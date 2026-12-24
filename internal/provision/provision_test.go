package provision

import (
	"errors"
	"io"
	"testing"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// Nothing that provisions through Instance tells a setup script that a
// terminal is there, whatever the process's own descriptors are.
func TestNewApplier_NeverSignalsTerminal(t *testing.T) {
	a := newApplier(nil, io.Discard, workspace.NewReporter(io.Discard))
	if a.SetupTerminal {
		t.Error("newApplier set SetupTerminal; provisioning must leave it false")
	}
	if a.Reporter == nil {
		t.Fatal("newApplier left Reporter nil")
	}
}

// TestIsDeclaredSourceConflict covers each wording Claude Code has used to refuse
// a marketplace add whose source differs from the declared one, plus failures
// that must not be mistaken for that refusal.
func TestIsDeclaredSourceConflict(t *testing.T) {
	cases := []struct {
		name string
		msg  string
		want bool
	}{
		{"older wording", `Cannot add marketplace "x": its network source differs from the one declared for it in settings`, true},
		{"extraKnownMarketplaces wording", `Cannot add marketplace "x": its source doesn't match its extraKnownMarketplaces entry in user or managed settings`, true},
		{"typographic apostrophe", "Cannot add marketplace \"x\": its source doesn\u2019t match its extraKnownMarketplaces entry", true},
		{"network failure", "exit status 128: could not resolve host", false},
		{"different casing is not matched", "its source DOESN'T MATCH ITS EXTRAKNOWNMARKETPLACES ENTRY", false},
		{"unrelated mismatch", "checksum doesn't match the expected value", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isDeclaredSourceConflict(errors.New(tc.msg)); got != tc.want {
				t.Errorf("isDeclaredSourceConflict(%q) = %v, want %v", tc.msg, got, tc.want)
			}
		})
	}
}
