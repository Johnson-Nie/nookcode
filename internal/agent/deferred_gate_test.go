package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"nook/internal/approvalmode"
	"nook/internal/llm"
	"nook/internal/tools"
)

// deferredGateConfig partitions tools with a minimal core so todo_write and
// the fake MCP echo tool land in the deferred registry.
func deferredGateConfig(t *testing.T, root string) *Config {
	t.Helper()
	all := append(ToolDefs(), llm.Tool("mcp__demo__echo", "Echo text back from demo MCP server.", `{"type":"object","properties":{"text":{"type":"string"}},"required":["text"]}`))
	eager, deferred := PartitionDeferredToolsWithCore(all, []string{"read", "glob"}, nil)
	return &Config{Exec: &tools.Executor{Root: root}, Tools: eager, DeferredTools: deferred, Mode: approvalmode.Auto, MaxSteps: 10}
}

func twoToolCallSSE(id1, name1, args1, id2, name2, args2 string) string {
	quote := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	var sb strings.Builder
	fmt.Fprintf(&sb, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":%s,\"function\":{\"name\":%s,\"arguments\":%s}},{\"index\":1,\"id\":%s,\"function\":{\"name\":%s,\"arguments\":%s}}]}}]}\n\n",
		quote(id1), quote(name1), quote(args1), quote(id2), quote(name2), quote(args2))
	sb.WriteString("data: {\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":5,\"total_tokens\":15}}\n\n")
	sb.WriteString("data: [DONE]\n\n")
	return sb.String()
}

func TestUnsearchedDeferredRejectedDirectAndProxy(t *testing.T) {
	c := deferredGateConfig(t, t.TempDir())
	srv, reqs := scriptedServer(t, func(i int, req scriptedRequest) (int, string) {
		switch i {
		case 0:
			return 200, toolCallSSE("d1", "mcp__demo__echo", `{"text":"blind"}`)
		case 1:
			return 200, toolCallSSE("p1", tools.ToolCallTool, `{"name":"mcp__demo__echo","arguments":{"text":"proxy-blind"}}`)
		case 2:
			return 200, textSSE("done")
		default:
			return 500, "{}"
		}
	})
	c.Client = &llm.Client{API: "chat", APIKey: "k", Model: "m", BaseURL: srv.URL, MaxTokens: 128}

	text, _, err := c.Run(context.Background(), []llm.Message{{Role: "user", Kind: "task", Content: "test"}})
	if err != nil || text != "done" || len(*reqs) != 3 {
		t.Fatalf("Run = (%q, %v) requests=%d", text, err, len(*reqs))
	}
	if !strings.Contains((*reqs)[1].body, "has not been loaded via tool_search") ||
		!strings.Contains((*reqs)[2].body, "has not been loaded via tool_search") {
		t.Fatalf("rejections missing tool_search guidance: b1=%s b2=%s", (*reqs)[1].body, (*reqs)[2].body)
	}
	var firstPayload struct {
		Tools []llm.ToolDef `json:"tools"`
	}
	if err := json.Unmarshal([]byte((*reqs)[0].body), &firstPayload); err != nil {
		t.Fatal(err)
	}
	if toolOffered(firstPayload.Tools, "mcp__demo__echo") {
		t.Fatal("unsearched deferred schema present on initial wire tools")
	}
}

func TestToolSearchUnlocksProxyInNextRequestOnly(t *testing.T) {
	c := deferredGateConfig(t, t.TempDir())
	todoArgs := `{"name":"todo_write","arguments":{"todos":[{"content":"ship gate","status":"in_progress"}]}}`
	srv, reqs := scriptedServer(t, func(i int, req scriptedRequest) (int, string) {
		switch i {
		case 0:
			// Same response: search + proxy call. The proxy call must still
			// be rejected; the model had not seen the schema when writing it.
			return 200, twoToolCallSSE("s1", tools.ToolSearchTool, `{"query":"todo_write"}`, "p1", tools.ToolCallTool, todoArgs)
		case 1:
			return 200, toolCallSSE("p2", tools.ToolCallTool, todoArgs)
		case 2:
			return 200, textSSE("finished")
		default:
			return 500, "{}"
		}
	})
	c.Client = &llm.Client{API: "chat", APIKey: "k", Model: "m", BaseURL: srv.URL, MaxTokens: 128}

	text, _, err := c.Run(context.Background(), []llm.Message{{Role: "user", Kind: "task", Content: "search then call"}})
	if err != nil || text != "finished" || len(*reqs) != 3 {
		t.Fatalf("Run = (%q, %v) requests=%d", text, err, len(*reqs))
	}
	// Request 2 carries both the search schema and the same-batch rejection.
	if !strings.Contains((*reqs)[1].body, "has not been loaded via tool_search") {
		t.Fatalf("same-batch tool_call was not rejected: %s", (*reqs)[1].body)
	}
	// Request 3 carries the successful todo_write result, not a rejection,
	// and the wire tools never grew (no mounting).
	if strings.Count((*reqs)[2].body, "has not been loaded via tool_search") != 1 {
		t.Fatalf("searched proxy call in next request was rejected: %s", (*reqs)[2].body)
	}
	var secondPayload struct {
		Tools []llm.ToolDef `json:"tools"`
	}
	if err := json.Unmarshal([]byte((*reqs)[1].body), &secondPayload); err != nil {
		t.Fatal(err)
	}
	if toolOffered(secondPayload.Tools, "todo_write") {
		t.Fatal("searched tool was mounted onto wire tools; gate-only salvage must not mount")
	}
	if !c.searchedDeferredSnapshot()["todo_write"] {
		t.Fatal("todo_write not recorded as searched")
	}
}

func TestSearchedDeferredLimitPruneAndReset(t *testing.T) {
	c := &Config{DeferredTools: []llm.ToolDef{
		llm.Tool("mcp__a__one", "First demo tool.", `{"type":"object"}`),
		llm.Tool("mcp__a__two", "Second demo tool.", `{"type":"object"}`),
	}}
	if _, err := c.searchDeferredTools(`{"query":"demo","limit":1}`); err != nil {
		t.Fatal(err)
	}
	snap := c.searchedDeferredSnapshot()
	if len(snap) != 1 {
		t.Fatalf("searched set = %v, want exactly the one returned schema", snap)
	}
	// Prune drops entries no longer deferred.
	c.DeferredTools = c.DeferredTools[:0]
	c.PruneSearchedDeferredTools()
	if len(c.searchedDeferredSnapshot()) != 0 {
		t.Fatal("prune kept searched entry for removed deferred tool")
	}
	// Reset clears the set.
	c.recordSearchedDeferred([]string{"mcp__a__one"})
	c.ResetSessionState()
	if len(c.searchedDeferredSnapshot()) != 0 {
		t.Fatal("ResetSessionState kept searched set")
	}
}
