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
	if report.BlockedDeadlock {
		t.Fatal("should not report deadlock while a live subtask is still running")
	}

	// Once live subtask ends, remaining task blocked on discarded dependency triggers deadlock flag.
	c.activeSubtasks.remove("inv-stalled")
	report, err = c.CheckTeamHealth(2 * time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if !report.BlockedDeadlock {
		t.Fatalf("expected BlockedDeadlock=true, got %+v", report)
	}
}
