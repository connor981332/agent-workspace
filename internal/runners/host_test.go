package runners

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunHostProjectLookup(t *testing.T) {
	caller := t.TempDir()
	project := t.TempDir()
	write := func(dir, name, script string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(name)), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), mode); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(caller)
	t.Setenv("PATH", caller)
	write(caller, "bin/rails", "#!/bin/sh\nexit 99\n", 0644)
	write(caller, "runtime", "#!/bin/sh\necho caller\n", 0755)
	write(project, "runtime", "#!/bin/sh\necho current-directory\n", 0755)
	write(project, "bin/runtime", "#!/bin/sh\necho project\n", 0755)
	write(project, "bin/only-project", "#!/bin/sh\necho only-project\n", 0755)
	write(project, "bin/rails", "#!/bin/sh\nprintf '%s\\n' \"$1\"\nexit 37\n", 0755)
	write(project, "bin/denied", "#!/bin/sh\n", 0644)
	bin := filepath.Join(project, "bin")

	for _, tc := range []struct {
		name, path, output, message string
		status                      int
	}{
		{"bin/rails", bin, "literal $HOME\n", "", 37},
		{"./bin/rails", bin, "literal $HOME\n", "", 37},
		{filepath.Join(bin, "rails"), "", "literal $HOME\n", "", 37},
		{"runtime", bin, "project\n", "", 0},
		{"only-project", bin, "only-project\n", "", 0},
		{"runtime", ":" + bin, "", "relative PATH", 126},
		{"runtime", "bin:" + bin, "", "relative PATH", 126},
		{"runtime", "missing:" + bin, "project\n", "", 0},
		{"runtime", "", "", "command not found", 127},
		{"bin/missing", bin, "", "command not found", 127},
		{"bin/denied", bin, "", "permission denied", 126},
		{"denied", bin, "", "permission denied", 126},
	} {
		t.Run(tc.name+"/"+tc.path, func(t *testing.T) {
			var out bytes.Buffer
			status, err := RunHost(project, []string{"PATH=" + caller, "PATH=" + tc.path},
				[]string{tc.name, "literal $HOME"}, Stdio{Out: &out})
			if status != tc.status || out.String() != tc.output ||
				(tc.message == "" && err != nil) ||
				(tc.message != "" && (err == nil || !strings.Contains(err.Error(), tc.message))) {
				t.Fatalf("status %d, output %q, error %v", status, out.String(), err)
			}
		})
	}
}
