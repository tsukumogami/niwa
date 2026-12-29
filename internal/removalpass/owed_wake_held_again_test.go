package removalpass

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/observe/runner"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// oneListing is a runner that lists rows and nothing else.
type oneListing []runner.Row

func (l oneListing) List(context.Context) (runner.Listing, error) {
	return runner.Listing{Rows: l}, nil
}
func (l oneListing) Version(context.Context) (string, error) { return "2.1.332 (Claude Code)", nil }

// A program lets a session go, somebody resumes it, the watcher stops it in the
// middle of a turn, and the program takes its hold again before the wake went
// out. The watcher then gives the wake up, for a session it finds running or
// doesn't find at all, and leaves a mark. The instance has to stay for that mark
// once the second hold has ended too.
//
// The registrations, the ends of the hold and the watcher's passes are the real
// ones. No call composes a registered session's launch yet, so its launch record
// is written by hand, and so are the lines of the resumed turn and the start of
// the watcher's act, which would need a Claude Code to run.
func TestOwedWake_OfASessionHeldAgain(t *testing.T) {
	for name, k := range map[string]struct {
		rows oneListing
		tree observe.TreeReading
		why  string
	}{
		"running in the program": {oneListing{{ID: heldSession[:8], SessionID: heldSession, PID: 4242, Status: "busy", State: "working"}},
			observe.TreeReading{}, observe.DropNotStopped},
		"not in the listing": {nil,
			observe.TreeReading{Tree: observe.TreeQuiet, Liveness: observe.LivenessGone}, observe.DropEntryGone},
	} {
		t.Run(name, func(t *testing.T) {
			f := newHeldFixture(t)
			swap(t, &launchreg.ListProcesses, func(context.Context, string) *removal.Listing { return &removal.Listing{} })
			key, err := launchreg.NewCallerKey()
			must(t, err)
			register := func() {
				t.Helper()
				must(t, launchreg.Register(t.Context(), launchreg.Registering{Root: f.root, Instance: f.instance, SessionID: heldSession,
					DispatchID: heldDispatch, CallerKey: key, Agent: "claude", Program: "a.program", CopyID: "copy-1"}))
			}
			letGo := func() {
				t.Helper()
				must(t, launchreg.EndHold(t.Context(), launchreg.Ending{
					Root: f.root, Instance: f.instance, SessionID: heldSession, Program: "a.program", CopyID: "copy-1", ClaudeDir: f.claude}))
			}
			state := func() observe.UnstickState {
				t.Helper()
				st, err := observe.ReadUnstickState(f.home(), heldSession)
				must(t, err)
				return st
			}

			register()
			must(t, workspace.WriteLaunchRecord(f.root, workspace.LaunchRecord{
				DispatchID: heldDispatch, SessionID: heldSession, Agent: "claude", InstanceName: filepath.Base(f.instance), WrittenAt: f.made}))
			letGo()

			// Resumed, and in the middle of a tool call when the watcher's act
			// began. That watcher ended before it wrote what came of the act.
			began := f.made.Add(-time.Hour).UTC().Truncate(time.Second)
			path := sessionlist.TranscriptPath(f.home(), f.instance, heldSession, heldSession)
			cut := `{"type":"assistant","uuid":"call-1","cwd":"` + f.instance + `","timestamp":"` + began.Add(-time.Minute).Format(time.RFC3339) +
				`","message":{"role":"assistant","model":"a-model","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{}}]}}` + "\n"
			must(t, os.MkdirAll(filepath.Dir(path), 0o700))
			must(t, os.WriteFile(path, []byte(cut), 0o600))
			f.mark(t, f.instance)
			must(t, observe.WriteUnstickState(f.home(), heldSession, observe.UnstickState{InFlight: began, Updated: began}))
			log := filepath.Join(filepath.Dir(f.root), "daemon.log")
			must(t, os.WriteFile(log, []byte("["+began.Format("2006-01-02T15:04:05.000Z")+"] [bg] bg settled "+heldSession[:8]+" (killed)\n"), 0o600))
			watch := func(rows oneListing, tree observe.TreeReading) {
				t.Helper()
				w := observe.NewWatcher(observe.Config{
					Home: f.home(), Reader: rows, PID: 77, DaemonLog: log,
					Now:        func() time.Time { return f.made },
					Transcript: func(observe.Marker) string { return path },
					Trees: func(context.Context, []observe.TreeQuery) map[string]observe.TreeReading {
						return map[string]observe.TreeReading{heldSession: tree}
					},
					StopFacts: func(observe.Marker, time.Time) observe.StopFacts {
						return observe.StopFacts{StopNote: observe.NoteFact{Kind: observe.NoteRetask, WrittenAt: began, ByObserver: true}}
					},
				}, "v")
				must(t, w.Pass(t.Context()))
			}
			watch(oneListing{{ID: heldSession[:8], SessionID: heldSession, State: "stopped"}}, observe.TreeReading{Tree: observe.TreeQuiet})
			if st := state(); st.PendingWake == nil || st.PendingWake.TurnID != "call-1" || st.DroppedWake != nil {
				t.Fatalf("after the stop the state is %+v; want a wake owed since call-1", st)
			}
			f.assertOwed(t, f.instance)

			// Held again, and only then does the watcher look again.
			register()
			if h, err := launchreg.ReadHolder(f.root, heldSession); err != nil || !h.Holds() {
				t.Fatalf("the second registration doesn't hold: %+v, %v", h, err)
			}
			watch(k.rows, k.tree)
			if st := state(); st.PendingWake != nil || st.DroppedWake == nil || st.DroppedWake.Why != k.why || st.DroppedWake.TurnID != "call-1" {
				t.Fatalf("held again, the state is %+v; want only a mark on call-1 with %s", st, k.why)
			}

			kept := func(when string) {
				t.Helper()
				got := OwedWakeItems(f.root, f.instance)
				if len(got) != 1 || got[0].Check != removal.CheckHold || !strings.Contains(got[0].Reason, heldSession) ||
					!strings.Contains(got[0].Reason, "gave up on waking it") {
					t.Errorf("%s the instance is kept for %+v; want the wake niwa gave up on", when, got)
				}
			}
			kept("held again,")
			letGo()
			kept("let go again,")
			late := f.made.Add(100 * time.Hour)
			if _, out := f.pass(t, PassActAll, late); !f.there(t, f.instance) {
				t.Fatalf("the pass took the instance:\n%s", out)
			}

			// Nothing but the mark kept it.
			must(t, observe.RemoveUnstickState(f.home(), heldSession))
			must(t, observe.RemoveMarker(hostdir.ObserverWatchedDir(f.home()), heldSession))
			if _, out := f.pass(t, PassActAll, late); f.there(t, f.instance) {
				t.Errorf("with no mark the pass kept the instance:\n%s", out)
			}
		})
	}
}
