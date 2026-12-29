package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCreateWorktreeCopiesParentChangesAndSummarizesNewFiles(t *testing.T) {
	repo := initTestGitRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "hello.txt"), []byte("hello parent edit\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "draft.txt"), []byte("untracked draft\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("ignored.log\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "ignored.log"), []byte("noise\n"), 0644); err != nil {
		t.Fatal(err)
	}

	wt, err := createWorktree(context.Background(), repo, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(wt.cleanup)

	for name, want := range map[string]string{"hello.txt": "hello parent edit\n", "draft.txt": "untracked draft\n"} {
		got, err := os.ReadFile(filepath.Join(wt.dir, name))
		if err != nil || string(got) != want {
			t.Fatalf("%s in worktree = %q, %v; want %q", name, got, err, want)
		}
	}
	if _, err := os.Stat(filepath.Join(wt.dir, "ignored.log")); !os.IsNotExist(err) {
		t.Fatalf("ignored files must not be copied, err=%v", err)
	}

	sum := wt.summary(context.Background())
	if !strings.Contains(sum, "Changed files: (none)") {
		t.Fatalf("parent changes must not count as child changes:\n%s", sum)
	}

	if err := os.WriteFile(filepath.Join(wt.dir, "new.go"), []byte("package x\n"), 0644); err != nil {
		t.Fatal(err)
	}
	sum = wt.summary(context.Background())
	if !strings.Contains(sum, "new.go") || !strings.Contains(sum, "+package x") {
		t.Fatalf("summary must show the new file and its content:\n%s", sum)
	}
	if strings.Contains(sum, "draft.txt") || strings.Contains(sum, "parent edit") {
		t.Fatalf("summary must exclude the parent snapshot:\n%s", sum)
	}
}

func TestCreateWorktreeCleanParentStartsAtHead(t *testing.T) {
	repo := initTestGitRepo(t)
	wt, err := createWorktree(context.Background(), repo, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(wt.cleanup)
	head, err := runGit(context.Background(), repo, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if wt.base != strings.TrimSpace(head) {
		t.Fatalf("clean parent: base=%s want HEAD %s", wt.base, head)
	}
}

func TestCopyUntrackedRefusesFileOverBudgetBeforeReading(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "big.bin")
	if err := os.WriteFile(src, make([]byte, 100), 0o644); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "out", "big.bin")
	if _, err := copyUntracked(src, dst, 10); !errors.Is(err, errUntrackedTooLarge) {
		t.Fatalf("err = %v, want errUntrackedTooLarge", err)
	}
	if _, err := os.Lstat(dst); !os.IsNotExist(err) {
		t.Fatalf("over-budget file was copied: %v", err)
	}
	n, err := copyUntracked(src, dst, 100)
	if err != nil || n != 100 {
		t.Fatalf("copy within budget: n=%d err=%v", n, err)
	}
}
