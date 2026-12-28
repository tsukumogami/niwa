package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	rekeyOtherDispatch = "66666666-6666-4666-8666-666666666666"
	rekeyOtherSession  = "77777777-7777-4777-8777-777777777777"
	rekeyThirdSession  = "88888888-8888-4888-8888-888888888888"
)

// rekeyFixture is a dispatched session whose resume Claude Code reports under
// lifecycleNewID, with every launch counted.
type rekeyFixture struct {
	*resumeFixture
	launches [][]string
}

func newRekeyFixture(t *testing.T) *rekeyFixture {
	t.Helper()
	f := &rekeyFixture{resumeFixture: newLifecycleResumeFixture(t)}
	f.writeTranscript(t, lifecycleNewID)
	noProcessBehindPIDs(t)
	captureAs(t, lifecycleNewID)
	prev := resumeLaunchFunc
	resumeLaunchFunc = func(_ context.Context, _ string, args []string, _ string, _ []string) error {
		f.launches = append(f.launches, args)
		return nil
	}
	t.Cleanup(func() { resumeLaunchFunc = prev })
	return f
}

// runsNow lists id as a running session in the instance, and nothing else.
func (f *rekeyFixture) runsNow(id string) {
	f.sessions = []removalpass.ClaudeSessionRow{{ID: id[:8], SessionID: id, Cwd: f.instancePath(), PID: 4242, Status: "busy"}}
}

func (f *rekeyFixture) mapping(id, dispatch string) workspace.SessionMapping {
	return workspace.SessionMapping{
		SessionID: id, InstanceName: resumeTestInstance, InstancePath: f.instancePath(),
		Agent: string(agent.AgentClaude), Ephemeral: true, Origin: workspace.MappingOriginDispatch,
		Handle: id[:8], DispatchID: dispatch, Created: time.Now().UTC().Truncate(time.Second),
	}
}

func (f *rekeyFixture) writeMapping(t *testing.T, id, dispatch string) {
	t.Helper()
	if err := workspace.WriteSessionMapping(f.root, f.mapping(id, dispatch)); err != nil {
		t.Fatal(err)
	}
}

func (f *rekeyFixture) mapped(id string) bool {
	_, err := workspace.ReadSessionMapping(f.root, id)
	return err == nil
}

func (f *rekeyFixture) launchRecordID(t *testing.T) string {
	t.Helper()
	rec, err := workspace.ReadLaunchRecord(f.root, resumeTestDispatchID)
	if err != nil {
		t.Fatal(err)
	}
	return rec.SessionID
}

type rekeyStop struct {
	name string
	step func(t *testing.T, f *rekeyFixture)
	// moved is set once the new id's session record is written: from there
	// on the next resume finishes the move.
	moved bool
}

// afterNewRecord names the first stop the next resume can finish.
const afterNewRecord = "after the new session record"

// rekeyStops are the points a move to a new id can stop at, in the order of
// its writes. Each does the one write that comes before its point, so a stop
// is every step up to it.
var rekeyStops = []rekeyStop{
	{name: "after the launch", step: func(*testing.T, *rekeyFixture) {}},
	{name: "after the state file", step: func(t *testing.T, f *rekeyFixture) {
		if err := workspace.MoveSessionState(t.Context(), f.root, resumeTestSessionID, lifecycleNewID, "test"); err != nil {
			t.Fatal(err)
		}
	}},
	{name: afterNewRecord, moved: true, step: func(t *testing.T, f *rekeyFixture) {
		f.writeMapping(t, lifecycleNewID, resumeTestDispatchID)
	}},
	{name: "after the hold", moved: true, step: func(t *testing.T, f *rekeyFixture) {
		if _, err := workspace.MoveHoldLocked(t.Context(), f.root, resumeTestSessionID, lifecycleNewID, "test"); err != nil {
			t.Fatal(err)
		}
	}},
	{name: "after the old session record", moved: true, step: func(t *testing.T, f *rekeyFixture) {
		if err := workspace.DeleteSessionMapping(f.root, resumeTestSessionID); err != nil {
			t.Fatal(err)
		}
	}},
}

// stopAt leaves the records as a resume stopped at the named point does.
func (f *rekeyFixture) stopAt(t *testing.T, name string) {
	t.Helper()
	n := slices.IndexFunc(rekeyStops, func(s rekeyStop) bool { return s.name == name })
	if n < 0 {
		t.Fatalf("no stop named %q", name)
	}
	f.writeMapping(t, resumeTestSessionID, resumeTestDispatchID)
	seedSessionState(t, f.root, resumeTestSessionID)
	for _, s := range rekeyStops[:n+1] {
		s.step(t, f)
	}
}

var rekeyTargets = []struct{ name, arg string }{
	{"old id", resumeTestSessionID},
	{"instance name", resumeTestInstance},
}

// refusesRunning runs a resume of arg and fails the test when it launched
// anything or didn't refuse. It returns the refusal's document.
func (f *rekeyFixture) refusesRunning(t *testing.T, arg string) (reason, detail string) {
	t.Helper()
	before := len(f.launches)
	stdout, stderr, err := runResumeJSON(t, arg)
	if len(f.launches) != before {
		t.Fatalf("resume launches the session again beside the running one\nstderr:\n%s", stderr)
	}
	if err == nil {
		t.Fatalf("resume of a running session didn't refuse: %s", stdout)
	}
	doc := decodeRefusal(t, []byte(stdout))
	return doc.Reason, doc.Detail
}

// settled fails the test unless every record is on the new id alone.
func (f *rekeyFixture) settled(t *testing.T) {
	t.Helper()
	if got := f.launchRecordID(t); got != lifecycleNewID {
		t.Errorf("the launch record names %s, want %s", got, lifecycleNewID)
	}
	if f.mapped(resumeTestSessionID) || !f.mapped(lifecycleNewID) {
		t.Errorf("session records: old %v, new %v, want the new one alone", f.mapped(resumeTestSessionID), f.mapped(lifecycleNewID))
	}
	nothingUnder(t, f.root, resumeTestSessionID)
}

// A move stopped after any one of its writes leaves records from which the
// next resume, by the old id or the instance name, finds the session that
// runs and starts nothing.
func TestRekeyStopStartsNoCopy(t *testing.T) {
	for n, stop := range rekeyStops {
		for _, target := range rekeyTargets {
			t.Run(stop.name+", by "+target.name, func(t *testing.T) {
				f := newRekeyFixture(t)
				f.stopAt(t, rekeyStops[n].name)
				f.runsNow(lifecycleNewID)

				reason, detail := f.refusesRunning(t, target.arg)
				if !stop.moved {
					if reason != retaskStraySession || !strings.Contains(detail, lifecycleNewID[:8]) {
						t.Errorf("refusal %q: %s, want %s naming the running session", reason, detail, retaskStraySession)
					}
					return
				}
				if !strings.Contains(detail, "finished moving") || !strings.Contains(detail, "running") {
					t.Errorf("the refusal doesn't say both that the records were repaired and that the session runs: %s", detail)
				}
				if strings.Contains(detail, "niwa retask "+resumeTestSessionID) {
					t.Errorf("the refusal names the old id in a command, which no longer resolves: %s", detail)
				}
				f.settled(t)
				if _, err := workspace.ReadHold(f.root, lifecycleNewID); err != nil {
					t.Errorf("the hold didn't follow the session: %v", err)
				}
			})
		}
	}
}

// listJobNow lists the session under its new id, idle in process pid or, with
// 0, with no process, and writes its job entry with the given state. It
// returns the job entry's path.
func (f *rekeyFixture) listJobNow(t *testing.T, state string, pid int) string {
	t.Helper()
	row := removalpass.ClaudeSessionRow{ID: lifecycleNewID[:8], SessionID: lifecycleNewID, Cwd: f.instancePath()}
	if pid > 0 {
		row.PID, row.Status = pid, "idle"
	}
	f.sessions = []removalpass.ClaudeSessionRow{row}
	doc, err := json.Marshal(map[string]any{
		"sessionId": lifecycleNewID, "cwd": f.instancePath(),
		"state": state, "tempo": "idle", "respawnFlags": recordRespawn(f.record()),
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "jobs", lifecycleNewID[:8], "state.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, doc, 0o600); err != nil {
		t.Fatal(err)
	}
	prev := retaskClaudeVersionFunc
	retaskClaudeVersionFunc = func(context.Context, string) (string, error) { return "2.1.400 (Claude Code)", nil }
	t.Cleanup(func() { retaskClaudeVersionFunc = prev })
	return path
}

// A resume that has just finished a move judges the session under its new id:
// it names niwa retask, by the instance, when retask would take the session
// there, and gives retask's reason when it wouldn't. Either way the refusal
// opens with what was finished, and nothing is launched, stopped or removed.
func TestRekeySettledRefusalAsksRetaskAboutTheNewID(t *testing.T) {
	const neither = "niwa retask doesn't take the session as it is now either: "
	for _, worker := range []struct {
		name, state, own string
		pid              int
	}{
		{name: "running", state: "done", pid: 4242, own: "still running"},
		{name: "stopped and listed", state: "stopped", own: "still lists the job entry of session " + lifecycleNewID},
	} {
		for _, c := range []struct {
			name string
			// why is in retask's reason, empty when retask takes the session.
			why  string
			hold bool
			mod  func(t *testing.T, f *rekeyFixture, job string)
		}{
			{name: "taken"},
			{name: "on hold", hold: true, why: "niwa wait clear --session " + lifecycleNewID},
			{name: "job state unreadable", why: "job state of session " + lifecycleNewID, mod: func(t *testing.T, _ *rekeyFixture, job string) {
				if err := os.WriteFile(job, []byte("{"), 0o600); err != nil {
					t.Fatal(err)
				}
			}},
			{name: "beside a stopped stray", why: "99999999", mod: func(_ *testing.T, f *rekeyFixture, _ string) {
				f.sessions = append(f.sessions, removalpass.ClaudeSessionRow{ID: "99999999", SessionID: rekeyThirdSession, Cwd: f.instancePath()})
			}},
		} {
			for _, target := range rekeyTargets {
				t.Run(worker.name+", "+c.name+", by "+target.name, func(t *testing.T) {
					f := newRekeyFixture(t)
					f.stopAt(t, afterNewRecord)
					if !c.hold {
						if _, err := workspace.RemoveHold(f.root, resumeTestSessionID); err != nil {
							t.Fatal(err)
						}
					}
					job := f.listJobNow(t, worker.state, worker.pid)
					if c.mod != nil {
						c.mod(t, f, job)
					}
					before, err := os.ReadFile(job)
					if err != nil {
						t.Fatal(err)
					}
					acted := countStopsAndRemovals(t)

					reason, detail := f.refusesRunning(t, target.arg)
					if reason != "failed" {
						t.Errorf("reason %q, want failed", reason)
					}
					note := "niwa finished moving session " + resumeTestSessionID + "'s records to " + lifecycleNewID
					if !strings.HasPrefix(detail, note) || strings.Count(detail, note) != 1 {
						t.Errorf("the refusal doesn't open with the finished move, once: %s", detail)
					}
					if !strings.Contains(detail, worker.own) {
						t.Errorf("the refusal doesn't say %q: %s", worker.own, detail)
					}
					// Past the note, nothing names the old id.
					if strings.Count(detail, resumeTestSessionID) != 1 {
						t.Errorf("the refusal names the old id past the note: %s", detail)
					}
					sends := strings.Contains(detail, "with niwa retask "+resumeTestInstance+" <prompt>")
					_, why, refused := strings.Cut(detail, neither)
					if c.why == "" && (!sends || refused) {
						t.Errorf("retask takes the session, and the refusal doesn't name it by the instance: %s", detail)
					}
					if c.why != "" && (sends || !refused || !strings.Contains(why, c.why)) {
						t.Errorf("want no pointer to retask and its reason with %q: %s", c.why, detail)
					}
					if worker.pid > 0 && !strings.Contains(detail, "niwa sessions "+resumeTestInstance+" --last-message") {
						t.Errorf("the refusal doesn't name niwa sessions by the instance: %s", detail)
					}

					f.settled(t)
					if *acted != 0 || len(f.calls(t)) != 0 {
						t.Errorf("resume stopped or removed a session (%d), or ran claude: %q", *acted, f.calls(t))
					}
					if after, err := os.ReadFile(job); err != nil || string(after) != string(before) {
						t.Errorf("the job entry changed (%v): %s", err, after)
					}
				})
			}
		}
	}
}

// With the instance gone, a running session's refusal after a finished move
// opens with the note too, and sends nobody to retask.
func TestRekeySettledRunningInstanceGone(t *testing.T) {
	for _, target := range rekeyTargets {
		t.Run("by "+target.name, func(t *testing.T) {
			f := newRekeyFixture(t)
			f.stopAt(t, afterNewRecord)
			f.runsNow(lifecycleNewID)
			if err := os.RemoveAll(f.instancePath()); err != nil {
				t.Fatal(err)
			}
			_, detail := f.refusesRunning(t, target.arg)
			if !strings.HasPrefix(detail, "niwa finished moving") || !strings.Contains(detail, "its instance is gone") ||
				!strings.Contains(detail, "niwa sessions "+resumeTestInstance+" --last-message") || strings.Contains(detail, "niwa retask") {
				t.Errorf("refusal: %s", detail)
			}
			f.settled(t)
		})
	}
}

// countStopsAndRemovals counts the sessions niwa asks Claude Code to stop or
// remove, and lets none through.
func countStopsAndRemovals(t *testing.T) *int {
	t.Helper()
	n := new(int)
	prevStop, prevRemove := stopSessionFunc, removalpass.RemoveClaudeSessionFunc
	t.Cleanup(func() { stopSessionFunc, removalpass.RemoveClaudeSessionFunc = prevStop, prevRemove })
	stopSessionFunc = func(context.Context, string) error { *n++; return nil }
	removalpass.RemoveClaudeSessionFunc = func(context.Context, string) (string, error) { *n++; return "", nil }
	return n
}

// A launch record that can't be rewritten: the resume warns and says what to
// do, and the next one starts nothing, whether the write works by then or not.
func TestRekeyStopFailedLaunchRecordWrite(t *testing.T) {
	for _, target := range rekeyTargets {
		t.Run("by "+target.name, func(t *testing.T) {
			f := newRekeyFixture(t)
			prev := launchreg.WriteLaunchRecord
			t.Cleanup(func() { launchreg.WriteLaunchRecord = prev })
			launchreg.WriteLaunchRecord = func(string, workspace.LaunchRecord) error { return errors.New("no space left on device") }

			_, stderr, err := runResumeJSON(t, resumeTestInstance)
			if err != nil {
				t.Fatalf("resume: %v\n%s", err, stderr)
			}
			for _, want := range []string{"could not update the launch record", "niwa resume " + resumeTestInstance, "niwa retask refuses"} {
				if !strings.Contains(stderr, want) {
					t.Errorf("the warning doesn't say %q: %s", want, stderr)
				}
			}
			f.runsNow(lifecycleNewID)

			// Still failing: nothing starts and nothing is lost.
			f.refusesRunning(t, target.arg)
			if got := f.launchRecordID(t); got != resumeTestSessionID {
				t.Fatalf("the launch record names %s after a failed write", got)
			}
			launchreg.WriteLaunchRecord = prev
			f.refusesRunning(t, target.arg)
			f.settled(t)
		})
	}
}

// A hold that can't move stops the move there: the launch record stays on the
// old id, and the next resume starts nothing and finishes once it can.
func TestRekeyStopHoldThatCannotMove(t *testing.T) {
	f := newRekeyFixture(t)
	seedSessionState(t, f.root, resumeTestSessionID)
	if _, err := workspace.WriteHold(f.root, lifecycleNewID, "asked under the new id"); err != nil {
		t.Fatal(err)
	}
	_, stderr, err := runResumeJSON(t, resumeTestInstance)
	if err != nil {
		t.Fatalf("resume: %v\n%s", err, stderr)
	}
	if !strings.Contains(stderr, "could not move") || !strings.Contains(stderr, "niwa resume "+resumeTestInstance) {
		t.Errorf("the warning doesn't say what failed and what to do: %s", stderr)
	}
	if got := f.launchRecordID(t); got != resumeTestSessionID || !f.mapped(resumeTestSessionID) {
		t.Fatalf("the move went on past the hold: launch record %s, old record %v", got, f.mapped(resumeTestSessionID))
	}
	f.runsNow(lifecycleNewID)
	if _, detail := f.refusesRunning(t, resumeTestSessionID); !strings.Contains(detail, "niwa wait clear --session "+resumeTestSessionID) {
		t.Errorf("the refusal doesn't say how to let the move finish: %s", detail)
	}
	if _, err := workspace.RemoveHold(f.root, resumeTestSessionID); err != nil {
		t.Fatal(err)
	}
	f.refusesRunning(t, resumeTestSessionID)
	f.settled(t)
}

// A stop inside the hold's own move leaves the same hold under both ids. The
// next resume finishes it with nobody's help.
func TestRekeyStopInsideTheHoldMove(t *testing.T) {
	for _, target := range rekeyTargets {
		t.Run("by "+target.name, func(t *testing.T) {
			f := newRekeyFixture(t)
			f.stopAt(t, afterNewRecord)
			if _, err := workspace.WriteHold(f.root, resumeTestSessionID, "waits on a person"); err != nil {
				t.Fatal(err)
			}
			left, err := os.ReadFile(holdFile(f.root, resumeTestSessionID))
			if err != nil {
				t.Fatal(err)
			}
			moved := strings.ReplaceAll(string(left), resumeTestSessionID, lifecycleNewID)
			if err := os.WriteFile(holdFile(f.root, lifecycleNewID), []byte(moved), 0o600); err != nil {
				t.Fatal(err)
			}
			f.runsNow(lifecycleNewID)
			f.refusesRunning(t, target.arg)
			f.settled(t)
			if hold, err := workspace.ReadHold(f.root, lifecycleNewID); err != nil || hold.Reason != "waits on a person" {
				t.Errorf("the hold didn't stay with the session: %+v, %v", hold, err)
			}
			if _, err := os.Stat(holdFile(f.root, resumeTestSessionID)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the hold is still under the old id: %v", err)
			}
		})
	}
}

// A hold niwa can't read stops the move, and the refusal names the command
// that removes it and the id it is under.
func TestRekeyStopHoldThatCannotBeRead(t *testing.T) {
	for _, id := range []string{resumeTestSessionID, lifecycleNewID} {
		t.Run(id, func(t *testing.T) {
			f := newRekeyFixture(t)
			f.stopAt(t, afterNewRecord)
			if _, err := workspace.WriteHold(f.root, resumeTestSessionID, "waits on a person"); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(holdFile(f.root, id), []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}
			f.runsNow(lifecycleNewID)
			reason, detail := f.refusesRunning(t, resumeTestInstance)
			if reason != retaskStateUnknown || !strings.Contains(detail, "niwa wait clear --session "+id) || !strings.Contains(detail, "running now") {
				t.Errorf("reason %q, detail %s", reason, detail)
			}
			if _, err := workspace.RemoveHold(f.root, id); err != nil {
				t.Fatal(err)
			}
			f.refusesRunning(t, resumeTestInstance)
			f.settled(t)
		})
	}
}

func holdFile(root, id string) string {
	return filepath.Join(workspace.HoldDir(root), id+".json")
}

// A leftover record of another id, with the launch record's own id holding
// the state file and no session record, doesn't take the launch record over.
func TestRekeyLeftoverWithoutTheOwnRecord(t *testing.T) {
	f := newRekeyFixture(t)
	f.writeMapping(t, rekeyThirdSession, resumeTestDispatchID)
	seedSessionState(t, f.root, resumeTestSessionID)
	if _, stderr, err := runResumeJSON(t, resumeTestInstance); err != nil {
		t.Fatalf("resume: %v\n%s", err, stderr)
	}
	if len(f.launches) != 1 || !slices.Contains(f.launches[0], resumeTestSessionID) {
		t.Errorf("launches %q, want one that continues %s", f.launches, resumeTestSessionID)
	}
}

// An old session record that can't be removed stops the move there too, with
// both records left, and the next resume starts nothing.
func TestRekeyStopOldRecordThatCannotGo(t *testing.T) {
	for _, target := range rekeyTargets {
		t.Run("by "+target.name, func(t *testing.T) {
			f := newRekeyFixture(t)
			// Once the new record is written, a directory that isn't empty
			// takes the old record's place, which no file removal removes.
			old := filepath.Join(f.root, workspace.StateDir, "sessions", resumeTestSessionID+".json")
			prev := writeResumedMappingFunc
			t.Cleanup(func() { writeResumedMappingFunc = prev })
			writeResumedMappingFunc = func(root string, m workspace.SessionMapping) error {
				if err := prev(root, m); err != nil {
					return err
				}
				if err := os.Remove(old); err != nil {
					return err
				}
				return os.MkdirAll(filepath.Join(old, "in-the-way"), 0o700)
			}

			_, stderr, err := runResumeJSON(t, resumeTestInstance)
			if err != nil {
				t.Fatalf("resume: %v\n%s", err, stderr)
			}
			if !strings.Contains(stderr, "could not remove the session record") || !strings.Contains(stderr, "niwa resume "+resumeTestInstance) {
				t.Errorf("the warning doesn't say what failed and what to do: %s", stderr)
			}
			if got := f.launchRecordID(t); got != resumeTestSessionID {
				t.Fatalf("the launch record moved to %s before the old session record was gone", got)
			}
			f.runsNow(lifecycleNewID)
			f.refusesRunning(t, target.arg)
			if err := os.RemoveAll(old); err != nil {
				t.Fatal(err)
			}
			f.refusesRunning(t, target.arg)
			f.settled(t)
		})
	}
}

// A resume that couldn't confirm the new id leaves only the old records. The
// session that runs in the instance still keeps the next resume from
// launching.
func TestRekeyStopFailedCapture(t *testing.T) {
	f := newRekeyFixture(t)
	dispatchCapture = func(agentplan.SessionRecords, string, string, time.Duration, func() time.Time, time.Duration) (string, string, error) {
		return "", "", errors.New("no record appeared")
	}
	if _, stderr, err := runResumeJSON(t, resumeTestInstance); err != nil {
		t.Fatalf("resume: %v\n%s", err, stderr)
	}
	f.runsNow(lifecycleNewID)
	for _, target := range rekeyTargets {
		if reason, _ := f.refusesRunning(t, target.arg); reason != retaskStraySession {
			t.Errorf("by %s: reason %q, want %s", target.name, reason, retaskStraySession)
		}
	}
}

// A repair touches the move's own records only: another dispatch's record in
// the same instance stays as it is, and its running session doesn't count as
// this one.
func TestRekeyRepairLeavesAnotherDispatch(t *testing.T) {
	f := newRekeyFixture(t)
	f.writeMapping(t, rekeyOtherSession, rekeyOtherDispatch)
	other, err := workspace.ReadSessionMapping(f.root, rekeyOtherSession)
	if err != nil {
		t.Fatal(err)
	}
	f.stopAt(t, afterNewRecord)
	f.runsNow(rekeyOtherSession)

	// This session is stopped, so the resume repairs and continues it.
	captureAs(t, lifecycleNewID)
	_, stderr, err := runResumeJSON(t, resumeTestInstance)
	if err != nil {
		t.Fatalf("resume: %v\n%s", err, stderr)
	}
	if len(f.launches) != 1 || !slices.Contains(f.launches[0], lifecycleNewID) || slices.Contains(f.launches[0], resumeTestSessionID) {
		t.Errorf("launches %q, want one that continues %s", f.launches, lifecycleNewID)
	}
	f.settled(t)
	after, err := workspace.ReadSessionMapping(f.root, rekeyOtherSession)
	if err != nil || after != other {
		t.Errorf("the other dispatch's record is %+v (%v), want it unchanged: %+v", after, err, other)
	}
}

// With two other records of the dispatch niwa can't tell which session is
// current, so it refuses and changes nothing.
func TestRekeyTwoCandidatesRefuse(t *testing.T) {
	f := newRekeyFixture(t)
	f.stopAt(t, afterNewRecord)
	f.writeMapping(t, rekeyThirdSession, resumeTestDispatchID)
	reason, detail := f.refusesRunning(t, resumeTestInstance)
	if reason != retaskStateUnknown {
		t.Errorf("reason %q, want %s", reason, retaskStateUnknown)
	}
	for _, want := range []string{lifecycleNewID, rekeyThirdSession, "niwa sessions <id> --last-message", "niwa resume " + resumeTestInstance} {
		if !strings.Contains(detail, want) {
			t.Errorf("the refusal doesn't say %q: %s", want, detail)
		}
	}
	if !f.mapped(resumeTestSessionID) || !f.mapped(lifecycleNewID) || !f.mapped(rekeyThirdSession) || f.launchRecordID(t) != resumeTestSessionID {
		t.Error("a refused repair changed the records")
	}
}

// A record left under an older id, with the launch record on the current one,
// is not an unfinished move: the records don't go back to the older id.
func TestRekeyOlderLeftoverIsNotCurrent(t *testing.T) {
	f := newRekeyFixture(t)
	rec := f.record()
	rec.SessionID = lifecycleNewID
	f.writeRecord(t, rec)
	f.writeMapping(t, resumeTestSessionID, resumeTestDispatchID)
	f.writeMapping(t, lifecycleNewID, resumeTestDispatchID)
	seedSessionState(t, f.root, lifecycleNewID)

	if _, stderr, err := runResumeJSON(t, resumeTestInstance); err != nil {
		t.Fatalf("resume: %v\n%s", err, stderr)
	}
	if len(f.launches) != 1 || !slices.Contains(f.launches[0], lifecycleNewID) {
		t.Errorf("launches %q, want one that continues %s", f.launches, lifecycleNewID)
	}
	if got := f.launchRecordID(t); got != lifecycleNewID {
		t.Errorf("the launch record went back to %s", got)
	}
}

// Two records, neither session listed and no state file to tell them apart:
// refuse.
func TestRekeyUndecidedRefuses(t *testing.T) {
	f := newRekeyFixture(t)
	f.writeMapping(t, resumeTestSessionID, resumeTestDispatchID)
	f.writeMapping(t, lifecycleNewID, resumeTestDispatchID)
	reason, detail := f.refusesRunning(t, resumeTestInstance)
	if reason != retaskStateUnknown || !strings.Contains(detail, lifecycleNewID+".json") {
		t.Errorf("refusal %q: %s, want %s naming the records", reason, detail, retaskStateUnknown)
	}
}

// What the listing check counts: a running session niwa can't place refuses,
// a stopped entry or a session elsewhere doesn't, and a listing that can't be
// read refuses.
func TestResumeUnknownSessionInTheInstance(t *testing.T) {
	for _, c := range []struct {
		name    string
		row     removalpass.ClaudeSessionRow
		listErr error
		reason  string // empty when the resume goes on
	}{
		{name: "running in a repository of the instance", row: removalpass.ClaudeSessionRow{ID: "99999999", SessionID: rekeyThirdSession, Cwd: "/app", PID: 7}, reason: retaskStraySession},
		{name: "stopped", row: removalpass.ClaudeSessionRow{ID: "99999999", SessionID: rekeyThirdSession, Cwd: "/"}},
		{name: "running elsewhere", row: removalpass.ClaudeSessionRow{ID: "99999999", SessionID: rekeyThirdSession, Cwd: "-elsewhere", PID: 7}},
		{name: "running with no directory", row: removalpass.ClaudeSessionRow{ID: "99999999", SessionID: rekeyThirdSession, PID: 7}, reason: retaskStateUnknown},
		{name: "no listing", listErr: errors.New("claude timed out"), reason: "failed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newRekeyFixture(t)
			captureAs(t, resumeTestSessionID)
			if c.row.Cwd != "" {
				c.row.Cwd = f.instancePath() + c.row.Cwd
			}
			if c.listErr == nil {
				f.sessions = []removalpass.ClaudeSessionRow{c.row}
			}
			f.listErr = c.listErr
			if c.reason != "" {
				if reason, detail := f.refusesRunning(t, resumeTestInstance); reason != c.reason {
					t.Errorf("reason %q (%s), want %s", reason, detail, c.reason)
				}
				return
			}
			if _, stderr, err := runResumeJSON(t, resumeTestInstance); err != nil || len(f.launches) != 1 {
				t.Errorf("resume: %v, %d launches\n%s", err, len(f.launches), stderr)
			}
		})
	}
}

// A session record that names no dispatch gives a running session in the
// instance to nobody, so it blocks the resume as an unrecorded one does. One
// that names another dispatch lets it go on, and so does one whose session
// Claude Code's own record says runs under another id now.
func TestResumeRecordedSessionInTheInstance(t *testing.T) {
	for _, c := range []struct {
		name, dispatch, reason string
		// recorded is the id the session record has when it isn't the one
		// that runs.
		recorded string
	}{
		{name: "no dispatch", reason: retaskStraySession},
		{name: "another dispatch", dispatch: rekeyOtherDispatch},
		{name: "another dispatch, resumed under another id", dispatch: rekeyOtherDispatch, recorded: rekeyOtherSession},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newRekeyFixture(t)
			captureAs(t, resumeTestSessionID)
			recorded := rekeyThirdSession
			if c.recorded != "" {
				recorded = c.recorded
				job := filepath.Join(testCallerRecordsRoot(t), recorded[:8])
				if err := os.MkdirAll(job, 0o700); err != nil {
					t.Fatal(err)
				}
				state := `{"sessionId":"` + recorded + `","resumeSessionId":"` + rekeyThirdSession + `","cwd":"` + f.instancePath() + `"}`
				if err := os.WriteFile(filepath.Join(job, "state.json"), []byte(state), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			f.writeMapping(t, recorded, c.dispatch)
			f.runsNow(rekeyThirdSession)
			if c.reason != "" {
				if reason, detail := f.refusesRunning(t, resumeTestInstance); reason != c.reason {
					t.Errorf("reason %q (%s), want %s", reason, detail, c.reason)
				}
				return
			}
			if _, stderr, err := runResumeJSON(t, resumeTestInstance); err != nil || len(f.launches) != 1 {
				t.Errorf("resume: %v, %d launches\n%s", err, len(f.launches), stderr)
			}
		})
	}
}

// A launch record that moved on between its first read and the lock isn't
// moved again from what was read before.
func TestRekeyRecordChangedBeforeTheLock(t *testing.T) {
	f := newRekeyFixture(t)
	f.stopAt(t, afterNewRecord)
	stale := f.record()
	now := stale
	now.SessionID = lifecycleNewID
	f.writeRecord(t, now)
	_, settled, err := settleRekey(t.Context(), f.root, resumeTestInstance, f.instancePath(), stale)
	if settled {
		t.Error("the move was made again")
	}
	if err == nil || !strings.Contains(err.Error(), "changed session "+resumeTestSessionID+"'s launch record") || !f.mapped(resumeTestSessionID) {
		t.Errorf("want a refusal that changes nothing, got %v", err)
	}
}

// A listing that can't be read stops a repair before it changes anything.
func TestRekeyRepairNeedsTheListing(t *testing.T) {
	f := newRekeyFixture(t)
	f.stopAt(t, afterNewRecord)
	f.listErr = errors.New("claude timed out")
	f.refusesRunning(t, resumeTestInstance)
	if !f.mapped(resumeTestSessionID) || f.launchRecordID(t) != resumeTestSessionID {
		t.Error("the records changed without a listing")
	}
}

// A program can't register the old id again while a move to a new one isn't
// finished, and the next niwa resume still finishes the move.
func TestRekeyStopRegisteringTheOldID(t *testing.T) {
	for _, stop := range rekeyStops {
		if !stop.moved {
			continue
		}
		t.Run(stop.name, func(t *testing.T) {
			f := newRekeyFixture(t)
			f.stopAt(t, stop.name)
			key, err := launchreg.NewCallerKey()
			if err != nil {
				t.Fatal(err)
			}
			err = launchreg.Register(t.Context(), launchreg.Registering{
				Root: f.root, Instance: f.instancePath(), SessionID: resumeTestSessionID, DispatchID: resumeTestDispatchID,
				CallerKey: key, Agent: string(agent.AgentClaude), Program: holdTestProgram, CopyID: "copy-1",
			})
			var refusal *enginebase.Refusal
			if !errors.As(err, &refusal) || refusal.Reason != clidoc.ReasonInstanceUsed || !strings.Contains(refusal.Detail, lifecycleNewID) {
				t.Errorf("registering the old id gave %v, want %s naming %s", err, clidoc.ReasonInstanceUsed, lifecycleNewID)
			}
			if _, err := launchreg.ReadHolder(f.root, resumeTestSessionID); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the refused registration left a hold: %v", err)
			}
			f.runsNow(lifecycleNewID)
			f.refusesRunning(t, resumeTestSessionID)
			f.settled(t)
		})
	}
}

// A resume that couldn't write the launch record leaves the old id in it, so a
// change for the new one is refused. Running niwa resume again with the id the
// refusal names settles that. The new id wouldn't: no launch record names it.
func TestRekeyStopAuthorityChange(t *testing.T) {
	f := newRekeyFixture(t)
	check := func() error {
		t.Helper()
		c, err := resolveDispatchedSession(f.root, authorityChangeCommand, lifecycleNewID)
		if err != nil {
			t.Fatal(err)
		}
		return checkRecordSession(f.root, c)
	}

	write := launchreg.WriteLaunchRecord
	t.Cleanup(func() { launchreg.WriteLaunchRecord = write })
	launchreg.WriteLaunchRecord = func(string, workspace.LaunchRecord) error { return errors.New("no space left on device") }
	if _, stderr, err := runResumeJSON(t, resumeTestInstance); err != nil {
		t.Fatalf("resume: %v\n%s", err, stderr)
	}
	if err := check(); err == nil || !strings.Contains(err.Error(), "run niwa resume "+resumeTestSessionID+" again") {
		t.Errorf("after the resume: %v", err)
	}

	launchreg.WriteLaunchRecord = write
	f.runsNow(lifecycleNewID)
	f.refusesRunning(t, lifecycleNewID)
	if got := f.launchRecordID(t); got != resumeTestSessionID {
		t.Fatalf("a resume by the new id moved the record to %s", got)
	}
	f.refusesRunning(t, resumeTestSessionID)
	f.settled(t)
	if err := check(); err != nil {
		t.Errorf("after running it again: %v", err)
	}
}
