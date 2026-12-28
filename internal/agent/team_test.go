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
