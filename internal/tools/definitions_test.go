package tools

import (
	"strings"
	"testing"
)

func TestDelegateDescriptionGuidance(t *testing.T) {
	var desc string
	for _, def := range Defs() {
		if def.Function.Name == DelegateTool {
			desc = def.Function.Description
		}
	}
	if desc == "" {
		t.Fatal("delegate tool is not defined")
	}
	for _, want := range []string{"pass resume instead of starting over", "do not poll", "status line", "verify the key claims"} {
		if !strings.Contains(desc, want) {
			t.Fatalf("delegate description missing %q: %s", want, desc)
		}
	}
}
