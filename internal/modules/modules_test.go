package modules

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/connor981332/agent-workspace/internal/upgrade"
)

// workspace is an owner checkout as aw init leaves it.
func workspace(t *testing.T) string {
	owner := t.TempDir()
	if err := os.MkdirAll(filepath.Join(owner, ".aw"), 0o755); err != nil {
		t.Fatal(err)
	}
	return owner
}

func TestEveryModuleReads(t *testing.T) {
	all, err := Available()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) == 0 {
		t.Fatal("no modules")
	}
	for _, m := range all {
		if m.Summary == "" {
			t.Errorf("module %s has no summary", m.Name)
		}
		if _, err := walk(m.Name, "acme", "Acme"); err != nil {
			t.Errorf("module %s: %v", m.Name, err)
		}
	}
	if _, err := Read("no-such-module"); err == nil || !strings.Contains(err.Error(), "aw modules") {
		t.Errorf("Read of an unknown module: %v", err)
	}
}

func TestRenderFillsPlaceholders(t *testing.T) {
	got := render("{{NAME}} {{TITLE}} {{PORT:3900}}", "acme", "Acme")
	if want := "acme Acme ${AW_PORT_3900:-3900}"; got != want {
		t.Errorf("render = %q, want %q", got, want)
	}
}

func TestInstallRefreshEject(t *testing.T) {
	owner := workspace(t)
	if err := os.WriteFile(filepath.Join(owner, "workspace.toml"), []byte("[workspace]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := Install(owner, "acme", "Acme", "object-store")
	if err != nil {
		t.Fatal(err)
	}
	script := "scripts/bucket-provider"
	if !slices.Contains(res.Files, script) {
		t.Errorf("Install = %+v", res)
	}
	if info, err := os.Stat(filepath.Join(owner, script)); err != nil || info.Mode().Perm()&0o100 == 0 {
		t.Errorf("the script is not executable: %v %v", info, err)
	}
	for _, f := range res.Files {
		data, _ := os.ReadFile(filepath.Join(owner, f))
		if strings.Contains(string(data), "{{") {
			t.Errorf("%s keeps a placeholder", f)
		}
		if upgrade.Recorded(owner, f) != upgrade.Hash(data) {
			t.Errorf("%s is not recorded as managed", f)
		}
	}
	toml, _ := os.ReadFile(filepath.Join(owner, "workspace.toml"))
	if !strings.Contains(string(toml), "# Added by the object-store module.") {
		t.Errorf("workspace.toml has no fragment:\n%s", toml)
	}
	if _, err := os.Stat(filepath.Join(owner, ".aw", "instructions.md")); err != nil {
		t.Errorf("no instructions: %v", err)
	}
	if got := Installed(owner); !slices.Equal(got, []string{"object-store"}) {
		t.Errorf("Installed = %v", got)
	}
	if services, ports := Services(owner); !slices.Equal(services, []string{"garage"}) || !slices.Equal(ports, []int{3900}) {
		t.Errorf("Services = %v %v", services, ports)
	}
	if paths, _ := Paths(owner, "acme", "Acme"); !slices.Equal(paths, res.Files) {
		t.Errorf("Paths = %v, want %v", paths, res.Files)
	}
	if _, err := Install(owner, "acme", "Acme", "object-store"); err == nil {
		t.Error("installed the same module twice")
	}

	// A hand edit is reported and kept, unless take names it; a file that is gone is restored.
	edited := filepath.Join(owner, script)
	if err := os.WriteFile(edited, []byte("mine\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(owner, res.Files[0])
	if res.Files[0] == script {
		other = filepath.Join(owner, res.Files[1])
	}
	os.Remove(other)
	got, err := Refresh(owner, "acme", "Acme", nil)
	if err != nil || !slices.Equal(got, []string{script}) {
		t.Errorf("Refresh = %v, %v", got, err)
	}
	if data, _ := os.ReadFile(edited); string(data) != "mine\n" {
		t.Error("Refresh overwrote a hand edit")
	}
	if _, err := os.Stat(other); err != nil {
		t.Errorf("Refresh did not restore a missing file: %v", err)
	}
	if got, _ := Refresh(owner, "acme", "Acme", []string{script}); len(got) != 0 {
		t.Errorf("Refresh with take = %v", got)
	}
	if data, _ := os.ReadFile(edited); string(data) == "mine\n" {
		t.Error("Refresh with take kept the hand edit")
	}

	// An ejected file is the team's: Refresh leaves it alone.
	if out, err := Eject(owner, "acme", "Acme", script); err != nil || !slices.Equal(out, []string{script}) {
		t.Errorf("Eject(file) = %v, %v", out, err)
	}
	os.WriteFile(edited, []byte("ours\n"), 0o755)
	if got, _ := Refresh(owner, "acme", "Acme", nil); len(got) != 0 {
		t.Errorf("Refresh reported an ejected file: %v", got)
	}
	if data, _ := os.ReadFile(edited); string(data) != "ours\n" {
		t.Error("Refresh rewrote an ejected file")
	}
	out, err := Eject(owner, "acme", "Acme", "object-store")
	if err != nil || len(out) != len(res.Files)-1 || slices.Contains(out, script) {
		t.Errorf("Eject(module) = %v, %v", out, err)
	}
	if _, err := Eject(owner, "acme", "Acme", "nothing"); err == nil {
		t.Error("ejected something neither installed nor managed")
	}
}

func TestInstallRefusesToReplaceAFile(t *testing.T) {
	owner := workspace(t)
	path := filepath.Join(owner, "infra", "compose.d", "postgres.yaml")
	os.MkdirAll(filepath.Dir(path), 0o755)
	os.WriteFile(path, []byte("theirs\n"), 0o644)
	if _, err := Install(owner, "acme", "Acme", "postgres"); err == nil || !strings.Contains(err.Error(), "nothing was installed") {
		t.Errorf("Install over an existing file: %v", err)
	}
	if data, _ := os.ReadFile(path); string(data) != "theirs\n" || len(Installed(owner)) != 0 {
		t.Error("a refused install changed the workspace")
	}
}

func TestInstallNamesFilesFromTheNamespace(t *testing.T) {
	owner := workspace(t)
	res, err := Install(owner, "acme", "Acme", "dns-standin")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(res.Files, "infra/dns/acme-dev.test.zone") {
		t.Errorf("Files = %v", res.Files)
	}
}
