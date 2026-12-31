package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nook/internal/llm"
	"nook/internal/session"
)

func compactRollbackRunner(t *testing.T) (*Runner, *[]string) {
	t.Helper()
	srv := mockServer(t)
	t.Cleanup(srv.Close)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("OPENAI_API_KEY", "test-key")
	t.Setenv("OPENAI_BASE_URL", srv.URL)
	root := t.TempDir()
	writeMockProvider(t, root)
	a, err := Setup(Params{WorkspaceTrust: "trust", Root: root, Mode: "auto", MaxSteps: 5})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Store.Close() })
	var printed []string
	return &Runner{App: a, Print: func(format string, args ...any) {
		printed = append(printed, format)
	}}, &printed
}

func taskTexts(history []llm.Message) []string {
	var out []string
	for _, m := range history {
		if session.IsTurnStart(m) {
			out = append(out, m.Content)
		}
	}
	return out
}

func TestRollbackAcrossCompactionRestoresEarlierTurns(t *testing.T) {
	r, _ := compactRollbackRunner(t)
	ctx := context.Background()
	r.Handle(ctx, "round 1")
	r.Handle(ctx, "round 2")
	r.Handle(ctx, "/compact")
	if got := taskTexts(r.App.History); len(got) != 1 || got[0] != "round 2" {
		t.Fatalf("compaction kept tasks %q", got)
	}
	if _, _, err := r.Rollback(1); err != nil {
		t.Fatal(err)
	}
	if got := taskTexts(r.App.History); len(got) != 1 || got[0] != "round 1" {
		t.Fatalf("rollback kept tasks %q, want round 1 restored", got)
	}
	for _, m := range r.App.History {
		if m.Compaction != nil || strings.Contains(m.Content, "round 2") {
			t.Fatalf("rolled-back turn or its summary survived: %+v", m)
		}
	}
	if last := r.App.History[len(r.App.History)-1]; last.Role != "assistant" || !strings.Contains(last.Content, "hi there") {
		t.Fatalf("round 1 reply missing: %+v", last)
	}
	resumed, err := r.App.Store.Load()
	if err != nil || len(taskTexts(resumed)) != 1 {
		t.Fatalf("session file not rewritten: %v %q", err, taskTexts(resumed))
	}
	audit, _ := os.ReadFile(r.App.Store.AuditPath())
	if !strings.Contains(string(audit), "restored="+session.CompactArchivePrefix) {
		t.Fatalf("audit lacks restore: %s", audit)
	}
	// Turns added after the compaction roll back without touching the archive.
	r.Handle(ctx, "round 3")
	r.Handle(ctx, "/compact")
	r.Handle(ctx, "round 4")
	if _, _, err := r.Rollback(1); err != nil {
		t.Fatal(err)
	}
	if got := taskTexts(r.App.History); len(got) != 1 || got[0] != "round 3" {
		t.Fatalf("post-compaction rollback kept %q", got)
	}
}

func TestRollbackFallsBackWhenArchiveIsUnsafe(t *testing.T) {
	r, printed := compactRollbackRunner(t)
	ctx := context.Background()
	r.Handle(ctx, "round 1")
	r.Handle(ctx, "round 2")
	r.Handle(ctx, "/compact")
	var suffix string
	for _, m := range r.App.History {
		if m.Compaction != nil {
			suffix = m.Compaction.Archive
		}
	}
	path := filepath.Join(session.Dir(), r.App.Store.ID+"-"+suffix+".jsonl")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(r.App.Store.Path, path); err != nil {
		t.Skip("symlinks unavailable")
	}
	if _, _, err := r.Rollback(1); err != nil {
		t.Fatal(err)
	}
	if got := taskTexts(r.App.History); len(got) != 0 {
		t.Fatalf("unsafe archive was used: %q", got)
	}
	if !strings.Contains(strings.Join(*printed, "\n"), "could not restore") {
		t.Fatal("fallback not reported")
	}
}

func TestCompactRefusesScaffoldOnlyHistory(t *testing.T) {
	r, printed := compactRollbackRunner(t)
	ctx := context.Background()
	r.Handle(ctx, "round 1")
	r.App.History = []llm.Message{{Role: "user", Kind: "checkpoint", Content: `{"version":1}`}}
	r.Handle(ctx, "/compact")
	if len(r.App.History) != 1 || !strings.Contains(strings.Join(*printed, "\n"), "Nothing to compact yet.") {
		t.Fatalf("lone checkpoint was compacted: %+v %q", r.App.History, *printed)
	}
}

func TestLoadCompactArchiveRejectsBadNames(t *testing.T) {
	r, _ := compactRollbackRunner(t)
	for _, bad := range []string{"", "pre-compact-", "../x", "pre-compact-1/../../y", "pre-rollback-1", "pre-compact-1.jsonl"} {
		if _, err := r.App.Store.LoadCompactArchive(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
