package provision

import (
	"io"
	"testing"
)

// TestNewApplier_NeverSignalsTerminal pins the provisioning constructor: the
// hook, dispatch, watch and resume paths do not tell setup scripts a terminal
// is there, whatever the process's own descriptors are.
func TestNewApplier_NeverSignalsTerminal(t *testing.T) {
	a := newApplier(nil, io.Discard)
	if a.SetupTerminal {
		t.Error("newApplier set SetupTerminal; provisioning paths must leave it false")
	}
	if a.Reporter == nil {
		t.Fatal("newApplier left Reporter nil")
	}
}
