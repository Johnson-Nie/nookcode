package agent

import (
	"fmt"
	"slices"

	"nook/internal/llm"
	"nook/internal/textutil"
)

const (
	// Shrinking aims below the hard limit to absorb estimate error; a request
	// the provider still rejects is retried once tighter, then goes flat.
	forkFitPercent     = 90
	forkFitResultBytes = 2048
	// A fork rejected for length is retried once against this share of the
	// hard input limit before the flat summary is used.
	forkRetryPercent = 75
	// The omission exists only in the summary request. Saying so where it
	// happens keeps the summary from blaming the tool or guessing the rest.
	forkOmittedPlaceholder = "[tool output omitted from this copy for the summary request only; the original was complete. Do not infer its contents.]"
)

func forkFitMarker(omitted int) string {
	return fmt.Sprintf("\n[... %d bytes omitted from this copy for the summary request only; the original output was complete. Do not count, total or infer anything from the missing part ...]\n", omitted)
}

// summaryEntryBytes bounds one message in a flat summary input: 4 KiB at the
// historical 128 KiB input, growing with the input up to 16 KiB.
func summaryEntryBytes(maxBytes int) int {
	return min(16<<10, max(4096, maxBytes/32))
}

// summaryToolBytes bounds one tool result in a flat summary input: 500 bytes
// at the historical input size, nearly a whole entry for larger inputs.
func summaryToolBytes(maxBytes int) int {
	if e := summaryEntryBytes(maxBytes); e > 4096 {
		return e - 64
	}
	return 500
}

// fitForkView shortens the oldest tool results until a fork summary request
// fits limit, so a history too large for the window keeps every turn instead
// of falling back to a short flat digest. Results are cut to head and tail
// first, then replaced by a placeholder; newer results stay intact. The view
// is copied, never modified. It reports false when even that is not enough.
func (c *Config) fitForkView(view []llm.Message, defs []llm.ToolDef, limit int) ([]llm.Message, bool) {
	if c.contextTokens(view, defs) <= limit {
		return view, true
	}
	target := limit * forkFitPercent / 100
	bytes, images := estimatePromptStats(view, defs)
	over := func() bool { return c.projectTokens((bytes+2)/3+images*2048) > target }
	out := slices.Clone(view)
	for _, keep := range []int{forkFitResultBytes, 0} {
		for i := range out {
			if !over() {
				break
			}
			m := &out[i]
			if m.Role != "tool" {
				continue
			}
			next := forkOmittedPlaceholder
			if keep > 0 {
				room := keep - len(forkFitMarker(len(m.Content)))
				head, tail := textutil.Prefix(m.Content, room*3/4), textutil.Suffix(m.Content, room-room*3/4)
				next = head + forkFitMarker(len(m.Content)-len(head)-len(tail)) + tail
			}
			if len(next) < len(m.Content) {
				bytes -= len(m.Content) - len(next)
				m.Content = next
			}
		}
	}
	return out, c.contextTokens(out, defs) <= limit
}
