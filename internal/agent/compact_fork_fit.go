package agent

import (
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
	forkFitMarker    = "\n[... older tool output shortened for the summary request ...]\n"
)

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
			next := prunedToolPlaceholder(*m, false)
			if keep > 0 {
				room := keep - len(forkFitMarker)
				next = textutil.Prefix(m.Content, room*3/4) + forkFitMarker + textutil.Suffix(m.Content, room-room*3/4)
			}
			if len(next) < len(m.Content) {
				bytes -= len(m.Content) - len(next)
				m.Content = next
			}
		}
	}
	return out, c.contextTokens(out, defs) <= limit
}
