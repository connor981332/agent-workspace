package lifecycle

import (
	"maps"
	"slices"
	"testing"

	"github.com/connor981332/agent-workspace/internal/config"
)

// dataWorkspace is a workspace with three data blocks and four projects: web depends on api, docs
// and worker on nothing. scoped makes db api's, and cache shared by api and worker; files stays the
// lane's either way.
func dataWorkspace(scoped bool) *config.Config {
	hooks := func() config.ProjectLifecycle {
		return config.ProjectLifecycle{Prepare: &config.Hook{Run: "p"}, Setup: &config.Hook{Run: "s"}, Reset: &config.Hook{Run: "r"}}
	}
	c := &config.Config{Projects: map[string]*config.Project{
		"api":    {Install: "bundle", Lifecycle: hooks()},
		"web":    {Install: "npm ci", DependsOn: []string{"api"}, Lifecycle: hooks()},
		"docs":   {Lifecycle: hooks()},
		"worker": {Lifecycle: config.ProjectLifecycle{Setup: &config.Hook{Run: "s"}}},
	}}
	c.Lifecycle.Prepare = &config.Hook{Run: "p"}
	c.Lanes.Data = map[string]*config.Data{"db": {Provider: "external"}, "cache": {Provider: "redis"}, "files": {Provider: "external"}}
	if scoped {
		c.Lanes.Data["db"].Projects = []string{"api"}
		c.Lanes.Data["cache"].Projects = []string{"worker", "api"}
	}
	return c
}

var (
	// What the lane-wide lifecycle plans and runs at claim. An unscoped workspace keeps it exactly.
	lanePlan = []string{"data.cache", "data.db", "data.files", "prepare", "api.prepare", "docs.prepare", "web.prepare",
		"api.install", "api.setup", "docs.setup", "web.install", "web.setup", "worker.setup"}
	laneAtClaim = []string{"data.cache", "data.db", "data.files", "prepare", "api.prepare", "docs.prepare", "web.prepare"}

	scopedPlan = []string{"data.files", "prepare", "data.cache", "data.db", "api.prepare", "docs.prepare", "web.prepare",
		"api.install", "api.setup", "docs.setup", "web.install", "web.setup", "worker.setup"}
	scopedAtClaim = []string{"data.files", "prepare", "docs.prepare"}
)

func TestPlanGolden(t *testing.T) {
	for _, tc := range []struct {
		name          string
		scoped, eager bool
		plan, claim   []string
	}{
		{"unscoped lazy", false, false, lanePlan, laneAtClaim},
		{"unscoped eager", false, true, lanePlan, lanePlan},
		{"scoped lazy", true, false, scopedPlan, scopedAtClaim},
		{"scoped eager", true, true, scopedPlan, scopedPlan},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := dataWorkspace(tc.scoped)
			if tc.eager {
				c.Lanes.Setup = "eager"
			}
			// Many runs, so that an order that leans on map iteration shows.
			for range 20 {
				steps := Plan(c, false, nil)
				if got := Names(steps); !slices.Equal(got, tc.plan) {
					t.Fatalf("plan: got %v, want %v", got, tc.plan)
				}
				if got := Names(AtClaim(c, steps)); !slices.Equal(got, tc.claim) {
					t.Fatalf("at claim: got %v, want %v", got, tc.claim)
				}
			}
		})
	}
}

func TestPlanRecordsSelection(t *testing.T) {
	steps := map[string]Step{}
	for _, s := range Plan(dataWorkspace(true), false, nil) {
		steps[s.Name] = s
	}
	for name, want := range map[string]struct {
		consumers, uses []string
		deferred        bool
	}{
		"data.files":   {},
		"prepare":      {},
		"data.db":      {consumers: []string{"api"}, deferred: true},
		"data.cache":   {consumers: []string{"api", "worker"}, deferred: true},
		"api.prepare":  {uses: []string{"cache", "db"}, deferred: true},
		"web.prepare":  {uses: []string{"cache", "db"}, deferred: true},
		"docs.prepare": {},
		"api.install":  {uses: []string{"cache", "db"}},
		"worker.setup": {uses: []string{"cache"}},
		"docs.setup":   {},
	} {
		s := steps[name]
		if !slices.Equal(s.Consumers, want.consumers) || !slices.Equal(s.Uses, want.uses) || s.Deferred() != want.deferred {
			t.Errorf("%s: consumers %v, uses %v, deferred %v; want %v, %v, %v", name, s.Consumers, s.Uses, s.Deferred(), want.consumers, want.uses, want.deferred)
		}
	}
	for _, s := range Plan(dataWorkspace(false), false, nil) {
		if s.Consumers != nil || s.Uses != nil || s.Deferred() {
			t.Errorf("unscoped %s: consumers %v, uses %v, deferred %v", s.Name, s.Consumers, s.Uses, s.Deferred())
		}
	}
}

func TestSelectData(t *testing.T) {
	for _, tc := range []struct {
		name     string
		projects []string
		scoped   []string // with db and cache scoped
	}{
		{"empty claim", nil, []string{"files"}},
		{"command outside every project", []string{""}, []string{"files"}},
		{"unrelated project", []string{"docs"}, []string{"files"}},
		{"consumer", []string{"api"}, []string{"cache", "db", "files"}},
		{"shared provider", []string{"worker"}, []string{"cache", "files"}},
		{"shared provider, both consumers", []string{"worker", "api"}, []string{"cache", "db", "files"}},
		{"transitive dependency", []string{"web"}, []string{"cache", "db", "files"}},
		{"multiple projects", []string{"docs", "worker"}, []string{"cache", "files"}},
		{"unknown project", []string{"mobile"}, []string{"files"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := SelectData(dataWorkspace(true), tc.projects); !slices.Equal(got, tc.scoped) {
				t.Errorf("scoped: got %v, want %v", got, tc.scoped)
			}
			if got, all := SelectData(dataWorkspace(false), tc.projects), []string{"cache", "db", "files"}; !slices.Equal(got, all) {
				t.Errorf("unscoped: got %v, want %v", got, all)
			}
		})
	}
}

func TestDemand(t *testing.T) {
	c := dataWorkspace(true)
	c.Projects["api"].DependsOn = []string{"lib", "web"} // a cycle, and a name the workspace lacks
	if got, want := Demand(c, []string{"web", "web"}), []string{"api", "web"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if got := Demand(c, nil); len(got) != 0 {
		t.Errorf("no projects: got %v", got)
	}
}

func TestConsumers(t *testing.T) {
	c := dataWorkspace(true)
	c.Lanes.Data["db"].Projects = []string{"web", "api", "web"}
	if got, want := Consumers(c, "db"), []string{"api", "web"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if c.Lanes.Data["db"].Projects[0] != "web" {
		t.Error("Consumers changed the configuration")
	}
	c.Lanes.Data["db"].Projects = []string{}
	if got := Consumers(c, "db"); got != nil {
		t.Errorf("an empty list is the lane's data: got %v", got)
	}
	if got := Consumers(c, "missing"); got != nil {
		t.Errorf("missing block: got %v", got)
	}
}

func TestLanePlanCheckout(t *testing.T) {
	for _, tc := range []struct {
		name string
		have []string
		want []string
	}{
		{"nothing checked out", []string{}, []string{"data.files", "prepare"}},
		{"unrelated project", []string{"docs"}, []string{"data.files", "prepare", "docs.prepare", "docs.setup"}},
		{"shared provider", []string{"worker"}, []string{"data.files", "prepare", "data.cache", "worker.setup"}},
		{"consumer with its dependent", []string{"api", "web"}, []string{"data.files", "prepare", "data.cache", "data.db",
			"api.prepare", "web.prepare", "api.install", "api.setup", "web.install", "web.setup"}},
		{"every project", nil, scopedPlan},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := dataWorkspace(true)
			steps := LanePlan(c, false, nil, tc.have, nil)
			if got := Names(steps); !slices.Equal(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
			// Checking a project out activates nothing: at claim time no scoped data runs.
			for _, s := range AtClaim(c, steps) {
				if s.Deferred() {
					t.Errorf("%s runs at claim", s.Name)
				}
			}
		})
	}
	// Unscoped, checkout keeps every data step.
	if got := Names(LanePlan(dataWorkspace(false), false, nil, []string{"docs"}, nil)); !slices.Equal(got[:3], []string{"data.cache", "data.db", "data.files"}) {
		t.Errorf("unscoped: got %v", got)
	}
}

func TestLanePlanFromPool(t *testing.T) {
	c := dataWorkspace(true)
	got := Names(LanePlan(c, true, nil, []string{"api", "docs"}, []string{"docs.setup"}))
	want := []string{"data.files", "prepare", "data.cache", "data.db", "api.prepare", "docs.prepare", "api.install", "api.reset", "docs.setup"}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestNeededScoped(t *testing.T) {
	c := dataWorkspace(true)
	for _, tc := range []struct {
		name    string
		project string
		after   []string
		want    map[string]bool
	}{
		{"workspace command", "", nil, map[string]bool{"data.files": true, "prepare": true, "data.db": false, "data.cache": false, "api.setup": false}},
		{"unrelated project", "docs", nil, map[string]bool{"data.files": true, "data.db": false, "data.cache": false, "docs.setup": true}},
		{"consumer", "api", nil, map[string]bool{"data.db": true, "data.cache": true, "api.prepare": true, "web.setup": false}},
		{"shared provider", "worker", nil, map[string]bool{"data.cache": true, "data.db": false}},
		{"transitive", "web", nil, map[string]bool{"data.db": true, "data.cache": true, "api.setup": false}},
		{"after a consumer's step", "docs", []string{"api.setup"}, map[string]bool{"data.db": true, "api.setup": true, "api.install": false}},
		{"a block no longer configured", "docs", nil, map[string]bool{"data.gone": true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			need := Needed(c, tc.project, tc.after)
			for _, step := range slices.Sorted(maps.Keys(tc.want)) {
				if need(step) != tc.want[step] {
					t.Errorf("%s: got %v, want %v", step, need(step), tc.want[step])
				}
			}
		})
	}
	// Unscoped, every command waits for every data step, as before.
	need := Needed(dataWorkspace(false), "docs", nil)
	for _, step := range []string{"data.db", "data.cache", "data.files"} {
		if !need(step) {
			t.Errorf("unscoped %s: not needed", step)
		}
	}
}

// arranged is a run's schedule by step name, its projects in name order.
func arranged(s schedule) (claim, data []string, projects map[string][]string) {
	projects = map[string][]string{}
	for p, list := range s.projects {
		projects[p] = Names(list)
	}
	return Names(s.claim), Names(s.data), projects
}

func TestArrange(t *testing.T) {
	for _, tc := range []struct {
		name     string
		scoped   bool
		run      []string // the Runner's Projects
		claim    []string
		data     []string
		projects map[string][]string
	}{
		{"unscoped, every step", false, nil, laneAtClaim, nil, map[string][]string{
			"api": {"api.install", "api.setup"}, "docs": {"docs.setup"}, "web": {"web.install", "web.setup"}, "worker": {"worker.setup"}}},
		{"unscoped, empty claim", false, []string{}, laneAtClaim, nil, map[string][]string{}},
		{"unscoped, one project", false, []string{"api"}, laneAtClaim, nil, map[string][]string{"api": {"api.install", "api.setup"}}},

		{"eager or aw setup", true, nil, scopedAtClaim, []string{"data.cache", "data.db"}, map[string][]string{
			"api": {"api.prepare", "api.install", "api.setup"}, "docs": {"docs.setup"},
			"web": {"web.prepare", "web.install", "web.setup"}, "worker": {"worker.setup"}}},
		{"empty claim", true, []string{}, scopedAtClaim, nil, map[string][]string{}},
		{"unrelated command", true, []string{"docs"}, scopedAtClaim, nil, map[string][]string{"docs": {"docs.setup"}}},
		{"consumer", true, []string{"api"}, scopedAtClaim, []string{"data.cache", "data.db"}, map[string][]string{
			"api": {"api.prepare", "api.install", "api.setup"}}},
		{"shared provider", true, []string{"worker"}, scopedAtClaim, []string{"data.cache"}, map[string][]string{"worker": {"worker.setup"}}},
		{"shared provider, both consumers", true, []string{"worker", "api"}, scopedAtClaim, []string{"data.cache", "data.db"}, map[string][]string{
			"api": {"api.prepare", "api.install", "api.setup"}, "worker": {"worker.setup"}}},
		{"transitive dependency", true, []string{"web"}, scopedAtClaim, []string{"data.cache", "data.db"}, map[string][]string{
			"web": {"web.prepare", "web.install", "web.setup"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := dataWorkspace(tc.scoped)
			r := &Runner{Cfg: c, Projects: tc.run}
			claim, data, projects := arranged(r.arrange(Plan(c, false, nil)))
			if !slices.Equal(claim, tc.claim) {
				t.Errorf("claim: got %v, want %v", claim, tc.claim)
			}
			if !slices.Equal(data, tc.data) {
				t.Errorf("data: got %v, want %v", data, tc.data)
			}
			if !maps.EqualFunc(projects, tc.projects, slices.Equal) {
				t.Errorf("projects: got %v, want %v", projects, tc.projects)
			}
		})
	}
}
