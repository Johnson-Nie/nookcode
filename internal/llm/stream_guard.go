package llm

import (
	"fmt"
	"strings"
	"unicode"
)

const (
	runawayWindow     = 16 * 1024
	runawayMaxPeriod  = 256
	runawayCheckEvery = 1024

	reasoningLoopWindow     = 32 << 10
	reasoningLoopNeedle     = 200
	reasoningLoopMinSpan    = 4000
	reasoningLoopMinRepeats = 4
	reasoningLoopCheckEvery = 512
)

// RunawayToolInputError signals that a streaming tool call's arguments
// degenerated into a short repeated unit. It is not transport-retryable; the
// agent loop may perform a single nudged re-request instead.
type RunawayToolInputError struct {
	ToolName   string
	ToolCallID string
	Unit       string
}

func (e *RunawayToolInputError) Error() string {
	return fmt.Sprintf("tool call %s arguments degenerated into repeated %q", e.ToolName, clipUnit(e.Unit, 40))
}

// ReasoningLoopError signals that a streaming thinking/reasoning block repeated
// the same long passage verbatim. It is non-retryable.
type ReasoningLoopError struct {
	Span int
}

func (e *ReasoningLoopError) Error() string {
	return "model reasoning entered a verbatim repetition loop"
}

func clipUnit(unit string, maxRunes int) string {
	r := []rune(unit)
	if len(r) > maxRunes {
		return string(r[:maxRunes]) + "…"
	}
	return unit
}

func repeatingUnit(text []rune) string {
	if len(text) < runawayWindow {
		return ""
	}
	s := text[len(text)-runawayWindow:]
outer:
	for p := 1; p <= runawayMaxPeriod; p++ {
		for i := p; i < len(s); i++ {
			if s[i] != s[i-p] {
				continue outer
			}
		}
		return string(s[len(s)-p:])
	}
	return ""
}

func readableUnit(unit string) string {
	isPunct := func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune(".,;:!?()[]{}\"'`", r)
	}
	r := []rune(unit)
	for _, isBreak := range []func(rune) bool{unicode.IsSpace, isPunct} {
		for k := range r {
			turned := append(append([]rune(nil), r[k:]...), r[:k]...)
			if !isBreak(turned[0]) && isBreak(turned[len(turned)-1]) {
				return string(turned)
			}
		}
	}
	return unit
}

type runawayToolState struct {
	text      []rune
	unchecked int
}

type runawayToolGuard struct {
	inputs map[string]*runawayToolState
}

func newRunawayToolGuard() *runawayToolGuard {
	return &runawayToolGuard{}
}

func (g *runawayToolGuard) feed(id, name, delta string) error {
	if g == nil || id == "" || delta == "" {
		return nil
	}
	if g.inputs == nil {
		g.inputs = make(map[string]*runawayToolState)
	}
	st := g.inputs[id]
	if st == nil {
		st = &runawayToolState{}
		g.inputs[id] = st
	}
	d := []rune(delta)
	st.text = append(st.text, d...)
	if len(st.text) > 2*runawayWindow {
		tail := make([]rune, runawayWindow)
		copy(tail, st.text[len(st.text)-runawayWindow:])
		st.text = tail
	}
	st.unchecked += len(d)
	if st.unchecked < runawayCheckEvery {
		return nil
	}
	st.unchecked = 0
	if repeated := repeatingUnit(st.text); repeated != "" {
		return &RunawayToolInputError{
			ToolName:   name,
			ToolCallID: id,
			Unit:       readableUnit(repeated),
		}
	}
	return nil
}

func (g *runawayToolGuard) finish(id string) {
	if g != nil && g.inputs != nil {
		delete(g.inputs, id)
	}
}

func reasoningLoopSpan(s string) int {
	if len(s) > reasoningLoopWindow {
		s = s[len(s)-reasoningLoopWindow:]
	}
	n := len(s)
	if n < reasoningLoopMinSpan {
		return 0
	}
	needle := s[n-reasoningLoopNeedle:]
	i := strings.LastIndex(s[:n-1], needle)
	if i < 0 {
		return 0
	}
	period := n - reasoningLoopNeedle - i
	j := n - period - 1
	for j >= 0 && s[j] == s[j+period] {
		j--
	}
	span := n - (j + 1)
	if span >= reasoningLoopMinSpan && span >= reasoningLoopMinRepeats*period {
		return span
	}
	return 0
}

type reasoningLoopGuard struct {
	buf       string
	unchecked int
}

func (g *reasoningLoopGuard) feed(delta string) *ReasoningLoopError {
	if g == nil || delta == "" {
		return nil
	}
	g.buf += delta
	if len(g.buf) > 2*reasoningLoopWindow {
		g.buf = g.buf[len(g.buf)-reasoningLoopWindow:]
	}
	g.unchecked += len(delta)
	if len(g.buf) < reasoningLoopMinSpan || g.unchecked < reasoningLoopCheckEvery {
		return nil
	}
	g.unchecked = 0
	if span := reasoningLoopSpan(g.buf); span > 0 {
		return &ReasoningLoopError{Span: span}
	}
	return nil
}
