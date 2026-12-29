package agent

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"

	"nook/internal/llm"
)

// After promotion, a child's next provider dispatch takes a background relay
// slot and leaves the foreground slot for the next foreground child.
func TestPromotedSubtaskMovesToBackgroundRelayLane(t *testing.T) {
	fg, bg := make(chan struct{}, 1), make(chan struct{}, 2)
	var next atomic.Pointer[chan struct{}]
	h := &investigationHost{
		model:     &Config{Client: &llm.Client{HTTP: &http.Client{}}},
		posts:     fg,
		nextPosts: &next,
	}
	if _, err := h.handle(context.Background(), investigationRequest{Kind: "begin", ID: "a"}); err != nil {
		t.Fatal(err)
	}
	if len(fg) != 1 || len(bg) != 0 {
		t.Fatalf("before promotion: fg=%d bg=%d", len(fg), len(bg))
	}
	next.Store(&bg) // promoted while the first dispatch holds its slot
	if _, err := h.handle(context.Background(), investigationRequest{Kind: "undispatched", ID: "a"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.handle(context.Background(), investigationRequest{Kind: "begin", ID: "b"}); err != nil {
		t.Fatal(err)
	}
	if len(fg) != 0 || len(bg) != 1 {
		t.Fatalf("after promotion: fg=%d bg=%d, want the background slot", len(fg), len(bg))
	}
	h.releaseUnusedPost()
	if len(bg) != 0 {
		t.Fatalf("background slot not released: %d", len(bg))
	}
}
