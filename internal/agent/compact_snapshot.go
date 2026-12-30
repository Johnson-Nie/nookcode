package agent

import (
	"nook/internal/llm"
	"nook/internal/textutil"
)

// maxCompactSummaryPreviewBytes bounds the rendered compaction message attached
// to CompactStats / RPC compacted events so JSONL frames stay small.
const maxCompactSummaryPreviewBytes = 16 << 10

func compactTokensFromBytes(bytes, images int) int {
	if bytes <= 0 && images <= 0 {
		return 0
	}
	return (bytes+2)/3 + images*2048
}

// estimateCompactBreakdown attributes estimated prompt tokens to each context
// category using the same byte/image accounting as estimatePromptTokens.
func estimateCompactBreakdown(view []llm.Message, defs []llm.ToolDef) *CompactBreakdown {
	var (
		systemBytes, systemImgs     int
		cpBytes, cpImgs             int
		summaryBytes, summaryImgs   int
		retainedBytes, retainedImgs int
		otherBytes, otherImgs       int
	)
	for i := range view {
		m := &view[i]
		b, img := messageBaseBytes(m, len(m.Content))
		switch {
		case m.Role == "system":
			systemBytes += b
			systemImgs += img
		case m.Kind == "checkpoint":
			cpBytes += b
			cpImgs += img
		case m.Kind == summaryKind || m.Kind == ledgerKind:
			summaryBytes += b
			summaryImgs += img
		case m.Retained || m.Kind == retainedNoticeKind:
			retainedBytes += b
			retainedImgs += img
		default:
			otherBytes += b
			otherImgs += img
		}
	}
	return &CompactBreakdown{
		System:     compactTokensFromBytes(systemBytes, systemImgs),
		Tools:      compactTokensFromBytes(toolDefsByteLen(defs), 0),
		Checkpoint: compactTokensFromBytes(cpBytes, cpImgs),
		Summary:    compactTokensFromBytes(summaryBytes, summaryImgs),
		Retained:   compactTokensFromBytes(retainedBytes, retainedImgs),
		Other:      compactTokensFromBytes(otherBytes, otherImgs),
	}
}

// extractCompactSummaryPreview returns a UTF-8-safe preview of the latest
// rendered compaction message (summary or ledger) and the number of retained
// verbatim messages in replacement.
func extractCompactSummaryPreview(replacement []llm.Message) (text string, truncated bool, retained int) {
	summary := ""
	for i := len(replacement) - 1; i >= 0; i-- {
		m := &replacement[i]
		if m.Retained {
			retained++
		}
		if summary == "" && (m.Kind == summaryKind || m.Kind == ledgerKind) {
			summary = m.Content
		}
	}
	if summary == "" {
		return "", false, retained
	}
	bounded := textutil.Prefix(summary, maxCompactSummaryPreviewBytes)
	return bounded, len(bounded) < len(summary), retained
}
