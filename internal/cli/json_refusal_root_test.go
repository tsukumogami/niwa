package cli

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
)

// A not-workspace-root refusal carries the enclosing root, found through a
// wrap as the reason is.
func TestEmitRefusalIfJSONCarriesANotWorkspaceRootRefusalsRoot(t *testing.T) {
	inner := &enginebase.Refusal{Reason: clidoc.ReasonNotWorkspaceRoot, Detail: "/ws/app is inside the workspace at /ws but isn't its root", Root: "/ws"}
	for _, in := range []error{inner, fmt.Errorf("checking: %w", inner)} {
		var out bytes.Buffer
		got := emitRefusalIfJSON(true, &out, verbWorkspaceCheck, map[string]string{"folder": "/ws/app"}, in)
		if got != in {
			t.Fatalf("returned %v, want the same error value", got)
		}
		doc := decodeRefusal(t, out.Bytes())
		if doc.Reason != clidoc.ReasonNotWorkspaceRoot || doc.Root != "/ws" {
			t.Fatalf("reason %q root %q, want not-workspace-root naming /ws", doc.Reason, doc.Root)
		}
		if doc.Request["folder"] != "/ws/app" {
			t.Fatalf("request = %v", doc.Request)
		}
	}
}

// A not-in-workspace refusal, and any error that doesn't name a root, prints
// no root member.
func TestEmitRefusalIfJSONPrintsNoRootWithoutOne(t *testing.T) {
	for _, in := range []error{
		&enginebase.Refusal{Reason: clidoc.ReasonNotInWorkspace, Detail: "/tmp/x isn't in a niwa workspace"},
		workerRefuse(verbStop, "t", retaskStateUnknown, "no state"),
		&usageRefusal{err: usageError("niwa: error: %s needs a folder", verbWorkspaceCheck)},
	} {
		var out bytes.Buffer
		_ = emitRefusalIfJSON(true, &out, verbWorkspaceCheck, map[string]string{"folder": "/tmp/x"}, in)
		if strings.Contains(out.String(), `"root"`) {
			t.Fatalf("%T printed a root member: %s", in, out.String())
		}
	}
}

// A root that can't be printed safely is left out, not repaired.
func TestEmitRefusalIfJSONLeavesOutARootItCantPrint(t *testing.T) {
	in := &enginebase.Refusal{Reason: clidoc.ReasonNotWorkspaceRoot, Detail: "inside", Root: "/ws‮"}
	var out bytes.Buffer
	_ = emitRefusalIfJSON(true, &out, verbWorkspaceCheck, map[string]string{}, in)
	if doc := decodeRefusal(t, out.Bytes()); doc.Root != "" {
		t.Fatalf("root = %q, want it left out", doc.Root)
	}
}
