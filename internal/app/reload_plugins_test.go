package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nook/internal/agent"
	"nook/internal/config"
	"nook/internal/llm"
	"nook/internal/tools"
)

func writeAppTestPlugin(t *testing.T, root, name, js string) {
	t.Helper()
	dir := filepath.Join(root, ".agents", "plugins", name)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"name":"` + name + `","description":"test plugin","version":"1.0.0","entry":"entry.js"}`
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(manifest), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "entry.js"), []byte(js), 0644); err != nil {
		t.Fatal(err)
	}
}

func hasTool(defs []llm.ToolDef, name string) bool {
	for _, d := range defs {
		if d.Function.Name == name {
			return true
		}
	}
	return false
}

func TestReloadPluginsUpdatesToolsPreservesTeamModeAndRebuildsDeferredDir(t *testing.T) {
	home := t.TempDir()
	root := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("NOOK_PLUGINS", "1")

	writeAppTestPlugin(t, root, "alpha", `harness.registerTool("alpha_tool", "Alpha helper.", {type: "object"}, () => "alpha");`)

	deferOn := true
	a := &App{
		Root:             root,
		WorkspaceTrusted: true,
		Config:           &config.File{DeferredTools: &deferOn},
		baseSystem:       "BASE SYSTEM",
		Cfg: &agent.Config{
			Exec:   &tools.Executor{Root: root},
			System: "BASE SYSTEM",
		},
	}
	a.SetTeamMode(true)
	a.ReloadPlugins(context.Background())

	if !hasTool(a.Cfg.DeferredTools, "alpha_tool") || !strings.Contains(a.Cfg.System, "alpha_tool") {
		t.Fatalf("after initial reload: deferred=%+v system=%q", a.Cfg.DeferredTools, a.Cfg.System)
	}
	for _, td := range tools.TeamToolDefs() {
		if !hasTool(a.Cfg.Tools, td.Function.Name) {
			t.Fatalf("team tool %q missing after reload", td.Function.Name)
		}
	}

	// Replace alpha with beta and reload again.
	if err := os.RemoveAll(filepath.Join(root, ".agents", "plugins", "alpha")); err != nil {
		t.Fatal(err)
	}
	writeAppTestPlugin(t, root, "beta", `harness.registerTool("beta_tool", "Beta helper.", {type: "object"}, () => "beta");`)
	a.ReloadPlugins(context.Background())

	if hasTool(a.Cfg.Tools, "alpha_tool") || hasTool(a.Cfg.DeferredTools, "alpha_tool") || strings.Contains(a.Cfg.System, "alpha_tool") {
		t.Fatalf("alpha_tool leaked after reload: tools=%d deferred=%+v system=%q", len(a.Cfg.Tools), a.Cfg.DeferredTools, a.Cfg.System)
	}
	if !hasTool(a.Cfg.DeferredTools, "beta_tool") || !strings.Contains(a.Cfg.System, "beta_tool") {
		t.Fatalf("beta_tool missing after reload: deferred=%+v system=%q", a.Cfg.DeferredTools, a.Cfg.System)
	}
	if strings.Count(a.Cfg.System, "Deferred tools (") != 1 {
		t.Fatalf("deferred directory duplicated in system prompt: %q", a.Cfg.System)
	}
	if !a.TeamMode() {
		t.Fatal("teamMode unexpectedly cleared on reload")
	}
	for _, td := range tools.TeamToolDefs() {
		if !hasTool(a.Cfg.Tools, td.Function.Name) {
			t.Fatalf("team tool %q missing after second reload", td.Function.Name)
		}
	}

	// Also verify eager (non-deferred) mode updates a.Cfg.Tools directly.
	deferOff := false
	a.Config.DeferredTools = &deferOff
	a.ReloadPlugins(context.Background())
	if !hasTool(a.Cfg.Tools, "beta_tool") {
		t.Fatalf("expected beta_tool in eager Cfg.Tools after reload")
	}
	if strings.Contains(a.Cfg.System, "Deferred tools (") {
		t.Fatalf("expected deferred directory removed when defer=false, got %q", a.Cfg.System)
	}
}
