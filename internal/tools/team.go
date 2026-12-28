package tools

import "nook/internal/llm"

const (
	TeamTaskTool = "team_task"
)

// TeamToolDefs returns the opt-in coordination tools for explicit team mode.
// They are intentionally excluded from default ToolDefs() so normal single-agent
// sessions stay minimal and never spawn teams unprompted.
func TeamToolDefs() []llm.ToolDef {
	return []llm.ToolDef{
		llm.Tool(
			TeamTaskTool,
			"Manage the session's shared team task board (create, list, claim, complete, accept, discard). Accept or discard automatically cleans up any worktree attached to the task. Prefer delegating with task_id for writable work so the worktree is kept until lead accepts.",
			`{"type":"object","additionalProperties":false,"properties":{"action":{"type":"string","enum":["create","list","claim","complete","accept","discard"]},"id":{"type":"string","minLength":1},"title":{"type":"string","minLength":1,"maxLength":512},"owner":{"type":"string","minLength":1,"maxLength":64},"depends_on":{"type":"array","items":{"type":"string","minLength":1}},"summary":{"type":"string","maxLength":4096}},"required":["action"]}`,
		),
	}
}
