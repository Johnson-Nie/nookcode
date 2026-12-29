package agent

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"nook/internal/session"
	"nook/internal/tools"
)

// teamRuns tracks which team tasks have a live delegation in this process so
// two delegations cannot run the same task at once.
type teamRuns struct {
	mu      sync.Mutex
	tasks   map[string]string // task ID -> invocation ID
	members map[string]string // member name -> invocation ID
}

func (r *teamRuns) reserveMember(name, invID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if owner, ok := r.members[name]; ok {
		return fmt.Errorf("team member %q is already running (%s); pick another name or wait for it to finish", name, owner)
	}
	if r.members == nil {
		r.members = make(map[string]string)
	}
	r.members[name] = invID
	return nil
}

func (r *teamRuns) releaseMember(name, invID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.members[name] == invID {
		delete(r.members, name)
	}
}

func (r *teamRuns) reserveTask(taskID, invID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if owner, ok := r.tasks[taskID]; ok {
		return fmt.Errorf("team task %q already has a running delegation (%s)", taskID, owner)
	}
	if r.tasks == nil {
		r.tasks = make(map[string]string)
	}
	r.tasks[taskID] = invID
	return nil
}

func (r *teamRuns) releaseTask(taskID, invID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.tasks[taskID] == invID {
		delete(r.tasks, taskID)
	}
}

func (r *teamRuns) taskActive(taskID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.tasks[taskID]
	return ok
}

func (c *Config) cleanupWorktreeRef(wtID, wtDir string) bool {
	if wtID != "" {
		if wt, ok := c.worktrees.take(wtID); ok {
			wt.keep = false
			wt.cleanup()
			return true
		}
	}
	if wtDir != "" && c.Exec != nil && c.Exec.Root != "" {
		return cleanupWorktreeDir(c.Exec.Root, wtDir)
	}
	return false
}

func (c *Config) cleanupTaskWorktree(task session.TeamTask) bool {
	return c.cleanupWorktreeRef(task.WorktreeID, task.WorktreeDir)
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
		if c.teamRuns.taskActive(strings.TrimSpace(args.ID)) {
			return tools.ToolResult{}, fmt.Errorf("team task %q has a running delegation; wait for it to finish", args.ID)
		}
		t, err := c.Session.CompleteTeamTask(args.ID, args.Owner, args.Summary, "", "")
		if err != nil {
			return tools.ToolResult{}, err
		}
		payload = t
	case "release":
		if c.teamRuns.taskActive(strings.TrimSpace(args.ID)) {
			return tools.ToolResult{}, fmt.Errorf("team task %q has a running delegation; cancel it instead", args.ID)
		}
		t, err := c.Session.ReleaseTeamTask(args.ID)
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

func (c *Config) teamSend(argsJSON string) (tools.ToolResult, error) {
	if c.Session == nil {
		return tools.ToolResult{}, fmt.Errorf("team_send requires an active session")
	}
	var args struct {
		To   string `json:"to"`
		Body string `json:"body"`
		From string `json:"from"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return tools.ToolResult{}, err
	}
	msg, err := c.Session.SendTeamMessage(args.From, args.To, args.Body)
	if err != nil {
		return tools.ToolResult{}, err
	}
	steered := false
	if msg.To != "lead" {
		if m, ok, err := c.Session.GetTeamMember(msg.To); err == nil && ok && m.InvocationID != "" {
			steered = c.SteerSubtask(m.InvocationID, fmt.Sprintf("[mailbox from %s]: %s", msg.From, msg.Body))
		}
	}
	payload := map[string]any{
		"message": msg,
		"steered": steered,
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return tools.ToolResult{}, err
	}
	return tools.ToolResult{Text: string(data)}, nil
}

func (c *Config) teamMailbox(argsJSON string) (tools.ToolResult, error) {
	if c.Session == nil {
		return tools.ToolResult{}, fmt.Errorf("team_mailbox requires an active session")
	}
	var args struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return tools.ToolResult{}, err
	}
	msgs, truncated, err := c.Session.ReadTeamMailboxTail(args.Name)
	if err != nil {
		return tools.ToolResult{}, err
	}
	name := strings.TrimSpace(args.Name)
	if name == "" {
		name = "lead"
	}
	payload := map[string]any{
		"name":     name,
		"messages": msgs,
	}
	if truncated {
		payload["truncated"] = true
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return tools.ToolResult{}, err
	}
	return tools.ToolResult{Text: string(data)}, nil
}
