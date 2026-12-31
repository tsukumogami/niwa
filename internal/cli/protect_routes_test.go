package cli

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/protect"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// protectReasonText is the reason of every entry these tests make, so an output
// that names it names the entry.
const protectReasonText = "only copy of the notes"

// putOnList writes an entry for the instance at dir, as niwa protect does. The
// fixtures here hold the instance's lock, fake it, or have no instance left.
func putOnList(t *testing.T, root, dir string) {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	facts := workspace.ProtectFacts(dir)
	if _, err := protect.Add(home, root, facts, protect.Entry{
		Instance: facts.Folder, Name: facts.Name, Created: facts.Created,
		By: suitePerson, At: time.Now(), Reason: protectReasonText,
	}); err != nil {
		t.Fatal(err)
	}
}

// pathsBelow lists every file and folder below dirs.
func pathsBelow(t *testing.T, dirs ...string) []string {
	t.Helper()
	var paths []string
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(p string, _ fs.DirEntry, err error) error {
			if err == nil {
				paths = append(paths, p)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return paths
}

// protectRoute is one way an instance goes, over a workspace of its own.
type protectRoute struct {
	root, inst string
	// jobs is Claude Code's jobs folder in the fixture, empty when it has none.
	jobs string
	// run goes the way and returns all it said.
	run func() string
	// asked lists what the workspace's own commands were asked about removing.
	asked func() []string
	// removed lists the sessions Claude Code was told to remove.
	removed func() []string
}

// logged reads the lines of a command's log.
func logged(t *testing.T, log string) func() []string {
	return func() []string { return gateRuns(t, log) }
}

// Every way niwa removes an instance leaves a protected one alone, with all that
// belongs to it: each case goes the same way twice, and without the entry the
// instance goes. In most of them its session and job entry are gone already.
func TestProtect_EveryRouteKeepsTheInstance(t *testing.T) {
	for name, build := range protectRoutes() {
		t.Run(name, func(t *testing.T) {
			t.Run("not on the list", func(t *testing.T) {
				r := build(t)
				if out := r.run(); !pathGone(r.inst) {
					t.Fatalf("the instance stayed without an entry, so this case shows nothing\n%s", out)
				}
			})
			t.Run("protected", func(t *testing.T) {
				r := build(t)
				putOnList(t, r.root, r.inst)
				watched := []string{r.root}
				if r.jobs != "" {
					watched = append(watched, r.jobs)
				}
				before := pathsBelow(t, watched...)
				out := r.run()
				for _, p := range before {
					if pathGone(p) {
						t.Errorf("%s is gone", p)
					}
				}
				if !strings.Contains(out, protectReasonText) {
					t.Errorf("the output doesn't give the entry's reason")
				}
				if strings.Contains(out, "unprotect") {
					t.Errorf("the output names the command that takes the entry off")
				}
				if got := r.asked(); len(got) != 0 {
					t.Errorf("a workspace command was asked about removing it: %v", got)
				}
				if r.removed != nil && len(r.removed()) != 0 {
					t.Errorf("Claude Code was told to remove %v", r.removed())
				}
				if t.Failed() {
					t.Logf("output:\n%s", out)
				}
			})
		})
	}
}

func protectRoutes() map[string]func(*testing.T) protectRoute {
	routes := map[string]func(*testing.T) protectRoute{}

	// The passes. The instance's session is gone, with its job entry.
	pass := func(prepare func(*testing.T, passFixture), run func(*testing.T, passFixture)) func(*testing.T) protectRoute {
		return func(t *testing.T) protectRoute {
			f := newPassFixture(t)
			t.Setenv("HOME", filepath.Dir(f.jobsDir))
			fake := &fakeClaudeSessions{rows: []removalpass.ClaudeSessionRow{unrelatedRow()}}
			installFakeClaudeSessions(t, fake)
			realRemoval(t)
			log := cleanupGate(t, f.root, "")
			if prepare != nil {
				prepare(t, f)
			}
			return protectRoute{root: f.root, inst: f.inst, asked: logged(t, log),
				removed: func() []string { return fake.removed },
				run:     func() string { run(t, f); return f.stderr.String() }}
		}
	}
	reap := func(t *testing.T, f passFixture) {
		if _, errOut, err := runReapCommand(t, f.root); err != nil {
			t.Errorf("reap: %v\n%s", err, errOut)
		}
	}
	dropRecord := func(t *testing.T, f passFixture) {
		if err := os.Remove(filepath.Join(f.root, ".niwa", "sessions", passSessionID+".json")); err != nil {
			t.Fatal(err)
		}
	}
	routes["reap"] = pass(nil, reap)
	routes["the pass before dispatch"] = pass(nil, func(_ *testing.T, f passFixture) { reapBeforeDispatch(f.root) })
	routes["the pass before create and watch"] = pass(nil, func(_ *testing.T, f passFixture) { reapOpportunistically(f.root) })
	routes["reap finishes an interrupted removal"] = pass(func(t *testing.T, f passFixture) {
		setLifecycle(t, f.inst, workspace.LifecycleRemoving)
	}, reap)
	// With no session record, reap finds a dispatched instance by its name and
	// its marker.
	onlyMarker := func(prepare func(t *testing.T, inst string)) func(*testing.T) protectRoute {
		return func(t *testing.T) protectRoute {
			var inst string
			r := pass(func(t *testing.T, f passFixture) {
				dropRecord(t, f)
				if err := os.RemoveAll(f.inst); err != nil {
					t.Fatal(err)
				}
				inst = makeReapInstance(t, f.root, dispInstOld)
				writeDispatchMarkerAt(t, inst, time.Now().Add(-2*removalpass.DispatchBackstopTTL))
				if prepare != nil {
					prepare(t, inst)
				}
			}, reap)(t)
			r.inst = inst
			return r
		}
	}
	routes["reap of a dispatched instance with no session record"] = onlyMarker(nil)
	routes["reap finishes an interrupted removal with no session record"] = onlyMarker(func(t *testing.T, inst string) {
		setLifecycle(t, inst, workspace.LifecycleRemoving)
	})
	routes["reap finishes the last steps of a removal"] = pass(func(t *testing.T, f passFixture) {
		dropRecord(t, f)
		if err := os.RemoveAll(f.inst); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(f.inst, workspace.StateDir), 0o755); err != nil {
			t.Fatal(err)
		}
	}, reap)

	// A stopped session whose work the workspace's command calls over.
	marked := func(f markedPass, run func() string) protectRoute {
		return protectRoute{root: f.root, inst: f.inst, jobs: f.jobsDir, run: run,
			removed: func() []string { return f.fake.removed },
			asked:   func() []string { return slices.Repeat([]string{"over"}, f.overAsked()) }}
	}
	routes["reap of a unit that is over"] = func(t *testing.T) protectRoute {
		f := newMarkedPass(t, 0, true)
		// The pass prints no line for a stopped unit it leaves; its result says why.
		return marked(f, func() string {
			var why strings.Builder
			for _, o := range f.run(t).Outcomes {
				if o.Over != nil {
					fmt.Fprintln(&why, o.Name, o.Over.Skipped)
				}
			}
			return why.String() + f.stderr.String()
		})
	}
	for name, args := range map[string][]string{"retire": nil, "retire past not over": {"--" + retireOverrideFlag}} {
		routes[name] = func(t *testing.T) protectRoute {
			f := newRetireFixture(t, true)
			return marked(f.markedPass, func() string {
				out, errOut, err := f.run(t, append([]string{"test-ws-pass"}, args...)...)
				return said(out, errOut, err)
			})
		}
	}

	for name, args := range map[string][]string{"cleanup": nil, "cleanup --discard-unpushed": {"--" + cleanupDiscardUnpushedFlag}} {
		routes[name] = func(t *testing.T) protectRoute {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			log := cleanupGate(t, f.root, "")
			return protectRoute{root: f.root, inst: f.inst, jobs: f.jobs, asked: logged(t, log),
				removed: func() []string { return f.rms },
				run: func() string {
					out, errOut, err := f.run(t, append([]string{tgtAlpha.sessionID}, args...)...)
					return said(out, errOut, err)
				}}
		}
	}

	destroy := func(force, whole bool, prepare func(t *testing.T, root string)) func(*testing.T) protectRoute {
		return func(t *testing.T) protectRoute {
			lockTestHome(t)
			root, _ := destroyScanInstance(t, nil)
			alpha := filepath.Join(root, "alpha")
			mapNamedSession(t, root, passSessionID, alpha, "worker")
			fake := &fakeClaudeSessions{rows: []removalpass.ClaudeSessionRow{unrelatedRow()}}
			installFakeClaudeSessions(t, fake)
			log := cleanupGate(t, root, "")
			stderr := quietDestroyCmd()
			args, confirm := []string{"alpha"}, ""
			if whole {
				args, confirm = nil, "testws"
			}
			setDestroyFlags(t, force, whole, confirm)
			if prepare != nil {
				prepare(t, root)
			}
			return protectRoute{root: root, inst: alpha, asked: logged(t, log),
				removed: func() []string { return fake.removed },
				run:     func() string { return said("", stderr.String(), runDestroy(destroyCmd, args)) }}
		}
	}
	routes["destroy"] = destroy(false, false, nil)
	routes["destroy --force"] = destroy(true, false, nil)
	routes["destroy finishes an interrupted removal"] = destroy(false, false, func(t *testing.T, root string) {
		setLifecycle(t, filepath.Join(root, "alpha"), workspace.LifecycleRemoving)
	})
	routes["destroy of the whole workspace"] = destroy(true, true, nil)

	for name, force := range map[string]bool{"reset": false, "reset --force": true} {
		routes[name] = func(t *testing.T) protectRoute {
			lockTestHome(t)
			root, inst, _ := resetCheckInstance(t, nil)
			fake := &fakeClaudeSessions{rows: []removalpass.ClaudeSessionRow{unrelatedRow()}}
			installFakeClaudeSessions(t, fake)
			log := cleanupGate(t, root, "")
			resetForce = force
			return protectRoute{root: root, inst: inst, asked: logged(t, log),
				removed: func() []string { return fake.removed },
				run:     func() string { err, errOut := runResetCheck(t); return said("", errOut, err) }}
		}
	}

	// The watch commands. discard stops a session first, the others find it gone.
	discard := func(run func(*testing.T, *discardEnv, watch.StagedRecord) string) func(*testing.T) protectRoute {
		return func(t *testing.T) protectRoute {
			d := newDiscardEnv(t, threeStagedPRs())
			d.destroyForReal()
			rec := d.recordFor(t, 2)
			log := cleanupGate(t, d.root, "")
			about := func() []string {
				return slices.DeleteFunc(gateRuns(t, log), func(l string) bool { return !strings.Contains(l, rec.InstancePath) })
			}
			return protectRoute{root: d.root, inst: rec.InstancePath, jobs: filepath.Join(d.jobsDir, rec.ShortID), asked: about,
				removed: func() []string {
					return slices.DeleteFunc(slices.Concat(d.claude.stops, d.claude.rms), func(id string) bool { return id != rec.ShortID })
				},
				run: func() string { return run(t, d, rec) }}
		}
	}
	routes["watch discard of one review"] = discard(func(t *testing.T, d *discardEnv, rec watch.StagedRecord) string {
		out, errOut, err := d.discardNamed(t, rec.Handle, discardOpts{yes: true})
		return said(out, errOut, err)
	})

	document := func(prepare func(*testing.T, *docDraftEnv), run func(*testing.T, *docDraftEnv) string) func(*testing.T) protectRoute {
		return func(t *testing.T) protectRoute {
			f := newDocDraftEnv(t)
			f.dropSession(t)
			if prepare != nil {
				prepare(t, f)
			}
			log := cleanupGate(t, f.root, "")
			// The store lies outside the workspace and goes with the instance.
			return protectRoute{root: f.root, inst: f.rec.InstancePath, jobs: f.rec.KotoRoot, asked: logged(t, log),
				run: func() string { return run(t, f) }}
		}
	}
	docPass := func(t *testing.T, f *docDraftEnv) string { return f.docs.mustRun(t) }
	routes["watch prunes a document session"] = document(nil, docPass)
	routes["watch settles a staging that was cut short"] = document(cutShort, docPass)
	routes["watch prunes a decided document session"] = document(func(t *testing.T, f *docDraftEnv) {
		_, store, ok := documentStoreFor(f.root, f.rec.Handle, f.rec)
		if !ok {
			t.Fatal("the document has no store")
		}
		if err := os.MkdirAll(store.Decided(), 0o755); err != nil {
			t.Fatal(err)
		}
		f.rec.Decided = &watch.DocumentDecision{Handle: f.rec.Handle, Outcome: watch.DecisionDiscarded}
		if err := watch.SaveStagedRecord(f.root, f.rec); err != nil {
			t.Fatal(err)
		}
	}, docPass)
	routes["watch discard of a document session"] = document(nil, func(t *testing.T, f *docDraftEnv) string {
		out, errOut, err := f.discardNamed(t, f.rec.Handle, discardOpts{yes: true})
		return said(out, errOut, err)
	})

	for name, i := range map[string]int{"watch prunes a review whose session is gone": 0, "watch prunes a stale review": 1} {
		routes[name] = func(t *testing.T) protectRoute {
			lockTestHome(t)
			root := setupDispatchWorkspace(t)
			recs := stagePruneRecords(t, root)
			prevDestroy := destroyInstanceFunc
			destroyInstanceFunc = os.RemoveAll
			t.Cleanup(func() { destroyInstanceFunc = prevDestroy })
			log := cleanupGate(t, root, "")
			// The other record's instance isn't this case's.
			if err := os.Remove(stagedRecordFile(t, root, recs[1-i])); err != nil {
				t.Fatal(err)
			}
			return protectRoute{root: root, inst: recs[i].InstancePath, asked: logged(t, log), run: func() string {
				var out bytes.Buffer
				pruneStagedRecords(context.Background(), &out, root, &fakeFreshnessClient{}, map[string]bool{}, nil)
				return out.String()
			}}
		}
	}
	return routes
}

// said joins what a command printed with its error.
func said(out, errOut string, err error) string {
	if err != nil {
		errOut += "\n" + err.Error()
	}
	return out + errOut
}

// stagedRecordFile is the one file that holds rec.
func stagedRecordFile(t *testing.T, root string, rec watch.StagedRecord) string {
	t.Helper()
	for _, p := range pathsBelow(t, filepath.Join(root, workspace.StateDir)) {
		if filepath.Base(p) == rec.Handle+".json" {
			return p
		}
	}
	t.Fatalf("no file holds the record %s", rec.Handle)
	return ""
}

// cutShort makes the fixture's session one whose staging stopped at its launch.
func cutShort(t *testing.T, f *docDraftEnv) {
	t.Helper()
	rec := f.rec
	rec.Launched, rec.SessionID, rec.ShortID = false, "", ""
	if err := watch.SaveStagedRecord(f.root, rec); err != nil {
		t.Fatal(err)
	}
	st, err := watch.LoadDocState(f.root)
	if err != nil {
		t.Fatal(err)
	}
	st.Documents[watch.DocKey(docPassRepo, docPassBrief("alpha"))].State = watch.DocLaunching
	if err := watch.SaveDocState(f.root, st); err != nil {
		t.Fatal(err)
	}
}

// The build trees of a protected instance are trimmed as before: the list says
// that it stays, not that its build output does.
func TestProtect_IdleBuildTreesAreStillTrimmed(t *testing.T) {
	f, target := newTrimFixture(t)
	putOnList(t, f.root, f.inst)
	res := runActingPass(t, f)
	if res.Trimmed != 1 || !pathGone(target) {
		t.Errorf("trimmed %d, the build tree gone %v; want it trimmed\n%s", res.Trimmed, pathGone(target), f.stderr)
	}
	if pathGone(f.clone) || res.Reaped != 0 || !strings.Contains(f.stderr.String(), protectReasonText) {
		t.Errorf("reaped %d, clone gone %v; want the instance kept by its entry\n%s", res.Reaped, pathGone(f.clone), f.stderr)
	}
}

// niwa reap --verdict-only answers held for a protected instance, with the entry
// as the reason, and could-not-check when the list can't be read. It asks no
// command of the workspace.
func TestProtect_TheRemovalQuestion(t *testing.T) {
	for _, tc := range []struct{ name, answer string }{
		{"on the list", "held"},
		{"unreadable list", "could-not-check"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPassFixture(t)
			t.Setenv("HOME", filepath.Dir(f.jobsDir))
			asked := logged(t, cleanupGate(t, f.root, ""))
			putOnList(t, f.root, f.inst)
			want := protectReasonText
			if tc.answer != "held" {
				list := workspace.ReadProtected(f.root).Path
				writeTestFile(t, list, "{")
				want = filepath.Base(list)
			}
			out, errOut, err := runReapCommand(t, f.root, "--verdict-only", "--json")
			if err != nil {
				t.Fatalf("the question failed: %v\n%s", err, errOut)
			}
			units := decodeVerdictsStrictly(t, strings.NewReader(out)).Units
			if len(units) != 1 || units[0].Answer != tc.answer || !strings.Contains(units[0].Checks[0].Evidence, want) {
				t.Errorf("want %s with %q in the reason:\n%s", tc.answer, want, out)
			}
			if got := asked(); len(got) != 0 {
				t.Errorf("a workspace command was asked: %v", got)
			}
		})
	}
}

// A session record whose instance is gone stays while an entry names that
// instance, and the workspace's on-reap command isn't run for it.
func TestProtect_ASweepLeavesTheRecordOfAMissingInstance(t *testing.T) {
	for _, protected := range []bool{false, true} {
		f := newStoredMappingFixture(t)
		stderr := captureReapStderr(t)
		stubDestroyAll(t)
		if protected {
			putOnList(t, f.root, f.gone)
		}
		if _, err := reapWorkspace(f.root, f.jobsDir, time.Now()); err != nil {
			t.Fatal(err)
		}
		if got := mappingExists(t, f.root, reapDeadSessionID); got != protected {
			t.Errorf("protected %v: the session record is there: %v\n%s", protected, got, stderr)
		}
		if got := ranFor(t, f.logPath, reapDeadSessionID); got == protected {
			t.Errorf("protected %v: the on-reap command ran: %v", protected, got)
		}
	}
}

// The automatic sweep leaves the worktrees of a protected instance. A person who
// names one, and the end of the agent's session that made it, remove it as ever.
func TestProtect_WorktreesOfAProtectedInstance(t *testing.T) {
	setup := func(t *testing.T) *createFlowFixture {
		f := newCreateFlowFixture(t)
		resetSessionCreateFlags(t)
		t.Cleanup(func() { resetSessionCreateFlags(t) })
		return f
	}
	t.Run("the sweep", func(t *testing.T) {
		f := setup(t)
		t.Setenv("NIWA_REAP_IDLE_GRACE", "24h")
		jobs := scratchJobsDir(t)
		liveCreateFlowOrigin(t, f)
		st := createHookWorktreeFor(t, f, "idle", otherSessionID, idleTranscript(t, 48*time.Hour))
		backdate(t, f, st, 48*time.Hour)
		putOnList(t, f.root, f.root)
		if n, said := sweep(t, f, jobs); n != 0 || !strings.Contains(said, protectReasonText) {
			t.Errorf("the sweep removed %d; want none, and the entry's reason\n%s", n, said)
		}
		assertKept(t, f, st)

		home, _ := os.UserHomeDir()
		if err := os.RemoveAll(filepath.Join(home, ".niwa")); err != nil {
			t.Fatal(err)
		}
		if n, said := sweep(t, f, jobs); n != 1 {
			t.Errorf("without the list the sweep removed %d; want 1\n%s", n, said)
		}
		assertRemoved(t, f, st)
	})
	t.Run("by name and at the end of its session", func(t *testing.T) {
		f := setup(t)
		scratchJobsDir(t)
		named, ended := createViaHook(t, f, "named"), createViaHook(t, f, "ended")
		putOnList(t, f.root, f.root)

		resetSessionCreateFlags(t)
		t.Chdir(f.repoPath)
		sessionDestroyByPath = named.WorktreePath
		t.Cleanup(func() { sessionDestroyByPath = "" })
		var out bytes.Buffer
		sessionDestroyCmd.SetOut(&out)
		sessionDestroyCmd.SetErr(&out)
		t.Cleanup(func() { sessionDestroyCmd.SetOut(os.Stdout); sessionDestroyCmd.SetErr(os.Stderr) })
		if err := runSessionDestroy(sessionDestroyCmd, nil); err != nil {
			t.Errorf("removing a worktree by its path: %v\n%s", err, &out)
		}
		assertWorktreeEnded(t, f, named)

		if _, errOut, err := runFromHook(t, f.repoPath, mustHookJSON(t, map[string]any{
			"hook_event_name": "WorktreeRemove", "session_id": "claude-sid", "worktree_path": ended.WorktreePath,
		})); err != nil {
			t.Errorf("the end of the session: %v\n%s", err, errOut)
		}
		assertWorktreeEnded(t, f, ended)
	})
}

// assertWorktreeEnded is assertRemoved for the ways that leave the branch.
func assertWorktreeEnded(t *testing.T, f *createFlowFixture, st worktree.SessionLifecycleState) {
	t.Helper()
	got, err := worktree.ReadSessionLifecycleState(f.sessionsDir, st.SessionID)
	if err != nil || got.Status != worktree.SessionStatusEnded || !pathGone(st.WorktreePath) {
		t.Errorf("status %q (%v), worktree gone %v; want it ended and gone", got.Status, err, pathGone(st.WorktreePath))
	}
}
