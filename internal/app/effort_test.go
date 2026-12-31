package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// setupEffortApp starts on r1 (reasoning, no configured effort); r2 configures
// an effort without the reasoning flag; plain is a non-reasoning model.
func setupEffortApp(t *testing.T) *App {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("KEY_A", "key-a")
	root := t.TempDir()
	cfg := `{"defaultProvider": "p", "defaultModel": "r1", "providers": {"p": {
		"baseUrl": "http://127.0.0.1:11/v1", "api": "chat", "apiKey": "$KEY_A",
		"models": [{"id": "r1", "reasoning": true}, {"id": "r2", "effort": "Medium"}, {"id": "plain"}]}}}`
	if err := os.WriteFile(filepath.Join(root, ".nook.json"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	a, err := Setup(Params{WorkspaceTrust: "trust", Root: root, MaxSteps: 5})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Store.Close() })
	return a
}

func wantEffortState(t *testing.T, a *App, effort, session, modelDefault string) {
	t.Helper()
	if e, s, m := a.EffortState(); e != effort || s != session || m != modelDefault {
		t.Fatalf("EffortState = (%q, %q, %q), want (%q, %q, %q)", e, s, m, effort, session, modelDefault)
	}
}

func TestSessionEffortOverride(t *testing.T) {
	a := setupEffortApp(t)
	wantEffortState(t, a, "", "", "")
	if err := a.SetSessionEffort(" High "); err != nil {
		t.Fatal(err)
	}
	wantEffortState(t, a, "high", "high", "")
	if err := a.SetSessionEffort("ultra"); err == nil || !strings.Contains(err.Error(), `use low, medium or high, or "" for the model default`) {
		t.Fatalf("SetSessionEffort(ultra) err = %v", err)
	}
	wantEffortState(t, a, "high", "high", "")

	// A model that configures an effort takes an override without the reasoning flag.
	if _, _, _, err := a.SwitchModel("", "r2"); err != nil {
		t.Fatal(err)
	}
	wantEffortState(t, a, "high", "high", "medium")
	if err := a.SetSessionEffort(""); err != nil {
		t.Fatal(err)
	}
	wantEffortState(t, a, "medium", "", "medium")

	// The session's own requests read the override; the client keeps its config.
	if err := a.SetSessionEffort("low"); err != nil {
		t.Fatal(err)
	}
	if a.Cfg.SessionEffort() != "low" || a.Cfg.Client.Effort != "medium" {
		t.Fatalf("session effort %q, client effort %q", a.Cfg.SessionEffort(), a.Cfg.Client.Effort)
	}

	if _, err := a.NewSession(); err != nil {
		t.Fatal(err)
	}
	wantEffortState(t, a, "medium", "", "medium")
}

func TestSessionEffortRefusedForNonReasoningModel(t *testing.T) {
	a := setupEffortApp(t)
	if err := a.SetSessionEffort("high"); err != nil {
		t.Fatal(err)
	}
	// Without an explicit effort the switch succeeds and drops the override.
	sw, err := a.SwitchModelWithEffort("", "plain", nil)
	if err != nil {
		t.Fatal(err)
	}
	if sw.Model != "plain" || !sw.EffortFallback {
		t.Fatalf("switch = %+v, want plain with EffortFallback", sw)
	}
	wantEffortState(t, a, "", "", "")
	if err := a.SetSessionEffort("high"); err == nil || !strings.Contains(err.Error(), `model "plain" does not take a reasoning effort`) {
		t.Fatalf("SetSessionEffort on plain err = %v", err)
	}
	wantEffortState(t, a, "", "", "")
}

func TestSwitchModelWithExplicitEffort(t *testing.T) {
	a := setupEffortApp(t)
	high, low, bad, none := "high", "low", "ultra", ""

	// An explicit effort the target cannot take fails the whole switch.
	if _, err := a.SwitchModelWithEffort("", "plain", &high); err == nil || !strings.Contains(err.Error(), "does not take a reasoning effort") {
		t.Fatalf("explicit effort on plain err = %v", err)
	}
	if _, err := a.SwitchModelWithEffort("", "r2", &bad); err == nil || !strings.Contains(err.Error(), "use low, medium or high") {
		t.Fatalf("invalid explicit effort err = %v", err)
	}
	if a.Model.ID != "r1" || a.Cfg.Client.Model != "r1" {
		t.Fatalf("failed switches moved the model to %s (client %s)", a.Model.ID, a.Cfg.Client.Model)
	}
	wantEffortState(t, a, "", "", "")

	sw, err := a.SwitchModelWithEffort("", "r2", &low)
	if err != nil {
		t.Fatal(err)
	}
	if sw.Model != "r2" || sw.EffortFallback {
		t.Fatalf("switch = %+v", sw)
	}
	wantEffortState(t, a, "low", "low", "medium")

	if _, err := a.SwitchModelWithEffort("", "r1", &none); err != nil {
		t.Fatal(err)
	}
	wantEffortState(t, a, "", "", "")
}
