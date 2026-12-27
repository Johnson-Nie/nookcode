package llm

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRunawayToolInputGuard(t *testing.T) {
	g := newRunawayToolGuard()
	unit := "time.sleep(1) "
	var gotErr error
	for range 2000 {
		if err := g.feed("call-1", "bash", unit); err != nil {
			gotErr = err
			break
		}
	}
	var runaway *RunawayToolInputError
	if !errors.As(gotErr, &runaway) {
		t.Fatalf("expected RunawayToolInputError, got %v", gotErr)
	}
	if runaway.ToolName != "bash" || runaway.ToolCallID != "call-1" {
		t.Fatalf("unexpected error metadata: %+v", runaway)
	}
	if IsRetryable(gotErr) {
		t.Fatal("RunawayToolInputError must not be transport-retryable")
	}
}

func TestRunawayToolInputGuardAllowsNormalPayload(t *testing.T) {
	g := newRunawayToolGuard()
	for i := range 200 {
		chunk := `{"line":` + strings.Repeat(string(rune('a'+(i%26))), 20) + `,"idx":` + string(rune('0'+(i%10))) + `},`
		if err := g.feed("call-2", "write", chunk); err != nil {
			t.Fatalf("unexpected error on varied payload at %d: %v", i, err)
		}
	}
}

func TestReasoningLoopGuard(t *testing.T) {
	var g reasoningLoopGuard
	passage := "Let me double check this subtle loop invariant in the parser before editing anything. "
	var gotErr *ReasoningLoopError
	for range 120 {
		if err := g.feed(passage); err != nil {
			gotErr = err
			break
		}
	}
	if gotErr == nil {
		t.Fatal("expected ReasoningLoopError for verbatim repeated reasoning")
	}
	if IsRetryable(gotErr) {
		t.Fatal("ReasoningLoopError must not be retryable")
	}
}

func TestReasoningLoopGuardAllowsNonVerbatimText(t *testing.T) {
	var g reasoningLoopGuard
	for i := range 200 {
		chunk := "Checking branch " + string(rune('A'+(i%26))) + " and line " + string(rune('0'+(i%10))) + " of the state machine. "
		if err := g.feed(chunk); err != nil {
			t.Fatalf("unexpected ReasoningLoopError at %d: %v", i, err)
		}
	}
}

func TestStreamStopsOnReasoningLoop(t *testing.T) {
	passage := "Wait, let me re-verify that exact sentence one more time in complete detail. "
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		for range 100 {
			_, _ = w.Write([]byte(`data: {"choices":[{"delta":{"reasoning_content":"` + passage + `"}}]}` + "\n\n"))
			flusher.Flush()
		}
		_, _ = w.Write([]byte(`data: {"choices":[{"delta":{"content":"done"},"finish_reason":"stop"}]}` + "\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
		flusher.Flush()
	}))
	defer srv.Close()

	c := &Client{BaseURL: srv.URL, APIKey: "k", Model: "m", API: "chat"}
	doneCalled := false
	err := c.Stream(context.Background(), []Message{{Role: "user", Content: "hi"}}, nil, nil, func(Message, Usage) {
		doneCalled = true
	}, func(string) {})
	var reasoning *ReasoningLoopError
	if !errors.As(err, &reasoning) {
		t.Fatalf("expected ReasoningLoopError, got %v", err)
	}
	if doneCalled {
		t.Fatal("onDone must not fire after ReasoningLoopError")
	}
}

func TestStreamStopsOnRunawayToolCallChat(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		_, _ = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"tc1","type":"function","function":{"name":"bash","arguments":"{\"cmd\":\""}}]}}]}` + "\n\n"))
		for range 2000 {
			_, _ = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"time.sleep(1) "}}]}}]}` + "\n\n"))
		}
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
		flusher.Flush()
	}))
	defer srv.Close()

	c := &Client{BaseURL: srv.URL, APIKey: "k", Model: "m", API: "chat"}
	err := c.Stream(context.Background(), []Message{{Role: "user", Content: "hi"}}, nil, nil, func(Message, Usage) {
		t.Fatal("onDone must not fire on runaway tool input")
	}, nil)
	var runaway *RunawayToolInputError
	if !errors.As(err, &runaway) {
		t.Fatalf("expected RunawayToolInputError, got %v", err)
	}
}
