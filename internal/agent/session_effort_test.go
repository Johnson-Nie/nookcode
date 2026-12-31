package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"nook/internal/llm"
)

// captureEfforts serves chat completions with replies in order (the last one
// repeats) and records the reasoning_effort of each request (nil when absent).
func captureEfforts(t *testing.T, replies ...string) (*httptest.Server, func() []any) {
	t.Helper()
	var mu sync.Mutex
	var efforts []any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		reply := replies[min(len(efforts), len(replies)-1)]
		efforts = append(efforts, body["reasoning_effort"])
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, forkCompactTextSSE("chat", reply, 100, 20))
	}))
	t.Cleanup(srv.Close)
	return srv, func() []any {
		mu.Lock()
		defer mu.Unlock()
		return append([]any(nil), efforts...)
	}
}

func TestSessionEffortOverridesModelRequests(t *testing.T) {
	srv, efforts := captureEfforts(t, "ok")
	cfg := &Config{Client: &llm.Client{BaseURL: srv.URL, APIKey: "test", Model: "m", Effort: "low"}}
	step := func() {
		t.Helper()
		msgs := []llm.Message{{Role: "user", Content: "hi"}}
		if _, _, err := cfg.streamStep(context.Background(), "Step", 1, msgs, nil, nil, nil, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	step()
	cfg.SetSessionEffort("high")
	step()
	cfg.SetSessionEffort("")
	step()
	cfg.SetSessionEffort("medium")
	cfg.ResetSessionState()
	step()
	want := []any{"low", "high", "low", "low"}
	if got := efforts(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("reasoning_effort per request = %v, want %v", got, want)
	}
	if cfg.SessionEffort() != "" || cfg.Client.Effort != "low" {
		t.Fatalf("after reset: session effort %q, client effort %q", cfg.SessionEffort(), cfg.Client.Effort)
	}
}

func TestCompactionSummaryEffortFollowsSession(t *testing.T) {
	flat := []llm.Message{{Role: "user", Kind: "task", Content: "work"}}
	fork := []llm.Message{
		{Role: "system", Content: "sys"},
		{Role: "user", Kind: "task", Content: "work"},
		{Role: "assistant", Content: "done"},
	}
	for _, tc := range []struct {
		name           string
		history        []llm.Message
		mode           string
		model, session string
		want           any
	}{
		// The flat summary is a fresh prompt: it lowers whatever the session uses.
		{"flat lowers a session override", flat, "summary_flat", "", "high", "low"},
		{"flat keeps a lower session override", flat, "summary_flat", "high", "low", "low"},
		{"flat sends no effort for a model without one", flat, "summary_flat", "", "", nil},
		// The fork summary reuses the session's prefix, so it keeps its settings.
		{"fork keeps the session override", fork, "summary_fork", "low", "high", "high"},
		{"fork sends no effort for a model without one", fork, "summary_fork", "", "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, efforts := captureEfforts(t, "<summary>brief</summary>")
			cfg := &Config{
				Client:       &llm.Client{BaseURL: srv.URL, APIKey: "test", Model: "m", Effort: tc.model, MaxTokens: 4096},
				ContextLimit: 128000,
			}
			cfg.SetSessionEffort(tc.session)
			summary, _, err := cfg.Summarize(context.Background(), tc.history, nil)
			if err != nil || summary != "brief" {
				t.Fatalf("Summarize = %q, %v", summary, err)
			}
			got := efforts()
			if len(got) != 1 || got[0] != tc.want {
				t.Fatalf("summary reasoning_effort = %v, want [%v]", got, tc.want)
			}
			if cfg.lastSummaryMode != tc.mode {
				t.Fatalf("summary mode = %q, want %q", cfg.lastSummaryMode, tc.mode)
			}
			if cfg.Client.Effort != tc.model || cfg.SessionEffort() != tc.session {
				t.Fatalf("Summarize changed effort state: client %q, session %q", cfg.Client.Effort, cfg.SessionEffort())
			}
		})
	}
}

func TestFlatSummaryTagRetryKeepsLowEffort(t *testing.T) {
	// The first draft has no summary tags, so requireSummaryTags asks again.
	srv, efforts := captureEfforts(t, "draft without tags", "<summary>brief</summary>")
	cfg := &Config{
		Client:       &llm.Client{BaseURL: srv.URL, APIKey: "test", Model: "m", Effort: "medium", MaxTokens: 4096},
		ContextLimit: 128000,
	}
	cfg.SetSessionEffort("high")
	summary, _, err := cfg.Summarize(context.Background(), []llm.Message{{Role: "user", Kind: "task", Content: "work"}}, nil)
	if err != nil || summary != "brief" {
		t.Fatalf("Summarize = %q, %v", summary, err)
	}
	if cfg.lastSummaryMode != "summary_flat" {
		t.Fatalf("summary mode = %q, want summary_flat", cfg.lastSummaryMode)
	}
	if got, want := efforts(), []any{"low", "low"}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("draft and retry reasoning_effort = %v, want %v despite session effort high", got, want)
	}
}
