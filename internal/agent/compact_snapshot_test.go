package agent

import (
	"strings"
	"testing"
	"unicode/utf8"

	"nook/internal/llm"
)

func TestEstimateCompactBreakdown(t *testing.T) {
	view := []llm.Message{
		{Role: "system", Content: "system prompt text"},
		{Role: "user", Kind: "checkpoint", Content: `{"version":1}`},
		{Role: "user", Kind: summaryKind, Content: "<CONTEXT_SUMMARY>done</CONTEXT_SUMMARY>"},
		{Role: "user", Kind: retainedNoticeKind, Content: "retained"},
		{Role: "assistant", Retained: true, Content: "kept assistant message"},
		{Role: "user", Content: "ordinary user message"},
	}
	defs := []llm.ToolDef{{Type: "function"}}
	bd := estimateCompactBreakdown(view, defs)
	if bd == nil {
		t.Fatal("expected non-nil breakdown")
	}
	if bd.System <= 0 || bd.Tools <= 0 || bd.Checkpoint <= 0 || bd.Summary <= 0 || bd.Retained <= 0 || bd.Other <= 0 {
		t.Fatalf("expected all breakdown categories > 0, got %+v", bd)
	}
}

func TestExtractCompactSummaryPreviewUTF8Truncation(t *testing.T) {
	// Repeat a 3-byte CJK rune so naive byte slicing would split a rune.
	longBody := strings.Repeat("壓", maxCompactSummaryPreviewBytes)
	replacement := []llm.Message{
		{Role: "user", Kind: "checkpoint", Content: "{}"},
		{Role: "user", Kind: summaryKind, Content: longBody},
		{Role: "assistant", Retained: true, Content: "r1"},
		{Role: "tool", Retained: true, Content: "r2"},
	}
	text, truncated, retained := extractCompactSummaryPreview(replacement)
	if !truncated {
		t.Fatal("expected truncated=true for oversized summary")
	}
	if !utf8.ValidString(text) {
		t.Fatal("truncated summary must remain valid UTF-8")
	}
	if len(text) > maxCompactSummaryPreviewBytes {
		t.Fatalf("len(text) = %d, want <= %d", len(text), maxCompactSummaryPreviewBytes)
	}
	if retained != 2 {
		t.Fatalf("retained = %d, want 2", retained)
	}
}
