package agent

import (
	"fmt"
	"slices"

	"nook/internal/llm"
	"nook/internal/session"
	"nook/internal/textutil"
)

// Recent tool batches survive compaction verbatim, so the model need not
// re-read what it just looked at.
const (
	retainPercent    = 8
	retainMinTokens  = 8000
	retainMaxTokens  = 40000
	retainCapPercent = 20 // wins over the floor in small windows
	retainMinOutput  = 256
	retainedNotice   = "Recent tool calls from earlier turns, retained verbatim:"
)

type retention struct {
	previous, current []llm.Message // before and after the active task
	older             []llm.Message // everything not retained
}

func retainTokens(budget int) int {
	return max(0, min(retainMaxTokens, max(retainMinTokens, budget*retainPercent/100), budget*retainCapPercent/100))
}

func messageTokens(msgs []llm.Message) int {
	total, images := 0, 0
	for i := range msgs {
		b, n := messageBaseBytes(&msgs[i], len(msgs[i].Content))
		total, images = total+b, images+n
	}
	return (total+2)/3 + images*2048
}

// batchAt returns the length of the complete tool batch starting at i, or 0.
func batchAt(history []llm.Message, i int) int {
	m := history[i]
	if m.Role != "assistant" || len(m.ToolCalls) == 0 {
		return 0
	}
	end := i + 1 + len(m.ToolCalls)
	if end > len(history) || slices.ContainsFunc(history[i+1:end], func(r llm.Message) bool { return r.Role != "tool" }) {
		return 0
	}
	return end - i
}

// shrinkBatch returns a copy marked as retained with each result bounded.
func shrinkBatch(batch []llm.Message, maxOutput int) []llm.Message {
	out := slices.Clone(batch)
	names := make(map[string]string, len(out[0].ToolCalls))
	for _, call := range out[0].ToolCalls {
		names[call.ID], _ = toolCallTarget(call)
	}
	for i := range out {
		m := &out[i]
		m.Retained = true
		if m.Role != "tool" {
			continue
		}
		if m.Kind == session.SubtaskResultKind {
			m.Content = subtaskContextText(*m, false)
		}
		if len(m.Content) <= maxOutput {
			continue
		}
		hint := "run a narrower command if the omitted part is needed"
		if names[m.ToolCallID] == "read" {
			hint = "re-read with a narrower offset/limit"
		}
		if o := m.Observation; o != nil && o.OutputFile != "" {
			hint += "; full output in " + o.OutputFile
		}
		marker := fmt.Sprintf("\n[... output truncated during compaction; %s ...]\n", hint)
		keep := max(0, maxOutput-len(marker))
		m.Content = textutil.Prefix(m.Content, keep*3/4) + marker + textutil.Suffix(m.Content, keep-keep*3/4)
	}
	return out
}

// retainRecent splits history into retained batches and the rest. The newest
// batch is always kept, with its results shortened as far as needed.
func retainRecent(history []llm.Message, budget int) retention {
	limit := retainTokens(budget)
	out := retention{older: history}
	if limit == 0 {
		return out
	}
	taskAt := -1
	for i, m := range history {
		if session.IsTurnStart(m) {
			taskAt = i
		}
	}
	type span struct {
		at, size int
		msgs     []llm.Message
	}
	var kept []span
	used := 0
	for i := len(history) - 1; i >= 0; i-- {
		size := batchAt(history, i)
		if size == 0 {
			continue
		}
		msgs := shrinkBatch(history[i:i+size], limit*3/2)
		cost := messageTokens(msgs)
		if len(kept) == 0 && cost > limit {
			msgs = shrinkBatch(history[i:i+size], max(retainMinOutput, limit*3/(size-1)-512))
			cost = messageTokens(msgs)
		}
		if len(kept) > 0 && used+cost > limit {
			break
		}
		kept = append(kept, span{i, size, msgs})
		used += cost
	}
	if len(kept) == 0 {
		return out
	}
	out.older = nil
	next := 0
	for _, s := range slices.Backward(kept) {
		out.older = append(out.older, history[next:s.at]...)
		next = s.at + s.size
		if s.at < taskAt {
			out.previous = append(out.previous, s.msgs...)
		} else {
			out.current = append(out.current, s.msgs...)
		}
	}
	out.older = append(out.older, history[next:]...)
	return out
}
