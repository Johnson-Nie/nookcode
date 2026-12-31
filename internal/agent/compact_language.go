package agent

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"nook/internal/llm"
	"nook/internal/session"
)

// A summary model may ignore the language rule; a script check catches the
// clear cases (Chinese user, English summary) without a tokenizer or model.
var (
	codeSpans     = regexp.MustCompile("(?s)```.*?```|`[^`\n]*`")
	scriptGroups  = []*unicode.RangeTable{unicode.Han, unicode.Hangul, unicode.Cyrillic, unicode.Arabic, unicode.Hebrew, unicode.Thai, unicode.Devanagari, unicode.Greek}
	scriptAliases = map[*unicode.RangeTable][]*unicode.RangeTable{unicode.Han: {unicode.Han, unicode.Hiragana, unicode.Katakana}}
)

const (
	userScriptShare    = 30 // percent of the user's letters that set the script
	summaryScriptShare = 15 // percent the summary needs in that script
	translateSystem    = "You translate conversation summaries for a coding agent. Change only the language."
)

// latestRequestText returns the latest user request with whitespace collapsed.
func latestRequestText(msgs []llm.Message) string {
	for _, m := range slices.Backward(msgs) {
		if session.IsTurnStart(m) {
			if text := strings.Join(strings.Fields(m.Content), " "); text != "" {
				return text
			}
		}
	}
	return ""
}

// scriptShare returns the percentage of text units in s, outside code, in the
// script group of table (Latin when table is nil). A unit is one CJK character
// or one word of an alphabetic script, so mixed text is weighed fairly.
func scriptShare(s string, table *unicode.RangeTable) int {
	s = codeSpans.ReplaceAllString(s, " ")
	tables := scriptAliases[table]
	if tables == nil && table != nil {
		tables = []*unicode.RangeTable{table}
	}
	cjk := []*unicode.RangeTable{unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul}
	total, in := 0, 0
	inWord := false
	for _, r := range s {
		letter := unicode.IsLetter(r)
		isCJK := letter && unicode.In(r, cjk...)
		if !letter || isCJK {
			inWord = false
		}
		if !letter || !isCJK && inWord {
			continue
		}
		inWord = !isCJK
		total++
		if table == nil && unicode.Is(unicode.Latin, r) || table != nil && unicode.In(r, tables...) {
			in++
		}
	}
	if total == 0 {
		return 0
	}
	return in * 100 / total
}

// summaryLanguageMismatch reports a summary whose script clearly differs from
// the user's: a non-Latin user script nearly absent from the summary, or a
// Latin-script user given a summary mostly in another script.
func summaryLanguageMismatch(request, summary string) bool {
	if request == "" || summary == "" {
		return false
	}
	for _, table := range scriptGroups {
		if scriptShare(request, table) >= userScriptShare {
			return scriptShare(summary, table) < summaryScriptShare
		}
	}
	return scriptShare(request, nil) >= 100-userScriptShare && scriptShare(summary, nil) < 50
}

// matchSummaryLanguage translates a summary that came back in another
// script. Only the summary is sent, so the request stays small; any failure
// keeps the original, which is still a usable summary.
func (c *Config) matchSummaryLanguage(ctx context.Context, summary string, history []llm.Message) (string, llm.Usage) {
	request := latestRequestText(history)
	if c.Client == nil || !summaryLanguageMismatch(request, summary) {
		return summary, llm.Usage{}
	}
	prompt := "Translate the summary below into the same language and script as this user message: «" + requestQuote(request) + "»\n" +
		"Keep every heading, list item, number, quoted source, code span, path, command and identifier exactly as written; translate only the prose. " +
		"Reply with the whole translated summary inside <summary></summary> tags.\n\n<summary>\n" + summary + "\n</summary>"
	client := c.Client
	if client.Effort == "high" || client.Effort == "medium" {
		client = client.Clone()
		client.Effort = "low"
	}
	var reply llm.Message
	_, usage, err := c.streamStepWithClient(ctx, client, "Compaction", 0,
		[]llm.Message{{Role: "system", Content: translateSystem}, {Role: "user", Content: prompt}}, nil, nil,
		func(m llm.Message, _ llm.Usage) { reply = m }, nil, nil)
	if err != nil || isTruncatedFinish(reply.FinishReason) {
		return summary, usage
	}
	translated, ok := extractSummary(reply.Content)
	if !ok || summaryLanguageMismatch(request, translated) {
		return summary, usage
	}
	return translated, usage
}
