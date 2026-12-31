package agent

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"nook/internal/checkpoint"
	"nook/internal/llm"
)

func TestFitForkViewShrinksOldestResultsFirst(t *testing.T) {
	view := []llm.Message{{Role: "system", Content: "sys"}, {Role: "user", Kind: "task", Content: "task"}}
	for i := range 10 {
		view = appendFixtureBatch(view, i, 30000)
	}
	view = append(view, llm.Message{Role: "user", Content: "Context compaction requested."})
	cfg := &Config{}
	full := cfg.contextTokens(view, nil)
	limit := full * 2 / 3
	out, ok := cfg.fitForkView(view, nil, limit)
	if !ok || cfg.contextTokens(out, nil) > limit {
		t.Fatalf("ok=%v tokens=%d limit=%d", ok, cfg.contextTokens(out, nil), limit)
	}
	if first := out[3].Content; !strings.Contains(first, "shortened for the summary request") || len(first) > forkFitResultBytes {
		t.Fatalf("oldest result not shortened: %d bytes", len(first))
	}
	if last := out[len(out)-2].Content; len(last) != 30000 {
		t.Fatalf("newest result changed: %d bytes", len(last))
	}
	if len(view[3].Content) != 30000 {
		t.Fatal("input view was modified")
	}
	if same, ok := cfg.fitForkView(view, nil, full); !ok || &same[0] != &view[0] {
		t.Fatal("a fitting view must be returned unchanged")
	}
	huge := append([]llm.Message{{Role: "user", Content: strings.Repeat("u", 90000)}}, view...)
	if _, ok := cfg.fitForkView(huge, nil, 20000); ok {
		t.Fatal("unshrinkable non-tool content reported as fitting")
	}
}

func TestFlatSummaryEntriesScaleWithInput(t *testing.T) {
	for in, want := range map[int]int{128 << 10: 4096, 256 << 10: 8192, 1 << 20: 16384, 64 << 10: 4096} {
		if got := summaryEntryBytes(in); got != want {
			t.Errorf("summaryEntryBytes(%d) = %d, want %d", in, got, want)
		}
	}
	facts, err := checkpointMessage(checkpoint.State{Version: checkpoint.Version})
	if err != nil {
		t.Fatal(err)
	}
	migration := strings.Repeat("CREATE INDEX a;\n", 400) + "MIDDLE-INDEX\n" + strings.Repeat("CREATE INDEX b;\n", 400)
	history := []llm.Message{facts, {Role: "user", Kind: "task", Content: "batch"}}
	history = append(appendFixtureBatch(history, 0, 0), llm.Message{Role: "assistant", Content: "done"})
	history[3].Content = migration
	small, err := buildCompactPrompt(history, nil, 128<<10)
	if err != nil {
		t.Fatal(err)
	}
	large, err := buildCompactPrompt(history, nil, 600<<10)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(small, "MIDDLE-INDEX") || !strings.Contains(large, "MIDDLE-INDEX") {
		t.Fatalf("entry cap did not scale: small=%v large=%v", strings.Contains(small, "MIDDLE-INDEX"), strings.Contains(large, "MIDDLE-INDEX"))
	}
}

func TestForkRetriesTighterAfterLengthRejection(t *testing.T) {
	for name, tc := range map[string]struct {
		batches, output, limit int
		wantFork               bool
	}{
		// Old outputs can be shortened further, so a second fork is sent.
		"retries smaller fork": {6, 3000, 4000, true},
		// Nothing left to shorten: no identical fork, the flat summary runs.
		"falls back to flat": {1, 100, 100000, false},
	} {
		t.Run(name, func(t *testing.T) {
			var bodies []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				bodies = append(bodies, string(b))
				w.Header().Set("Content-Type", "text/event-stream")
				if len(bodies) == 1 {
					fmt.Fprint(w, `data: {"error":{"code":"context_length_exceeded","message":"context window exceeded"}}`+"\n\n")
					return
				}
				fmt.Fprint(w, forkCompactTextSSE("chat", "<summary>summary</summary>", 100, 20))
			}))
			defer srv.Close()
			cfg := &Config{
				Client:       &llm.Client{BaseURL: srv.URL, APIKey: "test", Model: "mock", MaxTokens: 1000},
				System:       "Live system prompt.",
				Tools:        []llm.ToolDef{llm.Tool("read", "Read a file.", `{"type":"object"}`)},
				ContextLimit: tc.limit,
			}
			history := []llm.Message{{Role: "user", Kind: "task", Content: "short task"}}
			for i := range tc.batches {
				history = appendFixtureBatch(history, i, tc.output)
			}
			history = append(history, llm.Message{Role: "assistant", Content: "read complete"})
			if _, _, err := cfg.Compact(context.Background(), history); err != nil {
				t.Fatal(err)
			}
			if len(bodies) != 2 || !strings.Contains(bodies[0], `"tools"`) {
				t.Fatalf("requests = %d", len(bodies))
			}
			fork := strings.Contains(bodies[1], `"tools"`)
			if fork != tc.wantFork || fork && len(bodies[1]) >= len(bodies[0]) {
				t.Fatalf("second request fork=%v (%d bytes after %d)", fork, len(bodies[1]), len(bodies[0]))
			}
			if mode := cfg.LastCompactStats.Mode; mode != map[bool]string{true: "summary_fork", false: "summary_flat"}[tc.wantFork] {
				t.Fatalf("mode = %s", mode)
			}
		})
	}
}
