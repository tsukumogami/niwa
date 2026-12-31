package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/observe/runner"
)

// watchStops puts n stopped sessions beside the fixture's session on a dialog,
// under a new watcher, and returns their ids, which come before the dialog's
// in marker order.
func (f *answerFixture) watchStops(tb testing.TB, n int) []string {
	tb.Helper()
	cfg := f.config()
	rows := []runner.Row{{ID: answerTestSession[:8], SessionID: answerTestSession, PID: 4243, Status: "waiting", State: "working", WaitingFor: f.waitingFor}}
	trees := map[string]observe.TreeReading{}
	var ids []string
	for i := range n {
		id := fmt.Sprintf("0%07d-2222-4111-8111-111111111111", i)
		ids = append(ids, id)
		rows = append(rows, runner.Row{ID: id[:8], SessionID: id, State: "failed"})
		trees[id] = observe.TreeReading{Tree: observe.TreeQuiet, Process: observe.ProcessGone}
		if err := os.WriteFile(sessionattach.TranscriptPath(f.home, f.inst, id), []byte(`{"type":"user","message":{"role":"user","content":"go"}}`+"\n"), 0o600); err != nil {
			tb.Fatal(err)
		}
		m := observe.Marker{SessionID: id, DispatchID: "d-" + id[:8], WorkspaceRoot: f.root, Instance: f.inst, DispatchedAt: f.now().Add(-time.Hour)}
		if err := observe.WriteMarker(hostdir.ObserverWatchedDir(f.home), m); err != nil {
			tb.Fatal(err)
		}
	}
	cfg.Reader = listingRunner{runner.Listing{Rows: rows}}
	cfg.Trees = func(context.Context, []observe.TreeQuery) map[string]observe.TreeReading { return trees }
	cfg.BringBackFacts = cfg.Facts
	cfg.StopFacts = func(observe.Marker, time.Time) observe.StopFacts {
		return observe.StopFacts{StopNote: observe.NoteFact{Kind: observe.NoteNone}, Over: observe.OverNo, WakeRecord: observe.WakeFact{Known: true}}
	}
	f.w = observe.NewWatcher(cfg, "v")
	return ids
}

// TestStopsThePassHasNoTimeForKeepTheirLine runs ten passes over more stopped
// sessions than the pass's answer budget can ask the mode command about, with
// a session on a dialog beside them. Nothing about any of them changes, so
// each stop has the line of its first answer, and before it at most one that
// says it couldn't be asked. The dialog is asked first on every pass.
func TestStopsThePassHasNoTimeForKeepTheirLine(t *testing.T) {
	const stops, perPass, passes = 7, 3, 10
	f := newAnswerFixture(t, "")
	cmd := f.script(t, "mode.sh", `echo "$NIWA_SESSION_ID" >> .niwa/answers/sessions`+"\n"+modeAnswerScript(`"answer":"interactive"`))
	f.writeConfig(t, answersTable("mode", cmd, "final_say = true", `timeout = "10s"`))
	costEachRun(t, answerPassBudget/perPass)
	f.asksStops = true
	ids := f.watchStops(t, stops)

	answered := map[string]bool{}
	for n := range passes {
		f.pass(t)
		path := filepath.Join(f.root, ".niwa", "answers", "sessions")
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(path)
		asked := strings.Fields(string(data))
		if len(asked) != perPass || asked[0] != answerTestSession {
			t.Fatalf("pass %d asked about %v, want %d with the dialog's session first", n+1, asked, perPass)
		}
		for _, id := range asked[1:] {
			answered[id] = true
		}
	}
	for _, id := range ids {
		if !answered[id] {
			t.Errorf("%s was never asked about", id)
		}
		var words []string
		for _, l := range f.linesFor(t, id) {
			words = append(words, fmt.Sprintf("%v/%v", l["decision"], l["reason"]))
		}
		if !slices.Equal(words, []string{"leave/interactive"}) && !slices.Equal(words, []string{"cant-tell/answer-timeout", "leave/interactive"}) {
			t.Errorf("%s has the lines %v", id, words)
		}
	}
}

// BenchmarkStopsWithAModeCommand times a pass over 50 stopped sessions in a
// workspace with no mode command, and in one whose command has final_say and
// answers at once: a process started for each stop, on every pass.
func BenchmarkStopsWithAModeCommand(b *testing.B) {
	for _, final := range []bool{false, true} {
		b.Run(fmt.Sprintf("final_say=%v", final), func(b *testing.B) {
			f := newAnswerFixture(b, "")
			if final {
				f.writeConfig(b, modeFinalSay(f.script(b, "mode.sh", modeAnswerScript(`"answer":"interactive"`))))
			}
			f.asksStops = true
			f.watchStops(b, 50)
			for b.Loop() {
				if err := f.w.Pass(context.Background()); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
