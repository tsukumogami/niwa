package modecap

import (
	"slices"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
)

// allowed is the rule written out by hand, so the tests don't check within
// against itself. The keys are every mode Claude Code has, "" for a launch
// that passed none, and a mode niwa doesn't know.
var allowed = map[string][]string{
	"plan":              {"plan"},
	"default":           {"plan", "default", ""},
	"":                  {"plan", "default", ""},
	"acceptEdits":       {"plan", "default", "", "acceptEdits"},
	"auto":              {"plan", "auto"},
	"dontAsk":           {"plan", "dontAsk"},
	"bypassPermissions": {"plan", "default", "", "acceptEdits", "auto", "dontAsk", "bypassPermissions", "yolo"},
	"yolo":              {"plan", "yolo"},
}

// one is a single dispatcher whose mode is known.
func one(mode string) []Dispatcher { return []Dispatcher{{Mode: mode}} }

func TestPermits_EveryPair(t *testing.T) {
	for _, mode := range config.DispatchPermissionModes {
		if _, ok := allowed[mode]; !ok {
			t.Errorf("the table has no row for %s, a mode dispatch launches in", mode)
		}
	}
	for dispatcher, modes := range allowed {
		for child := range allowed {
			if got, want := Permits(one(dispatcher), child), slices.Contains(modes, child); got != want {
				t.Errorf("a dispatcher in %q permits %q: %v, want %v", dispatcher, child, got, want)
			}
		}
	}
}

// A dispatcher the caller has no mode for counts as default, whatever its
// Mode says, and one the caller leaves out limits nothing.
func TestPermits_UnknownDispatcherCountsAsDefault(t *testing.T) {
	for _, mode := range []string{"", "plan", "auto", "bypassPermissions"} {
		unknown := []Dispatcher{{Mode: mode, Unknown: true}}
		for child := range allowed {
			if got, want := Permits(unknown, child), slices.Contains(allowed["default"], child); got != want {
				t.Errorf("an unknown dispatcher with Mode %q permits %q: %v, want %v", mode, child, got, want)
			}
		}
		if got := Widest(unknown); got != "default" {
			t.Errorf("the widest under an unknown dispatcher with Mode %q is %q", mode, got)
		}
	}
	for child := range allowed {
		if !Permits(nil, child) {
			t.Errorf("no dispatcher refuses %q", child)
		}
	}
}

func TestWidest(t *testing.T) {
	unknown := Dispatcher{Unknown: true}
	for _, tc := range []struct {
		name        string
		dispatchers []Dispatcher
		want        string
	}{
		{"one in auto", one("auto"), "auto"},
		{"one with no mode", one(""), "default"},
		{"bypassPermissions and auto", []Dispatcher{{Mode: "bypassPermissions"}, {Mode: "auto"}}, "auto"},
		{"auto and bypassPermissions", []Dispatcher{{Mode: "auto"}, {Mode: "bypassPermissions"}}, "auto"},
		{"acceptEdits and default", []Dispatcher{{Mode: "acceptEdits"}, {Mode: "default"}}, "default"},
		{"auto and acceptEdits", []Dispatcher{{Mode: "auto"}, {Mode: "acceptEdits"}}, "plan"},
		{"auto and dontAsk", []Dispatcher{{Mode: "auto"}, {Mode: "dontAsk"}}, "plan"},
		{"auto and unknown", []Dispatcher{{Mode: "auto"}, unknown}, "plan"},
		{"bypassPermissions and unknown", []Dispatcher{{Mode: "bypassPermissions"}, unknown}, "default"},
		{"two in bypassPermissions", []Dispatcher{{Mode: "bypassPermissions"}, {Mode: "bypassPermissions"}}, "bypassPermissions"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := Widest(tc.dispatchers)
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
			if !Permits(tc.dispatchers, got) {
				t.Errorf("%q isn't permitted", got)
			}
		})
	}
}

func TestOrdered(t *testing.T) {
	for mode, want := range map[string]bool{
		"plan": true, "default": true, "acceptEdits": true, "bypassPermissions": true,
		"auto": false, "dontAsk": false, "yolo": false, "": false,
	} {
		if got := Ordered(mode); got != want {
			t.Errorf("Ordered(%q) = %v, want %v", mode, got, want)
		}
	}
}
