package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/observe/runner"
	"github.com/tsukumogami/niwa/internal/observe/sources"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// resumeOtherID is a session's other id in the cases where Claude Code
// resumed it under a new one.
const resumeOtherID = "dddddddd-1111-4222-8333-444444444444"

// endedOnAUsageLimit is f's session's transcript, ending on the error line of
// a usage limit hit an hour before now that has reset since.
func endedOnAUsageLimit(t *testing.T, f *modeFixture, now time.Time) {
	t.Helper()
	writeUsageLimit(t, f, modeTestSession, now)
}

// writeUsageLimit writes that transcript under id.
func writeUsageLimit(t *testing.T, f *modeFixture, id string, now time.Time) {
	t.Helper()
	writeUsageLimitIn(t, f, "inst-mode", id, now)
}

// writeUsageLimitIn is writeUsageLimit for a session that works in the
// instance dir.
func writeUsageLimitIn(t *testing.T, f *modeFixture, dir, id string, now time.Time) {
	t.Helper()
	at := now.Add(-time.Hour)
	path := sessionattach.TranscriptPath(enginebase.HomeDir(), filepath.Join(f.root, dir), id)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"type":"assistant","isApiErrorMessage":true,"error":"rate_limit","timestamp":%q,"quotaLimits":{"resetsAt":%d,"rateLimitType":"five_hour"},"message":{"role":"assistant","stop_reason":"stop_sequence"}}`,
		at.Format(time.RFC3339Nano), at.Add(10*time.Minute).Unix()) + "\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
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
		// now in resumeSessionId. Here niwa's records know the session by the
		// new id alone, so nothing ties that entry's first id to it, and the
		// lookup finds no folder for the new one. (The test below has the
		// sessions whose first id niwa's records name.)
		"filed under a first id niwa's records don't name": {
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

// A session Claude Code resumed by itself is watched and listed under its new
// id, while niwa's records and its job entry keep the first one. Its stop is
// decided on that entry, whether the pass that sees it stopped moves it or an
// earlier one did, and only when the entry ties the two ids together. Where it
// just left an id whose transcript isn't read any more, it is left alone for
// 30 minutes first, and decided as the others are from then on.
func TestAStopUnderANewIDIsDecidedOnTheFirstIDsEntry(t *testing.T) {
	const thirdID = "eeeeeeee-1111-4222-8333-444444444444"
	now := time.Now().UTC().Truncate(time.Second)
	first := modeTestSession[:8]
	unmoved := observe.Marker{SessionID: modeTestSession}
	moved := observe.Marker{SessionID: resumeOtherID, RecordedID: modeTestSession}
	unknown := []any{observe.CauseUnknown, observe.DecisionCantTell, observe.WhyCauseUnknown}
	due := []any{observe.CauseUsageLimit, observe.DecisionCantTell, observe.WhyHolderUnreadable}
	for name, tc := range map[string]struct {
		marker observe.Marker
		// running is the id the session is listed and has its transcript
		// under, the second one when empty.
		running string
		set     func(t *testing.T, f *modeFixture, entry func(folder, sessionID, resumed, dir, fields string))
		// leftID is set where the first pass finds that the session left an
		// id: want is then what the pass decides once the wait is over.
		leftID bool
		want   []any
	}{
		"nothing asked, moved by this pass": {marker: unmoved, want: due},
		"nothing asked, moved before":       {marker: moved, want: due},
		"a question open": {
			marker: moved,
			set: func(_ *testing.T, _ *modeFixture, entry func(folder, sessionID, resumed, dir, fields string)) {
				entry(first, modeTestSession, resumeOtherID, "inst-mode", `,"needsAsk":{"id":"q1"}`)
			},
			want: []any{observe.CauseStalledOnPerson, observe.DecisionLeave, observe.WhyStalledOnPerson},
		},
		"another first id than niwa's records name": {
			marker: moved,
			set: func(t *testing.T, f *modeFixture, entry func(folder, sessionID, resumed, dir, fields string)) {
				removeJob(t, f, first)
				entry(thirdID[:8], thirdID, resumeOtherID, "inst-mode", "")
			},
			want: unknown,
		},
		"the entry works in another instance": {
			marker: moved,
			set: func(_ *testing.T, _ *modeFixture, entry func(folder, sessionID, resumed, dir, fields string)) {
				entry(first, modeTestSession, resumeOtherID, "inst-other", "")
			},
			want: unknown,
		},
		// niwa's two records agree, and the session has a transcript there, so
		// everything but the tie between the two ids can be read.
		"niwa's records have the first id in another instance": {
			marker: moved,
			set: func(t *testing.T, f *modeFixture, _ func(folder, sessionID, resumed, dir, fields string)) {
				nameInstance(t, f, modeTestSession, "inst-other")
				rec, err := workspace.ReadLaunchRecordChecked(f.root, modeTestDispatch)
				if err != nil {
					t.Fatal(err)
				}
				rec.InstanceName = "inst-other"
				if err := workspace.WriteLaunchRecord(f.root, rec); err != nil {
					t.Fatal(err)
				}
				writeUsageLimitIn(t, f, "inst-other", resumeOtherID, now)
			},
			want: unknown,
		},
		"only the session mapping has the first id in another instance": {
			marker: moved,
			set: func(t *testing.T, f *modeFixture, _ func(folder, sessionID, resumed, dir, fields string)) {
				nameInstance(t, f, modeTestSession, "inst-other")
			},
			// The launch record still names inst-mode, so niwa's records
			// don't resolve the session and its activity isn't read either.
			want: []any{observe.CauseUnknown, observe.DecisionCantTell, observe.WhyActivityUnreadable},
		},
		"two entries name it": {
			marker: moved,
			set: func(_ *testing.T, _ *modeFixture, entry func(folder, sessionID, resumed, dir, fields string)) {
				entry(thirdID[:8], thirdID, resumeOtherID, "inst-mode", "")
			},
			want: unknown,
		},
		"a symlinked state file": {
			marker: moved,
			set: func(t *testing.T, f *modeFixture, _ func(folder, sessionID, resumed, dir, fields string)) {
				state := filepath.Join(f.jobs, first, "state.json")
				kept := filepath.Join(t.TempDir(), "state.json")
				if err := os.Rename(state, kept); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(kept, state); err != nil {
					t.Fatal(err)
				}
			},
			want: unknown,
		},
		"no entry": {
			marker: moved,
			set: func(t *testing.T, f *modeFixture, _ func(folder, sessionID, resumed, dir, fields string)) {
				removeJob(t, f, first)
			},
			want: unknown,
		},
		// Assumed: nobody has seen what the entry holds after a second one.
		"resumed a second time": {
			marker:  moved,
			running: thirdID,
			set: func(_ *testing.T, _ *modeFixture, entry func(folder, sessionID, resumed, dir, fields string)) {
				entry(first, modeTestSession, thirdID, "inst-mode", "")
			},
			leftID: true,
			want:   due,
		},
		// niwa resume moves niwa's records to the new id. What Claude Code
		// writes into the fresh entry after it is assumed, not measured.
		"brought back by niwa resume": {
			marker: unmoved,
			set: func(t *testing.T, f *modeFixture, entry func(folder, sessionID, resumed, dir, fields string)) {
				nameInstance(t, f, resumeOtherID, "inst-mode")
				if err := workspace.DeleteSessionMapping(f.root, modeTestSession); err != nil {
					t.Fatal(err)
				}
				rec, err := workspace.ReadLaunchRecordChecked(f.root, modeTestDispatch)
				if err != nil {
					t.Fatal(err)
				}
				rec.SessionID = resumeOtherID
				if err := workspace.WriteLaunchRecord(f.root, rec); err != nil {
					t.Fatal(err)
				}
				removeJob(t, f, first)
				entry(resumeOtherID[:8], resumeOtherID, "", "inst-mode", "")
			},
			leftID: true,
			want:   due,
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newModeFixture(t, "auto")
			setConfigDir(t, false)
			for _, dir := range []string{"inst-mode", "inst-other"} {
				if err := os.MkdirAll(filepath.Join(f.root, dir), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			entry := func(folder, sessionID, resumed, dir, fields string) {
				sessionsJob(t, f.jobs, folder, fmt.Sprintf(`{"sessionId":%q,"resumeSessionId":%q,"cwd":%q,"state":"failed"%s}`,
					sessionID, resumed, filepath.Join(f.root, dir), fields))
			}
			entry(first, modeTestSession, resumeOtherID, "inst-mode", "")
			if tc.set != nil {
				tc.set(t, f, entry)
			}
			running := tc.running
			if running == "" {
				running = resumeOtherID
			}
			writeUsageLimit(t, f, running, now)

			over := now.Add(observe.PersonWindow)
			want := [][]any{append([]any{running, now}, tc.want...)}
			if tc.leftID {
				want = [][]any{
					{running, now, observe.CauseUsageLimit, observe.DecisionLeave, observe.WhyUnattributedActive},
					append([]any{running, over}, tc.want...),
				}
			}
			// A decision is written again only when it changes, so the pass a
			// second before the wait is over adds no line.
			lines := passDecisionsFor(t, f, now, tc.marker, runner.Row{ID: first, SessionID: running, State: "failed"}, over.Add(-time.Second), over)
			var got [][]any
			for _, l := range lines {
				got = append(got, []any{l.Session, l.T, l.Cause, l.Decision, l.Reason})
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("decisions = %v; want %v", got, want)
			}
		})
	}
}

func removeJob(t *testing.T, f *modeFixture, folder string) {
	t.Helper()
	if err := os.RemoveAll(filepath.Join(f.jobs, folder)); err != nil {
		t.Fatal(err)
	}
}

// nameInstance has niwa's records name the instance dir for the session id.
func nameInstance(t *testing.T, f *modeFixture, id, dir string) {
	t.Helper()
	sessionsMapping(t, f.root, workspace.SessionMapping{
		SessionID: id, DispatchID: modeTestDispatch, InstanceName: dir, InstancePath: filepath.Join(f.root, dir),
		Agent: "claude", Created: modeTestWrittenAt, Origin: workspace.MappingOriginDispatch, DispatchMode: "auto",
	})
}
