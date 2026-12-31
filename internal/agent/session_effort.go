package agent

import (
	"context"

	"nook/internal/llm"
)

// SetSessionEffort overrides the reasoning effort of this session's model
// requests; "" restores the model's configured effort. Every request reads it
// again, and ResetSessionState clears it. Delegated subagents run in their own
// process and keep their model's configured effort.
func (c *Config) SetSessionEffort(effort string) {
	if effort == "" {
		c.sessionEffort.Store(nil)
		return
	}
	c.sessionEffort.Store(&effort)
}

// SessionEffort returns the session override, or "" when none is set.
func (c *Config) SessionEffort() string {
	if effort := c.sessionEffort.Load(); effort != nil {
		return *effort
	}
	return ""
}

// effectiveEffort is the effort this session's requests send by default.
func (c *Config) effectiveEffort() string {
	if effort := c.SessionEffort(); effort != "" {
		return effort
	}
	if c.Client != nil {
		return c.Client.Effort
	}
	return ""
}

// withSessionEffort applies the session override unless the caller already
// chose this request's effort, as the flat compaction summary does.
func (c *Config) withSessionEffort(ctx context.Context) context.Context {
	if _, ok := llm.EffortOverride(ctx); ok {
		return ctx
	}
	return llm.WithEffort(ctx, c.SessionEffort())
}
