package agent

import (
	"context"
	"encoding/json"
	"os"
	"runtime"
	"strings"
	"testing"

	"nook/internal/approvalmode"
	"nook/internal/hooks"
	"nook/internal/llm"
	"nook/internal/session"
	"nook/internal/tools"
)

// A delegated child must enforce the parent's PreToolUse hooks, use its bash
// environment allowlist, and audit its bash runs.
func TestWritableSubtaskInheritsShellHooksBashEnvAndAudit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("hook command uses sh")
	}
	repo := initTestGitRepo(t)
	runner, err := hooks.NewRunner(repo, hooks.Config{
		hooks.EventPreToolUse: {{Matcher: "^bash$", Command: `if grep -q forbidden; then echo "policy says no" >&2; exit 1; fi`}},
		hooks.EventStop:       {{Command: "exit 1"}}, // must stay with the parent session
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("NOOK_CHILD_MARK", "present")
	c := &Config{Exec: &tools.Executor{Root: repo, Hooks: runner, BashEnv: []string{"PATH", "NOOK_CHILD_MARK"}}, Tools: ToolDefs(), Mode: approvalmode.Auto}
	openSubtaskTestSession(t, c)

	var blocked, envOut, receipt string
	srv, _ := scriptedServer(t, func(i int, req scriptedRequest) (int, string) {
		switch i {
		case 0:
			return 200, toolCallSSE("del-1", tools.DelegateTool, `{"task":"run commands","context":"","writable":true}`)
		case 1:
			return 200, toolCallSSE("child-bash-1", "bash", `{"command":"echo forbidden > touched.txt"}`)
		case 2:
			blocked = req.body
			return 200, toolCallSSE("child-bash-2", "bash", `{"command":"echo mark-$NOOK_CHILD_MARK"}`)
		case 3:
			envOut = req.body
			return 200, textSSE("child done")
		case 4:
			receipt = req.body
			return 200, textSSE("parent done")
		default:
			// The Stop hook is parent-only; it may ask the parent for another step.
			return 200, textSSE("parent done")
		}
	})
	defer srv.Close()
	c.Client = &llm.Client{API: "chat", APIKey: "k", Provider: "p", Model: "m", BaseURL: srv.URL, MaxTokens: 128}

	if _, _, err := c.Run(context.Background(), []llm.Message{{Role: "user", Content: "delegate"}}); err != nil && !strings.Contains(err.Error(), "Stop") {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(blocked, "policy says no") {
		t.Fatalf("child bash ran without the PreToolUse hook: %s", blocked)
	}
	if !strings.Contains(envOut, "mark-present") {
		t.Fatalf("child bash did not use the parent bashEnv allowlist: %s", envOut)
	}
	if !strings.Contains(receipt, "child done") {
		t.Fatalf("Stop hook should not block the child; receipt=%s", receipt)
	}

	var transcript string
	for _, m := range decodeSubtaskRequest(t, receipt).Messages {
		var res session.SubtaskResult
		if m.Role == "tool" && json.Unmarshal([]byte(m.Content), &res) == nil && res.Transcript != "" {
			transcript = res.Transcript
		}
	}
	if transcript == "" {
		t.Fatal("receipt has no transcript path")
	}
	audit, err := os.ReadFile(strings.TrimSuffix(transcript, ".jsonl") + "-audit.jsonl")
	if err != nil {
		t.Fatalf("read child audit: %v", err)
	}
	if !strings.Contains(string(audit), `"kind":"bash"`) || !strings.Contains(string(audit), "mark-") {
		t.Fatalf("child bash run was not audited:\n%s", audit)
	}
}
