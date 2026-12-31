package app

import (
	"testing"

	"nook/internal/agent"
	"nook/internal/config"
	"nook/internal/llm"
)

func TestSetContextLimitRecomputesMaxTokensAndSurvivesModelSwitch(t *testing.T) {
	t.Setenv("OPENAI_CONTEXT_LIMIT", "")
	t.Setenv("ANTHROPIC_MAX_TOKENS", "")

	winA, maxA := 200000, 32768
	winB := 128000
	cfg := &config.File{
		DefaultProvider: "p",
		DefaultModel:    "a",
		Providers: map[string]config.Provider{
			"p": {
				API:     "chat",
				BaseURL: "http://127.0.0.1:1/v1",
				APIKey:  "k",
				Models: []config.Model{
					{ID: "a", ContextWindow: &winA, MaxTokens: &maxA},
					{ID: "b", ContextWindow: &winB},
				},
			},
		},
	}
	a := &App{
		Config:       cfg,
		Provider:     "p",
		Model:        cfg.Providers["p"].Models[0],
		ContextLimit: winA,
		Cfg: &agent.Config{
			ContextLimit: winA,
			Client:       &llm.Client{Model: "a", API: "chat", MaxTokens: maxA},
		},
	}

	if err := a.SetContextLimit(-1); err == nil {
		t.Fatal("expected error for negative context_window")
	}
	if a.ContextLimit != winA || a.Cfg.Client.MaxTokens != maxA {
		t.Fatalf("failed SetContextLimit mutated state: limit=%d max=%d", a.ContextLimit, a.Cfg.Client.MaxTokens)
	}

	// Shrink below MaxTokens: MaxTokens must clamp to usable budget.
	if err := a.SetContextLimit(16000); err != nil {
		t.Fatalf("SetContextLimit(16000): %v", err)
	}
	if a.ContextLimit != 16000 || a.Cfg.ContextLimit != 16000 {
		t.Fatalf("limit = %d/%d, want 16000", a.ContextLimit, a.Cfg.ContextLimit)
	}
	if a.Cfg.Client.MaxTokens != 4800 {
		t.Fatalf("clamped MaxTokens = %d, want 4800 (30%% of 16000)", a.Cfg.Client.MaxTokens)
	}

	// Grow back: MaxTokens must restore to configured maxA, not stay clamped at 4800.
	if err := a.SetContextLimit(512000); err != nil {
		t.Fatalf("SetContextLimit(512000): %v", err)
	}
	if a.ContextLimit != 512000 || a.Cfg.Client.MaxTokens != maxA {
		t.Fatalf("restored limit=%d max=%d, want 512000/%d", a.ContextLimit, a.Cfg.Client.MaxTokens, maxA)
	}

	// Preserve override across model switch.
	if _, _, _, err := a.SwitchModel("p", "b"); err != nil {
		t.Fatalf("SwitchModel(b): %v", err)
	}
	if a.ContextLimit != 512000 || a.Cfg.ContextLimit != 512000 {
		t.Fatalf("SwitchModel dropped override: got %d/%d, want 512000", a.ContextLimit, a.Cfg.ContextLimit)
	}

	// Clear override (0): falls back to model b's configured window.
	if err := a.SetContextLimit(0); err != nil {
		t.Fatalf("SetContextLimit(0): %v", err)
	}
	if a.ContextLimit != winB || a.Cfg.ContextLimit != winB {
		t.Fatalf("cleared limit = %d/%d, want %d", a.ContextLimit, a.Cfg.ContextLimit, winB)
	}
}
