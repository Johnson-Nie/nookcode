package agent

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"nook/internal/approvalmode"
	"nook/internal/llm"
	"nook/internal/session"
	"nook/internal/tools"
)

func TestTeamTaskAcceptCleansUpDelegateWorktree(t *testing.T) {
	repo := initTestGitRepo(t)
	c := &Config{
		Exec:  &tools.Executor{Root: repo},
		Tools: append(ToolDefs(), tools.TeamToolDefs()...),
		Mode:  approvalmode.Auto,
	}
	openSubtaskTestSession(t, c)

	created, err := c.Session.CreateTeamTask("update hello", nil)
	if err != nil {
		t.Fatal(err)
	}

	srv, _ := scriptedServer(t, func(i int, req scriptedRequest) (int, string) {
		switch i {
		case 0:
			args, _ := json.Marshal(map[string]any{
				"task":     "append line to hello.txt",
				"context":  "",
				"writable": true,
				"task_id":  created.ID,
			})
			return 200, toolCallSSE("del-1", tools.DelegateTool, string(args))
		case 1:
			return 200, toolCallSSE("child-edit", "edit", `{"path":"hello.txt","oldText":"hello world","newText":"hello team"}`)
		case 2:
			return 200, textSSE("Updated hello.txt inside worktree.")
		case 3:
			return 200, textSSE("Ready for lead review.")
		default:
			t.Fatalf("unexpected request %d", i)
			return 500, ""
		}
	})
	defer srv.Close()
	c.Client = &llm.Client{API: "chat", APIKey: "k", Provider: "p", Model: "m", BaseURL: srv.URL, MaxTokens: 128}

	if _, _, err := c.Run(context.Background(), []llm.Message{{Role: "user", Content: "run team task"}}); err != nil {
		t.Fatalf("Run failed: %v", err)
	}

	tasks, err := c.Session.ListTeamTasks()
	if err != nil || len(tasks) != 1 {
		t.Fatalf("tasks=%+v err=%v", tasks, err)
	}
	task := tasks[0]
	if task.Status != session.TeamTaskCompleted || task.WorktreeID == "" || task.WorktreeDir == "" {
		t.Fatalf("expected completed task with attached worktree, got %+v", task)
	}
	// Worktree must still exist BEFORE lead accepts.
	if _, err := os.Stat(task.WorktreeDir); err != nil {
		t.Fatalf("worktree should still exist before accept, err=%v", err)
	}

	// Lead accepts task -> worktree is automatically deleted.
	res, err := c.teamTask(`{"action":"accept","id":"` + task.ID + `"}`)
	if err != nil {
		t.Fatalf("teamTask accept failed: %v", err)
	}
	var out struct {
		Task            session.TeamTask `json:"task"`
		WorktreeCleaned bool             `json:"worktree_cleaned"`
	}
	if err := json.Unmarshal([]byte(res.Text), &out); err != nil {
		t.Fatalf("unmarshal accept output: %v", err)
	}
	if !out.WorktreeCleaned || out.Task.Status != session.TeamTaskAccepted {
		t.Fatalf("unexpected accept result: %+v", out)
	}
	if _, err := os.Stat(task.WorktreeDir); !os.IsNotExist(err) {
		t.Fatalf("worktree should be deleted after accept, err=%v", err)
	}
}

func TestTeamDelegateMemberAndMailbox(t *testing.T) {
	dir := t.TempDir()
	c := &Config{
		Exec:  &tools.Executor{Root: dir},
		Tools: append(ToolDefs(), tools.TeamToolDefs()...),
		Mode:  approvalmode.Auto,
	}
	openSubtaskTestSession(t, c)

	srv, _ := scriptedServer(t, func(i int, req scriptedRequest) (int, string) {
		switch i {
		case 0:
			return 200, toolCallSSE("del-1", tools.DelegateTool, `{"task":"check api","context":"","member":"backend"}`)
		case 1:
			return 200, textSSE("API check complete.")
		case 2:
			return 200, textSSE("Done.")
		default:
			t.Fatalf("unexpected request %d", i)
			return 500, ""
		}
	})
	defer srv.Close()
	c.Client = &llm.Client{API: "chat", APIKey: "k", Provider: "p", Model: "m", BaseURL: srv.URL, MaxTokens: 128}

	if _, _, err := c.Run(context.Background(), []llm.Message{{Role: "user", Content: "check api"}}); err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	m, ok, err := c.Session.GetTeamMember("backend")
	if err != nil || !ok || m.State != session.TeamMemberDone {
		t.Fatalf("expected backend member done, got m=%+v ok=%v err=%v", m, ok, err)
	}
	if _, err := c.teamSend(`{"to":"backend","body":"confirm status code","from":"lead"}`); err != nil {
		t.Fatalf("teamSend failed: %v", err)
	}
	mbRes, err := c.teamMailbox(`{"name":"backend"}`)
	if err != nil {
		t.Fatalf("teamMailbox failed: %v", err)
	}
	var mb struct {
		Name     string                `json:"name"`
		Messages []session.TeamMessage `json:"messages"`
	}
	if err := json.Unmarshal([]byte(mbRes.Text), &mb); err != nil {
		t.Fatalf("unmarshal mailbox: %v", err)
	}
	if mb.Name != "backend" || len(mb.Messages) != 1 || mb.Messages[0].Body != "confirm status code" {
		t.Fatalf("unexpected mailbox: %+v", mb)
	}
}
