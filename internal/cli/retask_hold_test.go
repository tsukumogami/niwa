package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// The hold check's tests: a session that set a hold with niwa wait set is
// refused held-for-person, before its stop and again after it, and a hold
// record retask can't read refuses the same way.

// holdTestSetAt is the set_at the fixtures give a hold, so a golden file's
// text doesn't move with the clock.
var holdTestSetAt = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// holdAgeText matches the age a held-for-person refusal states, which grows
// with the clock; a golden file writes it as <age>.
var holdAgeText = regexp.MustCompile(`\(\d+ (?:second|minute|hour|day)s? ago\)`)

// writeHoldRecord writes sessionID's hold as niwa wait set would, with setAt
// as its set_at.
func writeHoldRecord(t *testing.T, root, sessionID, reason string, setAt time.Time) {
	t.Helper()
	if err := os.MkdirAll(workspace.HoldDir(root), 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(workspace.Hold{Schema: workspace.HoldSchema, SessionID: sessionID, Reason: reason, SetAt: setAt})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace.HoldDir(root), sessionID+".json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRetask_RefusesHeldSession(t *testing.T) {
	rf := newRetaskFixture(t, func(rf *retaskFixture, _ *retaskSetup) {
		writeHoldRecord(t, rf.root, resumeTestSessionID, `need the "prod" API key`, holdTestSetAt)
	})
	_, stderr, code, err := runRetaskCommandLine(t, []string{resumeTestInstance, retaskTestPrompt})
	msg := assertRefusal(t, err, resumeTestInstance, retaskHeldForPerson)
	if code != 1 {
		t.Errorf("exit code %d, want 1", code)
	}
	if !strings.Contains(stderr, msg) {
		t.Errorf("standard error %q doesn't carry the refusal", stderr)
	}
	for _, w := range []string{
		// The reason, quoted as data.
		strconv.Quote(`need the "prod" API key`),
		// When it was set, and how long ago.
		"2026-01-02T03:04:05Z",
		" ago)",
		// Both ways to lift it.
		"niwa wait clear;",
		"niwa wait clear --session " + resumeTestSessionID,
		"a person answers it in the session itself (short id " + retaskTestShort + ")",
	} {
		if !strings.Contains(msg, w) {
			t.Errorf("refusal lacks %q: %s", w, msg)
		}
	}
	if strings.Contains(msg, "left it stopped") {
		t.Errorf("a refusal before any stop says the session was stopped: %s", msg)
	}
	rf.assertNoAction(t)
	rf.assertStoresUnchanged(t)
}

func TestRetask_HoldSetAfterPreStopRefusesAfterStop(t *testing.T) {
	rf := newRetaskFixture(t, nil)
	savedStop := stopSessionFunc
	t.Cleanup(func() { stopSessionFunc = savedStop })
	stopSessionFunc = func(ctx context.Context, short string) error {
		// The session runs niwa wait set after retask's first check and before
		// the stop lands.
		writeHoldRecord(t, rf.root, resumeTestSessionID, "need the owner's answer", holdTestSetAt)
		return savedStop(ctx, short)
	}
	_, _, code, err := runRetaskCommandLine(t, []string{resumeTestInstance, retaskTestPrompt})
	msg := assertRefusal(t, err, resumeTestInstance, retaskHeldForPerson)
	if code != 1 {
		t.Errorf("exit code %d, want 1", code)
	}
	for _, w := range []string{
		strconv.Quote("need the owner's answer"),
		"left it stopped",
		"niwa wait clear --session " + resumeTestSessionID,
	} {
		if !strings.Contains(msg, w) {
			t.Errorf("refusal lacks %q: %s", w, msg)
		}
	}
	if stops, rms, wakes := actionCount(rf.stubCalls(t)); stops != 1 || rms != 0 || wakes != 0 {
		t.Errorf("stub log holds %d stop, %d rm and %d wake calls, want one stop and nothing else", stops, rms, wakes)
	}
	// The hold is the session's own record; retask leaves it where it is.
	if _, err := workspace.ReadHold(rf.root, resumeTestSessionID); err != nil {
		t.Errorf("the hold is gone after the refusal: %v", err)
	}
}

func TestRetask_UnreadableHoldRefuses(t *testing.T) {
	cases := []struct {
		name string
		body string
		mode os.FileMode
	}{
		{"not json", "{", 0o600},
		{"a control character in the reason", `{"schema":"niwa.held-for-person/v1","session_id":"` + resumeTestSessionID + `","reason":"a\u001b[2Jb","set_at":"2026-01-02T03:04:05Z"}`, 0o600},
		{"loose mode", `{"schema":"niwa.held-for-person/v1","session_id":"` + resumeTestSessionID + `","reason":"why","set_at":"2026-01-02T03:04:05Z"}`, 0o644},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rf := newRetaskFixture(t, func(rf *retaskFixture, _ *retaskSetup) {
				if err := os.MkdirAll(workspace.HoldDir(rf.root), 0o700); err != nil {
					t.Fatal(err)
				}
				path := filepath.Join(workspace.HoldDir(rf.root), resumeTestSessionID+".json")
				if err := os.WriteFile(path, []byte(c.body), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(path, c.mode); err != nil {
					t.Fatal(err)
				}
			})
			stdout, _, _, err := runRetaskCommandLine(t, []string{"--json", resumeTestInstance, retaskTestPrompt})
			msg := assertRefusal(t, err, resumeTestInstance, retaskHoldUnreadable)
			path := filepath.Join(workspace.HoldDir(rf.root), resumeTestSessionID+".json")
			for _, w := range []string{path, "can't be read", "niwa wait clear --session " + resumeTestSessionID} {
				if !strings.Contains(msg, w) {
					t.Errorf("refusal lacks %q: %s", w, msg)
				}
			}
			if strings.Contains(msg, "\x1b") || strings.Contains(stdout, "\x1b") {
				t.Errorf("the refusal carries the reason's escape: %q %q", msg, stdout)
			}
			// The document names no path and no value.
			var doc struct {
				Reason string `json:"reason"`
				Detail string `json:"detail"`
			}
			if jerr := json.Unmarshal([]byte(stdout), &doc); jerr != nil || doc.Reason != retaskHoldUnreadable {
				t.Errorf("document = %q (%v), want reason %s", stdout, jerr, retaskHoldUnreadable)
			}
			if strings.Contains(doc.Detail, rf.root) {
				t.Errorf("the document's detail names the root: %q", doc.Detail)
			}
			rf.assertNoAction(t)
		})
	}
}

func TestHoldAge(t *testing.T) {
	now := time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		ago  time.Duration
		want string
	}{
		{-time.Hour, "0 seconds"},
		{time.Second, "1 second"},
		{59 * time.Second, "59 seconds"},
		{time.Minute, "1 minute"},
		{125 * time.Minute, "2 hours"},
		{47 * time.Hour, "47 hours"},
		{49 * time.Hour, "2 days"},
	} {
		if got := holdAge(now.Add(-c.ago), now); got != c.want {
			t.Errorf("holdAge(%v ago) = %q, want %q", c.ago, got, c.want)
		}
	}
}
