package agent

import (
	"context"
	"testing"
	"time"

	"nook/internal/approvalmode"
	"nook/internal/session"
	"nook/internal/tools"
)

func TestCheckTeamHealthDetectsStallDeadlockAndWorktrees(t *testing.T) {
	c := &Config{Exec: &tools.Executor{Root: t.TempDir()}, Tools: ToolDefs(), Mode: approvalmode.Auto}
	openSubtaskTestSession(t, c)

	t1, err := c.Session.CreateTeamTask("root task", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Session.ClaimTeamTask(t1.ID, "coder-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Session.CompleteTeamTask(t1.ID, "coder-1", "done", "wt-1", "/tmp/gmh-worktree-1/wt"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Session.CreateTeamTask("blocked leaf", []string{"missing-dep"}); err != nil {
		// CreateTeamTask rejects unknown dependencies; create a real unfinished dep below.
	}
	t2, err := c.Session.CreateTeamTask("dep target", nil)
	if err != nil {
		t.Fatal(err)
	}
	t3, err := c.Session.CreateTeamTask("waiting task", []string{t2.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Session.SettleTeamTask(t2.ID, "discard"); err != nil {
		t.Fatal(err)
	}
	_ = t3

	// Register one live subtask whose last activity is old -> stalled.
	c.activeSubtasks.start(context.Background(), SubtaskStatus{
		InvocationID: "inv-stalled",
		ToolCallID:   "call-1",
		Background:   true,
	}, time.Time{})
	c.activeSubtasks.mu.Lock()
	c.activeSubtasks.byID["inv-stalled"].lastActivity.Store(time.Now().Add(-10 * time.Minute).UnixNano())
	c.activeSubtasks.mu.Unlock()
	if err := c.Session.UpsertTeamMember(session.TeamMember{
		Name:         "coder-stale",
		InvocationID: "inv-stalled",
		State:        session.TeamMemberRunning,
	}); err != nil {
		t.Fatal(err)
	}

	report, err := c.CheckTeamHealth(2 * time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.PendingWorktrees) != 1 || report.PendingWorktrees[0] != t1.ID {
		t.Fatalf("expected pending worktree %s, got %+v", t1.ID, report.PendingWorktrees)
	}
	if len(report.StalledMembers) != 1 || report.StalledMembers[0] != "coder-stale" {
		t.Fatalf("expected stalled member coder-stale, got %+v", report.StalledMembers)
	}
	if !report.BlockedDeadlock {
		t.Fatal("a live subtask without a team task must not hide the deadlock")
	}

	// After the live subtask ends the deadlock is still reported.
	c.activeSubtasks.remove("inv-stalled")
	report, err = c.CheckTeamHealth(2 * time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if !report.BlockedDeadlock {
		t.Fatalf("expected BlockedDeadlock=true, got %+v", report)
	}
	if len(report.OrphanedMembers) != 1 || report.OrphanedMembers[0] != "coder-stale" || len(report.StalledMembers) != 0 {
		t.Fatalf("expected coder-stale orphaned (not stalled), got orphaned=%v stalled=%v", report.OrphanedMembers, report.StalledMembers)
	}
	if m, _, _ := c.Session.GetTeamMember("coder-stale"); m.State != session.TeamMemberStopped {
		t.Fatalf("orphaned member should be marked stopped, got %+v", m)
	}
	if report, _ = c.CheckTeamHealth(0); len(report.OrphanedMembers) != 0 {
		t.Fatalf("orphan should be reported once, got %v", report.OrphanedMembers)
	}
}

func TestCheckTeamHealthInProgressTaskSuppressesDeadlock(t *testing.T) {
	c := &Config{Exec: &tools.Executor{Root: t.TempDir()}, Tools: ToolDefs(), Mode: approvalmode.Auto}
	openSubtaskTestSession(t, c)
	root, err := c.Session.CreateTeamTask("root", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Session.CreateTeamTask("leaf", []string{root.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Session.ClaimTeamTask(root.ID, "coder"); err != nil {
		t.Fatal(err)
	}
	report, err := c.CheckTeamHealth(0)
	if err != nil {
		t.Fatal(err)
	}
	if report.BlockedDeadlock {
		t.Fatalf("leaf waits on an in_progress task, not a deadlock: %+v", report)
	}
}

func TestTeamTaskReleaseUnattendedTask(t *testing.T) {
	c := &Config{Exec: &tools.Executor{Root: t.TempDir()}, Tools: ToolDefs(), Mode: approvalmode.Auto}
	openSubtaskTestSession(t, c)
	task, err := c.Session.CreateTeamTask("left behind", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Session.ClaimTeamTask(task.ID, "ghost"); err != nil {
		t.Fatal(err)
	}
	report, err := c.CheckTeamHealth(0)
	if err != nil || len(report.UnattendedTasks) != 1 || report.UnattendedTasks[0] != task.ID {
		t.Fatalf("expected unattended %s, got %+v err=%v", task.ID, report.UnattendedTasks, err)
	}
	if err := c.teamRuns.reserveTask(task.ID, "inv-live"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.teamTask(`{"action":"release","id":"` + task.ID + `"}`); err == nil {
		t.Fatal("release must be refused while a delegation holds the task")
	}
	c.teamRuns.releaseTask(task.ID, "inv-live")
	if _, err := c.teamTask(`{"action":"release","id":"` + task.ID + `"}`); err != nil {
		t.Fatal(err)
	}
	got, _, _ := c.Session.GetTeamTask(task.ID)
	if got.Status != session.TeamTaskPending || got.Owner != "" {
		t.Fatalf("expected released pending task, got %+v", got)
	}
	if _, err := c.teamTask(`{"action":"release","id":"` + task.ID + `"}`); err == nil {
		t.Fatal("release of a pending task must fail")
	}
}
