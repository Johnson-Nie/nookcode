package agent

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"

	"nook/internal/checkpoint"
	"nook/internal/llm"
)

func settledFixture(reply string) []llm.Message {
	history := []llm.Message{{Role: "user", Kind: "task", Content: "batch 16"}}
	history = appendFixtureBatch(history, 0, 2000)
	return append(history, llm.Message{Role: "assistant", Content: reply, FinishReason: "stop"})
}

func TestRetainRecentKeepsFinalReply(t *testing.T) {
	got := retainRecent(settledFixture("batch 16 done"), 90000)
	if n := len(got.current); n != 3 || got.current[n-1].Content != "batch 16 done" || !got.current[n-1].Retained {
		t.Fatalf("final reply not retained after its batch: %+v", got.current)
	}
	for _, m := range got.older {
		if m.Content == "batch 16 done" {
			t.Fatal("retained reply also left in older")
		}
	}
	// A reply too large to keep must not leave its batch ending the context.
	got = retainRecent(settledFixture(strings.Repeat("r", 30000)), 90000)
	if len(got.current) != 0 || len(got.previous) != 0 {
		t.Fatalf("oversized reply: retained %+v", got.current)
	}
}

func TestConversationSettled(t *testing.T) {
	facts, err := checkpointMessage(checkpoint.State{Version: checkpoint.Version})
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		msgs []llm.Message
		want bool
	}{
		"final reply":         {append(settledFixture("done"), facts), true},
		"ends on tool result": {appendFixtureBatch([]llm.Message{{Role: "user", Kind: "task", Content: "t"}}, 0, 10), false},
		"new task pending":    {append(settledFixture("done"), llm.Message{Role: "user", Kind: "task", Content: "next"}), false},
		"truncated reply":     {[]llm.Message{{Role: "user", Kind: "task"}, {Role: "assistant", Content: "half", FinishReason: "length"}}, false},
	} {
		if got := conversationSettled(tc.msgs); got != tc.want {
			t.Errorf("%s: got %v", name, got)
		}
	}
}

func TestManualCompactBetweenTurns(t *testing.T) {
	var seen []llm.Message
	cfg := &Config{ContextLimit: 100000, CompactHistory: func(_ context.Context, h []llm.Message) (string, llm.Usage, error) {
		seen = h
		return "brief", llm.Usage{}, nil
	}}
	out, _, err := cfg.Compact(context.Background(), settledFixture("batch 16 done"))
	if err != nil {
		t.Fatal(err)
	}
	if last := out[len(out)-1]; last.Role != "assistant" || last.Content != "batch 16 done" {
		t.Fatalf("context must end on the final reply, got %+v", last)
	}
	var body string
	for _, m := range out {
		if m.Kind == summaryKind {
			body = m.Content
		}
	}
	if !strings.Contains(body, settledInstruction) || strings.Contains(body, continueInstruction) {
		t.Fatalf("summary body asks to continue a finished turn:\n%s", body)
	}
	prompt := testCompactPrompt(t, seen, nil)
	if !strings.Contains(prompt, summaryOpenSettled) || strings.Contains(prompt, "have not yet completed") {
		t.Fatal("summary request does not say the turn is finished")
	}
	for _, rule := range []string{"language the user writes in", "never stated"} {
		if !strings.Contains(prompt, rule) {
			t.Errorf("summary request lacks %q", rule)
		}
	}
	if fork := buildForkCompactInstruction(nil, turnActive); !strings.Contains(fork, summaryOpenActive) {
		t.Fatal("mid-turn fork request lost its framing")
	}
}

func TestManualCompactAfterStoppedTurn(t *testing.T) {
	var seen context.Context
	var history []llm.Message
	cfg := &Config{ContextLimit: 100000, CompactHistory: func(ctx context.Context, h []llm.Message) (string, llm.Usage, error) {
		seen, history = ctx, h
		return "brief", llm.Usage{}, nil
	}}
	// A turn stopped mid-way leaves tool results without a final reply.
	stopped := appendFixtureBatch([]llm.Message{{Role: "user", Kind: "task", Content: "migrate"}}, 0, 100)
	out, _, err := cfg.Compact(context.Background(), stopped)
	if err != nil {
		t.Fatal(err)
	}
	var body string
	for _, m := range out {
		if m.Kind == summaryKind {
			body = m.Content
		}
	}
	if !strings.Contains(body, stoppedInstruction) || strings.Contains(body, continueInstruction) || !strings.Contains(body, rereadInstruction) || !strings.Contains(body, recordInstruction) {
		t.Fatalf("stopped turn body:\n%s", body)
	}
	if turnStateFrom(seen, history) != turnStopped {
		t.Fatal("summary request not told the turn was stopped")
	}
	prompt, _, err := buildCompactPromptForState(history, nil, 128<<10, turnStateFrom(seen, history))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{summaryOpenStopped, "Do not guess what the missing parts contained"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("summary request lacks %q", want)
		}
	}
	// Automatic compaction inside a turn still asks to continue.
	plan, err := cfg.planCompaction(stopped, true)
	if err != nil {
		t.Fatal(err)
	}
	if plan.turn != turnActive || !strings.Contains(renderCompaction(summaryKind, plan.view(), llm.CompactionBody{Summary: "s"}).Content, continueInstruction) {
		t.Fatal("in-turn compaction lost its continue instruction")
	}
}

func TestSummaryRequestAnchorsLanguageAndScope(t *testing.T) {
	long := "K8s 升級批次 20：檢查\nnamespace `worker`" + strings.Repeat("的滾動更新", 60)
	history := []llm.Message{
		{Role: "user", Kind: "task", Content: "old english task"},
		{Role: "assistant", Content: "ok"},
		{Role: "user", Kind: "task", Content: long},
		{Role: "assistant", Content: "done"},
	}
	anchor := languageAnchor(history)
	if !strings.Contains(anchor, "«K8s 升級批次 20：檢查 namespace `worker`") || strings.Contains(anchor, "old english") ||
		!strings.HasSuffix(anchor, "…»") || !utf8.ValidString(anchor) || len(anchor) > languageAnchorBytes+200 {
		t.Fatalf("anchor = %q", anchor)
	}
	if languageAnchor([]llm.Message{{Role: "user", Kind: "checkpoint", Content: "{}"}}) != "" {
		t.Fatal("anchor without a user request")
	}
	prompt := testCompactPrompt(t, history, nil)
	// The flat request repeats its key rules and the anchor after the transcript.
	if end := strings.Index(prompt, flatReminder); end < strings.LastIndex(prompt, "[assistant] done") || !strings.HasSuffix(strings.TrimSpace(prompt), "…»") {
		t.Fatalf("flat request does not end with the reminder and anchor:\n%s", prompt[max(0, len(prompt)-600):])
	}
	fork := buildForkCompactInstruction(nil, turnSettled) + languageAnchor(history)
	for _, want := range []string{
		"same language and script as this latest user message", "never restate a request to match the work",
		"(not supported by tool output)", "only skills loaded with load_skill", "short verbatim quote",
		"do not predict what the user will ask next", "Only flag it: do not supply a corrected conclusion",
		"do not interpret codes or states", "omit any item without one", "habits, templates and earlier recommendations",
	} {
		if !strings.Contains(prompt, want) || !strings.Contains(fork, want) {
			t.Errorf("summary requests lack %q", want)
		}
	}
}
