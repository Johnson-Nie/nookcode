package agent

import (
	"os"
	"strconv"
	"strings"
)

// AutoCompactOverrideEnv moves the auto-compaction trigger. It accepts a token
// count (800000, 800K, 0.5M) or a share of the context window (80%).
const AutoCompactOverrideEnv = "NOOK_AUTO_COMPACT_OVERRIDE"

// AutoCompactOverride returns the requested trigger for a window. Unset,
// malformed and out-of-range values report false.
func AutoCompactOverride(window int) (int, bool) {
	raw := strings.TrimSpace(os.Getenv(AutoCompactOverrideEnv))
	if raw == "" || window <= 0 {
		return 0, false
	}
	scale, percent := 1.0, false
	switch raw[len(raw)-1] {
	case '%':
		scale, percent = float64(window)/100, true
	case 'k', 'K':
		scale = 1e3
	case 'm', 'M':
		scale = 1e6
	}
	if scale != 1 || percent {
		raw = raw[:len(raw)-1]
	}
	value, err := strconv.ParseFloat(raw, 64)
	// The negated comparisons also reject NaN.
	if err != nil || !(value > 0) || percent && !(value <= 100) {
		return 0, false
	}
	tokens := value * scale
	if !(tokens >= 1 && tokens <= float64(window)) {
		return 0, false
	}
	return int(tokens), true
}

// CompactTrigger is the prompt size that starts compaction, before reserving
// room for the model's output.
func CompactTrigger(window int) int {
	if tokens, ok := AutoCompactOverride(window); ok {
		return tokens
	}
	return int(float64(window) * CompactThreshold)
}

// AutoCompactTokens is the estimated prompt size that triggers compaction.
func (c *Config) AutoCompactTokens() int {
	if c.ContextLimit <= 0 {
		return 0
	}
	return c.contextBudget()
}
