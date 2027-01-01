package agent

import "nook/internal/llm"

// Tool registry access. ReloadPlugins and SetTeamMode can run on an RPC
// goroutine while a turn is reading the tool lists, so every read and
// write of Config.Tools / DeferredTools / System after setup goes
// through toolsMu. Writers replace the slices wholesale and never
// mutate definitions in place, so a snapshot slice header taken under
// the lock stays valid after it is released.

func (c *Config) eagerTools() []llm.ToolDef {
	c.toolsMu.Lock()
	defer c.toolsMu.Unlock()
	return c.Tools
}

func (c *Config) deferredTools() []llm.ToolDef {
	c.toolsMu.Lock()
	defer c.toolsMu.Unlock()
	return c.DeferredTools
}

func (c *Config) toolLists() (eager, deferred []llm.ToolDef) {
	c.toolsMu.Lock()
	defer c.toolsMu.Unlock()
	return c.Tools, c.DeferredTools
}

func (c *Config) systemPrompt() string {
	c.toolsMu.Lock()
	defer c.toolsMu.Unlock()
	return c.System
}

// ReplaceToolRegistry atomically swaps the eager/deferred tool lists
// (and the system prompt, unless system is empty) and clears the
// searched-deferred set: after a reload, a deferred tool may keep its
// name but carry a different schema, and the model must search again
// before tool_call unlocks it. Clearing under the same lock that
// searchDeferredTools records under means a search racing the reload
// cannot resurrect an entry for the old schema.
func (c *Config) ReplaceToolRegistry(tools, deferred []llm.ToolDef, system string) {
	c.toolsMu.Lock()
	defer c.toolsMu.Unlock()
	c.Tools = tools
	c.DeferredTools = deferred
	if system != "" {
		c.System = system
	}
	c.searchedDeferred = nil
}

// SetEagerTools swaps only the eager list (team mode attach/detach).
// The deferred partition and its schemas are unchanged, so the
// searched set stays valid.
func (c *Config) SetEagerTools(tools []llm.ToolDef) {
	c.toolsMu.Lock()
	defer c.toolsMu.Unlock()
	c.Tools = tools
}

// ClearSearchedDeferredTools drops every searched entry, re-gating all
// deferred tools until tool_search returns their schemas again.
func (c *Config) ClearSearchedDeferredTools() {
	c.toolsMu.Lock()
	defer c.toolsMu.Unlock()
	c.searchedDeferred = nil
}

func (c *Config) isSearchedDeferred(name string) bool {
	c.toolsMu.Lock()
	defer c.toolsMu.Unlock()
	return c.searchedDeferred[name]
}
