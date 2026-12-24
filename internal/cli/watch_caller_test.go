package cli

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
)

// niwa watch --once and niwa watch discard are a person's to run, and a
// schedule runs the first: an agent session is refused before either does
// anything, and anyone else runs both.

// wantPersonOnly checks err is the refusal an agent session gets.
func wantPersonOnly(t *testing.T, err error) {
	t.Helper()
	var wr *waitRefusal
	if !errors.As(err, &wr) || wr.word != clidoc.ReasonPersonOnly {
		t.Fatalf("err = %v, want a person-only refusal", err)
	}
	requireAll(t, err.Error(), "this runs in an agent session (", "from a plain terminal, outside any agent session", "nothing was ")
}

// runWatchDiscardCommand runs niwa watch discard as the flags and args give
// it.
func runWatchDiscardCommand(t *testing.T, source string, jsonOut bool, args ...string) (string, string, error) {
	t.Helper()
	prevSource, prevYes, prevJSON := watchDiscardSource, watchDiscardYes, watchDiscardJSON
	defer func() { watchDiscardSource, watchDiscardYes, watchDiscardJSON = prevSource, prevYes, prevJSON }()
	watchDiscardSource, watchDiscardYes, watchDiscardJSON = source, true, jsonOut
	cmd, out, errOut := newWatchCharCmd()
	err := runWatchDiscard(cmd, args)
	return out.String(), errOut.String(), err
}

// registerRoot puts root in the machine's registry, where a discard by name
// looks a review up.
func registerRoot(t *testing.T, root string) {
	t.Helper()
	gc, err := config.LoadGlobalConfig()
	if err != nil {
		t.Fatal(err)
	}
	gc.SetRegistryEntry("ws", config.RegistryEntry{Root: root})
	path, err := config.GlobalConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := config.SaveGlobalConfigTo(path, gc); err != nil {
		t.Fatal(err)
	}
}

func TestWatchCallers_Once(t *testing.T) {
	for _, r := range callerRows() {
		t.Run(r.name, func(t *testing.T) {
			e := newCapPassEnv(t, 1, "")
			r.become(t)
			cmd, _, errOut := newWatchCharCmd()
			err := runWatchOnce(cmd, nil)
			if !r.agent {
				if err != nil || e.launches != 1 {
					t.Errorf("err %v, %d launches; want one review\n%s", err, e.launches, errOut)
				}
				return
			}
			wantPersonOnly(t, err)
			requireAll(t, err.Error(), "or by a schedule", "nothing was staged")
		})
	}
}

func TestWatchCallers_OnceScheduled(t *testing.T) {
	for _, r := range callerRows() {
		t.Run(r.name, func(t *testing.T) {
			e := newSchedEnv(t, "")
			e.save(t)
			r.become(t)
			stdout, stderr, err := e.pass()
			if !r.agent {
				if err != nil {
					t.Fatalf("scheduled pass: %v\n%s", err, stderr)
				}
				assertStdoutLine(t, stdout, watchAdmissionStaged)
				return
			}
			wantPersonOnly(t, err)
			if e.provisions != 0 {
				t.Errorf("the refused pass made %d instances", e.provisions)
			}
		})
	}
}

func TestWatchCallers_Discard(t *testing.T) {
	for _, r := range callerRows() {
		t.Run(r.name, func(t *testing.T) {
			d := newDiscardEnv(t, threeStagedPRs())
			registerRoot(t, d.root)
			handle := d.recordFor(t, 2).Handle
			r.become(t)
			_, errOut, err := runWatchDiscardCommand(t, "", false, handle)
			if r.agent {
				wantPersonOnly(t, err)
			} else if left := d.stagedNumbers(t); err != nil || !slices.Equal(left, []int{1, 3}) {
				t.Errorf("by name: %v, staged %v\n%s", err, left, errOut)
			}
			_, errOut, err = runWatchDiscardCommand(t, "github", false)
			if r.agent {
				wantPersonOnly(t, err)
				if left := d.stagedNumbers(t); len(left) != 3 {
					t.Errorf("staged %v after a refusal, want all three", left)
				}
			} else if left := d.stagedNumbers(t); err != nil || len(left) != 0 {
				t.Errorf("by source: %v, staged %v\n%s", err, left, errOut)
			}
		})
	}
}

// A refused command calls neither GitHub nor koto nor Claude Code, waits for
// no lock and leaves every file as it was. The pass lock is held throughout: a
// command that got as far as taking it would say so instead.
func TestWatchCallers_ARefusalTouchesNothing(t *testing.T) {
	d := newDiscardEnv(t, threeStagedPRs())
	registerRoot(t, d.root)
	handle := d.recordFor(t, 2).Handle
	holdPassLock(t, d.root, time.Now())
	noGitHub(t)
	asked := stubNeedKoto(t, newFakeKoto(t).run)
	callerRow{env: map[string]string{"CLAUDECODE": "1"}, above: noAgentAbove}.become(t)

	launches, provisions := d.launches, d.provisions
	dirs := []string{d.root, watchPassHome(t)}
	before := treeOf(t, dirs)
	for name, run := range map[string]func() error{
		"--once": func() error {
			cmd, _, _ := newWatchCharCmd()
			return runWatchOnce(cmd, nil)
		},
		"--once --scheduled": func() error {
			prev := watchScheduled
			watchScheduled = true
			defer func() { watchScheduled = prev }()
			cmd, _, _ := newWatchCharCmd()
			return runWatchOnce(cmd, nil)
		},
		"discard by name": func() error {
			_, _, err := runWatchDiscardCommand(t, "", false, handle)
			return err
		},
		"discard by source": func() error {
			_, _, err := runWatchDiscardCommand(t, "github", false)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			wantPersonOnly(t, run())
			checkSameTree(t, before, treeOf(t, dirs))
		})
	}
	if d.launches != launches || d.provisions != provisions || len(d.claude.stops)+len(d.claude.rms)+len(*d.destroyed)+*asked != 0 {
		t.Errorf("launches %d, provisions %d, stops %v, removals %v, destroyed %v, koto asked %d times",
			d.launches-launches, d.provisions-provisions, d.claude.stops, d.claude.rms, *d.destroyed, *asked)
	}
}

// Under --json the refusal is the document every other niwa watch command
// refuses with, and it is all standard output holds.
func TestWatchCallers_DiscardJSONRefusal(t *testing.T) {
	callerRow{env: map[string]string{config.CallerKeyEnv: otherTestKey}, above: noAgentAbove, terminal: true}.become(t)
	for _, tc := range []struct {
		source  string
		args    []string
		request map[string]string
	}{
		{"", []string{"watch_acme_widget_2"}, map[string]string{"name": "watch_acme_widget_2"}},
		{"github", nil, map[string]string{"source": "github"}},
	} {
		out, _, err := runWatchDiscardCommand(t, tc.source, true, tc.args...)
		wantPersonOnly(t, err)
		var doc clidoc.Refusal
		if err := json.Unmarshal([]byte(out), &doc); err != nil {
			t.Fatalf("standard output isn't one document: %v\n%s", err, out)
		}
		if doc.Schema != clidoc.KindRefusal || doc.Command != verbWatchDiscard || doc.Reason != clidoc.ReasonPersonOnly {
			t.Errorf("document %+v", doc)
		}
		for k, v := range tc.request {
			if doc.Request[k] != v || len(doc.Request) != 1 {
				t.Errorf("request %v, want %v", doc.Request, tc.request)
			}
		}
		// The key was looked up in no workspace, so the refusal doesn't say it
		// matches none.
		if !strings.Contains(doc.Detail, "agent session (caller key), ") || !strings.Contains(doc.Detail, "from a plain terminal") {
			t.Errorf("detail %q", doc.Detail)
		}
	}
}

// The suite's own caller is a person, so the tests of both commands pass when
// an agent session runs them.
func TestWatchCallers_TheSuiteRunsAsAPerson(t *testing.T) {
	t.Setenv("CLAUDECODE", "1")
	t.Setenv(config.CallerKeyEnv, otherTestKey)
	t.Cleanup(callerplace.StubAncestry(func() callerplace.AncestryVerdict { return agentAbove }))
	if err := refuseAgentCaller("watch --once", "", ""); err != nil {
		t.Errorf("the suite's caller is refused: %v", err)
	}
}
