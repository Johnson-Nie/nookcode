package session

import (
	"path/filepath"
	"testing"

	"nook/internal/llm"
)

func TestLoadSubtaskHistory(t *testing.T) {
	setTestHome(t, t.TempDir())
	parent, err := New("parent")
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()

	child, err := parent.NewSubtask()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Append(llm.Message{Role: "user", Kind: "task", Content: "first task"}); err != nil {
		t.Fatal(err)
	}
	if err := child.AppendThinking("internal thought"); err != nil {
		t.Fatal(err)
	}
	if err := child.Append(llm.Message{Role: "assistant", Content: "first finding"}); err != nil {
		t.Fatal(err)
	}
	report := SubtaskResult{InvocationID: "inv-1", Transcript: child.Path, Status: "completed", Result: "first finding"}
	if err := child.FinalizeSubtask(report); err != nil {
		t.Fatal(err)
	}
	if err := child.Close(); err != nil {
		t.Fatal(err)
	}

	// Load by bare subtask ID.
	byID, err := parent.LoadSubtaskHistory(child.ID)
	if err != nil {
		t.Fatalf("LoadSubtaskHistory by ID failed: %v", err)
	}
	if len(byID) != 2 || byID[0].Content != "first task" || byID[1].Content != "first finding" {
		t.Fatalf("unexpected history by ID: %+v", byID)
	}

	// Load by exact transcript path.
	byPath, err := parent.LoadSubtaskHistory(child.Path)
	if err != nil {
		t.Fatalf("LoadSubtaskHistory by path failed: %v", err)
	}
	if len(byPath) != 2 || byPath[0].Content != "first task" || byPath[1].Content != "first finding" {
		t.Fatalf("unexpected history by path: %+v", byPath)
	}

	// Reject path outside this session's subtasks dir, missing ID, and invalid prefix.
	for _, bad := range []string{
		"",
		"not-a-subtask",
		filepath.Join(Dir(), "other.jsonl"),
		"../" + child.ID + ".jsonl",
		"subtask-missing123456",
	} {
		if _, err := parent.LoadSubtaskHistory(bad); err == nil {
			t.Errorf("expected error for invalid resume ref %q", bad)
		}
	}
}
