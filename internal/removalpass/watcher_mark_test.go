package removalpass_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/observe/runner"
	"github.com/tsukumogami/niwa/internal/testutil/fixturews"
)

// listed is a runner that lists rows and nothing else.
type listed []runner.Row

func (l listed) List(context.Context) (runner.Listing, error) { return runner.Listing{Rows: l}, nil }
func (l listed) Version(context.Context) (string, error)      { return "2.1.332 (Claude Code)", nil }

// TestOwedWakes writes the mark by hand. Here the watcher writes it, in a pass
// that gives up on an owed wake or finds an act a restart lost. The removal
// check has to read what that pass wrote, and to let go once the session has
// had a turn.
func TestTheWatchersOwnMarkKeepsTheInstance(t *testing.T) {
	for name, k := range map[string]struct {
		row  bool
		lost bool
		why  string
		want string
	}{
		"gone":                          {false, false, observe.DropEntryGone, gaveUp},
		"stopped, and a day has passed": {true, false, observe.DropTooOld, gaveUp},
		"stopped by an act nobody saw":  {true, true, observe.DropTurnUnproven, noTurn},
	} {
		t.Run(name, func(t *testing.T) {
			ws := fixturews.New(t)
			ws.Use(t)
			c := newCut(t, ws)
			id := c.w.Stopped.ID
			c.mark(t, c.marker(id))
			before := observe.UnstickState{PendingWake: c.pending()}
			if k.lost {
				before = observe.UnstickState{InFlight: c.stopped}
			}
			c.state(t, id, before)

			var rows listed
			tree := observe.TreeReading{Tree: observe.TreeQuiet, Liveness: observe.LivenessGone}
			log := filepath.Join(t.TempDir(), "daemon.log")
			job := strings.SplitN(id, "-", 2)[0]
			writeFile(t, log, "["+c.stopped.Format("2006-01-02T15:04:05.000Z")+"] [bg] bg settled "+job+" (killed)\n")
			if k.row {
				rows = listed{{ID: job, SessionID: id, State: "stopped"}}
				tree.Liveness = ""
			}
			pass := func() {
				t.Helper()
				w := observe.NewWatcher(observe.Config{
					Home: c.w.Home, Reader: rows, PID: 77, DaemonLog: log,
					Now:        func() time.Time { return c.now },
					Transcript: func(observe.Marker) string { return c.w.TranscriptPath(c.w.Stopped) },
					Trees: func(context.Context, []observe.TreeQuery) map[string]observe.TreeReading {
						return map[string]observe.TreeReading{id: tree}
					},
				}, "v")
				if err := w.Pass(context.Background()); err != nil {
					t.Fatal(err)
				}
			}
			pass()
			st, err := observe.ReadUnstickState(c.w.Home, id)
			if err != nil {
				t.Fatal(err)
			}
			if d := st.DroppedWake; d == nil || d.Why != k.why || d.TurnID != "call-1" || !st.InFlight.IsZero() || st.PendingWake != nil {
				t.Fatalf("state = %+v, want only a mark on call-1 with %s", st, k.why)
			}
			if keeps := c.keeps(t); len(keeps) != 1 || !strings.Contains(keeps[0].Evidence, k.want) {
				t.Fatalf("keeps = %+v, want one: %s", keeps, k.want)
			}

			c.transcript(t, id, c.laterTurn(t))
			if keeps := c.keeps(t); len(keeps) != 0 {
				t.Fatalf("keeps = %+v after a turn, want none", keeps)
			}
			pass()
			if st, err = observe.ReadUnstickState(c.w.Home, id); err != nil || st.DroppedWake != nil {
				t.Fatalf("state = %+v, %v after a turn, want no mark", st, err)
			}
			_, err = os.Stat(hostdir.ObserverWatchedDir(c.w.Home) + "/" + id + ".json")
			if gone := errors.Is(err, fs.ErrNotExist); gone == k.row {
				t.Errorf("the marker is gone = %v, want %v", gone, !k.row)
			}
		})
	}
}
