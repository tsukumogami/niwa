package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Only niwa destroy --force on an instance goes past a wake niwa owes a session
// of it, or gave up on. Every home and instance here is the test's own.

const (
	owedText   = "still owes it a wake"
	gaveUpText = "gave up on waking it"
)

// oweWake makes session sid of the instance at dir one niwa stopped in the
// middle of a tool call and still owes a wake.
func oweWake(t *testing.T, dir, sid string) {
	t.Helper()
	stopped := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	writeStopped(t, dir, sid, stopped, observe.UnstickState{PendingWake: &observe.PendingWake{StoppedAt: stopped, TurnID: "call-1"}})
}

// dropWake is oweWake for a wake niwa gave up on.
func dropWake(t *testing.T, dir, sid string) {
	t.Helper()
	stopped := time.Now().Add(-48 * time.Hour).UTC().Truncate(time.Second)
	writeStopped(t, dir, sid, stopped, observe.UnstickState{DroppedWake: &observe.DroppedWake{
		StoppedAt: stopped, TurnID: "call-1", DroppedAt: stopped.Add(24 * time.Hour), Why: "expired"}})
}

func writeStopped(t *testing.T, dir, sid string, stopped time.Time, st observe.UnstickState) {
	t.Helper()
	home := enginebase.HomeDir()
	writeTestFile(t, claudeconfig.TranscriptPath(claudeconfig.Dir(home, os.Getenv), dir, sid),
		`{"type":"assistant","uuid":"call-1","timestamp":"`+stopped.Add(-time.Minute).Format(time.RFC3339)+
			`","message":{"role":"assistant","model":"a-model","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{}}]}}`+"\n")
	if err := hostdir.EnsureObserverTree(home); err != nil {
		t.Fatal(err)
	}
	st.Updated = stopped
	if err := observe.WriteUnstickState(home, sid, st); err != nil {
		t.Fatal(err)
	}
}

// settleWake has session sid owed nothing.
func settleWake(t *testing.T, sid string) {
	t.Helper()
	if err := observe.RemoveUnstickState(enginebase.HomeDir(), sid); err != nil {
		t.Fatal(err)
	}
}

// owedPair is resetPair with a session in held, none of them running.
func owedPair(t *testing.T) (root, held string) {
	t.Helper()
	lateTestHome(t)
	root = resetPair(t)
	held = filepath.Join(root, "held")
	mapNamedSession(t, root, ownerSID, held, "fix-thing")
	installFakeClaudeSessions(t, &fakeClaudeSessions{})
	return root, held
}

// assertOwedRefusal checks that a command refused for the wake says each of
// want, names resuming the session before the removal, and left the instance
// held whole.
func assertOwedRefusal(t *testing.T, root string, err error, stderr string, want ...string) {
	t.Helper()
	assertOwedRefusalTo(t, "resume the session, or have the program that registered it launch it if it never ran, so that its work goes on", root, err, stderr, want...)
}

// assertOwedRefusalTo is assertOwedRefusal with the words for resuming.
func assertOwedRefusalTo(t *testing.T, resume, root string, err error, stderr string, want ...string) {
	t.Helper()
	if err == nil || errors.Is(err, errResetSeam) {
		t.Fatalf("err = %v, want a refusal\nstderr:\n%s", err, stderr)
	}
	out := stderr + "\n" + err.Error()
	want = append(want, resume+", or remove the instance anyway with niwa destroy --force ")
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Errorf("the refusal doesn't say %q:\n%s", w, out)
		}
	}
	assertInstancesExist(t, root, "held")
	if _, err := os.Stat(filepath.Join(root, "held", "app", "README")); err != nil {
		t.Errorf("the refused command removed part of the instance: %v", err)
	}
}

func destroyHeld(t *testing.T, force bool) (error, string) {
	t.Helper()
	setDestroyFlags(t, force, false, "")
	stderr := quietDestroyCmd()
	err := runDestroy(destroyCmd, []string{"held"})
	return err, stderr.String()
}

func assertDirGone(t *testing.T, dir string) {
	t.Helper()
	if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s is still there: %v", dir, err)
	}
}

func TestDestroy_KeepsAnInstanceOwedAWake(t *testing.T) {
	for name, k := range map[string]struct {
		owe  func(t *testing.T, dir, sid string)
		want string
	}{"owed": {oweWake, owedText}, "given up on": {dropWake, gaveUpText}} {
		t.Run(name, func(t *testing.T) {
			root, held := owedPair(t)
			k.owe(t, held, ownerSID)

			err, stderr := destroyHeld(t, false)
			assertOwedRefusal(t, root, err, stderr, k.want, ownerSID, "nothing was destroyed", "--force")

			settleWake(t, ownerSID)
			if err, stderr = destroyHeld(t, false); err != nil {
				t.Fatalf("destroy of an instance owed nothing: %v\n%s", err, stderr)
			}
			assertDirGone(t, held)
		})
	}
}

// --force destroys the instance and says what it passed over, once.
func TestDestroy_ForceWarnsOfTheWakeAndGoesOn(t *testing.T) {
	_, held := owedPair(t)
	dropWake(t, held, ownerSID)

	err, stderr := destroyHeld(t, true)
	if err != nil {
		t.Fatalf("destroy --force: %v\n%s", err, stderr)
	}
	if n := strings.Count(stderr, gaveUpText); n != 1 {
		t.Errorf("destroy --force named the wake %d times, want once:\n%s", n, stderr)
	}
	assertDirGone(t, held)
}

// A wake that comes to be owed after the judgment is found by the look right
// before the first removal.
func TestDestroy_FindsAWakeOwedSinceItJudged(t *testing.T) {
	t.Run("unforced", func(t *testing.T) {
		root, held := owedPair(t)
		ran := atTheFlip(t, func() { oweWake(t, held, ownerSID) })
		err, stderr := destroyHeld(t, false)
		if !ran() {
			t.Fatalf("destroy never began the removal: %v\n%s", err, stderr)
		}
		assertOwedRefusal(t, root, err, stderr, owedText, "nothing was destroyed", "niwa destroy --force held")
	})
	t.Run("forced", func(t *testing.T) {
		_, held := owedPair(t)
		ran := atTheFlip(t, func() { oweWake(t, held, ownerSID) })
		err, stderr := destroyHeld(t, true)
		if err != nil || !ran() {
			t.Fatalf("destroy --force: %v (began: %v)\n%s", err, ran(), stderr)
		}
		if !strings.Contains(stderr, owedText) {
			t.Errorf("destroy --force doesn't name the wake:\n%s", stderr)
		}
		assertDirGone(t, held)
	})
}

// --workspace removes nothing while an instance of it is owed a wake, with
// --force too, and names each one.
func TestDestroyWorkspace_KeepsEverythingForAnOwedWake(t *testing.T) {
	run := func(t *testing.T, root string, force bool) (error, string) {
		t.Helper()
		t.Cleanup(func() { _ = os.Chdir(filepath.Dir(root)) })
		setDestroyFlags(t, force, true, "testws")
		stderr := quietDestroyCmd()
		err := runDestroy(destroyCmd, nil)
		return err, stderr.String()
	}
	for name, force := range map[string]bool{"unforced": false, "forced": true} {
		t.Run(name, func(t *testing.T) {
			root, held := owedPair(t)
			free := filepath.Join(root, "free")
			mapNamedSession(t, root, otherSID, free, "other-thing")
			oweWake(t, held, ownerSID)
			dropWake(t, free, otherSID)

			err, stderr := run(t, root, force)
			assertOwedRefusalTo(t, "resume each session named above, or have the program that registered one launch it if it never ran, so that their work goes on", root, err, stderr, owedText, gaveUpText, "nothing was destroyed",
				"niwa destroy --force held", "niwa destroy --force free", "one by one")
			assertInstancesExist(t, root, "free")

			settleWake(t, ownerSID)
			settleWake(t, otherSID)
			if err, stderr = run(t, root, force); err != nil {
				t.Fatalf("destroy --workspace with no wake owed: %v\n%s", err, stderr)
			}
			assertDirGone(t, root)
		})
	}
	t.Run("owed since it judged", func(t *testing.T) {
		root, held := owedPair(t)
		prev := afterDestroyJudgment
		t.Cleanup(func() { afterDestroyJudgment = prev })
		afterDestroyJudgment = func(string) { oweWake(t, held, ownerSID) }
		err, stderr := run(t, root, false)
		assertOwedRefusal(t, root, err, stderr, owedText, "held: ", "niwa destroy --force held")
		assertInstancesExist(t, root, "free")
	})
	// The schedule goes after the look that follows the prompt, so only the look
	// right before the first removal can find this one.
	t.Run("owed since the prompt", func(t *testing.T) {
		root, held := owedPair(t)
		prev := destroyRemoveSchedule
		t.Cleanup(func() { destroyRemoveSchedule = prev })
		ran := false
		destroyRemoveSchedule = func(context.Context, io.Writer, io.Writer, string) error {
			ran = true
			oweWake(t, held, ownerSID)
			return nil
		}
		err, stderr := run(t, root, false)
		if !ran {
			t.Fatalf("destroy never came to the schedule: %v\n%s", err, stderr)
		}
		assertOwedRefusal(t, root, err, stderr, owedText, "held: ", "niwa destroy --force held")
		assertInstancesExist(t, root, "free")
	})
}

// A directory under the root that niwa doesn't list goes with the root, so a wake
// owed for work in it keeps everything too. It is no instance, so the refusal
// names neither niwa destroy --force nor resuming the session for it.
func TestDestroyRoot_KeepsAnUnlistedDirectoryOwedAWake(t *testing.T) {
	type fixture struct{ root, loose string }
	withInstances := func(t *testing.T) fixture {
		root, _ := owedPair(t)
		return fixture{root, filepath.Join(root, "loose")}
	}
	emptyRoot := func(t *testing.T) fixture {
		lateTestHome(t)
		root := destroyTestSetup(t, nil)
		installFakeClaudeSessions(t, &fakeClaudeSessions{})
		chdirTo(t, root)
		return fixture{root, filepath.Join(root, "loose")}
	}
	for name, c := range map[string]struct {
		set       func(t *testing.T) fixture
		workspace bool
		force     bool
	}{
		"--workspace":         {withInstances, true, false},
		"--workspace --force": {withInstances, true, true},
		"an empty root":       {emptyRoot, false, false},
	} {
		for _, when := range []string{"from the start", "since it judged", "since the prompt"} {
			t.Run(name+", "+when, func(t *testing.T) {
				f := c.set(t)
				if err := os.Mkdir(f.loose, 0o755); err != nil {
					t.Fatal(err)
				}
				run := func() (error, string) {
					t.Helper()
					t.Cleanup(func() { _ = os.Chdir(filepath.Dir(f.root)) })
					confirm := ""
					if c.workspace {
						confirm = "testws"
					}
					setDestroyFlags(t, c.force, c.workspace, confirm)
					stderr := quietDestroyCmd()
					err := runDestroy(destroyCmd, nil)
					return err, stderr.String()
				}
				judged := false
				prevJudged, prevSchedule := afterDestroyJudgment, destroyRemoveSchedule
				t.Cleanup(func() { afterDestroyJudgment, destroyRemoveSchedule = prevJudged, prevSchedule })
				afterDestroyJudgment = func(string) {
					judged = true
					if when == "since it judged" {
						oweWake(t, f.loose, strayWakeSID)
					}
				}
				destroyRemoveSchedule = func(context.Context, io.Writer, io.Writer, string) error {
					if when == "since the prompt" {
						oweWake(t, f.loose, strayWakeSID)
					}
					return nil
				}
				if when == "from the start" {
					oweWake(t, f.loose, strayWakeSID)
				}

				err, stderr := run()
				if err == nil {
					t.Fatalf("the workspace was destroyed; want it kept\n%s", stderr)
				}
				out := stderr + "\n" + err.Error()
				for _, w := range []string{"nothing was destroyed", "directory loose: ", strayWakeSID, owedText, movesOut, unshareFirst, sameAgain} {
					if !strings.Contains(out, w) {
						t.Errorf("the refusal doesn't say %q:\n%s", w, out)
					}
				}
				for _, not := range []string{"--force", "resume the session", "by hand"} {
					if strings.Contains(out, not) {
						t.Errorf("the refusal says %q for a directory that is no instance:\n%s", not, out)
					}
				}
				if judged != (when != "from the start") {
					t.Errorf("came to the prompt: %v", judged)
				}
				if _, err := os.Stat(f.loose); err != nil {
					t.Errorf("the directory isn't back under its own name: %v", err)
				}

				when = "never"
				settleWake(t, strayWakeSID)
				if err, stderr = run(); err != nil {
					t.Fatalf("destroy with no wake owed: %v\n%s", err, stderr)
				}
				assertDirGone(t, f.root)
			})
		}
	}
}

// strayWakeSID is a session no record of niwa's names.
const strayWakeSID = "99999999-0000-4000-8000-000000000009"

// With an owed wake and a program's hold on one instance, --workspace names what
// ends the hold, not a --force that the hold refuses. For another instance that is
// owed a wake alone it still names --force.
func TestDestroyWorkspace_AnOwedWakeBesideAProgramsHold(t *testing.T) {
	root, held := owedPair(t)
	free := filepath.Join(root, "free")
	mapNamedSession(t, root, otherSID, free, "other-thing")
	oweWake(t, held, ownerSID)
	oweWake(t, free, otherSID)
	holdSession(t, root, held, ownerSID)
	setDestroyFlags(t, false, true, "testws")
	stderr := quietDestroyCmd()

	err := runDestroy(destroyCmd, nil)
	assertOwedRefusal(t, root, err, stderr.String(), owedText, "niwa destroy --force free", "niwa hold end")
	if err != nil && strings.Contains(err.Error(), "--force held") {
		t.Errorf("the refusal names --force for the instance a program holds:\n%v", err)
	}
	assertInstancesExist(t, root, "free")
}

// Reset refuses, with --force too, and never names its own --force as the way
// past the wake.
func TestReset_KeepsAnInstanceOwedAWake(t *testing.T) {
	for name, force := range map[string]bool{"unforced": false, "forced": true} {
		t.Run(name, func(t *testing.T) {
			root, held := owedPair(t)
			dropWake(t, held, ownerSID)
			resetForce = force

			err, stderr := runResetCheckNamed(t, "held")
			assertOwedRefusal(t, root, err, stderr, gaveUpText, "nothing was reset", "niwa destroy --force held")
			if strings.Contains(stderr+err.Error(), "niwa reset --force") {
				t.Errorf("the refusal names reset's own --force: %v\n%s", err, stderr)
			}

			settleWake(t, ownerSID)
			assertResetDeletes(t, root, "held")
		})
	}
}

// Both forms look again right before the first removal: the unforced one once
// it has begun, the forced one after the configuration was refreshed.
func TestReset_FindsAWakeOwedSinceItChecked(t *testing.T) {
	t.Run("unforced", func(t *testing.T) {
		root, held := owedPair(t)
		ran := atTheFlip(t, func() { oweWake(t, held, ownerSID) })
		err, stderr := runResetCheckNamed(t, "held")
		if !ran() {
			t.Fatalf("reset never began the removal: %v\n%s", err, stderr)
		}
		assertOwedRefusal(t, root, err, stderr, owedText, "nothing was reset", "niwa destroy --force held")
	})
	t.Run("forced", func(t *testing.T) {
		root, held := owedPair(t)
		resetForce = true
		refresh := reconcileConfigFunc
		t.Cleanup(func() { reconcileConfigFunc = refresh })
		reconcileConfigFunc = func(_ context.Context, _ string, _ workspace.FetchClient, _ *workspace.Reporter, current *config.ParseResult) (*config.ParseResult, error) {
			oweWake(t, held, ownerSID)
			return current, nil
		}
		err, stderr := runResetCheckNamed(t, "held")
		assertOwedRefusal(t, root, err, stderr, owedText, "nothing was reset", "niwa destroy --force held")
	})
}

// Cleanup keeps the unit whatever it is told to let go, and doesn't ask the
// workspace's command about it.
func TestCleanup_KeepsAnInstanceOwedAWake(t *testing.T) {
	for name, flags := range map[string][]string{
		"plain": nil, "--discard-unpushed": {"--discard-unpushed"}, "--confirm": {"--confirm"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			gate := cleanupGate(t, f.root, "")
			dropWake(t, f.inst, tgtAlpha.sessionID)

			out, _, err := f.run(t, append(append([]string{"--json"}, flags...), tgtAlpha.sessionID)...)
			_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, retaskStateUnknown)
			for _, want := range []string{gaveUpText, "nothing was removed", "niwa destroy --force"} {
				if !strings.Contains(doc.Detail, want) {
					t.Errorf("the refusal doesn't say %q: %s", want, doc.Detail)
				}
			}
			assertCleanupKeptAll(t, f, tgtAlpha)
			if log := readCleanupLog(t, gate); log != "" {
				t.Errorf("the workspace's command was asked: %q", log)
			}
		})
	}
	t.Run("owed since it judged", func(t *testing.T) {
		f := newCleanupFixture(t)
		f.seed(t, tgtAlpha)
		ran := atTheFlip(t, func() { oweWake(t, f.inst, tgtAlpha.sessionID) })
		_, stderr, err := f.run(t, tgtAlpha.sessionID)
		if !ran() || err == nil || !strings.Contains(stderr+err.Error(), owedText) {
			t.Fatalf("err = %v (began: %v), want the wake named\n%s", err, ran(), stderr)
		}
		if _, err := os.Stat(filepath.Join(f.inst, ".niwa", "instance.json")); err != nil {
			t.Errorf("the instance directory was touched: %v", err)
		}
	})
	t.Run("nothing owed any more", func(t *testing.T) {
		f := newCleanupFixture(t)
		f.seed(t, tgtAlpha)
		dropWake(t, f.inst, tgtAlpha.sessionID)
		settleWake(t, tgtAlpha.sessionID)
		if _, stderr, err := f.run(t, tgtAlpha.sessionID); err != nil {
			t.Fatalf("cleanup with no wake owed: %v\n%s", err, stderr)
		}
		assertDirGone(t, f.inst)
	})
}

// A person's niwa retire marks the unit over and still keeps its instance while
// niwa owes the session a wake. Once nothing is owed, retire removes it.
func TestRetire_KeepsAnInstanceOwedAWake(t *testing.T) {
	f := newRetireFixture(t, true)
	oweWake(t, f.inst, passSessionID)
	out, _, err := f.run(t, "test-ws-pass")
	if err != nil {
		t.Fatalf("retire: %v", err)
	}
	if !strings.Contains(out, "kept by ") || !strings.Contains(out, owedText) {
		t.Errorf("output %q; want the instance kept because niwa %s", out, owedText)
	}
	const way = "resume the session, or have the program that registered it launch it if it never ran, so that its work goes on, or remove the instance anyway with niwa destroy --force test-ws-pass"
	if !strings.Contains(out, way) {
		t.Errorf("output %q doesn't name the ways on: %q", out, way)
	}
	if strings.Contains(out, savesWork) {
		t.Errorf("output %q names work, and there is none", out)
	}
	if len(*f.removed) != 0 || len(f.fake.removed) != 0 {
		t.Fatalf("removed %v, claude rm %v; want the unit kept", *f.removed, f.fake.removed)
	}

	settleWake(t, passSessionID)
	if out, _, err = f.run(t, "test-ws-pass"); err != nil {
		t.Fatalf("retire once nothing is owed: %v", err)
	}
	if strings.Contains(out, "--force") {
		t.Errorf("retire names --force for an instance it removed:\n%s", out)
	}
	if len(*f.removed) != 1 {
		t.Errorf("removed %v; want the instance removed once nothing is owed\n%s", *f.removed, out)
	}
}

// Work that isn't pushed goes with a forced destroy too, so retire says how to save
// it before it names one.
func TestRetire_AnOwedWakeBesideUnpushedWork(t *testing.T) {
	f := newRetireFixture(t, true)
	oweWake(t, f.inst, passSessionID)
	f.commitUnpushed(t, "feature/unpushed")
	out, _, err := f.run(t, "test-ws-pass")
	if err != nil {
		t.Fatalf("retire: %v", err)
	}
	if !strings.Contains(out, owedText) || !strings.Contains(out, "feature/unpushed") {
		t.Errorf("output %q; want the instance kept for the wake and the branch", out)
	}
	save, force := strings.Index(out, savesWork), strings.Index(out, "niwa destroy --force test-ws-pass")
	if save < 0 || force < save {
		t.Errorf("output %q; want %q and then the forced destroy", out, savesWork)
	}
	f.stillThere(t)
}

// savesWork is what retire says of work that keeps the instance beside a wake.
const savesWork = "push or copy out the work named above first, because removing the instance anyway deletes it too"

// --force doesn't go past a program's hold, so retire doesn't name it: neither for
// a hold it finds first, nor for one that comes while it works.
func TestRetire_AnOwedWakeBesideAProgramsHold(t *testing.T) {
	for name, late := range map[string]bool{"from the start": false, "while retire works": true} {
		t.Run(name, func(t *testing.T) {
			f := newRetireFixture(t, true)
			oweWake(t, f.inst, passSessionID)
			hold := func() { holdSession(t, f.root, f.inst, passSessionID) }
			if late {
				ask, asked := programHoldFunc, false
				t.Cleanup(func() { programHoldFunc = ask })
				programHoldFunc = func(root, instance, session string) removalpass.KeepWhy {
					why := ask(root, instance, session)
					if !asked {
						asked = true
						hold()
					}
					return why
				}
			} else {
				hold()
			}
			out, stderr, err := f.run(t, "test-ws-pass")
			if out += stderr; err != nil {
				out += err.Error()
			}
			if !strings.Contains(out, "a program that hosts Claude Code holds session "+passSessionID) || strings.Contains(out, "--force") {
				t.Errorf("output %q; want it to name the hold and no --force", out)
			}
			f.stillThere(t)
		})
	}
}

func (f retireFixture) stillThere(t *testing.T) {
	t.Helper()
	if len(*f.removed) != 0 || len(f.fake.removed) != 0 {
		t.Fatalf("removed %v, claude rm %v; want the unit kept", *f.removed, f.fake.removed)
	}
}

// A state file that can't be read is "couldn't check", and the reason names it.
func TestOwedWake_AnUnreadableStateFileKeepsTheInstance(t *testing.T) {
	root, held := owedPair(t)
	oweWake(t, held, ownerSID)
	writeTestFile(t, filepath.Join(observe.UnstickDir(enginebase.HomeDir()), ownerSID+".json"), "{")
	const want = "the watcher's state file can't be read"

	err, stderr := destroyHeld(t, false)
	assertOwedRefusal(t, root, err, stderr, want, ownerSID+".json", "a check couldn't run", "niwa destroy --force held")
	resetForce = true
	err, stderr = runResetCheckNamed(t, "held")
	assertOwedRefusal(t, root, err, stderr, want, "niwa destroy --force held")
	if got := removalpass.RefusalAnswerOf(err); got != "could-not-check" {
		t.Errorf("reset --force answers %q, want could-not-check", got)
	}
}

// Cleanup names what it can't tell about a wake when nothing else refused it,
// and leaves it out when something did.
func TestCleanup_AnUnreadableStateFile(t *testing.T) {
	const want = "the watcher's state file can't be read"
	for name, busy := range map[string]bool{"alone": false, "refused already": true} {
		t.Run(name, func(t *testing.T) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			oweWake(t, f.inst, tgtAlpha.sessionID)
			writeTestFile(t, filepath.Join(observe.UnstickDir(enginebase.HomeDir()), tgtAlpha.sessionID+".json"), "{")
			if busy {
				f.rows = append(f.rows, removalpass.ClaudeSessionRow{ID: "eeeeeeee", SessionID: "eeeeeeee-0000-4000-8000-000000000005", Cwd: f.inst})
			}
			_, stderr, err := f.run(t, tgtAlpha.sessionID)
			if err == nil {
				t.Fatalf("cleanup removed the instance\n%s", stderr)
			}
			if got := strings.Contains(stderr+err.Error(), want); got == busy {
				t.Errorf("names the state file = %v, want %v: %v\n%s", got, !busy, err, stderr)
			}
			if _, err := os.Stat(filepath.Join(f.inst, ".niwa", "instance.json")); err != nil {
				t.Errorf("the instance directory was touched: %v", err)
			}
		})
	}
}

// Not knowing the home directory, or whose the sessions are, is never "nothing
// owed".
func TestOwedWakeItems_WhatTheyCantRead(t *testing.T) {
	check := func(t *testing.T, root, held, want string) {
		t.Helper()
		items := removalpass.OwedWakeItems(root, held)
		if len(items) != 1 || items[0].Answer != "could-not-check" || !strings.Contains(items[0].Reason, want) {
			t.Errorf("items = %+v, want one that couldn't check and says %q", items, want)
		}
	}
	t.Run("the home directory", func(t *testing.T) {
		root, held := owedPair(t)
		home := enginebase.HomeDir
		t.Cleanup(func() { enginebase.HomeDir = home })
		enginebase.HomeDir = func() string { return "" }
		check(t, root, held, "the home directory isn't known")
	})
	t.Run("the session store", func(t *testing.T) {
		root, held := owedPair(t)
		if err := os.RemoveAll(filepath.Join(root, workspace.StateDir, "sessions")); err != nil {
			t.Fatal(err)
		}
		breakSessionStore(t, root)
		check(t, root, held, "the session store can't be read")
	})
}

// An instance a program holds, with a session niwa owes a wake, is kept for each
// of the two by itself, whether or not niwa can read them: the hold is named
// first, ending it leaves the wake, and the instance goes once neither is left.
func TestOwedWake_BesideAProgramsHold(t *testing.T) {
	const (
		held       = "a program that hosts Claude Code holds session " + passSessionID
		holdUnread = "a holder record niwa can't read may name it"
		wakeUnread = "the watcher's state file can't be read"
	)
	type command struct {
		name string
		run  func(t *testing.T, f askedRemoval) string
	}
	const pass = "the removal pass"
	commands := []command{{pass, func(t *testing.T, f askedRemoval) string {
		f.stderr.Reset()
		res := f.markedPass.run(t)
		return f.stderr.String() + f.outcome(t, res).Reason
	}}}
	for _, c := range askedCommands {
		commands = append(commands, command{c.name, func(t *testing.T, f askedRemoval) string {
			out, _ := c.run(t, f, "test-ws-pass")
			return out
		}})
	}
	for _, k := range []struct{ name, hold, wake string }{
		{"both read", held, owedText},
		{"the hold unread", holdUnread, owedText},
		{"the wake unread", held, wakeUnread},
		{"neither read", holdUnread, wakeUnread},
	} {
		for _, c := range commands {
			t.Run(k.name+"/"+c.name, func(t *testing.T) {
				f := newAskedRemoval(t)
				f.replaceCommand(t, "exit 0")
				oweWake(t, f.inst, passSessionID)
				if c.name == pass {
					// The pass comes to a stopped unit's hold only once it is
					// marked over, which retire does and keeps it for the wake.
					if out, _, err := f.run(t, "test-ws-pass"); err != nil || f.removedFromDisk(t) {
						t.Fatalf("marking it over: %v\n%s", err, out)
					}
				}
				holdSession(t, f.root, f.inst, passSessionID)
				if k.hold == holdUnread {
					holderRecord(t, f.root, passSessionID, "{")
				}
				if k.wake == wakeUnread {
					writeTestFile(t, filepath.Join(observe.UnstickDir(enginebase.HomeDir()), passSessionID+".json"), "{")
				}
				kept := func(want, not string) {
					t.Helper()
					out := c.run(t, f)
					if f.removedFromDisk(t) || len(f.fake.removed) != 0 {
						t.Fatalf("something was removed (claude rm %q); want it kept because %q:\n%s", f.fake.removed, want, out)
					}
					if !strings.Contains(out, want) || strings.Contains(out, not) {
						t.Errorf("want it to say %q and not %q:\n%s", want, not, out)
					}
				}

				kept(k.hold, k.wake)
				if k.hold == held {
					endProgramsHold(t, f.root, f.inst, passSessionID)
				} else {
					dropHold(t, f.root, passSessionID)
				}
				kept(k.wake, k.hold)
				settleWake(t, passSessionID)
				if out := c.run(t, f); !f.removedFromDisk(t) {
					t.Errorf("with neither left it is still kept:\n%s", out)
				}
			})
		}
	}
}

// endProgramsHold ends holdSession's hold the way its program does.
func endProgramsHold(t *testing.T, root, instance, sid string) {
	t.Helper()
	prev := launchreg.ListProcesses
	t.Cleanup(func() { launchreg.ListProcesses = prev })
	launchreg.ListProcesses = func(context.Context, string) *removal.Listing { return &removal.Listing{} }
	if err := launchreg.EndHold(t.Context(), launchreg.Ending{
		Root: root, Instance: instance, SessionID: sid, Program: "a.program", CopyID: "copy-1", ClaudeDir: t.TempDir(),
	}); err != nil {
		t.Fatal(err)
	}
}
