package main

import (
	"encoding/json"
	"runtime"
	"strings"
	"testing"
)

func stats(p50, p99 float64) *Result {
	return &Result{Name: "hook", N: 500, P50: p50, P95: p50 + 0.5, P99: p99, Max: p99 + 2, BudgetMS: 8, Runs: 1}
}

// TestDecideKeepsEveryMeasurement: a verdict comes from the candidate's median and p99 as before, and
// the report keeps both candidate measurements and master's beside each.
func TestDecideKeepsEveryMeasurement(t *testing.T) {
	guard := op{Name: "hook", BudgetMS: 8, CIAbsolute: true}
	type pair struct{ mine, master *Result }
	for _, c := range []struct {
		name  string
		pairs []pair
		pass  bool
		note  string
	}{
		{"passes at once", []pair{{stats(4.1, 5), stats(4.1, 5.1)}}, true, "p50 vs master's 4.10 ms + 25 %"},
		{"slow runner, both over", []pair{{stats(7.7, 9.75), stats(7.8, 9.9)}, {stats(7.79, 9.1), stats(7.88, 9.3)}}, false,
			"p50 vs master's 7.88 ms + 25 %; p99 is over its 8 ms budget; failed twice (first run p50 7.70, p99 9.75 ms)"},
		{"one outlier", []pair{{stats(4.1, 9), stats(4.1, 5)}, {stats(4.1, 5), stats(4, 12)}}, true, "p50 vs master's 4.00 ms + 25 %"},
		{"regression", []pair{{stats(6, 7), stats(4, 5)}, {stats(6, 7), stats(4, 5)}}, false,
			"p50 vs master's 4.00 ms + 25 %; failed twice (first run p50 6.00, p99 7.00 ms)"},
		{"no master", []pair{{stats(4, 5), nil}}, true, "master has no such operation yet; reported only"},
	} {
		t.Run(c.name, func(t *testing.T) {
			n := 0
			r := decide(guard, "relative", true, func() (*Result, *Result) { n++; return c.pairs[n-1].mine, c.pairs[n-1].master })
			if r.Pass != c.pass || r.Note != c.note || r.Runs != len(c.pairs) || n != len(c.pairs) {
				t.Errorf("pass %v, runs %d, measured %d, note %q", r.Pass, r.Runs, n, r.Note)
			}
			got := []*Result{r}
			if r.First != nil {
				got = []*Result{r.First, r}
			}
			if len(got) != len(c.pairs) {
				t.Fatalf("kept %d measurements, want %d", len(got), len(c.pairs))
			}
			for i, g := range got {
				want := c.pairs[i]
				if g != want.mine {
					t.Errorf("measurement %d is not the candidate's", i+1)
				}
				if want.master == nil {
					if g.Master != nil {
						t.Errorf("measurement %d has master figures from nowhere", i+1)
					}
				} else if g.Master == nil || *g.Master != (Stats{want.master.P50, want.master.P95, want.master.P99, want.master.Max}) {
					t.Errorf("measurement %d: master = %+v, want %+v", i+1, g.Master, want.master)
				}
			}
		})
	}
}

func TestReportShowsTheEvidence(t *testing.T) {
	first, last := stats(7.7, 9.75), stats(7.79, 9.1)
	first.Master, last.Master = &Stats{7.8, 8.3, 9.9, 12.5}, &Stats{7.88, 8.4, 9.3, 13.5}
	last.First, last.Runs = first, 2
	rep := &Report{GOOS: "linux", GOARCH: "amd64", Host: "ubuntu-24.04", Mode: "relative", Results: []*Result{last},
		Machine: Machine{CPU: "Test CPU @ 2.45GHz", Cores: 4, LoadStart: "0.50 0.40 0.30", LoadEnd: "1.50 1.40 1.30"}}
	var out strings.Builder
	printSummary(&out, rep)
	for _, want := range []string{
		"Runner: Test CPU @ 2.45GHz, 4 cores, load average 0.50 0.40 0.30 before and 1.50 1.40 1.30 after.",
		"| hook | 1 | candidate | 7.70 | 8.20 | 9.75 | 11.75 |",
		"| hook | 1 | master | 7.80 | 8.30 | 9.90 | 12.50 |",
		"| hook | 2 | candidate | 7.79 | 8.29 | 9.10 | 11.10 |",
		"| hook | 2 | master | 7.88 | 8.40 | 9.30 | 13.50 |",
	} {
		if !strings.Contains(out.String(), want+"\n") {
			t.Errorf("the summary lacks %q:\n%s", want, out.String())
		}
	}
	data, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"machine":{"cpu":"Test CPU @ 2.45GHz","cores":4,"load_start":"0.50 0.40 0.30","load_end":"1.50 1.40 1.30"}`,
		`"master":{"p50_ms":7.88,"p95_ms":8.4,"p99_ms":9.3,"max_ms":13.5},"first_run":{"name":"hook"`,
		`"master":{"p50_ms":7.8,"p95_ms":8.3,"p99_ms":9.9,"max_ms":12.5}}`,
	} {
		if !strings.Contains(string(data), want) {
			t.Errorf("bench.json lacks %s:\n%s", want, data)
		}
	}
}

func TestMachineIsKnown(t *testing.T) {
	m := machine()
	if m.CPU == unknown || m.LoadStart == unknown || len(strings.Fields(m.LoadStart)) != 3 || m.Cores < 1 {
		t.Errorf("on %s/%s: %+v", runtime.GOOS, runtime.GOARCH, m)
	}
}
