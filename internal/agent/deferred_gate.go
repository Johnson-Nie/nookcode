package agent

import (
	"fmt"

	"nook/internal/llm"
	"nook/internal/toolargs"
	"nook/internal/tools"
)

// Tool-index lookups and the tool_search loading gate, split out of
// task_run.go (which is over the file-size limit).
//
// searchedAtRequest (on taskRun) is the searched-deferred set captured
// when the current model request started; nil fails the gate closed.

func (t *taskRun) isEagerTool(name string) bool {
	t.ensureToolIndex()
	_, ok := t.eagerSchemas[name]
	return ok
}

func (t *taskRun) isDeferredOrEagerTool(name string) bool {
	t.ensureToolIndex()
	if _, ok := t.deferredSchemas[name]; ok {
		return true
	}
	_, ok := t.eagerSchemas[name]
	return ok
}

func (t *taskRun) isDeferredTool(name string) bool {
	t.ensureToolIndex()
	_, ok := t.deferredSchemas[name]
	return ok
}

// denyUnloadedTool rejects a deferred tool that tool_search had not loaded
// when the current request started, before hooks, approval or execution.
// keyName/keyArgs identify the target for progress/audit; tc is the wire
// call (direct name, or the tool_call proxy envelope) the denial answers.
func (t *taskRun) denyUnloadedTool(tc llm.ToolCall, keyName, keyArgs string) {
	obs := fmt.Sprintf("Deferred tool %s has not been loaded via tool_search. Call tool_search first to load its schema, then retry via tool_call in the next request.", keyName)
	t.denyPolicyTool(tc, keyName, keyArgs, tools.AuditSourcePolicy,
		"deferred tool not loaded via tool_search",
		"tool not loaded: "+keyName,
		obs,
		fmt.Errorf("deferred tool %s has not been loaded via tool_search", keyName))
}

func (t *taskRun) validateToolArgs(name, args string) error {
	t.ensureToolIndex()
	if schema, ok := t.eagerSchemas[name]; ok {
		return toolargs.Validate(schema, args)
	}
	if schema, ok := t.deferredSchemas[name]; ok {
		return toolargs.Validate(schema, args)
	}
	return fmt.Errorf("tool %s not offered in this turn", name)
}

// denyDirectDeferredTool rejects a direct call to a deferred tool, which
// is never on the wire. The guidance differs only in whether tool_search
// has already loaded the schema (then tool_call may invoke it). It
// reports whether the call was a deferred tool and has been denied.
func (t *taskRun) denyDirectDeferredTool(tc llm.ToolCall, argsJSON string) bool {
	if !t.isDeferredTool(tc.Function.Name) {
		return false
	}
	if t.searchedAtRequest[tc.Function.Name] {
		t.denyPolicyTool(tc, tc.Function.Name, argsJSON, tools.AuditSourcePolicy,
			"deferred tool called directly",
			"tool not offered: "+tc.Function.Name,
			fmt.Sprintf("Deferred tool %s is loaded but not on the wire tool list. Invoke it via tool_call instead of calling it directly.", tc.Function.Name),
			fmt.Errorf("deferred tool %s must be invoked via tool_call", tc.Function.Name))
	} else {
		t.denyUnloadedTool(tc, tc.Function.Name, argsJSON)
	}
	return true
}

// denyUnloadedProxyTarget is the hard gate for tool_call: a deferred
// target is callable only if tool_search had loaded its schema before
// this request started. Eager targets are already on the wire and stay
// allowed. It runs before mode, plugin/PreToolUse hooks, approval and
// execution, and reports whether the call has been denied.
func (t *taskRun) denyUnloadedProxyTarget(tc llm.ToolCall, targetName, targetArgs string) bool {
	if t.isDeferredTool(targetName) && !t.searchedAtRequest[targetName] {
		t.denyUnloadedTool(tc, targetName, targetArgs)
		return true
	}
	return false
}
