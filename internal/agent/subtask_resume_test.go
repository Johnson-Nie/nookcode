package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"nook/internal/approvalmode"
	"nook/internal/llm"
	"nook/internal/session"
	"nook/internal/tools"
)

func TestDelegateResumeCarriesPriorHistory(t *testing.T) {
	dir := t.TempDir()
	c := &Config{Exec: &tools.Executor{Root: dir}, Tools: ToolDefs(), Mode: approvalmode.Auto}
	openSubtaskTestSession(t, c)

	var firstTranscript string
	var secondChildBody string
	srv, _ := scriptedServer(t, func(i int, req scriptedRequest) (int, string) {
		switch i {
		case 0:
			return 200, toolCallSSE("del-1", tools.DelegateTool, `{"task":"initial lookup","context":"ctx-1"}`)
		case 1:
			return 200, textSSE("Found symbol Foo in foo.go.")
		case 2:
			var parsed struct {
				Messages []llm.Message `json:"messages"`
			}
			_ = json.Unmarshal([]byte(req.body), &parsed)
			for _, m := range parsed.Messages {
				if m.Role == "tool" && m.ToolCallID == "del-1" {
					var res session.SubtaskResult
					if err := json.Unmarshal([]byte(m.Content), &res); err == nil {
						firstTranscript = res.Transcript
					}
				}
			}
			if firstTranscript == "" {
				t.Fatalf("missing first transcript in parent request: %s", req.body)
			}
			args, _ := json.Marshal(map[string]any{
				"task":    "follow up on Foo",
				"context": "",
				"resume":  firstTranscript,
			})
			return 200, toolCallSSE("del-2", tools.DelegateTool, string(args))
		case 3:
			secondChildBody = req.body
			return 200, textSSE("Foo is only called from main.go.")
		case 4:
			return 200, textSSE("All done.")
		default:
			t.Fatalf("unexpected request %d", i)
			return 500, ""
		}
	})
	defer srv.Close()
	c.Client = &llm.Client{API: "chat", APIKey: "k", Provider: "p", Model: "m", BaseURL: srv.URL, MaxTokens: 128}

	ans, _, err := c.Run(context.Background(), []llm.Message{{Role: "user", Content: "investigate Foo"}})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if ans != "All done." {
		t.Fatalf("unexpected answer: %q", ans)
	}
	for _, want := range []string{"initial lookup", "Found symbol Foo in foo.go.", "follow up on Foo"} {
		if !strings.Contains(secondChildBody, want) {
			t.Fatalf("resumed child request missing %q:\n%s", want, secondChildBody)
		}
	}
}

func TestDelegateResumeRejectsInvalidRef(t *testing.T) {
	dir := t.TempDir()
	c := &Config{Exec: &tools.Executor{Root: dir}, Tools: ToolDefs(), Mode: approvalmode.Auto}
	openSubtaskTestSession(t, c)
	c.Client = &llm.Client{API: "chat", APIKey: "k", Provider: "p", Model: "m", BaseURL: "http://127.0.0.1:0", MaxTokens: 64}

	_, _, _, _, err := c.delegate(context.Background(), llm.ToolInvocation{ID: "inv-bad", ToolCallID: "bad", ToolName: tools.DelegateTool}, `{"task":"follow up","context":"","resume":"../escape.jsonl"}`, approvalIntent{}, nil)
	if err == nil {
		t.Fatal("expected error for invalid resume reference")
	}
}
