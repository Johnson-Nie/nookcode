package rpc

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"nook/internal/llm"
	"nook/internal/session"
)

func TestUsageReportsContextTokensAcrossLifecycle(t *testing.T) {
	a, runner, _ := setupTestApp(t, "auto", []fakeStep{{kind: "text", text: "unused"}})
	a.ContextLimit = 200000
	a.Cfg.ContextLimit = 200000
	const reportedPrompt = 50000
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		usage := map[string]any{
			"prompt_tokens":     reportedPrompt,
			"completion_tokens": 20,
			"total_tokens":      reportedPrompt + 20,
		}
		fmt.Fprint(w, sseChunk(map[string]any{"content": "ok"}, "stop", usage))
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	a.Cfg.Client.BaseURL = srv.URL

	// Pre-populate a saved session with ~12KB of ASCII so local estimate is distinct from baseline.
	saved, err := session.Open("ctx-test-saved", session.OpenOptions{Workspace: a.Root})
	if err != nil {
		t.Fatal(err)
	}
	payload := strings.Repeat("a", 12000)
	if err := saved.Append(llm.Message{Role: "user", Content: payload}); err != nil {
		t.Fatal(err)
	}
	if err := saved.Append(llm.Message{Role: "assistant", Content: "noted"}); err != nil {
		t.Fatal(err)
	}
	if err := saved.Close(); err != nil {
		t.Fatal(err)
	}

	d := startDriver(t, a, runner)
	defer d.quit(t)
	d.waitFor("ready", 5*time.Second)

	// 1. Fresh session before any LLM call uses local byte/image estimate.
	initial := d.query(t, "u-init", "usage", nil)
	initCtx, _ := initial["context_tokens"].(float64)
	initEst, hasEst := initial["context_tokens_estimated"].(bool)
	wantInit, wantInitEst := a.Cfg.ContextTokens(a.History)
	if !hasEst || !initEst || !wantInitEst {
		t.Fatalf("initial usage should be estimated: %v", initial)
	}
	if int(initCtx) != wantInit || wantInit <= 0 {
		t.Fatalf("initial context_tokens = %v, want %d (>0)", initCtx, wantInit)
	}

	// 2. Resuming a large saved session updates context_tokens before any turn runs.
	d.send(map[string]any{"id": "res", "type": "resume_session", "session": saved.ID})
	resResp := d.next(5 * time.Second)
	if resResp["type"] != "response" {
		t.Fatalf("resume_session unexpected frame: %v", resResp)
	}
	resumed := d.query(t, "u-res", "usage", nil)
	resCtx, _ := resumed["context_tokens"].(float64)
	resEst, _ := resumed["context_tokens_estimated"].(bool)
	wantRes, wantResEst := a.Cfg.ContextTokens(a.History)
	if !resEst || !wantResEst {
		t.Fatalf("resumed usage before LLM turn should be estimated: %v", resumed)
	}
	if int(resCtx) != wantRes || resCtx <= initCtx+3000 {
		t.Fatalf("resumed context_tokens = %v, want %d (> %v+3000)", resCtx, wantRes, initCtx)
	}

	// 3. After a turn with provider-reported prompt_tokens > estimate, source flips to measured.
	d.send(map[string]any{"id": "p1", "type": "prompt", "message": "hello"})
	d.waitForResponse("p1", 5*time.Second)
	d.waitFor("agent_settled", 10*time.Second)
	afterTurn := d.query(t, "u-turn", "usage", nil)
	turnCtx, _ := afterTurn["context_tokens"].(float64)
	turnEst, hasTurnEst := afterTurn["context_tokens_estimated"].(bool)
	if !hasTurnEst || turnEst {
		t.Fatalf("after measured turn, context_tokens_estimated should be explicit false: %v", afterTurn)
	}
	if int(turnCtx) < reportedPrompt {
		t.Fatalf("after measured turn, context_tokens = %v, want >= %d", turnCtx, reportedPrompt)
	}

	// 4. Switching to a new session resets measured baseline back to estimated.
	d.query(t, "new", "new_session", nil)
	reset := d.query(t, "u-new", "usage", nil)
	resetCtx, _ := reset["context_tokens"].(float64)
	resetEst, _ := reset["context_tokens_estimated"].(bool)
	if !resetEst {
		t.Fatalf("after new_session, context_tokens_estimated should be true: %v", reset)
	}
	if resetCtx >= resCtx {
		t.Fatalf("after new_session, context_tokens = %v, want < resumed %v", resetCtx, resCtx)
	}
}
