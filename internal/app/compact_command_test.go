package app

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestParseCompactMessage(t *testing.T) {
	for line, want := range map[string]string{
		"/compact": "", "/compact  keep going ": "keep going", "/compact\nkeep going": "keep going",
	} {
		cmd, ok := ParseSlashCommand(line)
		if !ok || cmd.Name != "/compact" || cmd.Arg != want {
			t.Errorf("%q: %+v %v", line, cmd, ok)
		}
	}
}

func TestCompactMessageRunsAfterCompaction(t *testing.T) {
	_, r, printed, _ := newTestRunner(t, true, nil)
	ctx := context.Background()
	r.Handle(ctx, "/compact")
	if !strings.Contains(strings.Join(*printed, "\n"), "Nothing to compact yet.") {
		t.Fatalf("output = %v", *printed)
	}
	r.Handle(ctx, "say hi")
	r.Handle(ctx, "/compact and continue")
	if r.LastErr != nil || r.Turns != 2 {
		t.Fatalf("turns=%d err=%v", r.Turns, r.LastErr)
	}
	out := strings.Join(*printed, "\n")
	if !strings.Contains(out, "Conversation compacted · ") || !strings.Contains(out, "steps summarized · context ") {
		t.Fatalf("output = %v", out)
	}

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	r.Handle(cancelled, "/compact do not run")
	if r.LastErr == nil || r.Turns != 2 {
		t.Fatalf("follow-up ran after failed compaction: turns=%d err=%v", r.Turns, r.LastErr)
	}
	*printed = nil
	r.Handle(ctx, "/usage")
	if got := fmt.Sprint(*printed); !strings.Contains(got, "auto-compact at ") {
		t.Fatalf("usage = %v", got)
	}
}
