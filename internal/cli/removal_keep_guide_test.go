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
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// refusedHeld is the launch store's refusal for a held directory that is a
// symbolic link, as the guide's example shows it.
const refusedHeld = "/home/a/ws/.niwa-launch/held is a symbolic link, and niwa won't read or write through it; remove the link, and niwa makes a private directory there on its next write"

// The kept lines the ephemeral-session-instances guide shows for a session's
// keeps are the lines a pass prints for the facts they describe, so the
// guide can't drift from the keep wording.
func TestGuideKeptLinesMatchThePass(t *testing.T) {
	guide := guideKeepsSection(t)
	const id = "0a000000-0000-4000-8000-00000000000a"
	set := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	asked := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name  string
		now   time.Time
		facts removal.SessionFacts
	}{
		{"mode", set, removal.SessionFacts{ID: id, Mode: removal.SessionMode{Value: "interactive", SetBy: "dispatch", SetAt: set}}},
		{"wait", set, removal.SessionFacts{ID: id, Wait: removal.SessionWait{Present: true, Reason: "needs the release token", SetAt: set}}},
		{"activity", set, removal.SessionFacts{ID: id, Activity: set.Add(-time.Hour)}},
		{"unreadable wait", set, removal.SessionFacts{ID: id, Wait: removal.SessionWait{Unreadable: true}}},
		{"refused store", set, removal.SessionFacts{ID: id, Wait: removal.SessionWait{Unreadable: true, Refused: refusedHeld}}},
		{"due wait", set.Add(15 * 24 * time.Hour), removal.SessionFacts{ID: id, Wait: removal.SessionWait{Present: true, Reason: "needs the release token", SetAt: set}}},
		{"koto wait", set, removal.SessionFacts{ID: id, KotoWait: removal.KotoWait{
			State: removal.KotoWaitInEffect, WaitID: "w-0123456789ab", HasTime: true, TimeAt: set.Add(14 * 24 * time.Hour), RecordedAt: set,
		}}},
		{"koto wait can't tell", asked, removal.SessionFacts{ID: id, KotoWait: removal.KotoWait{
			State: removal.KotoWaitCantTell, Reason: "the waits command timed out after 5s", AskedAt: asked,
		}}},
	}
	printed := map[string]bool{}
	for _, c := range cases {
		u := removal.Unit{Name: "test-ws-7", InstancePath: t.TempDir(), Liveness: removal.LivenessGone, Sessions: []removal.SessionFacts{c.facts}}
		v := removal.Evaluate(context.Background(), u, removal.Policy{Processes: &removal.Listing{}, Now: c.now})
		if v.Kind != removal.Keep || len(v.Checks) != 1 {
			t.Fatalf("%s: verdict %s %+v; want one keep", c.name, v.Kind, v.Checks)
		}
		var line bytes.Buffer
		removalpass.ReportReapKept(&line, removalpass.KeptUnit{Name: u.Name, Check: v.Checks[0]})
		printed[strings.TrimSuffix(line.String(), "\n")] = true
		if !strings.Contains(guide, line.String()) {
			t.Errorf("%s: the guide's keeps section doesn't show the line a pass prints:\n%s", c.name, line.String())
		}
	}
	// Every example kept line in the section is one of those lines, so an
	// example that drifts, or one added for facts the cases don't describe,
	// fails naming the guide's line.
	for _, l := range strings.Split(guide, "\n") {
		if strings.HasPrefix(l, "niwa: kept ") && !printed[l] {
			t.Errorf("the guide's example line isn't one a pass prints for the facts it describes:\n%s", l)
		}
	}
}

// The keeps section states each point the plan asks of it, in words a reader
// can hold the code to, and the command it names to let a waiting unit go is
// one the binary accepts.
func TestGuideKeepsSectionStatesWhatDoesNotKeep(t *testing.T) {
	// Sentences are compared with each run of white space read as one space,
	// so rewrapping the guide doesn't fail the test and a changed word does.
	guide := strings.Join(strings.Fields(guideKeepsSection(t)), " ")
	for _, anchor := range []string{
		// The three facts and the unreadable-record keep.
		"**Mode.** The session's mode is `interactive`. That's true whether dispatch, a person or an agent set it.",
		"**Wait record.** The session holds a wait record (`niwa wait`).",
		"**Koto wait.** When the workspace configures a waits command (`[session.answers.waits]`",
		"With no waits table nothing is asked and nothing is kept for koto.",
		"A unit kept for a koto wait goes once the waits command no longer reports a wait in effect",
		"A record is never removed while the directory is still there",
		"**A person's turn.** The session's transcript shows a person typed a prompt or answered a permission prompt within the last 72 hours.",
		"A mode record or wait record that's there but can't be read keeps the unit.",
		// The reason, look-again date and due wording.
		"Each keep prints as its own line, after whatever check kept the unit first, one per session in session-id order:",
		"The look-again date is when a person should look at the keep again.",
		"Once it passes, the keep reads `due`: the text line ends `, due`, and the JSON check carries `\"due\": true`",
		// What doesn't keep.
		"A session with no recorded mode (`not-recorded`) isn't kept for its mode.",
		"- A deleted Claude Code session's facts.",
		"A Codex session is never read as deleted",
		"- A session the session watcher flags `waiting_on_person`",
		"- The session watcher's own marker for a session.",
		"`niwa destroy`, `niwa cleanup` and `niwa reset` ignore these keeps, except the one for [an owed wake](#a-wake-niwa-still-owes).",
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
