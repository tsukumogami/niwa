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
	guide, err := os.ReadFile(filepath.Join("..", "..", "docs", "guides", "ephemeral-session-instances.md"))
	if err != nil {
		t.Fatal(err)
	}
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
		if !strings.Contains(string(guide), line.String()) {
			t.Errorf("%s: the guide doesn't show the line a pass prints:\n%s", c.name, line.String())
		}
	}
	if !strings.Contains(string(guide), "niwa wait clear --session <id>") {
		t.Error("the guide doesn't name niwa wait clear --session <id>")
	}
}
