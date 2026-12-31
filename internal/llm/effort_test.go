package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// sentEffort streams one request and returns the effort its body carried,
// read the way each API shape encodes it.
func sentEffort(t *testing.T, c *Client, ctx context.Context) any {
	t.Helper()
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		// The request body is all this test needs; refuse it to end the stream.
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"message":"stop"}}`)
	}))
	defer srv.Close()
	c.BaseURL, c.APIKey = srv.URL, "test-key"
	_ = c.Stream(ctx, []Message{{Role: "user", Content: "hi"}}, nil, nil, func(Message, Usage) {}, nil)
	if body == nil {
		t.Fatal("no request reached the server")
	}
	field := func(m any, key string) any {
		obj, _ := m.(map[string]any)
		return obj[key]
	}
	switch c.Mode() {
	case "responses":
		return field(body["reasoning"], "effort")
	case "anthropic":
		if out := field(body["output_config"], "effort"); out != nil {
			return out
		}
		return field(body["thinking"], "budget_tokens")
	case "gemini":
		return field(field(body["generationConfig"], "thinkingConfig"), "thinkingBudget")
	}
	return body["reasoning_effort"]
}

func TestWithEffortOverridesClientEffortPerRequest(t *testing.T) {
	for _, tc := range []struct {
		name, model, api string
		maxTokens        int
		low, high        any
	}{
		{"chat", "m", "", 0, "low", "high"},
		{"responses", "m", "responses", 0, "low", "high"},
		{"anthropic manual", "claude-sonnet-4-5", "anthropic", 16384, float64(1024), float64(8192)},
		{"anthropic adaptive", "claude-opus-4-6", "anthropic", 16384, "low", "high"},
		{"gemini", "gemini-2.5-pro", "gemini", 0, float64(2048), float64(24576)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &Client{Model: tc.model, API: tc.api, MaxTokens: tc.maxTokens, Effort: "low"}
			if got := sentEffort(t, c, context.Background()); got != tc.low {
				t.Fatalf("without an override: effort = %v, want the client's %v", got, tc.low)
			}
			if got := sentEffort(t, c, WithEffort(context.Background(), "high")); got != tc.high {
				t.Fatalf("with WithEffort(high): effort = %v, want %v", got, tc.high)
			}
			if got := sentEffort(t, c, WithEffort(context.Background(), "")); got != tc.low {
				t.Fatalf("WithEffort(\"\") must keep the client's effort: got %v, want %v", got, tc.low)
			}
			if c.Effort != "low" {
				t.Fatalf("an override must not change the client: Effort = %q", c.Effort)
			}
		})
	}
}

func TestWithEffortEnablesEffortForClientWithoutOne(t *testing.T) {
	c := &Client{Model: "m"}
	if got := sentEffort(t, c, context.Background()); got != nil {
		t.Fatalf("a client without effort sent reasoning_effort %v", got)
	}
	if got := sentEffort(t, c, WithEffort(context.Background(), "medium")); got != "medium" {
		t.Fatalf("reasoning_effort = %v, want the override medium", got)
	}
}
