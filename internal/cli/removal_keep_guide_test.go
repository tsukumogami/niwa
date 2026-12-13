package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
)

// The kept lines the ephemeral-session-instances guide shows for a session's
// keeps are the lines a pass prints for the facts they describe, so the
// guide can't drift from the keep wording.
func TestGuideKeptLinesMatchThePass(t *testing.T) {
	guide := guideKeepsSection(t)
	const id = "0a000000-0000-4000-8000-00000000000a"
	set := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name  string
		now   time.Time
		facts removal.SessionFacts
	}{
		{"mode", set, removal.SessionFacts{ID: id, Mode: removal.SessionMode{Value: "interactive", SetBy: "dispatch", SetAt: set}}},
		{"wait", set, removal.SessionFacts{ID: id, Wait: removal.SessionWait{Present: true, Reason: "needs the release token", SetAt: set}}},
		{"activity", set, removal.SessionFacts{ID: id, Activity: set.Add(-time.Hour)}},
		{"unreadable wait", set, removal.SessionFacts{ID: id, Wait: removal.SessionWait{Unreadable: true}}},
		{"due wait", set.Add(15 * 24 * time.Hour), removal.SessionFacts{ID: id, Wait: removal.SessionWait{Present: true, Reason: "needs the release token", SetAt: set}}},
	}
	for _, c := range cases {
		u := removal.Unit{Name: "test-ws-7", InstancePath: t.TempDir(), Liveness: removal.LivenessGone, Sessions: []removal.SessionFacts{c.facts}}
		v := removal.Evaluate(context.Background(), u, removal.Policy{Processes: &removal.Listing{}, Now: c.now})
		if v.Kind != removal.Keep || len(v.Checks) != 1 {
			t.Fatalf("%s: verdict %s %+v; want one keep", c.name, v.Kind, v.Checks)
		}
		var line bytes.Buffer
		reportKeptUnit(&line, keptUnit{Name: u.Name, Check: v.Checks[0]})
		if !strings.Contains(guide, line.String()) {
			t.Errorf("%s: the guide's keeps section doesn't show the line a pass prints:\n%s", c.name, line.String())
		}
	}
}

// The keeps section states each point the plan asks of it, in words a reader
// can hold the code to, and the command it names to let a waiting unit go is
// one the binary accepts.
func TestGuideKeepsSectionStatesWhatDoesNotKeep(t *testing.T) {
	guide := guideKeepsSection(t)
	for _, anchor := range []string{
		"A session with no recorded mode (`not-recorded`) isn't\n  kept for its mode.",
		"A mode record or wait record that's there\n  but can't be read keeps the unit.",
		"- A deleted Claude Code session's facts.",
		"A Codex session is never read as\n  deleted",
		"- A session the session watcher flags `waiting_on_person`",
		"- The session watcher's own marker for a session.",
		"`niwa destroy`, `niwa cleanup` and `niwa reset` ignore these keeps.",
		"niwa wait clear --session <id>",
	} {
		if !strings.Contains(guide, anchor) {
			t.Errorf("the guide's keeps section doesn't say %q", anchor)
		}
	}
	if newWaitClearCmd().Flags().Lookup(waitSessionFlag) == nil || waitSessionFlag != "session" {
		t.Errorf("niwa wait clear has no --session flag, which the guide names")
	}
}

// guideKeepsSection is the guide's "What a session in use keeps" section, up
// to the next heading of the same or a higher level.
func guideKeepsSection(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "docs", "guides", "ephemeral-session-instances.md"))
	if err != nil {
		t.Fatal(err)
	}
	const heading = "\n### What a session in use keeps\n"
	s := string(b)
	i := strings.Index(s, heading)
	if i < 0 {
		t.Fatalf("the guide has no %q section", strings.TrimSpace(heading))
	}
	s = s[i+len(heading):]
	for _, next := range []string{"\n### ", "\n## ", "\n# "} {
		if j := strings.Index(s, next); j >= 0 {
			s = s[:j]
		}
	}
	return s
}
