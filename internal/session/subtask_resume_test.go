package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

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

func TestLoadSubtaskHistoryRepairsToolBatchesAndHonorsCompact(t *testing.T) {
	setTestHome(t, t.TempDir())
	parent, err := New("parent-repair")
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()

	child, err := parent.NewSubtask()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Append(llm.Message{Role: "user", Kind: "task", Content: "old task"}); err != nil {
		t.Fatal(err)
	}
	if err := child.MarkCompact("compact summary"); err != nil {
		t.Fatal(err)
	}
	if err := child.Append(llm.Message{
		Role: "assistant",
		ToolCalls: []llm.ToolCall{{
			ID:   "call-orphan",
			Type: "function",
			Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{Name: "read", Arguments: `{"path":"a.go"}`},
		}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := child.Close(); err != nil {
		t.Fatal(err)
	}

	got, err := parent.LoadSubtaskHistory(child.ID)
	if err != nil {
		t.Fatalf("LoadSubtaskHistory failed: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("expected summary + assistant + repaired tool message, got %+v", got)
	}
	if !strings.Contains(got[0].Content, "compact summary") || got[2].Role != "tool" || got[2].ToolCallID != "call-orphan" {
		t.Fatalf("unexpected repaired history: %+v", got)
	}
}

func TestAppendThinkingTruncatesOnUTF8Boundary(t *testing.T) {
	setTestHome(t, t.TempDir())
	parent, err := New("parent-utf8")
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	child, err := parent.NewSubtask()
	if err != nil {
		t.Fatal(err)
	}
	// Repeat a 3-byte rune so maxThinkingRecordBytes falls mid-rune.
	text := "a" + strings.Repeat("中", maxThinkingRecordBytes/3+10)
	if err := child.AppendThinking(text); err != nil {
		t.Fatal(err)
	}
	if err := child.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(child.Path)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	_, _, _, err = scanRecords(strings.NewReader(string(raw)), func(_ []byte, m llm.Message) {
		if m.Role == thinkingRole {
			found = true
			if !utf8.ValidString(m.Content) {
				t.Fatalf("truncated thinking is not valid UTF-8")
			}
			if len(m.Content) > maxThinkingRecordBytes {
				t.Fatalf("truncated thinking exceeded cap: %d", len(m.Content))
			}
		}
	})
	if err != nil || !found {
		t.Fatalf("found=%v err=%v", found, err)
	}
}

func TestLoadSubtaskHistoryRejectsMismatchedOutputID(t *testing.T) {
	setTestHome(t, t.TempDir())
	parent, err := New("parent-owner")
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	other, err := New("other-owner")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()

	foreignChild, err := other.NewSubtask()
	if err != nil {
		t.Fatal(err)
	}
	if err := foreignChild.Append(llm.Message{Role: "user", Kind: "task", Content: "foreign"}); err != nil {
		t.Fatal(err)
	}
	if err := foreignChild.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(foreignChild.Path)
	if err != nil {
		t.Fatal(err)
	}
	// Plant the foreign transcript under parent's subtasks directory.
	parentSubDir := filepath.Join(parent.familyDirLocked(), subtaskDir)
	if err := os.MkdirAll(parentSubDir, 0700); err != nil {
		t.Fatal(err)
	}
	planted := filepath.Join(parentSubDir, foreignChild.ID+".jsonl")
	if err := os.WriteFile(planted, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := parent.LoadSubtaskHistory(foreignChild.ID); err == nil {
		t.Fatal("expected mismatched OutputID header to be rejected")
	}
}
