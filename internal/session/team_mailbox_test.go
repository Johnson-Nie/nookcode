package session

import "testing"

func TestTeamMembersAndMailbox(t *testing.T) {
	setTestHome(t, t.TempDir())
	s, err := New("team-mb-session")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	// Validate member names prevent traversal and bad characters.
	for _, bad := range []string{"", "../evil", "BadCase", "-lead", "a/b"} {
		if err := ValidateTeamMemberName(bad); err == nil {
			t.Errorf("expected invalid member name error for %q", bad)
		}
	}

	if err := s.UpsertTeamMember(TeamMember{
		Name:         "backend",
		Profile:      "coder",
		InvocationID: "inv-1",
		State:        TeamMemberRunning,
	}); err != nil {
		t.Fatal(err)
	}
	m, ok, err := s.GetTeamMember("backend")
	if err != nil || !ok || m.InvocationID != "inv-1" {
		t.Fatalf("unexpected member lookup: m=%+v ok=%v err=%v", m, ok, err)
	}

	if _, err := s.SendTeamMessage("backend", "frontend", "API response field renamed to total_cents"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SendTeamMessage("", "lead", "ready for review"); err != nil {
		t.Fatal(err)
	}

	feMsgs, err := s.ReadTeamMailbox("frontend")
	if err != nil || len(feMsgs) != 1 || feMsgs[0].From != "backend" {
		t.Fatalf("unexpected frontend mailbox: %+v err=%v", feMsgs, err)
	}
	leadMsgs, err := s.ReadTeamMailbox("")
	if err != nil || len(leadMsgs) != 1 || leadMsgs[0].Body != "ready for review" {
		t.Fatalf("unexpected lead mailbox: %+v err=%v", leadMsgs, err)
	}
}
