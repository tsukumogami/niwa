package removalpass

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Owed wakes beside what else happens to an instance: a program registers and
// ends its hold, a caller outside the pass judges it, somebody renames its
// folder. Every home and instance is the test's own.

const owedAWake = "still owes it a wake"

func (f *heldFixture) home() string { return filepath.Dir(f.claude) }

// owe makes the session one niwa stopped in the middle of a tool call in the
// instance at dir and still owes a wake.
func (f *heldFixture) owe(t *testing.T, dir string) {
	t.Helper()
	stopped := f.made.Add(-90 * time.Hour).UTC().Truncate(time.Second)
	path := sessionlist.TranscriptPath(f.home(), dir, heldSession, heldSession)
	must(t, os.MkdirAll(filepath.Dir(path), 0o700))
	must(t, os.WriteFile(path, []byte(`{"type":"assistant","uuid":"call-1","cwd":"`+dir+`","timestamp":"`+stopped.Add(-time.Minute).Format(time.RFC3339)+
		`","message":{"role":"assistant","model":"a-model","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{}}]}}`+"\n"), 0o600))
	must(t, hostdir.EnsureObserverTree(f.home()))
	must(t, observe.WriteUnstickState(f.home(), heldSession, observe.UnstickState{
		PendingWake: &observe.PendingWake{StoppedAt: stopped, TurnID: "call-1"}, Updated: stopped}))
}

// mark writes the watcher's marker of the session in the instance at dir.
func (f *heldFixture) mark(t *testing.T, dir string) {
	t.Helper()
	must(t, hostdir.EnsureObserverTree(f.home()))
	must(t, observe.WriteMarker(hostdir.ObserverWatchedDir(f.home()), observe.Marker{
		SessionID: heldSession, DispatchID: heldDispatch, WorkspaceRoot: f.root, Instance: dir, DispatchedAt: f.made}))
}

// assertOwed checks that the instance at dir is kept for the session's wake
// alone.
func (f *heldFixture) assertOwed(t *testing.T, dir string) {
	t.Helper()
	got := OwedWakeItems(f.root, dir)
	if len(got) != 1 || got[0].Check != removal.CheckHold || !strings.Contains(got[0].Reason, heldSession) || !strings.Contains(got[0].Reason, owedAWake) {
		t.Errorf("%s is kept for %+v; want the wake of session %s", filepath.Base(dir), got, heldSession)
	}
}

func (f *heldFixture) assertFree(t *testing.T, dir string) {
	t.Helper()
	if got := OwedWakeItems(f.root, dir); len(got) != 0 {
		t.Errorf("%s is kept for %+v; want nothing owed", filepath.Base(dir), got)
	}
}

// A program ends its hold and registers the same session in another instance.
// The wake is owed for work in the first one, which nothing but the transcript
// names any more when the watcher keeps no marker.
func TestOwedWake_OfASessionRegisteredElsewhere(t *testing.T) {
	for name, marked := range map[string]bool{"with the watcher's marker": true, "without a marker": false} {
		t.Run(name, func(t *testing.T) {
			f := newHeldFixture(t)
			swap(t, &launchreg.ListProcesses, func(context.Context, string) *removal.Listing { return &removal.Listing{} })
			key, err := launchreg.NewCallerKey()
			must(t, err)
			r := launchreg.Registering{Root: f.root, Instance: f.instance, SessionID: heldSession, DispatchID: heldDispatch,
				CallerKey: key, Agent: "claude", Program: "a.program", CopyID: "copy-1"}
			must(t, launchreg.Register(t.Context(), r))
			f.owe(t, f.instance)
			if marked {
				f.mark(t, f.instance)
			}
			must(t, launchreg.EndHold(t.Context(), launchreg.Ending{
				Root: f.root, Instance: f.instance, SessionID: heldSession, Program: "a.program", CopyID: "copy-1", ClaudeDir: f.claude}))
			f.assertOwed(t, f.instance)

			r.Instance, r.DispatchID = f.addInstance(t, "ws+b-bbbbbbbb", otherDispatch), otherDispatch
			must(t, launchreg.Register(t.Context(), r))
			f.assertOwed(t, f.instance)

			must(t, observe.RemoveUnstickState(f.home(), heldSession))
			f.assertFree(t, f.instance)
		})
	}
}

// A program composes the launch of the session it holds, and the session is owed
// a wake once the hold has ended. The passes are real ones: the hold keeps the
// instance, then the wake alone does, and then nothing. A session mapping can be
// gone, and the launch record is then the only one that names the instance.
func TestOwedWake_OfAComposedSession(t *testing.T) {
	for name, mapped := range map[string]bool{"with its mapping": true, "with its launch record alone": false} {
		t.Run(name, func(t *testing.T) {
			f := newHeldFixture(t)
			swap(t, &launchreg.ListProcesses, func(context.Context, string) *removal.Listing { return &removal.Listing{} })
			// A program's instance has no authority record before its launch is composed.
			must(t, os.Remove(workspace.AuthorityRecordPath(f.instance)))
			key, err := launchreg.NewCallerKey()
			must(t, err)
			must(t, launchreg.Register(t.Context(), launchreg.Registering{Root: f.root, Instance: f.instance, SessionID: heldSession,
				DispatchID: heldDispatch, CallerKey: key, Agent: "claude", Program: "a.program", CopyID: "copy-1"}))
			must(t, launchreg.Compose(t.Context(), launchreg.Composing{Root: f.root, Instance: f.instance, SessionID: heldSession, DispatchID: heldDispatch,
				Launch: workspace.LaunchRecord{Schema: workspace.LaunchRecordSchema, Agent: "claude", Settings: "{}", Env: map[string]string{}}}))
			f.owe(t, f.instance)
			if !mapped {
				must(t, workspace.DeleteSessionMapping(f.root, heldSession))
				f.leaveTranscriptElsewhere(t)
			}
			// kept runs a pass and checks that it leaves the instance, for this reason.
			kept := func(why string, never string) {
				t.Helper()
				if _, said := f.pass(t, PassActAll, f.pastTheWait()); !f.there(t, f.instance) || !strings.Contains(said, why) || strings.Contains(said, never) {
					t.Fatalf("the instance is there: %v; want it kept because %q, and not because %q:\n%s", f.there(t, f.instance), why, never, said)
				}
			}
			kept("a.program", owedAWake)

			must(t, launchreg.EndHold(t.Context(), launchreg.Ending{
				Root: f.root, Instance: f.instance, SessionID: heldSession, Program: "a.program", CopyID: "copy-1", ClaudeDir: f.claude}))
			f.assertOwed(t, f.instance)
			kept(owedAWake, "a.program")

			must(t, observe.RemoveUnstickState(f.home(), heldSession))
			if _, said := f.pass(t, PassActAll, f.pastTheWait()); f.there(t, f.instance) {
				t.Errorf("with nothing owed the instance is still there:\n%s", said)
			}
		})
	}
}

// The rule a failed dispatch's rollback and the watch's two removals share keeps
// the instance too, whether or not a mapping names the session.
func TestOwedWake_InJudgeByRule(t *testing.T) {
	for name, mapped := range map[string]bool{"mapped": true, "not mapped": false} {
		t.Run(name, func(t *testing.T) {
			f := newHeldFixture(t)
			if mapped {
				f.mapSession(t, f.instance, heldSession, heldDispatch)
			}
			ask := func() removal.Verdict {
				t.Helper()
				v, unasked := JudgeByRule(t.Context(), f.root, RollbackUnit{InstancePath: f.instance, Liveness: removal.LivenessGone},
					func() (string, error) { return filepath.Join(f.claude, "jobs"), nil }, io.Discard)
				if unasked != "" {
					t.Fatalf("the rule wasn't asked: %s", unasked)
				}
				return v
			}
			f.owe(t, f.instance)
			if v := ask(); v.Kind != removal.Keep || len(v.Checks) != 1 || v.Checks[0].Name != removal.CheckHold ||
				!strings.Contains(v.Checks[0].Evidence, heldSession) || !strings.Contains(v.Checks[0].Evidence, owedAWake) {
				t.Errorf("the verdict is %+v; want the wake's keep alone", v)
			}
			must(t, observe.RemoveUnstickState(f.home(), heldSession))
			if v := ask(); v.Kind != removal.Reap {
				t.Errorf("with nothing owed the verdict is %+v; want the instance let go", v)
			}
		})
	}
}

// Somebody renames an instance's folder. What names the session's instance still
// has the old path, and so does the instance's own state until the next apply.
func TestOwedWake_OfARenamedInstance(t *testing.T) {
	for name, record := range map[string]func(t *testing.T, f *heldFixture){
		"a marker":        func(t *testing.T, f *heldFixture) { f.mark(t, f.instance) },
		"a mapping":       func(t *testing.T, f *heldFixture) { f.mapSession(t, f.instance, heldSession, heldDispatch) },
		"the transcript":  func(*testing.T, *heldFixture) {},
		"a launch record": func(t *testing.T, f *heldFixture) { f.launchedOnly(t) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newHeldFixture(t)
			other := f.addInstance(t, "ws+b-bbbbbbbb", otherDispatch)
			f.owe(t, f.instance)
			record(t, f)
			f.assertOwed(t, f.instance)

			moved := filepath.Join(f.root, "renamed")
			must(t, os.Rename(f.instance, moved))
			f.assertOwed(t, moved)
			f.assertFree(t, other)

			must(t, observe.RemoveUnstickState(f.home(), heldSession))
			f.assertFree(t, moved)
		})
	}
}

// launchedOnly leaves a launch record as the only one that names the session's
// instance: its transcript names a folder outside the workspace.
func (f *heldFixture) launchedOnly(t *testing.T) {
	t.Helper()
	must(t, workspace.WriteLaunchRecord(f.root, workspace.LaunchRecord{
		DispatchID: heldDispatch, SessionID: heldSession, Agent: "claude", InstanceName: filepath.Base(f.instance), WrittenAt: f.made}))
	f.leaveTranscriptElsewhere(t)
}

// leaveTranscriptElsewhere has the session's transcript name a folder outside the
// workspace in place of the instance.
func (f *heldFixture) leaveTranscriptElsewhere(t *testing.T) {
	t.Helper()
	from := sessionlist.TranscriptPath(f.home(), f.instance, heldSession, heldSession)
	data, err := os.ReadFile(from)
	must(t, err)
	elsewhere := filepath.Join(f.home(), "elsewhere")
	to := sessionlist.TranscriptPath(f.home(), elsewhere, heldSession, heldSession)
	must(t, os.MkdirAll(filepath.Dir(to), 0o700))
	must(t, os.WriteFile(to, []byte(strings.ReplaceAll(string(data), f.instance, elsewhere)), 0o600))
	must(t, os.Remove(from))
}
