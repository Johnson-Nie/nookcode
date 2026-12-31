package rpc

import (
	"fmt"
	"strings"
	"testing"
)

func TestSetContextWindowRPC(t *testing.T) {
	t.Setenv("OPENAI_CONTEXT_LIMIT", "")
	t.Setenv("ANTHROPIC_MAX_TOKENS", "")

	d, a, _ := startEffortDriver(t)
	origWindow := a.ContextLimit
	origMaxTokens := a.Cfg.Client.MaxTokens

	for _, tc := range []struct {
		req  map[string]any
		want string
	}{
		{map[string]any{"type": "set_context_window"}, `set_context_window needs {"context_window": N}`},
		{map[string]any{"type": "set_context_window", "context_window": nil}, `set_context_window needs {"context_window": N}`},
		{map[string]any{"type": "set_context_window", "context_window": -100}, `context_window must be >= 0`},
	} {
		tc.req["id"] = "bad"
		d.send(tc.req)
		rec, _ := replyFor(d, "bad")
		if rec["type"] != "error" || !strings.Contains(fmt.Sprint(rec["error"]), tc.want) {
			t.Fatalf("%v = %v, want error containing %q", tc.req, rec, tc.want)
		}
	}

	d.send(map[string]any{"id": "cw1", "type": "set_context_window", "context_window": 16000})
	rec, _ := replyFor(d, "cw1")
	data := replyData(t, rec)
	if int(data["context_window"].(float64)) != 16000 {
		t.Fatalf("context_window = %v, want 16000", data["context_window"])
	}
	if int(data["auto_compact_tokens"].(float64)) != 11200 {
		t.Fatalf("auto_compact_tokens = %v, want 11200", data["auto_compact_tokens"])
	}
	if _, ok := data["context_tokens_estimated"].(bool); !ok {
		t.Fatalf("missing context_tokens_estimated in %v", data)
	}

	state := d.query(t, "s1", "get_state", nil)
	if int(state["context_window"].(float64)) != 16000 {
		t.Fatalf("get_state context_window = %v, want 16000", state["context_window"])
	}

	// Clearing restores original window and max_tokens.
	d.send(map[string]any{"id": "cw0", "type": "set_context_window", "context_window": 0})
	rec, _ = replyFor(d, "cw0")
	data = replyData(t, rec)
	if int(data["context_window"].(float64)) != origWindow {
		t.Fatalf("cleared context_window = %v, want %d", data["context_window"], origWindow)
	}
	if int(data["max_tokens"].(float64)) != origMaxTokens {
		t.Fatalf("cleared max_tokens = %v, want %d", data["max_tokens"], origMaxTokens)
	}
	d.quit(t)
}
