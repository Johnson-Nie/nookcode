package agent

import (
	"context"
	"strings"
	"testing"

	"nook/internal/checkpoint"
	"nook/internal/llm"
)

func commitmentFixture() ([]llm.Message, checkpoint.State) {
	history := []llm.Message{
		{Role: "user", Kind: "task", Content: "追蹤批次 20：請用繁體中文回答，並且不要動 config.go"},
		{Role: "assistant", Content: "批次 20 結論：尾延遲來自 inv-db。我會在下一批重跑測試。"},
	}
	state := checkpoint.State{Constraints: []checkpoint.Text{{Source: "user/task:1", Content: "Keep answers short"}}}
	return history, state
}

func TestKeepSourcedCommitmentsDropsUnverifiableItems(t *testing.T) {
	history, state := commitmentFixture()
	src := sourcesForCommitments(history, state)
	summary := strings.Join([]string{
		"6. Next Steps",
		"7. run the tests again",
		"- keep going",
		"",
		"## 7. Commitments & Constraints",
		`- Answer in Traditional Chinese (user: "請用繁體中文回答")`,
		"- Fixed conclusion format (assistant 自定慣例)",
		"  continuation of the habit",
		`- Never touch main.go (user: "不要動 main.go")`,
		`- Conclusion template (user: "尾延遲來自 inv-db")`,
		`- Keep answers short (user: "keep answers SHORT")`,
		"- 重跑測試（助手承諾：「我會在下一批重跑測試」）",
	}, "\n")
	out, dropped := keepSourcedCommitments(summary, src)
	if dropped != 3 {
		t.Fatalf("dropped %d, want 3:\n%s", dropped, out)
	}
	for _, gone := range []string{"自定慣例", "continuation of the habit", "main.go", "Conclusion template"} {
		if strings.Contains(out, gone) {
			t.Errorf("kept unverifiable %q", gone)
		}
	}
	for _, kept := range []string{"7. run the tests again", "- keep going", "請用繁體中文回答", "Keep answers short", "重跑測試"} {
		if !strings.Contains(out, kept) {
			t.Errorf("dropped %q", kept)
		}
	}
	for _, heading := range []string{"7. **Commitments & Constraints**", "7. 承諾與約束"} {
		out, dropped := keepSourcedCommitments(heading+"\n- habit (assistant 慣例)", src)
		if dropped != 1 || !strings.HasSuffix(out, "\n- none") {
			t.Errorf("%q: dropped=%d out=%q", heading, dropped, out)
		}
	}
	if out, dropped := keepSourcedCommitments("1. Task Overview\n- x", src); dropped != 0 || out != "1. Task Overview\n- x" {
		t.Fatal("summary without the section changed")
	}
}

func TestCompactionFiltersUnsourcedCommitments(t *testing.T) {
	history, _ := commitmentFixture()
	cfg := &Config{ContextLimit: 100000, CompactHistory: func(context.Context, []llm.Message) (string, llm.Usage, error) {
		return "1. Task Overview\n- batch 20\n\n7. Commitments & Constraints\n- Use the fixed conclusion (assistant 慣例)\n- Reply in Chinese (user: \"請用繁體中文回答\")", llm.Usage{}, nil
	}}
	out, _, err := cfg.Compact(context.Background(), history)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range out {
		if m.Kind == summaryKind {
			if strings.Contains(m.Content, "fixed conclusion") || !strings.Contains(m.Content, "Reply in Chinese") || strings.Contains(m.Compaction.Summary, "fixed conclusion") {
				t.Fatalf("commitments not filtered:\n%s", m.Content)
			}
			return
		}
	}
	t.Fatal("no summary message")
}
