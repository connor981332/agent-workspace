package timing

import (
	"bytes"
	"regexp"
	"testing"
	"time"
)

func TestPhasesAreRecordedInOrder(t *testing.T) {
	r := Start()
	time.Sleep(2 * time.Millisecond)
	r.Mark("load")
	r.Mark("parse")
	ph := r.Phases()
	if len(ph) != 2 || ph[0].Name != "load" || ph[1].Name != "parse" {
		t.Fatalf("phases = %+v", ph)
	}
	if ph[0].Duration < 2*time.Millisecond {
		t.Errorf("load took %v, want at least the 2ms slept", ph[0].Duration)
	}
	if r.Total() < ph[0].Duration+ph[1].Duration {
		t.Errorf("total %v is less than its phases", r.Total())
	}
}

func TestReport(t *testing.T) {
	r := Start()
	r.Mark("load")
	var b bytes.Buffer
	r.Report(&b, "hook")
	if !regexp.MustCompile(`^aw: timings: hook load=\d+\.\d{3}ms total=\d+\.\d{3}ms\n$`).MatchString(b.String()) {
		t.Errorf("report = %q", b.String())
	}
}

func TestDebug(t *testing.T) {
	t.Setenv("AW_DEBUG", "1")
	if !Debug() {
		t.Error("AW_DEBUG=1 is not debug")
	}
	t.Setenv("AW_DEBUG", "true")
	if Debug() {
		t.Error("only AW_DEBUG=1 asks for timings")
	}
}
