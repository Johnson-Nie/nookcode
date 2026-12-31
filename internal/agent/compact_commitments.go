package agent

import (
	"regexp"
	"strings"

	"nook/internal/checkpoint"
	"nook/internal/llm"
)

// The summary model lists its own habits and templates as commitments even
// when told not to, so section 7 items are checked against the transcript.
var (
	commitmentsHeading = regexp.MustCompile(`(?i)^\s{0,3}(#{1,6}\s*)?(\*\*)?\s*7\s*[.)、:：]\s*(\*\*)?.*(commitment|constraint|承諾|承诺|約束|约束)`)
	markdownHeading    = regexp.MustCompile(`^\s{0,3}#{1,6}\s`)
	listItem           = regexp.MustCompile(`^(\s*)([-*•]|\d+[.)])\s+`)
	commitmentSource   = regexp.MustCompile(`(?i)[(（]\s*(user|使用者|用戶|用户|assistant(?:\s+promised|\s+promise)?|助手承諾|助手承诺|助手)\s*[:：]\s*["“「『](.+?)["”」』]\s*[)）]`)
)

type commitmentSources struct{ user, assistant []string }

func normalizeQuote(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

// sourcesForCommitments collects what users and the assistant actually said:
// live messages plus the checkpoint's verbatim records of earlier turns. A
// previous summary is not a source, so an invented item cannot carry forward.
func sourcesForCommitments(history []llm.Message, state checkpoint.State) commitmentSources {
	var src commitmentSources
	add := func(speaker, text string) {
		if text = normalizeQuote(text); text == "" {
			return
		}
		if strings.HasPrefix(speaker, "assistant") {
			src.assistant = append(src.assistant, text)
		} else if strings.HasPrefix(speaker, "user") {
			src.user = append(src.user, text)
		}
	}
	for _, m := range history {
		if m.Role == "assistant" || m.Role == "user" && !isCompactionScaffold(m) || m.Kind == "task" {
			add(m.Role, m.Content)
		}
	}
	if state.ActiveTask != nil {
		add("user", state.ActiveTask.Content)
	}
	for _, t := range state.Constraints {
		add(t.Source, t.Content)
	}
	for _, t := range state.Decisions {
		add(t.Source, t.Content)
	}
	return src
}

func (s commitmentSources) quoted(speaker, quote string) bool {
	quote = normalizeQuote(quote)
	if len([]rune(quote)) < 2 {
		return false
	}
	pool := s.user
	if !strings.HasPrefix(strings.ToLower(speaker), "user") && speaker != "使用者" && speaker != "用戶" && speaker != "用户" {
		pool = s.assistant
	}
	for _, text := range pool {
		if strings.Contains(text, quote) {
			return true
		}
	}
	return false
}

// keepSourcedCommitments drops every item of the Commitments & Constraints
// section that lacks a source quote found in what its speaker said. Without a
// recognizable section the summary is returned unchanged.
func keepSourcedCommitments(summary string, src commitmentSources) (string, int) {
	lines := strings.Split(summary, "\n")
	start := -1
	for i, line := range lines {
		if commitmentsHeading.MatchString(line) {
			start = i
		}
	}
	if start < 0 {
		return summary, 0
	}
	end := len(lines)
	for i := start + 1; i < len(lines); i++ {
		if markdownHeading.MatchString(lines[i]) {
			end = i
			break
		}
	}
	// Group the section into items: a list line or unindented text starts
	// one; deeper or blank lines continue it.
	var items [][]string
	indent := -1
	for _, line := range lines[start+1 : end] {
		m := listItem.FindStringSubmatch(line)
		switch {
		case m != nil && (indent < 0 || len(m[1]) <= indent):
			indent = len(m[1])
			items = append(items, []string{line})
		case strings.TrimSpace(line) != "" && len(line)-len(strings.TrimLeft(line, " \t")) == 0 && m == nil:
			indent = -1
			items = append(items, []string{line})
		case len(items) > 0:
			items[len(items)-1] = append(items[len(items)-1], line)
		}
	}
	kept, dropped := []string{}, 0
	for _, item := range items {
		text := strings.Join(item, "\n")
		ok := false
		for _, match := range commitmentSource.FindAllStringSubmatch(text, -1) {
			if src.quoted(match[1], match[2]) {
				ok = true
				break
			}
		}
		if ok {
			kept = append(kept, item...)
		} else if strings.TrimSpace(text) != "" {
			dropped++
		}
	}
	if dropped == 0 {
		return summary, 0
	}
	if len(kept) == 0 {
		kept = []string{"- none"}
	}
	out := append(append(append([]string{}, lines[:start+1]...), kept...), lines[end:]...)
	return strings.Join(out, "\n"), dropped
}
