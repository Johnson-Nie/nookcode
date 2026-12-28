package agent

import (
	"encoding/json"
	"fmt"
	"strings"

	"nook/internal/session"
	"nook/internal/tools"
)

func (c *Config) cleanupTaskWorktree(task session.TeamTask) bool {
	if task.WorktreeID != "" {
		if wt, ok := c.worktrees.take(task.WorktreeID); ok {
			wt.keep = false
			wt.cleanup()
			return true
		}
	}
	if task.WorktreeDir != "" && c.Exec != nil && c.Exec.Root != "" {
		return cleanupWorktreeDir(c.Exec.Root, task.WorktreeDir)
	}
	return false
}

func (c *Config) teamTask(argsJSON string) (tools.ToolResult, error) {
	if c.Session == nil {
		return tools.ToolResult{}, fmt.Errorf("team_task requires an active session")
	}
	var args struct {
		Action    string   `json:"action"`
		ID        string   `json:"id"`
		Title     string   `json:"title"`
		Owner     string   `json:"owner"`
		DependsOn []string `json:"depends_on"`
		Summary   string   `json:"summary"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return tools.ToolResult{}, err
	}
	var payload any
	switch strings.TrimSpace(args.Action) {
	case "create":
		t, err := c.Session.CreateTeamTask(args.Title, args.DependsOn)
		if err != nil {
			return tools.ToolResult{}, err
		}
		payload = t
	case "list":
		tasks, err := c.Session.ListTeamTasks()
		if err != nil {
			return tools.ToolResult{}, err
		}
		byID := make(map[string]session.TeamTask, len(tasks))
		for _, t := range tasks {
			byID[t.ID] = t
		}
		type taskView struct {
			session.TeamTask
			Blocked bool `json:"blocked,omitempty"`
		}
		views := make([]taskView, 0, len(tasks))
		for _, t := range tasks {
			blocked := t.Status == session.TeamTaskPending && session.TeamTaskBlocked(t, byID)
			views = append(views, taskView{TeamTask: t, Blocked: blocked})
		}
		payload = map[string]any{"tasks": views}
	case "claim":
		t, err := c.Session.ClaimTeamTask(args.ID, args.Owner)
		if err != nil {
			return tools.ToolResult{}, err
		}
		payload = t
	case "complete":
		t, err := c.Session.CompleteTeamTask(args.ID, args.Owner, args.Summary, "", "")
		if err != nil {
			return tools.ToolResult{}, err
		}
		payload = t
	case "accept", "discard":
		t, err := c.Session.SettleTeamTask(args.ID, args.Action)
		if err != nil {
			return tools.ToolResult{}, err
		}
		cleaned := c.cleanupTaskWorktree(t)
		payload = map[string]any{
			"task":             t,
			"worktree_cleaned": cleaned,
		}
	default:
		return tools.ToolResult{}, fmt.Errorf("unknown team_task action %q", args.Action)
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return tools.ToolResult{}, err
	}
	return tools.ToolResult{Text: string(data)}, nil
}
