package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/observe/runner"
	"github.com/tsukumogami/niwa/internal/observe/sources"
)

// resumeOtherID is a session's other id in the cases where Claude Code
// resumed it under a new one.
const resumeOtherID = "dddddddd-1111-4222-8333-444444444444"

// endedOnAUsageLimit is f's session's transcript, ending on the error line of
// a usage limit hit an hour before now that has reset since.
func endedOnAUsageLimit(t *testing.T, f *modeFixture, now time.Time) {
	t.Helper()
	at := now.Add(-time.Hour)
	f.writeTranscript(t, fmt.Sprintf(`{"type":"assistant","isApiErrorMessage":true,"error":"rate_limit","timestamp":%q,"quotaLimits":{"resetsAt":%d,"rateLimitType":"five_hour"},"message":{"role":"assistant","stop_reason":"stop_sequence"}}`,
		at.Format(time.RFC3339Nano), at.Add(10*time.Minute).Unix())+"\n")
}

// A session that stopped on a usage limit is given that cause only when its
// job entry says it isn't waiting for an answer. In every case here nothing is
// kept of what the session was last doing. Then, with an entry that can't be
// read, or none, nobody can tell whether an answer is owed, whatever the
// transcript ends on. (One last seen on a dialog, or asking, is owed an answer
// whatever its entry says.) The first case shows the set-up does give the
// cause. The next two differ from it in the job entry alone; the resumed one
// also has another job id, in its row and in the daemon log.
func TestAUsageLimitStopNeedsAReadableJobEntry(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	job := modeTestSession[:8]
	for name, tc := range map[string]struct {
		// folder is the job entry's folder and body its state file; an empty
		// folder is no entry.
		folder, body string
		ask          sources.Ask
		cause        observe.Cause
		why          observe.DecisionReason
	}{
		"readable, nothing asked": {
			job, fmt.Sprintf(`{"sessionId":%q,"state":"failed"}`, modeTestSession),
			sources.AskNone, observe.CauseUsageLimit, observe.WhyHolderUnreadable,
		},
		"unreadable": {
			job, `{"sessionId":`,
			sources.AskUnreadable, observe.CauseUnknown, observe.WhyCauseUnknown,
		},
		"missing": {
			"", "",
			sources.AskNoEntry, observe.CauseUnknown, observe.WhyCauseUnknown,
		},
		// Claude Code keeps a resumed session's entry in the folder named for
		// its first id, with that id in sessionId and the one it runs under
		// now in resumeSessionId. Here the session is watched and listed
		// under the new id. Niwa doesn't do that to a session Claude Code
		// resumed by itself yet (the test below), so this is the level where
		// the entry is looked up. The lookup finds no folder for the new id.
		"resumed under a new id, looked up by the new one": {
			resumeOtherID[:8], fmt.Sprintf(`{"sessionId":%q,"resumeSessionId":%q,"state":"failed"}`, resumeOtherID, modeTestSession),
			sources.AskNoEntry, observe.CauseUnknown, observe.WhyCauseUnknown,
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newModeFixture(t, "auto")
			setConfigDir(t, false)
			if err := os.RemoveAll(filepath.Join(f.jobs, job)); err != nil {
				t.Fatal(err)
			}
			id := job
			if tc.folder != "" {
				id = tc.folder
				sessionsJob(t, f.jobs, tc.folder, tc.body)
			}
			endedOnAUsageLimit(t, f, now)

			if got := sources.ReadJobRecord(f.jobs, modeTestSession); got.Ask != tc.ask {
				t.Fatalf("the entry reads %q, want %q", got.Ask, tc.ask)
			}
			got := passDecisions(t, f, now, runner.Row{ID: id, SessionID: modeTestSession, State: "failed"})
			if len(got) != 1 || got[0].Cause != tc.cause || got[0].Decision != observe.DecisionCantTell || got[0].Reason != tc.why {
				t.Fatalf("decision lines = %+v; want one, cause %q, cant-tell, %s", got, tc.cause, tc.why)
			}
		})
	}
}

// A session Claude Code resumed under a new id by itself is still watched
// under its first one, while the listing names the new one. No row matches,
// so its stop gets no decision line at all, though its entry reads fine under
// the first id.
func TestAStopUnderANewIdGetsNoDecisionYet(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	f := newModeFixture(t, "auto")
	setConfigDir(t, false)
	sessionsJob(t, f.jobs, modeTestSession, fmt.Sprintf(`{"sessionId":%q,"resumeSessionId":%q,"state":"failed"}`, modeTestSession, resumeOtherID))
	endedOnAUsageLimit(t, f, now)

	if got := sources.ReadJobRecord(f.jobs, modeTestSession); got.Ask != sources.AskNone {
		t.Fatalf("the entry reads %q under the first id, want %q", got.Ask, sources.AskNone)
	}
	if got := passDecisions(t, f, now, runner.Row{ID: modeTestSession[:8], SessionID: resumeOtherID, State: "failed"}); len(got) != 0 {
		t.Fatalf("decision lines = %+v; want none", got)
	}
}
