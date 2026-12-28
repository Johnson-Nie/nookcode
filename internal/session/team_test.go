package session

import "testing"

func TestTeamTaskLifecycleAndDependencies(t *testing.T) {
	setTestHome(t, t.TempDir())
	s, err := New("team-session")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	t1, err := s.CreateTeamTask("schema design", nil)
	if err != nil {
		t.Fatal(err)
	}
	t2, err := s.CreateTeamTask("wire API", []string{t1.ID})
	if err != nil {
		t.Fatal(err)
	}

	// Cannot claim dependent task before prerequisite completes.
	if _, err := s.ClaimTeamTask(t2.ID, "backend"); err == nil {
		t.Fatal("expected blocked claim to fail")
	}
	// Cannot accept pending task directly.
	if _, err := s.SettleTeamTask(t1.ID, "accept"); err == nil {
		t.Fatal("expected accept on pending task to fail")
	}
	// Claim t1 succeeds once, second claim fails.
	if _, err := s.ClaimTeamTask(t1.ID, "architect"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimTeamTask(t1.ID, "other"); err == nil {
		t.Fatal("expected duplicate claim to fail")
	}
	// Completing t1 unblocks t2.
	if _, err := s.CompleteTeamTask(t1.ID, "architect", "schema ready", "wt-1", "/tmp/gmh-worktree-1/wt"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimTeamTask(t2.ID, "backend"); err != nil {
		t.Fatalf("expected t2 claim to succeed after t1 complete: %v", err)
	}
	// Accept t1 succeeds; settling twice fails.
	settled, err := s.SettleTeamTask(t1.ID, "accept")
	if err != nil || settled.Status != TeamTaskAccepted || settled.WorktreeID != "wt-1" {
		t.Fatalf("unexpected settled task: %+v err=%v", settled, err)
	}
	if _, err := s.SettleTeamTask(t1.ID, "discard"); err == nil {
		t.Fatal("expected double settle to fail")
	}
	// Discard t2 while in_progress is allowed.
	if _, err := s.SettleTeamTask(t2.ID, "discard"); err != nil {
		t.Fatalf("expected discard to succeed: %v", err)
	}
}
