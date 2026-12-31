package agent

import (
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
