package rpc

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"nook/internal/llm"
)

// A turn with thinking reaches the GUI as flat thinking_delta events
// in stream order, then one thinking_end carrying the full text, and
// agent_settled.text stays the answer only.
func TestThinkingEventsOverRPC(t *testing.T) {
	a, runner, _ := setupTestApp(t, "auto", []fakeStep{
		{kind: "text", text: "Done.", thinking: "Let me think."},
	})
	d := startDriver(t, a, runner)
	d.waitFor("ready", 5*time.Second)
	d.send(map[string]any{"id": "p1", "type": "prompt", "message": "hi"})
	d.waitFor("response", 5*time.Second)
	d.waitFor("turn_started", 5*time.Second)

	var deltas []string
	for i := 0; i < 3; i++ {
		ev := d.waitFor("thinking_delta", 5*time.Second)
		text, _ := ev["text"].(string)
		deltas = append(deltas, text)
	}
	if got := strings.Join(deltas, ""); strings.TrimSpace(got) != "Let me think." {
		t.Fatalf("thinking deltas = %q, want them to join to %q", deltas, "Let me think.")
	}
	end := d.waitFor("thinking_end", 5*time.Second)
	if text, _ := end["text"].(string); strings.TrimSpace(text) != "Let me think." {
		t.Fatalf("thinking_end text = %q, want the full thinking", text)
	}
	settled := d.waitFor("agent_settled", 10*time.Second)
	if settled["error"] != nil {
		t.Fatalf("settled with error: %v", settled["error"])
	}
	text, _ := settled["text"].(string)
	if !strings.Contains(text, "Done.") {
		t.Fatalf("settled text = %q, want it to contain Done.", text)
	}
	if strings.Contains(text, "think") {
		t.Fatalf("settled text = %q, must not contain thinking", text)
	}
	// The fake provider reports no reasoning tokens, so the usage
	// object must not carry a reasoning field at all.
	usage, _ := settled["usage"].(map[string]any)
	if _, ok := usage["reasoning"]; ok {
		t.Fatalf("settled usage = %v, want no reasoning field when the provider reports none", usage)
	}
	d.quit(t)
}

// usageJSON surfaces reasoning tokens when the provider reported
// them, and omits the field when it did not. Reasoning is a subset
// of completion, so it never changes the totals.
func TestUsageJSONReasoning(t *testing.T) {
	with := usageJSON(llm.Usage{PromptTokens: 10, CompletionTokens: 8, TotalTokens: 18, ReasoningTokens: 5})
	b, err := json.Marshal(with)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if m["reasoning"] != float64(5) || m["completion"] != float64(8) || m["total"] != float64(18) {
		t.Fatalf("usage JSON = %s, want reasoning 5, completion 8, total 18", b)
	}
	without := usageJSON(llm.Usage{PromptTokens: 10, CompletionTokens: 8, TotalTokens: 18})
	b, err = json.Marshal(without)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "reasoning") {
		t.Fatalf("usage JSON = %s, want no reasoning field when zero", b)
	}
}

func TestSubtaskThinkingEventsAndPersistenceOverRPC(t *testing.T) {
	const timeout = 10 * time.Second
	a, runner, _ := setupTestApp(t, "auto", []fakeStep{
		{kind: "tool", tool: "delegate", args: map[string]any{"task": "inspect and think", "context": ""}},
		{kind: "text", text: "child answer", thinking: "Child reasoning."},
		{kind: "text", text: "parent done"},
	})
	d := startDriver(t, a, runner)
	t.Cleanup(func() { _ = d.inW.Close() })
	d.waitFor("ready", timeout)
	d.send(map[string]any{"id": "p1", "type": "prompt", "message": "delegate it"})
	d.waitForResponse("p1", timeout)

	start := d.waitFor("subtask_started", timeout)
	invocation, _ := start["invocation_id"].(string)
	transcript, _ := start["output_file"].(string)
	if invocation == "" || transcript == "" {
		t.Fatalf("missing child identity: %v", start)
	}

	var childThinkDeltas []string
	var sawChildThinkEnd, sawChildTextDelta, sawSubtaskDone bool
	for !sawSubtaskDone {
		ev := d.next(timeout)
		sub, _ := ev["subtask_id"].(string)
		switch ev["type"] {
		case "thinking_delta":
			if sub == invocation {
				text, _ := ev["text"].(string)
				childThinkDeltas = append(childThinkDeltas, text)
			}
		case "thinking_end":
			if sub == invocation {
				text, _ := ev["text"].(string)
				if strings.TrimSpace(text) != "Child reasoning." {
					t.Fatalf("child thinking_end = %q", text)
				}
				sawChildThinkEnd = true
			}
		case "text_delta":
			if sub == invocation {
				if text, _ := ev["text"].(string); strings.Contains(text, "child") {
					sawChildTextDelta = true
				}
			}
		case "subtask_done":
			if ev["invocation_id"] == invocation {
				if bg, _ := ev["background"].(bool); bg {
					t.Fatalf("foreground subtask_done marked background=true: %v", ev)
				}
				if ev["status"] != "completed" {
					t.Fatalf("unexpected subtask_done status: %v", ev)
				}
				sawSubtaskDone = true
			}
		}
	}
	if got := strings.TrimSpace(strings.Join(childThinkDeltas, "")); got != "Child reasoning." {
		t.Fatalf("child thinking deltas = %q", got)
	}
	if !sawChildThinkEnd {
		t.Fatal("expected child thinking_end event with subtask_id")
	}
	if !sawChildTextDelta {
		t.Fatal("expected child text_delta event with subtask_id")
	}
	settled := d.waitFor("agent_settled", timeout)
	if settled["error"] != nil {
		t.Fatalf("settled with error: %v", settled["error"])
	}
	raw, err := os.ReadFile(transcript)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"role":"__thinking__"`) || !strings.Contains(string(raw), "Child reasoning.") {
		t.Fatalf("expected __thinking__ persisted in subtask transcript, got:\n%s", raw)
	}
}
