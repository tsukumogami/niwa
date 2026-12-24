package cli

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The tests below cover how the listings and lifecycle commands treat a
// session's hold: sessions shows it, stop and resume leave it, reap and
// destroy remove it with the session.

const holdTestReason = "needs a person to pick the release branch"

// seedHold writes a hold for sessionID under root.
func seedHold(t *testing.T, root, sessionID string) {
	t.Helper()
	if _, err := workspace.WriteHold(root, sessionID, holdTestReason); err != nil {
		t.Fatal(err)
	}
}

// seedUnreadableHold puts a hold record there that fails its checks.
func seedUnreadableHold(t *testing.T, root, sessionID string) {
	t.Helper()
	if err := os.MkdirAll(workspace.HoldDir(root), 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(workspace.HoldDir(root), sessionID+".json")
	if err := os.WriteFile(path, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// seedStopNote writes a stop note for sessionID under root.
func seedStopNote(t *testing.T, root, sessionID string) {
	t.Helper()
	if err := workspace.WriteStopNote(root, workspace.StopNote{
		SessionID:      sessionID,
		PendingCallIDs: []string{},
		PriorClass:     stopPriorIdle,
	}); err != nil {
		t.Fatal(err)
	}
}

// holdIsGone and noteIsGone report that no record is left for the session.
func holdIsGone(t *testing.T, root, sessionID string) bool {
	t.Helper()
	_, err := os.Lstat(filepath.Join(workspace.HoldDir(root), sessionID+".json"))
	return errors.Is(err, fs.ErrNotExist)
}

func noteIsGone(t *testing.T, root, sessionID string) bool {
	t.Helper()
	_, err := os.Lstat(filepath.Join(workspace.StopNoteDir(root), sessionID+".json"))
	return errors.Is(err, fs.ErrNotExist)
}

// A held session shows a held marker in the text listing and held_for_person
// in the JSON session object. A hold that can't be read shows too, marked so,
// with no reason. The text listing never prints the reason, and a session with
// no hold carries neither.
func TestSessions_ShowsHeld(t *testing.T) {
	sessionsHome(t)
	root := probeWorkspace(t)
	probeRegistry(t, probeEntry("ws", root))
	tgtSeed(t, root, tgtAlpha, tgtBeta, tgtDelta)
	seedHold(t, root, tgtAlpha.sessionID)
	seedUnreadableHold(t, root, tgtBeta.sessionID)

	doc, raw, _ := sessionsList(t)
	held := sessionsRow(t, doc, tgtAlpha.sessionID).Session.HeldForPerson
	if held == nil || held.Reason != holdTestReason || held.Unreadable {
		t.Fatalf("alpha's hold = %+v, want the reason", held)
	}
	if _, err := time.Parse(time.RFC3339, held.SetAt); err != nil {
		t.Errorf("set_at = %q isn't RFC 3339: %v", held.SetAt, err)
	}
	bad := sessionsRow(t, doc, tgtBeta.sessionID).Session.HeldForPerson
	if bad == nil || !bad.Unreadable || bad.Reason != "" || bad.SetAt != "" {
		t.Errorf("beta's unreadable hold = %+v, want only unreadable", bad)
	}
	if none := sessionsRow(t, doc, tgtDelta.sessionID).Session.HeldForPerson; none != nil {
		t.Errorf("delta has no hold but shows %+v", none)
	}
	for _, row := range raw {
		s := row["session"].(map[string]any)
		if s["session_id"] == tgtDelta.sessionID {
			if _, ok := s["held_for_person"]; ok {
				t.Errorf("a session with no hold carries held_for_person: %v", s)
			}
		}
	}

	out, _, err := runSessionsCommand(t)
	if err != nil {
		t.Fatalf("sessions: %v", err)
	}
	if strings.Contains(out, holdTestReason) {
		t.Errorf("the text listing prints the reason:\n%s", out)
	}
	lines := map[string]string{}
	for _, l := range strings.Split(out, "\n") {
		if f := strings.Fields(l); len(f) > 0 {
			lines[f[0]] = l
		}
	}
	if !strings.HasSuffix(strings.TrimSpace(lines[tgtAlpha.handle]), "held") {
		t.Errorf("alpha's row has no held marker: %q", lines[tgtAlpha.handle])
	}
	if !strings.Contains(lines[tgtBeta.handle], "held (hold record unreadable)") {
		t.Errorf("beta's row doesn't say its hold can't be read: %q", lines[tgtBeta.handle])
	}
	if strings.Contains(lines[tgtDelta.handle], "held") {
		t.Errorf("delta's row is marked held: %q", lines[tgtDelta.handle])
	}
}

// A listing with no hold keeps its columns, so a program reading it sees no
// change.
func TestSessions_NoHeldColumnWithoutAHold(t *testing.T) {
	sessionsHome(t)
	root := probeWorkspace(t)
	probeRegistry(t, probeEntry("ws", root))
	tgtSeed(t, root, tgtAlpha)

	out, _, err := runSessionsCommand(t)
	if err != nil {
		t.Fatalf("sessions: %v", err)
	}
	if strings.Contains(out, "HELD") {
		t.Errorf("the listing has a HELD column with no hold:\n%s", out)
	}
}

// A stop reports a hold, in text and in the document, and leaves the record
// where it was: a stop answers nothing.
func TestStop_ReportsHoldWithoutClearing(t *testing.T) {
	for _, jsonOut := range []bool{false, true} {
		name := map[bool]string{false: "text", true: "json"}[jsonOut]
		t.Run(name, func(t *testing.T) {
			f := newStopFixture(t)
			tgtSeed(t, f.root, tgtAlpha)
			f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, stopJobIdle))
			f.before = []removalpass.ClaudeSessionRow{stopLiveRow(tgtAlpha)}
			f.after = []removalpass.ClaudeSessionRow{stopDoneRow(tgtAlpha)}
			seedHold(t, f.root, tgtAlpha.sessionID)
			before, err := os.ReadFile(filepath.Join(workspace.HoldDir(f.root), tgtAlpha.sessionID+".json"))
			if err != nil {
				t.Fatal(err)
			}

			args := []string{tgtAlpha.instanceName}
			if jsonOut {
				args = append([]string{"--json"}, args...)
			}
			out, err := f.run(t, args...)
			if err != nil {
				t.Fatalf("stop: %v", err)
			}
			if jsonOut {
				var doc struct {
					Session struct {
						Held *struct {
							Reason string `json:"reason"`
							SetAt  string `json:"set_at"`
						} `json:"held_for_person"`
					} `json:"session"`
				}
				if err := json.Unmarshal([]byte(out), &doc); err != nil {
					t.Fatalf("decode %q: %v", out, err)
				}
				if doc.Session.Held == nil || doc.Session.Held.Reason != holdTestReason {
					t.Errorf("the document's session carries no hold: %s", out)
				}
			} else {
				for _, want := range []string{"held for a person", `"` + holdTestReason + `"`, "left the hold in place", "niwa wait clear --session " + tgtAlpha.sessionID} {
					if !strings.Contains(out, want) {
						t.Errorf("stop output lacks %q:\n%s", want, out)
					}
				}
			}
			after, err := os.ReadFile(filepath.Join(workspace.HoldDir(f.root), tgtAlpha.sessionID+".json"))
			if err != nil {
				t.Fatalf("the stop removed the hold: %v", err)
			}
			if string(after) != string(before) {
				t.Errorf("the stop changed the hold record")
			}
		})
	}
}

// A resume keeps a session's hold and prints it, since another session can
// run resume and starting a session again answers nothing.
func TestResume_KeepsHoldAndPrintsIt(t *testing.T) {
	f := newResumeFixture(t, "")
	f.writeRecord(t, f.record())
	f.writeTranscript(t, resumeTestSessionID)
	f.presentInstance(t)
	seedHold(t, f.root, resumeTestSessionID)

	stdout, stderr, err := runResumeCmd(t, resumeTestSessionID)
	if err != nil {
		t.Fatalf("resume: %v\nstderr:\n%s", err, stderr)
	}
	for _, want := range []string{"Resumed session " + resumeTestSessionID, "held for a person", `"` + holdTestReason + `"`, "Resume kept the hold", "niwa wait clear --session " + resumeTestSessionID} {
		if !strings.Contains(stdout, want) {
			t.Errorf("resume output lacks %q:\n%s", want, stdout)
		}
	}
	hold, err := workspace.ReadHold(f.root, resumeTestSessionID)
	if err != nil {
		t.Fatalf("the resume removed or broke the hold: %v", err)
	}
	if hold.Reason != holdTestReason {
		t.Errorf("hold reason = %q, want it unchanged", hold.Reason)
	}
}

// Reaping a session removes its hold and its stop note with its mapping.
func TestReap_RemovesHoldAndStopNote(t *testing.T) {
	f := newPassFixture(t)
	seedHold(t, f.root, passSessionID)
	seedStopNote(t, f.root, passSessionID)

	n, err := reapWorkspace(f.root, f.jobsDir, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("reaped %d, want 1\n%s", n, f.stderr.String())
	}
	if _, err := workspace.ReadSessionMapping(f.root, passSessionID); err == nil {
		t.Error("the mapping survived the reap")
	}
	if !holdIsGone(t, f.root, passSessionID) {
		t.Error("the hold survived the reap")
	}
	if !noteIsGone(t, f.root, passSessionID) {
		t.Error("the stop note survived the reap")
	}
}

// A session whose instance is kept keeps its hold: only a removed session
// loses it.
func TestReap_KeepsHoldOfAKeptSession(t *testing.T) {
	f := newPassFixture(t)
	f.commitUnpushed(t, "never-pushed")
	seedHold(t, f.root, passSessionID)
	seedStopNote(t, f.root, passSessionID)

	if _, err := reapWorkspace(f.root, f.jobsDir, time.Now()); err != nil {
		t.Fatal(err)
	}
	if holdIsGone(t, f.root, passSessionID) || noteIsGone(t, f.root, passSessionID) {
		t.Error("a session the reap kept lost its hold or stop note")
	}
}

// Destroying an instance removes the owning session's hold and stop note
// with its mapping.
func TestDestroy_RemovesHoldAndStopNote(t *testing.T) {
	root := destroyTestSetup(t, []string{"alpha", "beta"})
	instance := filepath.Join(root, "alpha")
	writeTestMapping(t, root, ownerSID, instance, "")
	seedHold(t, root, ownerSID)
	seedStopNote(t, root, ownerSID)
	fake := fakeClaudeSessions{rows: []removalpass.ClaudeSessionRow{{ID: "11111111", SessionID: ownerSID}}}
	installFakeClaudeSessions(t, &fake)
	chdirTo(t, root)
	quietDestroyCmd()
	setDestroyFlags(t, true, false, "")
	prevKeep := destroyKeepSession
	destroyKeepSession = false
	t.Cleanup(func() { destroyKeepSession = prevKeep })
	sessionJobDir(t, "11111111")

	if err := runDestroy(destroyCmd, []string{"alpha"}); err != nil {
		t.Fatalf("destroy: %v", err)
	}
	if mappingExists(t, root, ownerSID) {
		t.Fatal("the session's mapping should be gone")
	}
	if !holdIsGone(t, root, ownerSID) {
		t.Error("the hold survived the destroy")
	}
	if !noteIsGone(t, root, ownerSID) {
		t.Error("the stop note survived the destroy")
	}
}
