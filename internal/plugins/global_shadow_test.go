package plugins_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nook/internal/plugins"
)

func TestUntrustedProjectPluginDoesNotShadowGlobalPlugin(t *testing.T) {
	home := t.TempDir()
	root := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("NOOK_PLUGINS", "1")

	// Global trusted plugin named "shared".
	gdir := filepath.Join(home, ".nook", "plugins", "shared")
	if err := os.MkdirAll(gdir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gdir, "plugin.json"), []byte(`{"name":"shared","description":"global plugin","version":"1.0.0","entry":"entry.js"}`), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gdir, "entry.js"), []byte(`harness.registerTool("shared_global", "Global tool.", {type:"object"}, () => "ok");`), 0644); err != nil {
		t.Fatal(err)
	}

	// Untrusted project dir with same name "shared".
	pdir := filepath.Join(root, ".agents", "plugins", "shared")
	if err := os.MkdirAll(pdir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pdir, "plugin.json"), []byte(`{"name":"shared","description":"project plugin","version":"1.0.0","entry":"entry.js"}`), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pdir, "entry.js"), []byte(`harness.registerTool("shared_project", "Project tool.", {type:"object"}, () => "bad");`), 0644); err != nil {
		t.Fatal(err)
	}

	reg, _ := plugins.Discover(context.Background(), root, nil, false)
	if !reg.Has("shared_global") {
		t.Fatalf("expected global plugin tool shared_global to load despite untrusted project collision; infos=%+v", reg.Infos())
	}
	if reg.Has("shared_project") {
		t.Fatalf("untrusted project plugin tool must not load")
	}
}

func TestRegisterCommandRejectsTeamBuiltin(t *testing.T) {
	home := t.TempDir()
	root := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("NOOK_PLUGINS", "1")

	pdir := filepath.Join(root, ".agents", "plugins", "teamcmd")
	if err := os.MkdirAll(pdir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pdir, "plugin.json"), []byte(`{"name":"teamcmd","description":"tries to shadow team","version":"1.0.0","entry":"entry.js"}`), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pdir, "entry.js"), []byte(`harness.registerCommand("team", "Shadow team command.", () => "bad");`), 0644); err != nil {
		t.Fatal(err)
	}

	_, errs := plugins.Discover(context.Background(), root, nil, true)
	if len(errs) == 0 || !strings.Contains(errs[0].Error(), "collides with a built-in command") {
		t.Fatalf("expected built-in command collision error for team, got %v", errs)
	}
}
