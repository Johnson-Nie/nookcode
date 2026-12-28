package agent

import (
	"context"
	"strings"
	"testing"

	"nook/internal/approvalmode"
	"nook/internal/llm"
	"nook/internal/tools"
)

func TestResolveDelegateProfile(t *testing.T) {
	cases := []struct {
		profile  string
		writable bool
		want     string
		wantErr  bool
	}{
		{"", false, delegateProfileExplore, false},
		{"", true, delegateProfileCoder, false},
		{"explore", false, delegateProfileExplore, false},
		{"reviewer", false, delegateProfileReviewer, false},
		{"coder", true, delegateProfileCoder, false},
		{"explore", true, "", true},
		{"reviewer", true, "", true},
		{"coder", false, "", true},
		{"unknown", false, "", true},
	}
	for _, tc := range cases {
		got, err := resolveDelegateProfile(tc.profile, tc.writable)
		if (err != nil) != tc.wantErr || got != tc.want {
			t.Errorf("resolveDelegateProfile(%q, %v) = (%q, %v), want (%q, err=%v)", tc.profile, tc.writable, got, err, tc.want, tc.wantErr)
		}
	}
}

func TestDelegateProfileReviewerUsesLSPAndReviewPrompt(t *testing.T) {
	dir := t.TempDir()
	c := &Config{Exec: &tools.Executor{Root: dir}, Tools: ToolDefs(), Mode: approvalmode.Auto}
	openSubtaskTestSession(t, c)

	var childBody string
	srv, _ := scriptedServer(t, func(i int, req scriptedRequest) (int, string) {
		switch i {
		case 0:
			return 200, toolCallSSE("del-1", tools.DelegateTool, `{"task":"review foo.go","context":"","profile":"reviewer"}`)
		case 1:
			childBody = req.body
			return 200, textSSE("No issues found.")
		case 2:
			return 200, textSSE("Review done.")
		default:
			t.Fatalf("unexpected request %d", i)
			return 500, ""
		}
	})
	defer srv.Close()
	c.Client = &llm.Client{API: "chat", APIKey: "k", Provider: "p", Model: "m", BaseURL: srv.URL, MaxTokens: 128}

	ans, _, err := c.Run(context.Background(), []llm.Message{{Role: "user", Content: "review foo.go"}})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if ans != "Review done." {
		t.Fatalf("unexpected answer: %q", ans)
	}
	if !strings.Contains(childBody, "read-only code review") {
		t.Fatalf("expected reviewer prompt in child request: %s", childBody)
	}
	if !strings.Contains(childBody, `"name":"lsp"`) {
		t.Fatalf("expected lsp tool in reviewer child request: %s", childBody)
	}
	if strings.Contains(childBody, `"name":"write"`) || strings.Contains(childBody, `"name":"edit"`) || strings.Contains(childBody, `"name":"bash"`) {
		t.Fatalf("reviewer must stay read-only: %s", childBody)
	}
}
