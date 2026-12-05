package lanes

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/connor981332/agent-workspace/internal/evidence"
	"github.com/connor981332/agent-workspace/internal/forge"
	"github.com/connor981332/agent-workspace/internal/gitx/run"
	"github.com/connor981332/agent-workspace/internal/state"
)

// A report stays offline (R2): it shows what the forge said when a mutating sweep last asked it,
// and how long ago. aw sweep --refresh and aw sweep --apply ask it, and record the answer here.

const forgeCacheFile = "forge-proofs.json"

type forgeAnswer struct {
	Kind    string       `json:"kind"`
	Change  forge.Change `json:"change"`
	Checked string       `json:"checked"` // RFC 3339
}

func forgeKey(r state.LaneRepo, head string) string {
	return r.Path + "\x00" + r.BaseRef + "\x00" + head
}

func (m *Manager) forgeCachePath() string { return filepath.Join(m.archiveStateDir(), forgeCacheFile) }

func (m *Manager) readForgeCache() map[string]forgeAnswer {
	out := map[string]forgeAnswer{}
	if m.Store == nil {
		return out
	}
	b, err := os.ReadFile(m.forgeCachePath())
	if err == nil && len(b) < 4<<20 {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

// recordForgeAnswer keeps the latest answer for a lane repository's head, dropping entries for heads
// the repository has since left. It is a cache: losing a race with another sweep loses nothing.
func (m *Manager) recordForgeAnswer(r state.LaneRepo, head string, a forgeAnswer) {
	if m.Store == nil {
		return
	}
	all := m.readForgeCache()
	prefix := r.Path + "\x00" + r.BaseRef + "\x00"
	for k := range all {
		if strings.HasPrefix(k, prefix) {
			delete(all, k)
		}
	}
	all[forgeKey(r, head)] = a
	b, err := json.Marshal(all)
	if err != nil {
		return
	}
	f, err := os.CreateTemp(m.archiveStateDir(), ".forge-proofs-*")
	if err != nil {
		return
	}
	name := f.Name()
	defer os.Remove(name)
	_, err = f.Write(b)
	if cerr := f.Close(); err != nil || cerr != nil {
		return
	}
	_ = os.Rename(name, m.forgeCachePath())
}

// cachedForgeProof applies a recorded answer for exactly this head, saying how old it is, or says
// that the report did not ask the forge.
func (m *Manager) cachedForgeProof(r state.LaneRepo, ev *evidence.Repo, cache map[string]forgeAnswer, now time.Time) {
	a, ok := cache[forgeKey(r, ev.Head)]
	if !ok {
		ev.Reason += "; the forge was not asked, since a report stays offline"
		ev.NeedsForge = true
		return
	}
	ev.ForgeChecked = a.Checked
	ch := a.Change
	ev.Forge = &ch
	ago := ""
	if t, err := time.Parse(time.RFC3339, a.Checked); err == nil {
		ago = ", asked " + age(now.Sub(t)) + " ago"
	}
	if ch.Merged() {
		ev.Proof, ev.Reason = evidence.Forge, ""
		return
	}
	what := ch.Availability
	if ch.Availability == forge.Verified {
		what = fmt.Sprintf("change !%d was %s", ch.IID, ch.State)
	}
	ev.Reason += fmt.Sprintf(" (%s: %s%s)", a.Kind, what, ago)
	ev.NeedsForge = true
}

// refreshBases fetches each remote-tracking base the given lanes record, once, into its own
// remote-tracking ref. It never touches a branch, a working tree or the owner's checkout.
func (m *Manager) refreshBases(ctx context.Context, lanes []state.Lane) []string {
	var problems []string
	done := map[string]bool{}
	for _, l := range lanes {
		repos, err := state.LaneRepos(m.Store.DB(), l.Number)
		if err != nil {
			continue
		}
		for _, r := range repos {
			rest, ok := strings.CutPrefix(r.BaseRef, "refs/remotes/")
			if !ok {
				continue
			}
			remote, branch, ok := strings.Cut(rest, "/")
			if !ok {
				continue
			}
			owner := filepath.Join(m.WS.Owner, m.relOf(r))
			key := owner + "\x00" + r.BaseRef
			if done[key] {
				continue
			}
			done[key] = true
			stop := Beat(m.Progress, fmt.Sprintf("fetching %s in %s", rest, repoLabel(r)))
			_, err := run.In(owner).Run(ctx, "fetch", "--quiet", "--no-tags", remote, "+refs/heads/"+branch+":"+r.BaseRef)
			stop()
			if err != nil {
				problems = append(problems, fmt.Sprintf("%s: fetching %s failed: %v", repoLabel(r), rest, err))
			}
		}
	}
	slices.Sort(problems)
	return problems
}
