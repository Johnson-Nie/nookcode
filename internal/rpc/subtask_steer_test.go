package rpc

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"nook/internal/agent"
	"nook/internal/app"
)

func TestSteerSubtaskRPCValidation(t *testing.T) {
	var out bytes.Buffer
	s := &Server{
		app: &app.App{Cfg: &agent.Config{}},
		out: &out,
	}
	s.handleLine(`{"id":"r1","type":"steer_subtask"}`)
	var resp Response
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v (%s)", err, out.String())
	}
	if resp.Type != "error" || !strings.Contains(resp.Error, "invocation_id and message") {
		t.Fatalf("unexpected validation response: %+v", resp)
	}

	out.Reset()
	s.handleLine(`{"id":"r2","type":"steer_subtask","invocation_id":"missing","message":"narrow scope"}`)
	resp = Response{}
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v (%s)", err, out.String())
	}
	if resp.Type != "response" {
		t.Fatalf("expected response, got %+v", resp)
	}
	raw, _ := json.Marshal(resp.Data)
	var data steerSubResponse
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatalf("decode data: %v", err)
	}
	if data.Steered {
		t.Fatal("expected steered=false for unknown subtask")
	}
}
