package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/testutil/claudestub"
)

// Whatever the watcher's record of a wake says, and also when it can't be read,
// retire doesn't say to clear the other session's job entry, for a wake of either
// session. The instance stays even when somebody moves the entry out.
func TestRetire_SeesTheWatchersWakeInEveryState(t *testing.T) {
	stopped := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	state := func(st observe.UnstickState) func(*testing.T, string, string) {
		return func(t *testing.T, dir, sid string) { writeStopped(t, dir, sid, stopped, st) }
	}
	for _, tc := range []struct {
		name string
		owe  func(t *testing.T, dir, sid string)
		goes bool
	}{
		{name: "none", owe: func(*testing.T, string, string) {}, goes: true},
		{name: "pending", owe: oweWake},
		{name: "given up on", owe: dropWake},
		{name: "in flight", owe: state(observe.UnstickState{InFlight: stopped})},
		{name: "unreadable", owe: func(t *testing.T, _, sid string) {
			if err := hostdir.EnsureObserverTree(enginebase.HomeDir()); err != nil {
				t.Fatal(err)
			}
			writeTestFile(t, filepath.Join(enginebase.HomeDir(), ".niwa", "observer", "unstick", sid+".json"), "{")
		}},
	} {
		for who, id := range map[string]string{"the target": passSessionID, "the other": besideID} {
			t.Run(tc.name+", "+who, func(t *testing.T) {
				f := newRetireFixture(t, true)
				installListingFake(t, &listingFake{}) // puts the listing back at the end
				removalpass.ListClaudeSessionsFunc = func(context.Context) ([]removalpass.ClaudeSessionRow, error) { return nil, nil }
				holderJob(t, f.jobsDir, besideID[:8], besideID, filepath.Join(f.inst, "app"), false)
				tc.owe(t, f.inst, id)

				_, err := f.refusal(t, passSessionID)
				if got := strings.Contains(err.Error(), "clear its job entry"); got != tc.goes {
					t.Errorf("says to clear the entry: %v, want %v: %v", got, tc.goes, err)
				}
				if err := os.Rename(filepath.Join(f.jobsDir, besideID[:8]), filepath.Join(t.TempDir(), "moved")); err != nil {
					t.Fatal(err)
				}
				_, _, _ = f.run(t, passSessionID)
				if _, err := os.Stat(f.inst); os.IsNotExist(err) != tc.goes {
					t.Errorf("with the entry moved out the instance is gone: %v, want %v", os.IsNotExist(err), tc.goes)
				}
			})
		}
	}
}

// The guide's table of the commands that take a session niwa owes a wake, each row
// followed with both commands. A row names what the guide says for it.
func TestRetire_TheGuidesCommandsForAnOwedWakeWork(t *testing.T) {
	const (
		byRetaskRow = "| that session, stopped or idle, and no other in the instance | `niwa retask <session-id> <prompt>` |"
		byResumeRow = "| not that session, and no other running in the instance | `niwa resume <session-id> <prompt>` |"
		beside      = "| that session and another one in the instance | neither, while the other is listed |"
		runs        = "| not that session, but another one running in the instance | neither, while the other runs |"
		noOne       = "Neither command reaches the session when both answer `no launch record names it`."
	)
	guide, err := os.ReadFile(filepath.Join("..", "..", "docs", "guides", "held-sessions.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name           string
		listed         bool // the session given to retire
		idle           bool // and running, with nothing to do
		other          bool // the other one is listed
		alive          bool // and running
		owed           string
		row            string
		resume, retask string // what each refusal says, "" for a command that works
	}{
		{name: "only that session", listed: true, owed: resumeTestSessionID, row: byRetaskRow, resume: "niwa retask"},
		{name: "only that session, idle", listed: true, idle: true, owed: resumeTestSessionID, row: byRetaskRow, resume: "niwa retask"},
		{name: "none", owed: resumeTestSessionID, row: byResumeRow, retask: "job-entry-gone"},
		{name: "only the other, stopped", other: true, owed: resumeTestSessionID, row: byResumeRow, retask: "job-entry-gone"},
		{name: "both, the other stopped", listed: true, other: true, owed: resumeTestSessionID, row: beside,
			resume: "another Claude Code session is rooted in the instance", retask: "stray-session"},
		{name: "both, the other running", listed: true, other: true, alive: true, owed: resumeTestSessionID, row: beside,
			resume: "another Claude Code session is rooted in the instance", retask: "stray-session"},
		{name: "only the other, running", other: true, alive: true, owed: resumeTestSessionID, row: runs,
			resume: "another Claude Code session is rooted in the instance", retask: "job-entry-gone"},
		{name: "another id", owed: laterSID, row: noOne, resume: "no launch record names it", retask: "no launch record names it"},
		{name: "another id, the given session listed", listed: true, owed: laterSID, row: noOne, resume: "no launch record names it", retask: "no launch record names it"},
		{name: "the other's own", other: true, owed: besideID, row: noOne, resume: "no launch record names it", retask: "no launch record names it"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(string(guide), tc.row+"\n") {
				t.Errorf("the guide doesn't say %q", tc.row)
			}
			rf := newRetaskFixture(t, func(f *retaskFixture, s *retaskSetup) {
				if !tc.idle {
					stoppedWorker(f, s)
				}
				if !tc.listed {
					s.Session = nil
				}
			})
			inst := rf.instancePath()
			if tc.other {
				if err := rf.stub.AddSession(claudestub.Session{Short: besideID[:8], SessionID: besideID, Cwd: inst, Alive: tc.alive, Status: "idle", State: "stopped"}); err != nil {
					t.Fatal(err)
				}
			}
			oweWake(t, inst, tc.owed)

			check := func(name, want string, err error) {
				t.Helper()
				if want == "" && err != nil {
					t.Errorf("niwa %s doesn't take the session: %v", name, err)
				} else if want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
					t.Errorf("niwa %s should refuse with %q: %v", name, want, err)
				}
			}
			// The one that is refused goes first: it changes nothing for the other.
			byResume := func() { _, _, err := runResumeCmd(t, tc.owed, "go on"); check("resume", tc.resume, err) }
			byRetask := func() { _, _, err := rf.run(t, tc.owed, "go on"); check("retask", tc.retask, err) }
			if tc.resume == "" {
				byRetask()
				byResume()
			} else {
				byResume()
				byRetask()
			}
		})
	}
}
