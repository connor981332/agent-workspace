// Package providers owns per-lane data (lifecycle.md, "Providers"): where getting teardown wrong
// destroys something. A provider acts only on what is recorded as the lane's, drops by exact recorded
// name, and never connects to a template.
package providers

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/state"
	"github.com/connor981332/agent-workspace/internal/workspace"
)

// Lane is what a provider knows about the lane it acts on.
type Lane struct {
	Number int    `json:"number"`
	Dir    string `json:"lane"`
	Name   string `json:"name"`
	Root   string `json:"root"`
	State  string `json:"state"`
	// Generation is the lane's, which says whether its data is ready. It is not part of the
	// external provider protocol.
	Generation int `json:"-"`
}

// Provider is one kind of per-lane data. owned is what is recorded as the lane's. record must be
// called before a new object is created, so that a crash leaves nothing unrecorded.
type Provider interface {
	// Create makes the lane's data, from the template where there is one.
	Create(ctx context.Context, l Lane, owned []string, record func(string) error) error
	// Reset returns the lane's data to its initial state.
	Reset(ctx context.Context, l Lane, owned []string, record func(string) error) error
	// Env returns the variables a lane's commands receive.
	Env(ctx context.Context, l Lane, owned []string) (map[string]string, error)
	// Discover returns objects project code made from recorded ones (S18), leaving out foreign.
	Discover(ctx context.Context, l Lane, owned, foreign []string) ([]string, error)
	// Drop removes one recorded object.
	Drop(ctx context.Context, l Lane, name string) error
	// Snapshot copies the lane's data under a name, and returns the objects it made, also when it
	// fails: the caller drops those, so it must name nothing it did not make.
	Snapshot(ctx context.Context, l Lane, name string, owned []string) ([]string, error)
	// Restore replaces the lane's data with a snapshot's objects.
	Restore(ctx context.Context, l Lane, name string, objects, owned []string) error
	// Describe reports what exists, for aw and aw doctor.
	Describe(ctx context.Context, l Lane, owned []string) (string, error)
}

// ErrNoSnapshots says a provider cannot take snapshots.
var ErrNoSnapshots = errors.New("this provider takes no snapshots")

var snapshotName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,30}$`)

// CheckSnapshotName refuses a name that could not be part of a database name.
func CheckSnapshotName(name string) error {
	if !snapshotName.MatchString(name) {
		return fmt.Errorf("%q is not a snapshot name → use lowercase letters, digits and underscores, starting with a letter, at most 31 characters", name)
	}
	return nil
}

// Set is a workspace's data, for one lane's commands.
type Set struct {
	Cfg      *config.Config
	Store    *state.Store
	Owner    string // the owner checkout, where external providers run
	StateDir func(lane int) (string, error)
}

// New returns the provider for a data block.
func (s *Set) New(name string) (Provider, error) {
	d, ok := s.Cfg.Lanes.Data[name]
	if !ok {
		return nil, fmt.Errorf("there is no [lanes.data.%s] → check workspace.toml", name)
	}
	switch d.Provider {
	case "postgres":
		p, err := newPostgres(d, s.Cfg.Workspace.Namespace)
		if err == nil {
			p.onlyProject, p.owner = s.rehearsalProject(), s.Owner
		}
		return p, err
	case "redis":
		r, err := newRedis(d)
		if err == nil {
			r.onlyProject = s.rehearsalProject()
		}
		return r, err
	case "external":
		return &external{name: name, data: d, owner: s.Owner, rehearsal: s.rehearsalExports()}, nil
	}
	return nil, fmt.Errorf("[lanes.data.%s] has an unknown provider %q → use postgres, redis or external", name, d.Provider)
}

// rehearsalProject is the Compose project a rehearsal's data must live in, or "" outside a rehearsal.
func (s *Set) rehearsalProject() string {
	if workspace.IsRehearsal(s.Owner) {
		return s.Cfg.Workspace.Namespace + "-infra"
	}
	return ""
}

// rehearsalExports is the shell prefix that gives a provider a rehearsal's names, or "" outside one.
func (s *Set) rehearsalExports() string {
	if !workspace.IsRehearsal(s.Owner) {
		return ""
	}
	ns := s.Cfg.Workspace.Namespace
	return "export AW_REHEARSAL=1 AW_NAMESPACE=" + ns + " AW_INFRA_PROJECT=" + ns + "-infra AW_INFRA_NETWORK=" + ns + "-dev-net; "
}

// Names returns the workspace's data names, sorted.
func (s *Set) Names() []string {
	out := make([]string, 0, len(s.Cfg.Lanes.Data))
	for name := range s.Cfg.Lanes.Data {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

func (s *Set) recorder(ctx context.Context, lane int, data string) func(string) error {
	return func(object string) error {
		return s.Store.Write(ctx, func(tx *sql.Tx) error { return state.RecordLaneData(tx, lane, data, object) })
	}
}

// Provision creates or resets a lane's data, and records the variables its commands receive.
func (s *Set) Provision(ctx context.Context, l Lane, data string, fromPool bool) error {
	p, err := s.New(data)
	if err != nil {
		return err
	}
	owned, err := state.LaneData(s.Store.DB(), l.Number, data)
	if err != nil {
		return err
	}
	// What an earlier generation or attempt recorded for the lane's commands goes first, so that a
	// reset or create that fails part-way hands no one stale credentials (#192).
	if err := s.forgetEnv(l, data); err != nil {
		return err
	}
	record := s.recorder(ctx, l.Number, data)
	// A recycled lane that was given no data, or a lane whose earlier attempt stopped part-way, has
	// nothing to reset, so it is created. What it did create is recorded and is reused.
	if fromPool && len(owned) > 0 {
		// Copies project code made since the last look (tests, usually) go back to nothing too.
		if err := s.Discover(ctx, l); err != nil {
			return err
		}
		if owned, err = state.LaneData(s.Store.DB(), l.Number, data); err != nil {
			return err
		}
		err = p.Reset(ctx, l, owned, record)
	} else {
		err = p.Create(ctx, l, owned, record)
	}
	if err != nil {
		return err
	}
	return s.WriteEnv(ctx, l, data)
}

// forgetEnv removes what a data block recorded for the lane's commands.
func (s *Set) forgetEnv(l Lane, data string) error {
	dir, err := s.StateDir(l.Number)
	if err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(dir, "data", data+".env")); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// WriteEnv records the variables a lane's commands receive from one data block, including the
// block's env templates.
func (s *Set) WriteEnv(ctx context.Context, l Lane, data string) error {
	p, err := s.New(data)
	if err != nil {
		return err
	}
	owned, err := state.LaneData(s.Store.DB(), l.Number, data)
	if err != nil {
		return err
	}
	vars, err := p.Env(ctx, l, owned)
	if err != nil {
		return err
	}
	out := map[string]string{}
	prefix := "AW_" + envWord(data) + "_"
	for k, v := range vars {
		if !strings.HasPrefix(k, "{") {
			out[prefix+k] = v
		}
	}
	for k, tmpl := range s.Cfg.Lanes.Data[data].Env {
		v, err := render(tmpl, vars, l)
		if err != nil {
			return fmt.Errorf("[lanes.data.%s.env] %s: %w", data, k, err)
		}
		out[k] = v
	}
	dir, err := s.StateDir(l.Number)
	if err != nil {
		return err
	}
	return writeEnvFile(filepath.Join(dir, "data", data+".env"), out)
}

var placeholder = regexp.MustCompile(`\{[a-z]+(:[A-Za-z0-9_]+)?\}`)

// render fills a value's placeholders: {lane}, {name}, {url} and {url:<database>}. A provider's Env
// offers them under keys of the form "{url:x}".
func render(tmpl string, vars map[string]string, l Lane) (string, error) {
	var bad error
	out := placeholder.ReplaceAllStringFunc(tmpl, func(p string) string {
		switch p {
		case "{lane}":
			return l.Dir
		case "{name}":
			return l.Name
		}
		if v, ok := vars[p]; ok {
			return v
		}
		bad = fmt.Errorf("%s is not something this provider offers", p)
		return p
	})
	return out, bad
}

func envWord(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z':
			return r - 'a' + 'A'
		case r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			return r
		}
		return '_'
	}, s)
}

func writeEnvFile(path string, vars map[string]string) error {
	keys := make([]string, 0, len(vars))
	for k, v := range vars {
		if strings.ContainsAny(v, "\n\r") {
			return fmt.Errorf("the value of %s has a line break, which an env file cannot hold", k)
		}
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var b strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&b, "%s=%s\n", k, vars[k])
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(b.String()), 0o600)
}

// Discover records objects project code made from the lane's recorded ones (S18). Another lane's
// recorded names are never taken, however they look.
func (s *Set) Discover(ctx context.Context, l Lane) error { return s.DiscoverData(ctx, l, s.Names()) }

// DiscoverData is Discover for some of the lane's data blocks only: a setup asks only the providers
// of the data it selected, so that a provider nothing uses is never contacted (#192).
func (s *Set) DiscoverData(ctx context.Context, l Lane, names []string) error {
	for _, data := range names {
		p, err := s.New(data)
		if err != nil {
			return err
		}
		owned, err := state.LaneData(s.Store.DB(), l.Number, data)
		if err != nil {
			return err
		}
		if len(owned) == 0 {
			continue
		}
		foreign, err := state.OtherLanesData(s.Store.DB(), l.Number, data)
		if err != nil {
			return err
		}
		found, err := p.Discover(ctx, l, owned, foreign)
		if err != nil {
			return fmt.Errorf("listing %s's data: %w", data, err)
		}
		record := s.recorder(ctx, l.Number, data)
		for _, name := range found {
			if err := record(name); err != nil {
				return err
			}
		}
	}
	return nil
}

// DropLane removes all of a lane's recorded data, by exact name. Each object's record goes when the
// object does, so a retry finishes the job and never touches anything else. A failure does not stop
// the rest: every other object is still dropped, and each one that could not be keeps its record, as
// evidence of what is left and what a retry acts on. A block whose copies could not be listed keeps
// all of its objects, since dropping a database first would hide the copies named after it.
func (s *Set) DropLane(ctx context.Context, l Lane) error {
	var failed []error
	for _, data := range s.Names() {
		if err := s.DiscoverData(ctx, l, []string{data}); err != nil {
			failed = append(failed, fmt.Errorf("%w; its data stays recorded", err))
			continue
		}
		p, err := s.New(data)
		if err != nil {
			return err
		}
		owned, err := state.LaneData(s.Store.DB(), l.Number, data)
		if err != nil {
			return err
		}
		// Longest first: a copy goes before the database it was named after.
		slices.SortFunc(owned, func(a, b string) int { return len(b) - len(a) })
		for _, object := range owned {
			if err := p.Drop(ctx, l, object); err != nil {
				failed = append(failed, fmt.Errorf("dropping %s of %s: %w", object, data, err))
				continue
			}
			if err := s.Store.Write(ctx, func(tx *sql.Tx) error { return state.ForgetLaneData(tx, l.Number, data, object) }); err != nil {
				return err
			}
		}
	}
	return errors.Join(failed...)
}

// Snapshot takes a named snapshot of the lane's data. Names are shared across the workspace, and a
// name in use is never overwritten. It copies only the blocks ready in the lane's generation, and
// records the others as absent, so that a restore knows to leave them alone; a provider nothing has
// activated is never contacted (#192). If a copy fails, the copies already made are dropped; any
// that cannot be stay recorded, and the snapshot is never restored.
func (s *Set) Snapshot(ctx context.Context, l Lane, name string) ([]string, error) {
	if err := CheckSnapshotName(name); err != nil {
		return nil, err
	}
	if existing, err := state.SnapshotNamed(s.Store.DB(), name); err != nil {
		return nil, err
	} else if len(existing) > 0 {
		return nil, fmt.Errorf("a snapshot named %s already exists, and a name in use is never overwritten → choose another name", name)
	}
	var members []string
	if err := s.Store.Write(ctx, func(tx *sql.Tx) error {
		members = nil
		for _, data := range s.Names() {
			a, err := state.ActivationOf(tx, l.Number, l.Generation, data)
			if err != nil {
				return err
			}
			membership := state.SnapshotAbsent
			if a.Ready() && len(a.Owned) > 0 {
				membership = state.SnapshotPending
				members = append(members, data)
			}
			if err := state.RecordSnapshot(tx, state.Snapshot{Data: data, Name: name, Lane: l.Number, Membership: membership}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	var taken []string
	fail := func(err error) ([]string, error) {
		return nil, errors.Join(err, s.abandonSnapshot(ctx, l, name))
	}
	for _, data := range members {
		p, err := s.New(data)
		if err != nil {
			return fail(err)
		}
		owned, err := state.LaneData(s.Store.DB(), l.Number, data)
		if err != nil {
			return fail(err)
		}
		objects, err := p.Snapshot(ctx, l, name, owned)
		membership := state.SnapshotMember
		if errors.Is(err, ErrNoSnapshots) {
			membership, objects, err = state.SnapshotAbsent, nil, nil
		}
		if err != nil {
			err = fmt.Errorf("snapshotting %s: %w", data, err)
			if len(objects) == 0 {
				return fail(err)
			}
			// Recorded before they are dropped, even if the command was cancelled, so that a copy that
			// cannot be dropped is known.
			if rerr := s.Store.Write(context.WithoutCancel(ctx), func(tx *sql.Tx) error {
				return state.SetSnapshot(tx, data, name, state.SnapshotPending, objects)
			}); rerr != nil {
				err = errors.Join(err, fmt.Errorf("recording its copies %s: %w", strings.Join(objects, ", "), rerr))
			}
			return fail(err)
		}
		if err := s.Store.Write(context.WithoutCancel(ctx), func(tx *sql.Tx) error { return state.SetSnapshot(tx, data, name, membership, objects) }); err != nil {
			return fail(err)
		}
		if membership == state.SnapshotMember {
			taken = append(taken, data)
		}
	}
	if len(taken) == 0 {
		err := errors.New("nothing in this workspace takes snapshots → only the postgres provider and external providers do")
		if len(members) == 0 {
			err = problem.Errorf("none of this lane's data is ready, so there is nothing to snapshot").WithFix("use it first, or aw setup " + l.Name)
		}
		return fail(err)
	}
	return taken, nil
}

// abandonSnapshot removes what a failed snapshot made, by the names its providers returned. A copy
// that cannot be dropped keeps its record, marked pending, so that it is known and never restored.
func (s *Set) abandonSnapshot(ctx context.Context, l Lane, name string) error {
	ctx = context.WithoutCancel(ctx)
	blocks, err := state.SnapshotNamed(s.Store.DB(), name)
	if err != nil {
		return err
	}
	var failed []error
	for _, b := range blocks {
		left := []string{}
		if len(b.Objects) > 0 {
			p, err := s.New(b.Data)
			if err != nil {
				left = b.Objects
				failed = append(failed, err)
			}
			for _, object := range b.Objects {
				if p == nil {
					break
				}
				if err := p.Drop(ctx, l, object); err != nil {
					left = append(left, object)
					failed = append(failed, fmt.Errorf("removing %s of the failed snapshot %s: %w", object, name, err))
				}
			}
		}
		if err := s.Store.Write(ctx, func(tx *sql.Tx) error {
			if len(left) == 0 {
				return state.ForgetSnapshot(tx, b.Data, name)
			}
			return state.SetSnapshot(tx, b.Data, name, state.SnapshotPending, left)
		}); err != nil {
			failed = append(failed, err)
		}
	}
	return errors.Join(failed...)
}

// Restored is what a restore did with each of the workspace's data blocks.
type Restored struct {
	// Data are the blocks replaced with the snapshot's copies.
	Data []string
	// Kept are the blocks the snapshot has no copy of, left as they were.
	Kept []string
	// Legacy says the snapshot predates membership records: whether it left out the blocks in
	// Kept, or they did not exist when it was taken, is unknown.
	Legacy bool
}

// Restore replaces the lane's data with a named snapshot: only the blocks the snapshot holds, each of
// which must be ready in the lane, checked before anything is replaced. The rest are left as they are.
func (s *Set) Restore(ctx context.Context, l Lane, name string) (Restored, error) {
	var out Restored
	blocks, err := state.SnapshotNamed(s.Store.DB(), name)
	if err != nil {
		return out, err
	}
	if len(blocks) == 0 {
		return out, fmt.Errorf("there is no snapshot named %s → aw snapshots lists them", name)
	}
	held := map[string]state.Snapshot{}
	for _, b := range blocks {
		if b.Membership == state.SnapshotPending {
			return out, problem.Errorf("the snapshot %s is incomplete: taking it failed, and its copy of %s (%s) could not be removed, so it is never restored", name, b.Data, strings.Join(b.Objects, ", ")).WithFix("drop those yourself, or choose another snapshot")
		}
		out.Legacy = out.Legacy || b.Membership == state.SnapshotLegacy
		if b.Represented() {
			held[b.Data] = b
		}
	}
	var unready []string
	for _, data := range s.Names() {
		if _, ok := held[data]; !ok {
			out.Kept = append(out.Kept, data)
			continue
		}
		a, err := state.ActivationOf(s.Store.DB(), l.Number, l.Generation, data)
		if err != nil {
			return out, err
		}
		if !a.Ready() || len(a.Owned) == 0 {
			unready = append(unready, data)
		}
	}
	if len(unready) > 0 {
		return out, problem.Errorf("the snapshot %s holds %s, which this lane has not made ready, so nothing was restored", name, strings.Join(unready, ", ")).WithFix("use it first, or aw setup " + l.Name)
	}
	for _, data := range s.Names() {
		snap, ok := held[data]
		if !ok {
			continue
		}
		p, err := s.New(data)
		if err != nil {
			return out, err
		}
		owned, err := state.LaneData(s.Store.DB(), l.Number, data)
		if err != nil {
			return out, err
		}
		if err := p.Restore(ctx, l, name, snap.Objects, owned); err != nil {
			return out, fmt.Errorf("restoring %s: %w", data, err)
		}
		out.Data = append(out.Data, data)
	}
	if len(out.Data) == 0 {
		return out, problem.Errorf("the snapshot %s holds none of this workspace's data", name).WithFix("aw snapshots lists them")
	}
	return out, nil
}
