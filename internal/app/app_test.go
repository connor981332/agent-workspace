package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/connor981332/agent-workspace/internal/config"
	"github.com/connor981332/agent-workspace/internal/workspace"
)

const minimalConfig = "[workspace]\nname = \"Shop\"\nnamespace = \"shop\"\nschema = 1\n\n[projects.web]\nrepo = \"git@example.com:shop/web.git\"\n"

func workspaceDir(t *testing.T, toml string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, config.TeamFile), []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestOpenModes(t *testing.T) {
	ctx := context.Background()
	dir := workspaceDir(t, minimalConfig)
	for _, mode := range []Mode{ConfigOnly, Read} {
		a, err := Open(ctx, Options{Dir: dir, Mode: mode, Version: "test"})
		if err != nil {
			t.Fatalf("mode %d: %v", mode, err)
		}
		if a.Cfg == nil || a.Cfg.Workspace.Namespace != "shop" {
			t.Errorf("mode %d: configuration %+v", mode, a.Cfg)
		}
		if a.Store != nil {
			t.Errorf("mode %d opened a state before any exists", mode)
		}
		a.Close()
	}
	w, err := Open(ctx, Options{Dir: dir, Mode: Write, Version: "test"})
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	if w.Store == nil || w.Store.ReadOnly() != nil {
		t.Fatal("write did not open the state for writing")
	}
	w.Close()
	r, err := Open(ctx, Options{Dir: dir, Mode: Read, Version: "test"})
	if err != nil {
		t.Fatalf("read after write: %v", err)
	}
	defer r.Close()
	if r.Store == nil || r.Store.ReadOnly() == nil {
		t.Error("read did not open the existing state read-only")
	}
}

func TestOpenBrokenConfiguration(t *testing.T) {
	ctx := context.Background()
	dir := workspaceDir(t, minimalConfig+"unknown_key = 1\n")
	if _, err := Open(ctx, Options{Dir: dir, Mode: ConfigOnly, Version: "test"}); err == nil {
		t.Fatal("a broken configuration opened")
	}
	a, err := Open(ctx, Options{Dir: dir, Mode: ConfigOnly, Version: "test", Lenient: true})
	if err != nil {
		t.Fatalf("lenient: %v", err)
	}
	var cerrs config.Errors
	if a.WS == nil || a.Cfg != nil || !errors.As(a.Broken, &cerrs) {
		t.Errorf("lenient open = %+v, want the workspace and the configuration's errors", a)
	}
	if _, err := Open(ctx, Options{Dir: dir, Mode: Write, Version: "test", Lenient: true}); err == nil {
		t.Error("a state-changing command opened a broken configuration")
	}
}

func TestOpenOutsideAWorkspace(t *testing.T) {
	_, err := Open(context.Background(), Options{Dir: t.TempDir(), Mode: ConfigOnly})
	var nf *workspace.NotFoundError
	if !errors.As(err, &nf) {
		t.Errorf("error = %v, want workspace.NotFoundError", err)
	}
}
