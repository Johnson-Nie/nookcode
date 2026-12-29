package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
		if c.teamRuns.taskActive(strings.TrimSpace(args.ID)) {
			return tools.ToolResult{}, fmt.Errorf("team task %q has a running delegation; wait for it to finish", args.ID)
		}
		var applied []string
		if args.Action == "accept" {
			task, ok, err := c.Session.GetTeamTask(args.ID)
			if err != nil {
				return tools.ToolResult{}, err
			}
			if !ok {
				return tools.ToolResult{}, fmt.Errorf("task %q not found", args.ID)
			}
			if task.Status != session.TeamTaskCompleted {
				return tools.ToolResult{}, fmt.Errorf("task %q must be completed before accept (current status: %s)", task.ID, task.Status)
			}
			if applied, err = c.applyTaskWorktree(task); err != nil {
				return tools.ToolResult{}, err
			}
		}
		t, err := c.Session.SettleTeamTask(args.ID, args.Action)
		if err != nil {
			return tools.ToolResult{}, err
		}
		cleaned := c.cleanupTaskWorktree(t)
		out := map[string]any{
			"task":             t,
			"worktree_cleaned": cleaned,
		}
		if args.Action == "accept" {
			out["applied_files"] = applied
		}
		payload = out
	default:
		return tools.ToolResult{}, fmt.Errorf("unknown team_task action %q", args.Action)
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return tools.ToolResult{}, err
	}
	return tools.ToolResult{Text: string(data)}, nil
}

// relayTeam forwards a member's mailbox call to the supervisor.
func (c *Config) relayTeam(kind, argsJSON string) (tools.ToolResult, error) {
	var args struct {
		To   string `json:"to"`
		Body string `json:"body"`
	}
	if argsJSON != "" {
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return tools.ToolResult{}, err
		}
	}
	reply := c.worker.call(investigationRequest{Kind: kind, Team: &teamRelay{To: args.To, Body: args.Body}})
	if err := reply.err(); err != nil {
		return tools.ToolResult{}, err
	}
	return tools.ToolResult{Text: reply.Text}, nil
}

func (c *Config) teamSend(argsJSON string) (tools.ToolResult, error) {
	if c.worker != nil {
		return c.relayTeam("team_send", argsJSON)
	}
	if c.Session == nil {
		return tools.ToolResult{}, fmt.Errorf("team_send requires an active session")
	}
	var args struct {
		To   string `json:"to"`
		Body string `json:"body"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return tools.ToolResult{}, err
	}
	payload, err := c.sendTeamMessage(teamLead, args.To, args.Body)
	if err != nil {
		return tools.ToolResult{}, err
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return tools.ToolResult{}, err
	}
	return tools.ToolResult{Text: string(data)}, nil
}

const teamLead = "lead"

// sendTeamMessage stores a mailbox message and steers it into the recipient's
// live run when there is one. The sender is set by the caller from who is
// actually calling, never from model-supplied arguments.
func (c *Config) sendTeamMessage(from, to, body string) (map[string]any, error) {
	to = strings.TrimSpace(to)
	if to == from {
		return nil, fmt.Errorf("team_send cannot send a message to yourself (%s)", from)
	}
	msg, err := c.Session.SendTeamMessage(from, to, body)
	if err != nil {
		return nil, err
	}
	steered := false
	if msg.To != teamLead {
		if m, ok, err := c.Session.GetTeamMember(msg.To); err == nil && ok && m.InvocationID != "" {
			steered = c.SteerSubtask(m.InvocationID, fmt.Sprintf("[mailbox from %s]: %s", msg.From, msg.Body))
		}
	}
	return map[string]any{"message": msg, "steered": steered}, nil
}

func (c *Config) teamMailbox(argsJSON string) (tools.ToolResult, error) {
	if c.worker != nil {
		return c.relayTeam("team_mailbox", "")
	}
	if c.Session == nil {
		return tools.ToolResult{}, fmt.Errorf("team_mailbox requires an active session")
	}
	var args struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return tools.ToolResult{}, err
	}
	payload, err := c.readTeamMailbox(args.Name)
	if err != nil {
		return tools.ToolResult{}, err
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return tools.ToolResult{}, err
	}
	return tools.ToolResult{Text: string(data)}, nil
}

// applyTaskWorktree applies the changes a completed task made in its kept
// worktree to the parent workspace and returns the changed paths, relative to
// the repository root. git apply is all-or-nothing, so on any conflict the
// workspace is untouched and the task stays completed with its worktree.
func (c *Config) applyTaskWorktree(task session.TeamTask) ([]string, error) {
	if task.WorktreeDir == "" {
		return nil, nil
	}
	if c.ActiveToolMode() == ToolModePlan {
		return nil, errors.New("accepting a task with a worktree writes to the workspace and is not available in plan mode")
	}
	if c.Exec == nil || c.Exec.Root == "" {
		return nil, errors.New("accept requires a workspace")
	}
	if !strings.HasPrefix(filepath.Base(filepath.Dir(filepath.Clean(task.WorktreeDir))), "gmh-worktree-") {
		return nil, fmt.Errorf("task %q worktree %s is not a delegation worktree", task.ID, task.WorktreeDir)
	}
	if info, err := os.Stat(task.WorktreeDir); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("task %q worktree %s is missing; discard the task or delegate it again", task.ID, task.WorktreeDir)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*worktreeGitTimeout)
	defer cancel()
	top, err := runGit(ctx, c.Exec.Root, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, fmt.Errorf("accept requires a git workspace: %w", err)
	}
	repoRoot := strings.TrimSpace(top)
	wt := &worktreeHandle{dir: task.WorktreeDir, tmpBase: filepath.Dir(filepath.Clean(task.WorktreeDir))}
	if err := wt.stageAll(ctx); err != nil {
		return nil, fmt.Errorf("stage worktree changes: %w", err)
	}
	base := wt.changeBase()
	names, err := runGit(ctx, wt.dir, "diff", "--cached", "--name-only", "-z", base)
	if err != nil {
		return nil, fmt.Errorf("list worktree changes: %w", err)
	}
	workspaceRoot := c.Exec.Root
	if resolved, err := filepath.EvalSymlinks(workspaceRoot); err == nil {
		workspaceRoot = resolved // git reports the canonical top level
	}
	var files []string
	for _, rel := range strings.Split(names, "\x00") {
		if rel == "" {
			continue
		}
		inWorkspace, err := filepath.Rel(workspaceRoot, filepath.Join(repoRoot, rel))
		if err != nil || inWorkspace == ".." || strings.HasPrefix(inWorkspace, ".."+string(filepath.Separator)) {
			return nil, fmt.Errorf("task %q changes %s outside the workspace; apply it manually from %s", task.ID, rel, task.WorktreeDir)
		}
		if tools.IsProtectedWorkspacePath(c.Exec.Root, inWorkspace) {
			return nil, fmt.Errorf("task %q changes protected path %s; review and apply it manually from %s", task.ID, rel, task.WorktreeDir)
		}
		files = append(files, rel)
	}
	if len(files) == 0 {
		return nil, nil
	}
	patch, err := runGit(ctx, wt.dir, "diff", "--cached", "--binary", "--no-color", base)
	if err != nil {
		return nil, fmt.Errorf("build worktree patch: %w", err)
	}
	f, err := os.CreateTemp("", "nook-accept-*.patch")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	if _, err := f.WriteString(patch); err != nil {
		_ = f.Close()
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	if _, err := runGit(ctx, repoRoot, "apply", "--binary", "--whitespace=nowarn", f.Name()); err != nil {
		return nil, fmt.Errorf("task %q does not apply cleanly to the workspace (it changed since the delegation started?); nothing was written: %w", task.ID, err)
	}
	return files, nil
}

func (c *Config) readTeamMailbox(name string) (map[string]any, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = teamLead
	}
	msgs, truncated, err := c.Session.ReadTeamMailboxTail(name)
	if err != nil {
		return nil, err
	}
	payload := map[string]any{
		"name":     name,
		"messages": msgs,
	}
	if truncated {
		payload["truncated"] = true
	}
	return payload, nil
}

// handleMemberTeam serves a member's relayed team_send or team_mailbox call.
// The sender and mailbox come from the delegation, not from the child.
func (c *Config) handleMemberTeam(member, kind string, relay *teamRelay) (string, error) {
	if member == "" {
		return "", errors.New("team tools are only available to named team members")
	}
	if c.Session == nil {
		return "", errors.New("team tools require an active session")
	}
	if relay == nil {
		relay = &teamRelay{}
	}
	var payload map[string]any
	var err error
	switch kind {
	case "team_send":
		payload, err = c.sendTeamMessage(member, relay.To, relay.Body)
		if err == nil && strings.TrimSpace(relay.To) == teamLead {
			c.publishEvent(Event{Kind: EventNotice, NoticeLevel: "info",
				Text: fmt.Sprintf("Team message from %s to lead (read it with team_mailbox).", member)})
		}
	case "team_mailbox":
		payload, err = c.readTeamMailbox(member)
	default:
		err = fmt.Errorf("unknown team relay %q", kind)
	}
	if err != nil {
		return "", err
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	return string(data), err
}
