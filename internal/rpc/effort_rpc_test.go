package rpc

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"nook/internal/app"
)

// effortServer answers chat requests and reports each request's
// reasoning_effort. The first request calls read and blocks until release is
// closed; every later one answers with text.
type effortServer struct {
	efforts chan any
	started chan struct{}
	release chan struct{}
	count   atomic.Int32
}

func (e *effortServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	e.efforts <- body["reasoning_effort"]
	first := e.count.Add(1) == 1
	if first {
		close(e.started)
		<-e.release
	}
	w.Header().Set("Content-Type", "text/event-stream")
	usage := map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15}
	if first {
		fmt.Fprint(w, sseChunk(map[string]any{"tool_calls": []map[string]any{{
			"index": 0, "id": "call_read", "type": "function",
			"function": map[string]any{"name": "read", "arguments": `{"path":"t.txt"}`},
		}}}, "", nil))
		fmt.Fprint(w, sseChunk(map[string]any{}, "tool_calls", usage))
	} else {
		fmt.Fprint(w, sseChunk(map[string]any{"content": "done"}, "", nil))
		fmt.Fprint(w, sseChunk(map[string]any{}, "stop", usage))
	}
	fmt.Fprint(w, "data: [DONE]\n\n")
}

// startEffortDriver serves r1 (reasoning, configured effort low) and plain
// (no reasoning) from one provider; r1 is the starting model.
func startEffortDriver(t *testing.T) (*driver, *app.App, *effortServer) {
	t.Helper()
	llm := &effortServer{efforts: make(chan any, 16), started: make(chan struct{}), release: make(chan struct{})}
	srv := httptest.NewServer(llm)
	t.Cleanup(srv.Close)
	t.Cleanup(func() {
		select {
		case <-llm.release:
		default:
			close(llm.release)
		}
	})
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("OPENAI_API_KEY", "test")
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "t.txt"), []byte("theta\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := fmt.Sprintf(`{"providers": {"mock": {"apiKey": "$OPENAI_API_KEY", "baseUrl": %q, "api": "chat",
		"models": [{"id": "r1", "reasoning": true, "effort": "low"}, {"id": "plain"}]}}}`, srv.URL+"/v1")
	if err := os.WriteFile(filepath.Join(root, ".nook.json"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	a, err := app.Setup(app.Params{WorkspaceTrust: "trust", Root: root, Mode: "auto", MaxSteps: 10, DisableBackground: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Store.Close() })
	d := startDriver(t, a, &app.Runner{App: a, Print: func(string, ...any) {}})
	d.waitFor("ready", 5*time.Second)
	return d, a, llm
}

// replyFor returns the response or error frame for id and reports whether an
// agent_settled frame arrived before it. Other frames stay queued, in order.
func replyFor(d *driver, id string) (reply map[string]any, settledBefore bool) {
	d.t.Helper()
	queue := d.pending
	d.pending = nil
	deadline := time.Now().Add(10 * time.Second)
	for {
		var rec map[string]any
		if len(queue) > 0 {
			rec, queue = queue[0], queue[1:]
		} else {
			rest := time.Until(deadline)
			if rest <= 0 {
				d.t.Fatalf("timed out waiting for the reply to %q", id)
			}
			rec = d.next(rest)
		}
		if (rec["type"] == "response" || rec["type"] == "error") && rec["id"] == id {
			d.pending = append(d.pending, queue...)
			return rec, settledBefore
		}
		if rec["type"] == "agent_settled" {
			settledBefore = true
		}
		d.pending = append(d.pending, rec)
	}
}

func replyData(t *testing.T, rec map[string]any) map[string]any {
	t.Helper()
	if rec["type"] != "response" {
		t.Fatalf("reply %v = %v, want a response", rec["id"], rec)
	}
	data, _ := rec["data"].(map[string]any)
	return data
}

func wantEffortFields(t *testing.T, what string, data map[string]any, effort, session, modelDefault string) {
	t.Helper()
	if data["effort"] != effort || data["session_effort"] != session || data["model_default_effort"] != modelDefault {
		t.Fatalf("%s effort fields = (%v, %v, %v), want (%q, %q, %q)", what,
			data["effort"], data["session_effort"], data["model_default_effort"], effort, session, modelDefault)
	}
}

func waitStarted(t *testing.T, llm *effortServer) {
	t.Helper()
	select {
	case <-llm.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the first LLM request did not arrive")
	}
}

func TestSetEffortAppliesFromTheNextTurn(t *testing.T) {
	d, _, llm := startEffortDriver(t)
	wantEffortFields(t, "initial get_state", d.query(t, "s0", "get_state", nil), "low", "", "low")

	d.send(map[string]any{"id": "p1", "type": "prompt", "message": "read t.txt"})
	replyData(t, d.waitForResponse("p1", 5*time.Second))
	waitStarted(t, llm)
	d.send(map[string]any{"id": "e1", "type": "set_effort", "effort": "high"})
	close(llm.release)
	reply, settled := replyFor(d, "e1")
	if !settled {
		t.Fatal("set_effort was answered before the running turn settled; it must queue behind it")
	}
	wantEffortFields(t, "set_effort", replyData(t, reply), "high", "high", "low")

	d.send(map[string]any{"id": "p2", "type": "prompt", "message": "again"})
	replyData(t, d.waitForResponse("p2", 5*time.Second))
	d.waitFor("agent_settled", 10*time.Second)
	d.waitFor("agent_settled", 10*time.Second)
	var got []any
	for range 3 {
		got = append(got, <-llm.efforts)
	}
	if want := []any{"low", "low", "high"}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("reasoning_effort per request = %v, want %v (the running turn keeps its effort)", got, want)
	}
	wantEffortFields(t, "get_state", d.query(t, "s1", "get_state", nil), "high", "high", "low")

	// "" clears the override: the reply and the next turn use the model's effort.
	d.send(map[string]any{"id": "e2", "type": "set_effort", "effort": ""})
	reply, _ = replyFor(d, "e2")
	wantEffortFields(t, "set_effort \"\"", replyData(t, reply), "low", "", "low")
	d.send(map[string]any{"id": "p3", "type": "prompt", "message": "once more"})
	replyData(t, d.waitForResponse("p3", 5*time.Second))
	d.waitFor("agent_settled", 10*time.Second)
	if got := <-llm.efforts; got != "low" {
		t.Fatalf("reasoning_effort after clearing the override = %v, want the model's low", got)
	}
	wantEffortFields(t, "get_state after clearing", d.query(t, "s2", "get_state", nil), "low", "", "low")
	d.quit(t)
}

func TestSetEffortStaysOrderedBehindSetModel(t *testing.T) {
	d, a, llm := startEffortDriver(t)
	d.send(map[string]any{"id": "p1", "type": "prompt", "message": "read t.txt"})
	replyData(t, d.waitForResponse("p1", 5*time.Second))
	waitStarted(t, llm)
	// Sent in this order while the turn runs, they must also run in this order:
	// the effort is checked against plain, which takes none.
	d.send(map[string]any{"id": "m1", "type": "set_model", "model": "plain"})
	d.send(map[string]any{"id": "e1", "type": "set_effort", "effort": "high"})
	close(llm.release)
	model, _ := replyFor(d, "m1")
	if data := replyData(t, model); data["model"] != "plain" || data["effort_fallback"] != false {
		t.Fatalf("set_model = %v", data)
	}
	effort, _ := replyFor(d, "e1")
	if effort["type"] != "error" || !strings.Contains(fmt.Sprint(effort["error"]), `model "plain" does not take a reasoning effort`) {
		t.Fatalf("set_effort after switching to plain = %v, want an error", effort)
	}
	if a.Cfg.SessionEffort() != "" {
		t.Fatalf("session effort = %q after a refused set_effort", a.Cfg.SessionEffort())
	}
	d.quit(t)
}

func TestSetModelEffortAndModelList(t *testing.T) {
	d, _, _ := startEffortDriver(t)
	for _, tc := range []struct {
		req  map[string]any
		want string
	}{
		{map[string]any{"type": "set_effort"}, `set_effort needs {"effort"`},
		{map[string]any{"type": "set_effort", "effort": nil}, `set_effort needs {"effort"`},
		{map[string]any{"type": "set_effort", "effort": "ultra"}, `use low, medium or high, or "" for the model default`},
		{map[string]any{"type": "set_model", "model": "plain", "effort": "high"}, `model "plain" does not take a reasoning effort`},
	} {
		tc.req["id"] = "bad"
		d.send(tc.req)
		rec, _ := replyFor(d, "bad")
		if rec["type"] != "error" || !strings.Contains(fmt.Sprint(rec["error"]), tc.want) {
			t.Fatalf("%v = %v, want an error containing %q", tc.req, rec, tc.want)
		}
	}
	state := d.query(t, "s0", "get_state", nil)
	if state["model"] != "r1" {
		t.Fatalf("a refused set_model moved the model to %v", state["model"])
	}
	wantEffortFields(t, "get_state after refusals", state, "low", "", "low")

	d.send(map[string]any{"id": "e1", "type": "set_effort", "effort": "high"})
	rec, _ := replyFor(d, "e1")
	wantEffortFields(t, "set_effort", replyData(t, rec), "high", "high", "low")
	d.send(map[string]any{"id": "m2", "type": "set_model", "model": "plain"})
	rec, _ = replyFor(d, "m2")
	data := replyData(t, rec)
	if data["effort_fallback"] != true {
		t.Fatalf("set_model to plain = %v, want effort_fallback", data)
	}
	wantEffortFields(t, "set_model to plain", data, "", "", "")

	d.send(map[string]any{"id": "m3", "type": "set_model", "model": "r1", "effort": "medium"})
	rec, _ = replyFor(d, "m3")
	data = replyData(t, rec)
	if data["model"] != "r1" || data["effort_fallback"] != false {
		t.Fatalf("set_model r1 with effort = %v", data)
	}
	wantEffortFields(t, "set_model r1 with effort", data, "medium", "medium", "low")

	models := map[string]map[string]any{}
	providers, _ := d.query(t, "l1", "list_models", nil)["providers"].([]any)
	for _, p := range providers {
		list, _ := p.(map[string]any)["models"].([]any)
		for _, m := range list {
			row, _ := m.(map[string]any)
			models[fmt.Sprint(row["id"])] = row
		}
	}
	if models["r1"]["reasoning"] != true || models["r1"]["effort"] != "low" ||
		models["plain"]["reasoning"] != false || models["plain"]["effort"] != "" {
		t.Fatalf("list_models rows = %v", models)
	}
	d.quit(t)
}
