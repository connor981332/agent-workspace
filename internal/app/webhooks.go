package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/problem"
	"github.com/connor981332/agent-workspace/internal/procs"
	"github.com/connor981332/agent-workspace/internal/state"
)

type webhookRecord struct {
	Lane  int    `json:"lane"`
	Name  string `json:"name"`
	PID   int    `json:"pid"`
	Start string `json:"start"`
	Log   string `json:"log"`
}

func webhookKey(provider string) string { return "webhook:" + provider }

// WebhookHolder is the name of the lane, or the owner, that receives a provider's webhooks, or "".
func (w *App) WebhookHolder(provider string) string {
	raw, _ := w.Store.Meta(webhookKey(provider))
	var rec webhookRecord
	if json.Unmarshal([]byte(raw), &rec) != nil {
		return ""
	}
	return rec.Name
}

// WebhookResult is what aw webhook did.
type WebhookResult struct {
	Stopped bool   // the forwarder was stopped, and nothing receives the webhooks
	Lane    string // the lane, or the owner, that receives them now
	URL     string // where they arrive
}

// ForwardWebhooks sends a provider's webhooks to the caller's lane, on the seat it holds, or with
// stop, to nobody. The lane that received them before is told.
func (w *App) ForwardWebhooks(ctx context.Context, provider string, hook *config.Webhook, stop bool) (WebhookResult, error) {
	m := w.Lanes()
	n := m.CallerLane()
	name := "the owner"
	if n > 0 {
		l, err := state.LaneByNumber(w.Store.DB(), n)
		if err != nil {
			return WebhookResult{}, err
		}
		name = l.Name
	}
	raw, _ := w.Store.Meta(webhookKey(provider))
	var previous webhookRecord
	if raw != "" && json.Unmarshal([]byte(raw), &previous) == nil && previous.PID > 0 {
		procs.Stop(procs.Proc{PID: previous.PID, Start: previous.Start, Log: previous.Log}, 2*time.Second)
		if previous.Lane != n && previous.Lane > 0 {
			msg := fmt.Sprintf("Lane %s now receives the %s webhooks, so this lane no longer does.", name, provider)
			if err := w.Store.Write(ctx, addNote(previous.Lane, msg)); err != nil {
				return WebhookResult{}, err
			}
		}
	}
	if stop {
		return WebhookResult{Stopped: true}, w.Store.SetMeta(ctx, webhookKey(provider), "")
	}
	project, sname, s := ServerOf(w.Cfg, hook.Server)
	if s == nil {
		return WebhookResult{}, problem.Errorf("[webhooks.%s] server %q is not configured", provider, hook.Server).WithFix("name it as <project>.<server>")
	}
	seat := -1
	leases, err := state.Leases(w.Store.DB())
	if err != nil {
		return WebhookResult{}, err
	}
	for _, l := range leases {
		r, err := w.Broker().Lookup(l.Resource)
		if err == nil && l.Lane == n && slices.Contains(r.Servers, project+"."+sname) {
			seat = l.Seat
		}
	}
	if seat < 0 {
		return WebhookResult{}, problem.New("this lane holds no seat on the server that receives these webhooks", "run aw serve first")
	}
	url := fmt.Sprintf("http://localhost:%d%s", Port(w.Cfg, s, seat), hook.Path)
	where, err := m.LocateIn(n, project)
	if err != nil {
		return WebhookResult{}, err
	}
	dir, err := w.WS.StateDir()
	if err != nil {
		return WebhookResult{}, err
	}
	log := filepath.Join(dir, "webhooks", provider+".log")
	p, err := procs.Start(ctx, procs.Spec{Command: strings.ReplaceAll(hook.Listen, "{url}", url), Dir: where.Dir, Env: where.Env, Log: log})
	if err != nil {
		return WebhookResult{}, fmt.Errorf("the %s forwarder did not start: %w", provider, err)
	}
	data, _ := json.Marshal(webhookRecord{Lane: n, Name: name, PID: p.PID, Start: p.Start, Log: log})
	if err := w.Store.SetMeta(ctx, webhookKey(provider), string(data)); err != nil {
		return WebhookResult{}, err
	}
	return WebhookResult{Lane: name, URL: url}, nil
}

func addNote(lane int, msg string) func(*sql.Tx) error {
	return func(tx *sql.Tx) error { return state.AddNotification(tx, lane, "webhook", msg) }
}
