package app

import (
	"testing"

	"nook/internal/agent"
	"nook/internal/tools"
)

func TestSetTeamModeTogglesToolsCleanly(t *testing.T) {
	a := &App{
		allTools: agent.ToolDefs(),
		Cfg:      &agent.Config{Tools: agent.ToolDefs()},
	}
	baseCount := len(a.Cfg.Tools)
	for _, d := range a.Cfg.Tools {
		if isTeamToolName(d.Function.Name) {
			t.Fatalf("team tool %q must not be loaded by default", d.Function.Name)
		}
	}

	a.SetTeamMode(true)
	a.SetTeamMode(true) // idempotent
	wantCount := baseCount + len(tools.TeamToolDefs())
	if !a.TeamMode() || len(a.Cfg.Tools) != wantCount {
		t.Fatalf("after enable: teamMode=%v tools=%d want=%d", a.TeamMode(), len(a.Cfg.Tools), wantCount)
	}

	a.SetTeamMode(false)
	if a.TeamMode() || len(a.Cfg.Tools) != baseCount {
		t.Fatalf("after disable: teamMode=%v tools=%d want=%d", a.TeamMode(), len(a.Cfg.Tools), baseCount)
	}
}

func TestParseTeamSlashCommand(t *testing.T) {
	cases := []struct {
		in      string
		wantRPC string
		wantSub string
		wantErr bool
	}{
		{"/team", "team_status", "status", false},
		{"/team status", "team_status", "status", false},
		{"/team on", "set_team_mode", "on", false},
		{"/team off", "set_team_mode", "off", false},
		{"/team bogus", "team_status", "", true},
	}
	for _, tc := range cases {
		cmd, ok := ParseSlashCommand(tc.in)
		if !ok {
			t.Fatalf("ParseSlashCommand(%q) did not match", tc.in)
		}
		if cmd.RPCType != tc.wantRPC || cmd.Subcommand != tc.wantSub || (cmd.UsageErr != "") != tc.wantErr {
			t.Errorf("ParseSlashCommand(%q) = %+v, want rpc=%q sub=%q err=%v", tc.in, cmd, tc.wantRPC, tc.wantSub, tc.wantErr)
		}
	}
}
