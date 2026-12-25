package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// lateRoute is one removal route over a clean instance with a clone in it.
type lateRoute struct {
	root, inst, clone string
	// run runs the route once and returns what it printed, its error's text
	// included, its removal answer, and whether it let the instance go.
	run func(t *testing.T) (out, answer string, gone bool)
}

// lateRoutes are the routes that remove one instance: the reap pass, which
// dispatch and create run too, and the commands a person runs. The commands
// ask before_remove first and judge after it. So work put in while it runs is
// in their judgment, and only what comes later needs the second look.
var lateRoutes = []struct {
	name string
	make func(t *testing.T) lateRoute
}{
	{"reap", func(t *testing.T) lateRoute {
		f := newPassFixture(t)
		return lateRoute{root: f.root, inst: f.inst, clone: f.clone, run: func(t *testing.T) (string, string, bool) {
			f.stderr.Reset()
			n, err := reapWorkspace(f.root, f.jobsDir, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			out, answer := f.stderr.String(), clidoc.AnswerHeld
			if strings.Contains(out, "could not check") {
				answer = clidoc.AnswerCouldNotCheck
			}
			return out, answer, n == 1
		}}
	}},
	{"retire", func(t *testing.T) lateRoute {
		f := newRetireFixture(t, true)
		return lateRoute{root: f.root, inst: f.inst, clone: f.clone, run: func(t *testing.T) (string, string, bool) {
			f.stderr.Reset()
			out, errOut, err := f.run(t, "test-ws-pass")
			if err != nil {
				t.Fatalf("retire: %v\n%s", err, errOut)
			}
			gone := strings.HasSuffix(out, " and removed it\n")
			out += f.stderr.String()
			answer := clidoc.AnswerHeld
			if strings.Contains(out, "could not check") {
				answer = clidoc.AnswerCouldNotCheck
			}
			return out, answer, gone
		}}
	}},
	{"cleanup", func(t *testing.T) lateRoute {
		f := newCleanupFixture(t)
		f.seed(t, tgtAlpha)
		clone := cleanupCloneInto(t, f.inst)
		return lateRoute{root: f.root, inst: f.inst, clone: clone, run: func(t *testing.T) (string, string, bool) {
			_, errOut, err := f.run(t, tgtAlpha.sessionID)
			return handLateResult(errOut, err)
		}}
	}},
	{"destroy", func(t *testing.T) lateRoute {
		lateTestHome(t)
		installFakeClaudeSessions(t, &fakeClaudeSessions{})
		root, clone := destroyScanInstance(t, nil)
		return lateRoute{root: root, inst: filepath.Join(root, "alpha"), clone: clone, run: func(t *testing.T) (string, string, bool) {
			stderr := quietDestroyCmd()
			err := runDestroy(destroyCmd, []string{"alpha"})
			return handLateResult(stderr.String(), err)
		}}
	}},
	{"reset", func(t *testing.T) lateRoute {
		lateTestHome(t)
		installFakeClaudeSessions(t, &fakeClaudeSessions{})
		root, inst, clone := resetCheckInstance(t, nil)
		return lateRoute{root: root, inst: inst, clone: clone, run: func(t *testing.T) (string, string, bool) {
			err, stderr := runResetCheck(t)
			if errors.Is(err, errResetSeam) {
				err = nil
			}
			return handLateResult(stderr, err)
		}}
	}},
}

// lateTestHome puts niwa's own records in a temporary home.
func lateTestHome(t *testing.T) {
	t.Helper()
	home, prev := canonicalTempDir(t), enginebase.HomeDir
	enginebase.HomeDir = func() string { return home }
	t.Cleanup(func() { enginebase.HomeDir = prev })
}

// handLateResult is a person's command's result in lateRoute.run's shape.
func handLateResult(stderr string, err error) (string, string, bool) {
	if err == nil {
		return stderr, "", true
	}
	return stderr + "\n" + err.Error(), removalpass.RefusalAnswerOf(err), false
}

// atTheFlip runs put once, after a removal's last judgment and right before
// it marks the instance removing. The returned function reports whether put
// ran.
func atTheFlip(t *testing.T, put func()) (ran func() bool) {
	t.Helper()
	did, prev := false, removalpass.AtFlipFunc
	t.Cleanup(func() { removalpass.AtFlipFunc = prev })
	removalpass.AtFlipFunc = func(string) {
		if !did {
			did = true
			put()
		}
	}
	return func() bool { return did }
}

// lateArrival is one thing put into an instance during its removal.
type lateArrival struct {
	name string
	// at is what is put in, relative to the instance; for the untracked file
	// it is relative to the clone. says is how a refusal names it.
	at, says string
	inClone  bool
	// clone moves a ready clone to at; otherwise a file is written there.
	clone bool
}

var lateArrivals = []lateArrival{
	{name: "a file in the root", at: "loose.txt", says: "loose.txt"},
	{name: "a file in a new folder", at: "notes/plan.txt", says: "notes/plan.txt"},
	{name: "a new clone with a commit of its own", at: "late", says: "late: ", clone: true},
	{name: "an untracked file in a clone that was there", at: "new.txt", says: "app/new.txt", inClone: true},
}

// ready prepares a for r and returns what puts it in, and what takes it out
// again.
func (a lateArrival) ready(t *testing.T, r lateRoute) (put, undo func()) {
	t.Helper()
	base := r.inst
	if a.inClone {
		base = r.clone
	}
	at := filepath.Join(base, filepath.FromSlash(a.at))
	top := filepath.Join(base, strings.SplitN(a.at, "/", 2)[0])
	undo = func() {
		if _, err := os.Lstat(at); err != nil {
			t.Errorf("what arrived is gone: %v", err)
		}
		if err := os.RemoveAll(top); err != nil {
			t.Error(err)
		}
	}
	if !a.clone {
		return func() { putLate(t, at) }, undo
	}
	made := lateClone(t, r.clone)
	return func() {
		if err := os.Rename(made, at); err != nil {
			t.Error(err)
		}
	}, undo
}

// assertLateKept checks that r kept its instance whole with its marker ready.
func assertLateKept(t *testing.T, r lateRoute, out string, gone bool) {
	t.Helper()
	if gone {
		t.Fatalf("the instance went with what arrived\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(r.clone, ".git", "HEAD")); err != nil {
		t.Errorf("the kept instance isn't whole: %v", err)
	}
	st, err := workspace.LoadState(r.inst)
	if err != nil {
		t.Fatal(err)
	}
	if !st.IsReady() {
		t.Errorf("the kept instance's marker reads %q; want it back to ready", st.Lifecycle)
	}
}

// assertLateGoes checks that r's next run takes the instance.
func assertLateGoes(t *testing.T, r lateRoute) {
	t.Helper()
	if out, _, gone := r.run(t); !gone {
		t.Errorf("the next run kept the instance:\n%s", out)
	}
}

// Work that arrives after a route's judgment keeps the instance, named, with
// its marker put back, and once it is taken out the same command lets the
// instance go.
func TestRemoval_WorkThatArrivesAfterTheJudgmentKeepsTheInstance(t *testing.T) {
	for _, route := range lateRoutes {
		for _, a := range lateArrivals {
			t.Run(route.name+"/"+a.name, func(t *testing.T) {
				r := route.make(t)
				put, undo := a.ready(t, r)
				ran := atTheFlip(t, put)

				out, answer, gone := r.run(t)
				if !ran() {
					t.Fatalf("the removal never reached its flip\n%s", out)
				}
				assertLateKept(t, r, out, gone)
				if !strings.Contains(out, "changed during the pass: ") || !strings.Contains(out, a.says) {
					t.Errorf("output doesn't say what changed (%q):\n%s", a.says, out)
				}
				if answer != clidoc.AnswerHeld {
					t.Errorf("answer = %q; want %q\n%s", answer, clidoc.AnswerHeld, out)
				}
				undo()
				assertLateGoes(t, r)
			})
		}
	}
}

// A change in a clone that was there keeps the instance on its own. What
// arrived beside it is named with it, whether it came right before the flip or
// while before_remove ran.
func TestRemoval_WhatArrivesBesideAChangeIsNamedToo(t *testing.T) {
	for _, route := range lateRoutes {
		for when, during := range map[string]func(*testing.T, lateRoute, func()) func() bool{
			"before the flip": func(t *testing.T, _ lateRoute, put func()) func() bool { return atTheFlip(t, put) },
			"while before_remove runs": func(t *testing.T, r lateRoute, put func()) func() bool {
				return whileTheGateRuns(t, r.root, put)
			},
		} {
			t.Run(route.name+"/"+when, func(t *testing.T) {
				r := route.make(t)
				ran := during(t, r, func() {
					putLate(t, filepath.Join(r.clone, "new.txt"))
					putLate(t, filepath.Join(r.inst, "loose.txt"))
				})

				out, _, gone := r.run(t)
				if !ran() {
					t.Fatalf("nothing was put in\n%s", out)
				}
				assertLateKept(t, r, out, gone)
				for _, want := range []string{"new.txt", "loose.txt"} {
					if !strings.Contains(out, want) {
						t.Errorf("output doesn't name %s:\n%s", want, out)
					}
				}
			})
		}
	}
}

// Work put in while before_remove runs keeps the instance on the commands
// that judge after the command. The reap, and retire through it, judge before it.
func TestRemovalByHand_WorkThatArrivesWhileBeforeRemoveRunsKeepsTheInstance(t *testing.T) {
	for _, route := range lateRoutes {
		if route.name == "reap" || route.name == "retire" {
			continue
		}
		for _, a := range lateArrivals {
			t.Run(route.name+"/"+a.name, func(t *testing.T) {
				r := route.make(t)
				put, _ := a.ready(t, r)
				ran := whileTheGateRuns(t, r.root, put)

				out, _, gone := r.run(t)
				if !ran() {
					t.Fatalf("the before_remove command never waited for the work\n%s", out)
				}
				assertLateKept(t, r, out, gone)
				if name := filepath.Base(a.at); !strings.Contains(out, name) {
					t.Errorf("the refusal doesn't name %s:\n%s", name, out)
				}
			})
		}
	}
}

// With nothing put in, a removal whose before_remove command takes a few
// seconds goes through on every route: nothing niwa writes in between counts
// as new.
func TestRemoval_NothingPutInLetsTheInstanceGo(t *testing.T) {
	for _, route := range lateRoutes {
		t.Run(route.name, func(t *testing.T) {
			r := route.make(t)
			ran := whileTheGateRuns(t, r.root, func() { time.Sleep(2 * time.Second) })
			out, _, gone := r.run(t)
			if !ran() {
				t.Fatalf("the before_remove command never ran\n%s", out)
			}
			if !gone {
				t.Errorf("the instance was kept with nothing put in:\n%s", out)
			}
		})
	}
}

// shutFolder is a folder with a file in it that can't be read, and what opens
// it and takes it away.
func shutFolder(t *testing.T, inst string) (put, undo func()) {
	t.Helper()
	if os.Getuid() == 0 {
		t.Skip("root reads every folder")
	}
	dir := filepath.Join(inst, "shut")
	open := func() { os.Chmod(dir, 0o755) }
	t.Cleanup(open)
	put = func() {
		putLate(t, filepath.Join(dir, "a.txt"))
		if err := os.Chmod(dir, 0); err != nil {
			t.Error(err)
		}
	}
	undo = func() {
		open()
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	}
	return put, undo
}

// A second look that can't finish keeps the instance as a check that couldn't
// run, with its marker put back.
func TestRemoval_ASecondLookThatCantFinishKeepsTheInstance(t *testing.T) {
	for _, route := range lateRoutes {
		t.Run(route.name, func(t *testing.T) {
			r := route.make(t)
			put, undo := shutFolder(t, r.inst)
			atTheFlip(t, put)

			out, answer, gone := r.run(t)
			assertLateKept(t, r, out, gone)
			if answer != clidoc.AnswerCouldNotCheck {
				t.Errorf("answer = %q; want %q\n%s", answer, clidoc.AnswerCouldNotCheck, out)
			}
			if !strings.Contains(out, "shut") {
				t.Errorf("output doesn't name the folder it couldn't read:\n%s", out)
			}
			undo()
			assertLateGoes(t, r)
		})
	}
}

// When the marker can't be put back, the text says what state the instance is
// in, nothing is deleted, and the next run takes the instance once what
// arrived is out.
func TestRemoval_AMarkerThatCantBePutBackIsNamed(t *testing.T) {
	for _, route := range lateRoutes {
		t.Run(route.name, func(t *testing.T) {
			r := route.make(t)
			put, undo := lateArrivals[0].ready(t, r)
			atTheFlip(t, put)
			prev := removalpass.RestoreLifecycleFunc
			t.Cleanup(func() { removalpass.RestoreLifecycleFunc = prev })
			removalpass.RestoreLifecycleFunc = func(string, string) error { return errors.New("the disk is full") }

			out, _, gone := r.run(t)
			if gone {
				t.Fatalf("the instance went\n%s", out)
			}
			for _, want := range []string{"loose.txt", "its marker couldn't be put back", "half-removed though nothing in it was removed", "the disk is full"} {
				if !strings.Contains(out, want) {
					t.Errorf("output lacks %q:\n%s", want, out)
				}
			}
			if _, err := os.Stat(filepath.Join(r.clone, ".git", "HEAD")); err != nil {
				t.Errorf("the instance isn't whole: %v", err)
			}
			st, err := workspace.LoadState(r.inst)
			if err != nil || st.EffectiveLifecycle() != workspace.LifecycleRemoving {
				t.Errorf("marker = %+v, %v; want it still removing", st, err)
			}
			removalpass.RestoreLifecycleFunc = prev
			undo()
			assertLateGoes(t, r)
		})
	}
}

// The look for a mount comes before the flip and the second look after it. A
// mount stops the removal before the flip. A file and a mount that both arrive
// after the first look are stopped by the second, which names the file, and the
// mount is named by the next run. Nothing goes until both are out.
func TestRemoval_AMountAndAFileThatArrivesLate(t *testing.T) {
	for _, route := range lateRoutes {
		t.Run(route.name, func(t *testing.T) {
			r := route.make(t)
			putFile, takeOut := lateArrivals[0].ready(t, r)
			mounted := mountStates(r.clone)[0]
			ran := atTheFlip(t, func() {
				putFile()
				mounted.set(t)
			})
			kept := func(want string) {
				t.Helper()
				out, answer, gone := r.run(t)
				assertLateKept(t, r, out, gone)
				if !strings.Contains(out, want) {
					t.Errorf("output lacks %q:\n%s", want, out)
				}
				if answer != clidoc.AnswerHeld {
					t.Errorf("answer = %q; want %q\n%s", answer, clidoc.AnswerHeld, out)
				}
			}

			mounted.set(t)
			kept(mounted.want)
			if ran() {
				t.Fatal("the removal reached its flip with something mounted")
			}

			mountPoints(t)
			kept(lateArrivals[0].says)
			if !ran() {
				t.Fatal("the removal never reached its flip")
			}

			takeOut()
			kept(mounted.want)

			mountPoints(t)
			assertLateGoes(t, r)
		})
	}
}

// waivedEvidence is the evidence of every item that root's one removal record
// lists as waived, a line each.
func waivedEvidence(t *testing.T, root string) string {
	t.Helper()
	recs, err := release.Removals(enginebase.HomeDir(), root, time.Now(), "")
	if err != nil || len(recs) != 1 {
		t.Fatalf("removal records %+v, %v; want one", recs, err)
	}
	var out []string
	for _, w := range recs[0].Waived {
		out = append(out, w.Evidence)
	}
	return strings.Join(out, "\n")
}

// destroy --force doesn't refuse late work: it prints it and records it, next
// to what it waived before.
func TestDestroy_ForceListsAndRecordsLateWork(t *testing.T) {
	root, _, _ := waivedFixture(t)
	installFakeClaudeSessions(t, &fakeClaudeSessions{})
	inst := filepath.Join(root, "alpha")
	atTheFlip(t, func() { putLate(t, filepath.Join(inst, "loose.txt")) })
	stderr := quietDestroyCmd()
	setDestroyFlags(t, true, false, "")

	if err := runDestroy(destroyCmd, []string{"alpha"}); err != nil {
		t.Fatalf("destroy --force: %v\n%s", err, stderr.String())
	}
	if _, err := os.Lstat(inst); !os.IsNotExist(err) {
		t.Errorf("the instance is still there: %v", err)
	}
	for where, text := range map[string]string{"stderr": stderr.String(), "the removal record": waivedEvidence(t, root)} {
		for _, want := range []string{"notes.txt", "changed during the pass: loose.txt"} {
			if !strings.Contains(text, want) {
				t.Errorf("%s lacks %q:\n%s", where, want, text)
			}
		}
	}
}

// A last look that couldn't finish under --discard-unpushed refuses too, and
// doesn't say that work arrived.
func TestCleanup_DiscardSaysWhenTheLastLookCouldntFinish(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	cleanupCloneInto(t, f.inst)
	put, _ := shutFolder(t, f.inst)
	atTheFlip(t, put)

	_, _, err := f.run(t, "--"+cleanupDiscardUnpushedFlag, tgtAlpha.sessionID)
	if err == nil {
		t.Fatal("cleanup went on after a look that couldn't finish")
	}
	if !strings.Contains(err.Error(), "a check couldn't run") || strings.Contains(err.Error(), "it arrived") {
		t.Errorf("refusal doesn't say a check couldn't run, or says that work arrived:\n%s", err)
	}
	assertCleanupKeptAll(t, f, tgtAlpha)
}

// cleanup --discard-unpushed refuses once for work that arrived after the
// flag was given, names that work alone and says that the same command takes
// it too. Run again, it does, and records all of it.
func TestCleanup_DiscardRefusesLateWorkOnce(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	cleanupCloneInto(t, f.inst)
	writeTestFile(t, filepath.Join(f.inst, "old.txt"), "seen\n")
	atTheFlip(t, func() { putLate(t, filepath.Join(f.inst, "loose.txt")) })

	_, _, err := f.run(t, "--"+cleanupDiscardUnpushedFlag, tgtAlpha.sessionID)
	if err == nil {
		t.Fatal("cleanup discarded a file nobody had seen")
	}
	for _, want := range []string{"changed during the pass: loose.txt", "nothing was removed", cleanupLateWayOut} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal lacks %q:\n%s", want, err)
		}
	}
	if strings.Contains(err.Error(), "old.txt") {
		t.Errorf("refusal names what the flag had already waived:\n%s", err)
	}
	assertCleanupKeptAll(t, f, tgtAlpha)
	if recs, err := release.Removals(enginebase.HomeDir(), f.root, time.Now(), ""); err != nil || len(recs) != 0 {
		t.Errorf("removal records %+v, %v; want none after a refusal", recs, err)
	}

	if _, errOut, err := f.run(t, "--"+cleanupDiscardUnpushedFlag, tgtAlpha.sessionID); err != nil {
		t.Fatalf("the second cleanup --discard-unpushed: %v\n%s", err, errOut)
	}
	if _, err := os.Lstat(f.inst); !os.IsNotExist(err) {
		t.Errorf("the instance is still there: %v", err)
	}
	for _, want := range []string{"old.txt", "loose.txt"} {
		if got := waivedEvidence(t, f.root); !strings.Contains(got, want) {
			t.Errorf("the removal record lacks %s:\n%s", want, got)
		}
	}
}

// A linked worktree and its clone can lie on both sides, one in the instance
// and one in the session's job directory. The verdict reads both, and so does
// the last look, so cleanup --discard-unpushed doesn't take the worktree for
// one that just arrived and refuse on every run.
func TestCleanup_DiscardWithAWorktreeAcrossTheJobDirectory(t *testing.T) {
	for _, c := range []struct {
		name string
		// cloneInJobDir puts the clone there and its worktree in the instance.
		cloneInJobDir bool
	}{
		{"the worktree in the job directory", false},
		{"the clone in the job directory", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			dir := leftJobDir(t, f, tgtAlpha.sessionID)
			cloneIn, worktreeIn := filepath.Join(f.inst, "public"), dir
			if c.cloneInJobDir {
				cloneIn, worktreeIn = dir, f.inst
			}
			clone := jobDirRepo(t, f.root, cloneIn)
			passGit(t, clone, "worktree", "add", "-q", "-b", "side", filepath.Join(worktreeIn, "side"))

			if _, errOut, err := f.run(t, "--"+cleanupDiscardUnpushedFlag, tgtAlpha.sessionID); err != nil {
				t.Fatalf("cleanup --discard-unpushed: %v\n%s", err, errOut)
			}
			assertNothingAt(t, f.inst, "the instance")
			assertNothingAt(t, dir, "the job directory")
		})
	}
}
