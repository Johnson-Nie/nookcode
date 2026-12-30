package agent

import (
	"context"
	"slices"
	"strings"

	"nook/internal/llm"
)

const maxSummaryRetries = 4

const summaryRequest = `You have been working on the task described above but have not yet completed it. Write a continuation summary that will allow you (or another instance of yourself) to resume work efficiently in a future context window where the full conversation history will NOT be available - only this summary. Your summary must be structured, concise, and actionable. Optimize for enabling immediate resumption with zero redundant work. Preserve exact file paths, symbols, commands and verification/error status, and never claim unverified completion. Do NOT call any tools; reply with plain text only.

Context compaction replaces earlier SKILL.md reads. Include under Active Context a **Retained Skills** list naming the skills still needed.

Use exactly these seven sections:
1. Task Overview — core request, success criteria, deliverables; target IDs, URLs and recipients; scope boundaries; clarified ambiguities
2. Progress — completed work with specific references such as file paths
3. Technical Context & Decisions — requirements, constraints, key decisions and their rationale
4. Errors & Fixes — every error and how it was fixed; abandoned approaches and why
5. Active Context — external resources, sessions, environment and multi-agent context; intermediate results and assumptions; dependencies; Retained Skills
6. Next Steps — exhaustively: remaining steps, files, verification, cleanup and blockers
7. Commitments & Constraints — standing rules, roles and format requirements; promises; user preferences; boundaries

Be concise but complete - err on the side of including concrete details needed to prevent duplicate work, omitted plan steps, repeated mistakes, or broken promises.
Wrap your response in <summary></summary> tags.`

const summaryFeedback = "That response did not contain a non-empty <summary></summary> block. Reply again with the full summary wrapped in <summary></summary> tags, and no tool calls."

// extractSummary returns the body between the outermost summary tags.
func extractSummary(s string) (string, bool) {
	_, rest, ok := strings.Cut(s, "<summary>")
	end := strings.LastIndex(rest, "</summary>")
	if !ok || end < 0 {
		return "", false
	}
	body := strings.TrimSpace(rest[:end])
	return body, body != ""
}

// requireSummaryTags retries an untagged draft with feedback, then settles for
// the latest non-empty text: a usable summary beats a failed turn.
func (c *Config) requireSummaryTags(ctx context.Context, client *llm.Client, request []llm.Message, defs []llm.ToolDef, draft string) (string, llm.Usage, error) {
	var spent llm.Usage
	for range maxSummaryRetries {
		if body, ok := extractSummary(draft); ok {
			return body, spent, nil
		}
		next := append(slices.Clone(request),
			llm.Message{Role: "assistant", Content: draft},
			llm.Message{Role: "user", Content: summaryFeedback})
		if c.ContextLimit > 0 && client != nil && estimatePromptTokens(next, defs) > c.ContextLimit-client.OutputTokenLimit() {
			break
		}
		var reply llm.Message
		_, usage, err := c.streamStepWithClient(ctx, client, "Compaction", 0, next, defs, nil, func(m llm.Message, _ llm.Usage) {
			reply = m
		}, nil, nil)
		spent.Add(usage)
		if err != nil {
			if ctx.Err() != nil || c.persistErr != nil {
				return "", spent, err
			}
			break
		}
		if !isTruncatedFinish(reply.FinishReason) && len(reply.ToolCalls) == 0 && strings.TrimSpace(reply.Content) != "" {
			draft = reply.Content
		}
	}
	if body, ok := extractSummary(draft); ok {
		return body, spent, nil
	}
	return strings.TrimSpace(draft), spent, nil
}
