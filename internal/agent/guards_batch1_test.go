package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"nook/internal/llm"
)

func TestDoomLoopStripsVolatileJSONTimingFields(t *testing.T) {
	g := NewDoomLoopGuard(3)
	key := CanonicalToolKey("status", `{}`)

	for i := range 3 {
		detected, _ := g.Check("status", `{}`)
		if i < 2 && detected {
			t.Fatalf("unexpected detection at call %d", i+1)
		}
		if i == 2 && !detected {
			t.Fatal("expected doom-loop detection when only volatile timing fields changed")
		}
		obs := `{"ok":true,"nested":{"durationMs":` + string(rune('1'+i)) + `,"updatedAt":"2026-12-27T10:00:0` + string(rune('0'+i)) + `Z"},"timestamp":` + string(rune('1'+i)) + `,"duration_ms":` + string(rune('5'+i)) + `}`
		g.Observe(key, obs)
	}

	// Changing a non-timing field must still break the streak.
	g2 := NewDoomLoopGuard(3)
	g2.Check("status", `{}`)
	g2.Observe(key, `{"ok":true,"state":"pending","durationMs":1}`)
	g2.Check("status", `{}`)
	g2.Observe(key, `{"ok":true,"state":"done","durationMs":2}`)
	if detected, _ := g2.Check("status", `{}`); detected {
		t.Fatal("business field change should have cleared the doom-loop streak")
	}
}

func TestCompactThrashCircuitBreaker(t *testing.T) {
	var st compactThrashState
	const limit = 100000
	const budget = 70000

	if !st.allow(75000, budget, limit) {
		t.Fatal("expected compaction to be allowed initially")
	}
	st.noteCompacted()
	if !st.verify(72000, budget) {
		t.Fatal("expected verify to suspend when post-compaction usage stays >= budget")
	}
	if st.allow(74000, budget, limit) {
		t.Fatal("expected compaction to stay suspended near baseline")
	}
	// Meaningful growth above baseline re-arms.
	if !st.allow(82000, budget, limit) {
		t.Fatal("expected growth above baseline+growthStep to re-arm compaction")
	}

	// Structural drop below 85% of budget re-arms.
	st.noteCompacted()
	st.verify(71000, budget)
	if !st.allow(int(float64(budget)*0.84), budget, limit) {
		t.Fatal("expected structural drop below 85% of budget to re-arm")
	}

	// 90% ceiling re-arms.
	st.noteCompacted()
	st.verify(85000, budget)
	if !st.allow(90000, budget, limit) {
		t.Fatal("expected 90% safety ceiling to re-arm")
	}
}

func TestActiveDeadlinePausesDuringDialog(t *testing.T) {
	var fired atomic.Bool
	ad := newActiveDeadline(120*time.Millisecond, func() {
		fired.Store(true)
	})
	defer ad.stop()

	time.Sleep(40 * time.Millisecond)
	ad.pause()
	ad.pause() // nested pause
	time.Sleep(160 * time.Millisecond)
	if fired.Load() {
		t.Fatal("deadline must not fire while paused")
	}
	ad.resume() // still paused (depth 1)
	time.Sleep(120 * time.Millisecond)
	if fired.Load() {
		t.Fatal("deadline must not fire until all nested pauses resume")
	}
	ad.resume()
	deadline := time.Now().Add(200 * time.Millisecond)
	for !fired.Load() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !fired.Load() {
		t.Fatal("deadline did not fire after resuming")
	}
}

func TestStreamTurnStepRetriesRunawayToolInputOnce(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		if n == 1 {
			_, _ = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"tc1","type":"function","function":{"name":"bash","arguments":"{\"cmd\":\""}}]}}]}` + "\n\n"))
			for range 2000 {
				_, _ = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"time.sleep(1) "}}]}}]}` + "\n\n"))
			}
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
			flusher.Flush()
			return
		}
		_, _ = w.Write([]byte(`data: {"choices":[{"delta":{"content":"recovered"},"finish_reason":"stop"}]}` + "\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
		flusher.Flush()
	}))
	defer srv.Close()

	c := &Config{
		Client: &llm.Client{BaseURL: srv.URL, APIKey: "k", Model: "m", API: "chat"},
	}
	history := []llm.Message{{Role: "user", Content: "run check"}}
	var total llm.Usage
	res, _, after, _, err := c.streamTurnStep(context.Background(), history, history, nil, &total)
	if err != nil {
		t.Fatalf("expected recovery on second attempt, got %v", err)
	}
	if res.assistant.Content != "recovered" {
		t.Fatalf("content = %q, want recovered", res.assistant.Content)
	}
	if len(after) != len(history) {
		t.Fatalf("transient runaway nudge must not mutate history: got %d msgs, want %d", len(after), len(history))
	}
	if calls.Load() != 2 {
		t.Fatalf("calls = %d, want 2", calls.Load())
	}
}
