package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionhold"
	"github.com/tsukumogami/niwa/internal/testutil/holderstub"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// openStates is the two answers that keep a session's folder and records, and
// the reason word of each.
var openStates = map[string]string{
	"held":       sessionhold.ReasonOpenElsewhere,
	"can't tell": sessionhold.ReasonOpenElsewhereUnknown,
}

// openedBy starts a process that has session open and works outside the
// workspace. Its record says no kind when niwa isn't to be able to tell.
func openedBy(t *testing.T, state, jobsDir, session string) *holderstub.Process {
	t.Helper()
	h := holderstub.Holder{
		SessionsDir: filepath.Join(filepath.Dir(jobsDir), "sessions"), Session: session,
		Kind: "interactive", Entrypoint: "sdk-ts", Dir: t.TempDir(),
	}
	if state == "can't tell" {
		h.Kind = ""
	}
	p, err := holderstub.Start(h)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.End)
	return p
}

// beforeOpenRead runs do right before the nth read of Claude Code's records from
// here on. The function it returns gives the number of reads there were.
func beforeOpenRead(t *testing.T, n int, do func()) func() int {
	t.Helper()
	reads, read := 0, removalpass.ReadOpenRecordsFunc
	removalpass.ReadOpenRecordsFunc = func(c sessionhold.Config) *sessionhold.Snapshot {
		if reads++; reads == n {
			do()
		}
		return read(c)
	}
	t.Cleanup(func() { removalpass.ReadOpenRecordsFunc = read })
	return func() int { return reads }
}

// assertKeptOpen checks that said gives the kept reason word, and doesn't name
// the command that ends a registered hold, which can't end this one.
func assertKeptOpen(t *testing.T, said, word string) {
	t.Helper()
	if !strings.Contains(said, ": "+word+": ") {
		t.Errorf("the reason doesn't start with %q:\n%s", word, said)
	}
	if strings.Contains(said, "niwa hold end") {
		t.Errorf("niwa hold end can't end this:\n%s", said)
	}
}

// openReviews is two staged reviews whose job entries are gone. Tests open the
// session of held and never the one of free.
type openReviews struct {
	*discardEnv
	held, free watch.StagedRecord
}

func newOpenReviews(t *testing.T) *openReviews {
	t.Helper()
	d := newDiscardEnv(t, threeStagedPRs())
	d.destroyForReal()
	p := &openReviews{discardEnv: d, held: d.recordFor(t, 2), free: d.recordFor(t, 3)}
	for _, rec := range []watch.StagedRecord{p.held, p.free} {
		if err := os.RemoveAll(filepath.Join(d.jobsDir, rec.ShortID)); err != nil {
			t.Fatal(err)
		}
		if err := workspace.WriteSessionMapping(d.root, reviewMapping(rec)); err != nil {
			t.Fatal(err)
		}
		if !seedReviewInstanceTrust(io.Discard, rec.InstancePath, true) {
			t.Fatal("no trust was seeded for the instance")
		}
	}
	return p
}

// prune is what a watch pass does about rec.
func (p *openReviews) prune(t *testing.T, rec watch.StagedRecord) string {
	t.Helper()
	var out bytes.Buffer
	pruneStagedRecord(t.Context(), &out, p.root, rec.Handle, rec, nil, nil, nil, p.jobsDir,
		removalpass.NewOnReapStep(p.root, &out), removalpass.NewRemovalGate(p.root, removeStepWatchDiscard, &out), nil)
	return out.String()
}

// openNow runs watch open on rec, which has nothing to attach to.
func (p *openReviews) openNow(t *testing.T, rec watch.StagedRecord) string {
	t.Helper()
	var out bytes.Buffer
	err := openStagedReview(t.Context(), &out, p.root, rec.Handle, &fakeWatchOpenClient{})
	if err == nil {
		t.Fatal("open went ahead with no session to open")
	}
	return out.String() + err.Error()
}

// left reports which of rec's three parts are still there.
func (p *openReviews) left(rec watch.StagedRecord) (instance, mapping, record bool) {
	_, merr := workspace.ReadSessionMapping(p.root, rec.SessionID)
	_, rerr := watch.LoadStagedRecord(p.root, rec.Handle)
	return exists(rec.InstancePath), merr == nil, rerr == nil
}

func (p *openReviews) assertWhole(t *testing.T, rec watch.StagedRecord, said string) {
	t.Helper()
	if inst, mapping, record := p.left(rec); !inst || !mapping || !record {
		t.Errorf("instance %v, mapping %v, record %v; want the review left whole\n%s", inst, mapping, record, said)
	}
}

func (p *openReviews) assertCleared(t *testing.T, rec watch.StagedRecord, said string) {
	t.Helper()
	if inst, mapping, record := p.left(rec); inst || mapping || record {
		t.Errorf("instance %v, mapping %v, record %v left; want all gone\n%s", inst, mapping, record, said)
	}
}

// A watch pass, and watch open, keep a review whose session is gone from Claude
// Code's list while another program has it open, and discard it once that ends.
// The pre-removal command isn't asked about a review that is kept.
func TestOpenElsewhere_KeepsAReview(t *testing.T) {
	routes := map[string]func(*openReviews, *testing.T, watch.StagedRecord) string{
		"pass": (*openReviews).prune, "open": (*openReviews).openNow,
	}
	for route, run := range routes {
		for state, word := range openStates {
			t.Run(route+"/"+state, func(t *testing.T) {
				p := newOpenReviews(t)
				gateLog := declareLoggingGate(t, p.root, "/never-kept")
				holder := openedBy(t, state, p.jobsDir, p.held.SessionID)
				said := run(p, t, p.held)
				p.assertWhole(t, p.held, said)
				assertKeptOpen(t, said, word)
				if ran := gateRuns(t, gateLog); len(ran) != 0 {
					t.Errorf("the pre-removal command was asked: %q", ran)
				}
				p.assertCleared(t, p.free, run(p, t, p.free))
				holder.End()
				p.assertCleared(t, p.held, run(p, t, p.held))
			})
		}
	}
}

// A pass removes nothing of a review whose session is live, so it brings the
// record up to date whoever has the session open, and also when the record gives
// no session id.
func TestOpenElsewhere_ALiveReviewIsKeptUpToDate(t *testing.T) {
	for state := range openStates {
		for _, noID := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/no session id %v", state, noID), func(t *testing.T) {
				p := newOpenReviews(t)
				rec := p.held
				writeJobStateFile(t, p.jobsDir, rec.ShortID, rec.SessionID, rec.InstancePath, map[string]any{"state": "running"})
				openedBy(t, state, p.jobsDir, rec.SessionID)
				if noID {
					rec.SessionID = ""
				}
				if err := watch.SaveStagedRecord(p.root, rec); err != nil {
					t.Fatal(err)
				}
				var out bytes.Buffer
				pruneStagedRecord(t.Context(), &out, p.root, rec.Handle, rec, nil, map[string]bool{}, nil, p.jobsDir,
					removalpass.NewOnReapStep(p.root, &out), removalpass.NewRemovalGate(p.root, removeStepWatchDiscard, &out), nil)
				got, err := watch.LoadStagedRecord(p.root, rec.Handle)
				if err != nil || !exists(rec.InstancePath) {
					t.Fatalf("the review went: %v\n%s", err, &out)
				}
				if got.State != watch.StateStale || !strings.Contains(out.String(), "still live") {
					t.Errorf("the record's state is %q, want %q\n%s", got.State, watch.StateStale, &out)
				}
			})
		}
	}
}

// A pass reads who has the session open once before anything, once after the
// pre-removal command and twice in the removal rule. A program that opens it
// before the second read or before the last one still keeps the whole review, also
// one that holds only a filled build cache, which keeps nothing by itself.
func TestOpenElsewhere_KeepsAReviewOpenedDuringThePass(t *testing.T) {
	const reads = 4
	for state, word := range openStates {
		for _, at := range []int{2, reads} {
			for _, cached := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/read %d/build cache %v", state, at, cached), func(t *testing.T) {
					p := newOpenReviews(t)
					if cached {
						for _, rec := range []watch.StagedRecord{p.held, p.free} {
							writeTestFile(t, filepath.Join(rec.InstancePath, cacheEntryRel), "x")
						}
					}
					key := resolvedKey(t, p.held.InstancePath)
					count := beforeOpenRead(t, 0, nil)
					p.assertCleared(t, p.free, p.prune(t, p.free))
					if n := count(); n != reads {
						t.Fatalf("the discard of a free review read %d times, want %d", n, reads)
					}
					beforeOpenRead(t, at, func() { openedBy(t, state, p.jobsDir, p.held.SessionID) })
					said := p.prune(t, p.held)
					p.assertWhole(t, p.held, said)
					assertKeptOpen(t, said, word)
					if cached && !exists(filepath.Join(p.held.InstancePath, cacheEntryRel)) {
						t.Errorf("the build cache of an instance in use was removed\n%s", said)
					}
					if !trustHolds(t, claudeUserConfig(t), key) {
						t.Errorf("the trust of an instance in use was withdrawn\n%s", said)
					}
				})
			}
		}
	}
}

// An undecided document whose session is open elsewhere keeps its instance, its
// record and its koto store from the pass and from watch open, whether it was
// open from the start or was opened during the pass.
func TestOpenElsewhere_KeepsADocument(t *testing.T) {
	prune := func(t *testing.T, f *docDraftEnv) string {
		var out bytes.Buffer
		pruneStagedDocument(t.Context(), &out, f.root, f.rec.Handle, f.rec, f.jobsDir,
			removalpass.NewOnReapStep(f.root, &out), removalpass.NewRemovalGate(f.root, removeStepWatchDiscard, &out))
		return out.String()
	}
	open := func(t *testing.T, f *docDraftEnv) string {
		var out bytes.Buffer
		err := openStagedReview(t.Context(), &out, f.root, f.rec.Handle, &fakeWatchOpenClient{})
		if err == nil {
			t.Fatal("open went ahead with no session to open")
		}
		return out.String() + err.Error()
	}
	for state, word := range openStates {
		for _, c := range []struct {
			name string
			at   int
			run  func(*testing.T, *docDraftEnv) string
		}{{"pass", 1, prune}, {"pass, opened after the gate", 2, prune}, {"pass, opened last", 4, prune}, {"open", 1, open}} {
			t.Run(state+"/"+c.name, func(t *testing.T) {
				f := newDocDraftEnv(t)
				f.dropSession(t)
				var holder *holderstub.Process
				beforeOpenRead(t, c.at, func() { holder = openedBy(t, state, f.jobsDir, f.rec.SessionID) })
				said := c.run(t, f)
				f.assertWhole(t, said)
				assertKeptOpen(t, said, word)
				if holder == nil {
					t.Fatal("the session was never opened")
				}
				holder.End()
				f.assertGone(t, c.run(t, f))
			})
		}
	}
}

// A document whose draft was discarded is removed by the next pass, though its
// session can still be listed. The pass keeps it all while somebody has that
// session open, from the start or since the workspace's command ran.
func TestOpenElsewhere_KeepsADiscardedDraft(t *testing.T) {
	for state, word := range openStates {
		for _, late := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/late %v", state, late), func(t *testing.T) {
				f := newDocDraftEnv(t)
				if !stagedInstanceLiveFunc(f.jobsDir, f.rec.InstancePath) {
					t.Fatal("the session isn't listed any more")
				}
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
				if err := workspace.WriteSessionMapping(f.root, reviewMapping(f.rec)); err != nil {
					t.Fatal(err)
				}
				gate := declareLoggingGate(t, f.root, "/never-kept")
				prune := func() string {
					var out bytes.Buffer
					pruneStagedDocument(t.Context(), &out, f.root, f.rec.Handle, f.rec, f.jobsDir,
						removalpass.NewOnReapStep(f.root, &out), removalpass.NewRemovalGate(f.root, removeStepWatchDiscard, &out))
					return out.String()
				}
				left := func() (instance, mapping, record bool) {
					_, merr := workspace.ReadSessionMapping(f.root, f.rec.SessionID)
					_, rerr := watch.LoadStagedRecord(f.root, f.rec.Handle)
					return !pathGone(f.rec.InstancePath), merr == nil, rerr == nil
				}

				at, runs := 1, 0
				if late {
					at, runs = 2, 1
				}
				var holder *holderstub.Process
				beforeOpenRead(t, at, func() { holder = openedBy(t, state, f.jobsDir, f.rec.SessionID) })
				said := prune()
				if instance, mapping, record := left(); !instance || !mapping || !record {
					t.Fatalf("instance %v, mapping %v, record %v; want all three kept\n%s", instance, mapping, record, said)
				}
				assertKeptOpen(t, said, word)
				if got := len(gateRuns(t, gate)); got != runs {
					t.Errorf("the workspace's command ran %d times, want %d", got, runs)
				}
				holder.End()
				said = prune()
				if instance, mapping, record := left(); instance || mapping || record {
					t.Errorf("instance %v, mapping %v, record %v after the holder ended; want none\n%s", instance, mapping, record, said)
				}
			})
		}
	}
}

// The mapping of a review with neither a staged record nor an instance goes at
// the next pass, unless somebody has its session open.
func TestOpenElsewhere_KeepsAReviewsMapping(t *testing.T) {
	for state, word := range openStates {
		t.Run(state, func(t *testing.T) {
			p := newOpenReviews(t)
			for _, rec := range []watch.StagedRecord{p.held, p.free} {
				if err := os.RemoveAll(rec.InstancePath); err != nil {
					t.Fatal(err)
				}
				if err := watch.DeleteStagedRecord(p.root, rec.Handle); err != nil {
					t.Fatal(err)
				}
			}
			holder := openedBy(t, state, p.jobsDir, p.held.SessionID)
			sync := func() string {
				var out bytes.Buffer
				syncReviewMappings(&out, p.root, p.jobsDir)
				return out.String()
			}
			said := sync()
			_, held, _ := p.left(p.held)
			_, free, _ := p.left(p.free)
			if !held || free {
				t.Fatalf("the open session's mapping is there: %v, the free one's: %v\n%s", held, free, said)
			}
			assertKeptOpen(t, said, word)
			holder.End()
			said = sync()
			if _, held, _ = p.left(p.held); held {
				t.Errorf("the mapping is still there with nobody in the session\n%s", said)
			}
		})
	}
}

// The sweep keeps the worktree whose own session is open and removes the other
// one of the same instance, whether the session was open from the start or was
// opened after the first question.
func TestOpenElsewhere_KeepsAWorktreeFromTheSweep(t *testing.T) {
	for state, word := range openStates {
		for _, late := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/late %v", state, late), func(t *testing.T) {
				f, sts, jobs := newSweepLimitFixture(t, 1)
				newFakeGitHub(t, rateLimited)
				gateLog := declareLoggingGate(t, f.root, "/never-kept")
				st := createHookWorktreeFor(t, f, "open", heldSessionID, idleTranscript(t, 48*time.Hour))
				backdate(t, f, st, 48*time.Hour)
				// The open session is one of the instance's own.
				if err := workspace.WriteSessionMapping(f.root, workspace.SessionMapping{
					SessionID: heldSessionID, InstanceName: filepath.Base(f.root), InstancePath: f.root,
				}); err != nil {
					t.Fatal(err)
				}

				at := 1
				if late {
					at = 2
				}
				var holder *holderstub.Process
				beforeOpenRead(t, at, func() { holder = openedBy(t, state, jobs, heldSessionID) })
				n, out := sweep(t, f, jobs)
				if n != 1 || pathGone(st.WorktreePath) || !pathGone(sts[0].WorktreePath) {
					t.Errorf("the sweep removed %d; want the worktree of the session that isn't open alone:\n%s", n, out)
				}
				if !strings.Contains(out, "niwa: kept worktree ") {
					t.Errorf("the sweep doesn't say what it kept:\n%s", out)
				}
				assertKeptOpen(t, out, word)
				if asked := strings.Contains(strings.Join(gateRuns(t, gateLog), "\n"), st.WorktreePath); asked != late {
					t.Errorf("the pre-removal command was asked about the kept worktree: %v, want %v", asked, late)
				}
				if holder == nil {
					t.Fatal("the session was never opened")
				}
				holder.End()
				if n, out := sweep(t, f, jobs); n != 1 || !pathGone(st.WorktreePath) {
					t.Errorf("with no program the sweep removed %d:\n%s", n, out)
				}
			})
		}
	}
}

// A worktree's record can lack the id of the session that made it. The sweep then
// goes by the name of the transcript, and keeps the worktree when that tells
// nothing either.
func TestOpenElsewhere_KeepsAWorktreeWhoseRecordHasNoSession(t *testing.T) {
	for name, tc := range map[string]struct{ transcript, open, word string }{
		"its transcript names an open session":        {heldSessionID, "held", openStates["held"]},
		"its transcript names one that can't be told": {heldSessionID, "can't tell", openStates["can't tell"]},
		"its transcript names no session":             {"transcript", "", openStates["can't tell"]},
	} {
		t.Run(name, func(t *testing.T) {
			f, sts, jobs := newSweepLimitFixture(t, 1)
			newFakeGitHub(t, rateLimited)
			transcript := filepath.Join(t.TempDir(), tc.transcript+".jsonl")
			if err := os.Rename(idleTranscript(t, 48*time.Hour), transcript); err != nil {
				t.Fatal(err)
			}
			st := createHookWorktreeFor(t, f, "open", heldSessionID, transcript)
			stripJobFields(t, f, st)
			backdate(t, f, st, 48*time.Hour)

			var holder *holderstub.Process
			if tc.open != "" {
				holder = openedBy(t, tc.open, jobs, heldSessionID)
			}
			_, out := sweep(t, f, jobs)
			if pathGone(st.WorktreePath) || !pathGone(sts[0].WorktreePath) {
				t.Errorf("want the other worktree removed and this one kept:\n%s", out)
			}
			assertKeptOpen(t, out, tc.word)
			if holder == nil {
				if !strings.Contains(out, "niwa worktree destroy "+st.SessionID) {
					t.Errorf("the sweep doesn't name the way out:\n%s", out)
				}
				return
			}
			holder.End()
			if _, out := sweep(t, f, jobs); !pathGone(st.WorktreePath) {
				t.Errorf("with no program the sweep kept the worktree:\n%s", out)
			}
		})
	}
}

// A held session's record is kept when its folder is missing.
func TestOpenElsewhere_TheFolderIsMissing(t *testing.T) {
	routes := map[string]func(*openReviews, *testing.T, watch.StagedRecord) string{
		"pass": (*openReviews).prune,
		"open": (*openReviews).openNow,
		"discard": func(p *openReviews, t *testing.T, rec watch.StagedRecord) string {
			res, errOut, _ := p.discardJSON(t, rec.Handle)
			return res.Reason + errOut
		},
	}
	// The instance of the hold is the review's by its path, or by the dispatch
	// id its launch record gives.
	holds := map[string]func(t *testing.T, p *openReviews){
		"by path": func(t *testing.T, p *openReviews) {
			holdSession(t, p.root, p.held.InstancePath, retaskTestOtherSID)
		},
		"by dispatch id": func(t *testing.T, p *openReviews) {
			if err := workspace.WriteLaunchRecord(p.root, workspace.LaunchRecord{
				DispatchID: holdTestDispatch, SessionID: p.held.SessionID, Agent: "claude",
				InstanceName: filepath.Base(p.held.InstancePath), WrittenAt: time.Now(),
			}); err != nil {
				t.Fatal(err)
			}
			holdSession(t, p.root, filepath.Join(p.root, "test-ws+moved-dddddddd"), retaskTestOtherSID)
		},
	}
	for route, run := range routes {
		for name, hold := range holds {
			t.Run(route+"/"+name, func(t *testing.T) {
				p := newOpenReviews(t)
				for _, rec := range []watch.StagedRecord{p.held, p.free} {
					if err := os.RemoveAll(rec.InstancePath); err != nil {
						t.Fatal(err)
					}
				}
				hold(t, p)
				said := run(p, t, p.held)
				if _, mapping, record := p.left(p.held); !mapping || !record || !strings.Contains(said, retaskTestOtherSID) {
					t.Errorf("mapping %v, record %v; want both kept for the hold\n%s", mapping, record, said)
				}
				p.assertCleared(t, p.free, run(p, t, p.free))
				dropHold(t, p.root, retaskTestOtherSID)
				p.assertCleared(t, p.held, run(p, t, p.held))
			})
		}
	}
}

// A person's discard doesn't ask about processes, whether the review's folder is
// there or not.
func TestOpenElsewhere_DiscardGoesAhead(t *testing.T) {
	for state := range openStates {
		for _, missing := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/folder missing %v", state, missing), func(t *testing.T) {
				d := newDiscardEnv(t, threeStagedPRs())
				d.destroyForReal()
				open, free := d.recordFor(t, 2), d.recordFor(t, 3)
				openedBy(t, state, d.jobsDir, open.SessionID)
				for _, rec := range []watch.StagedRecord{open, free} {
					if missing {
						if err := os.RemoveAll(rec.InstancePath); err != nil {
							t.Fatal(err)
						}
					}
					res, errOut, code := d.discardJSON(t, rec.Handle)
					if code != 0 || res.Outcome != clidoc.WatchDiscarded || !pathGone(rec.InstancePath) {
						t.Errorf("exit %d, %+v; want it discarded\n%s", code, res, errOut)
					}
				}
			})
		}
	}
}

// spoilOpenRecords leaves nothing that tells who has a session open: Claude
// Code lists a session and has no folder of process records, and a staged record
// that can't be read may name any instance.
func spoilOpenRecords(t *testing.T, root, home string) {
	t.Helper()
	jobs := jobsDirFor(home)
	listJob(t, jobs, otherSessionID)
	if err := os.RemoveAll(filepath.Join(filepath.Dir(jobs), "sessions")); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(root, ".niwa", "watch", "review_b-0a1b2c3d.json"), "{")
}

// A failed staging takes back the instance it made, which no program was given,
// even when niwa can't tell who has a session open.
func TestOpenElsewhere_AFailedStagingTakesItsInstanceBack(t *testing.T) {
	t.Run("review", func(t *testing.T) {
		root, home := setupWatchCharEnv(t)
		fakes := installWatchCharFakes(t)
		destroyInstanceFunc = realDestroyInstance // installWatchCharFakes restores the original
		claudeListingOnPath(t)
		spoilOpenRecords(t, root, home)
		fakes.fetchErr = errors.New("boom")
		client := newPullHeadServer(t)
		cmd, stdout, stderr := newWatchCharCmd()
		if err := stageReview(cmd, root, root, "", client, watchCharPR, reviewPlan{}); err == nil {
			t.Fatal("stageReview succeeded, want the fetch error")
		}
		if fakes.provisioned.path == "" || !pathGone(fakes.provisioned.path) {
			t.Errorf("the instance %q is still there:\n%s%s", fakes.provisioned.path, stdout, stderr)
		}
	})
	t.Run("document", func(t *testing.T) {
		root, home := setupWatchCharEnv(t)
		fakes := installWatchCharFakes(t)
		destroyInstanceFunc = realDestroyInstance // installWatchCharFakes restores the original
		claudeListingOnPath(t)
		stubWatchTrust(t, home, false)
		stubKotoVersion(t, "koto 0.49.0")
		spoilOpenRecords(t, root, home)
		dispatchLaunch = func(context.Context, launchRequest) error { return os.ErrPermission }
		s, key := newTestDocumentSource(t, root, true)
		var stderr bytes.Buffer
		s.cmd.SetErr(&stderr)
		if _, err := stageOneDocument(t, s); err == nil {
			t.Fatal("Stage succeeded with a failing launch")
		}
		if fakes.provisioned.path == "" || !pathGone(fakes.provisioned.path) {
			t.Errorf("the instance %q is still there:\n%s", fakes.provisioned.path, &stderr)
		}
		if e := s.state.Documents[key]; e.State != watch.DocPending {
			t.Errorf("the document's state is %s, want pending", e.State)
		}
	})
}

// A document staging cut short before its session started has no session anyone
// could have open, so the next pass clears it, though niwa couldn't tell about
// one.
func TestOpenElsewhere_ACutShortStagingIsCleared(t *testing.T) {
	f := newDocDraftEnv(t)
	f.dropSession(t)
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
	if err := os.RemoveAll(filepath.Join(filepath.Dir(f.jobsDir), "sessions")); err != nil {
		t.Fatal(err)
	}
	out := f.docs.mustRun(t)
	if !pathGone(rec.InstancePath) {
		t.Errorf("the instance of a staging cut short is still there\n%s", out)
	}
	if _, err := watch.LoadStagedRecord(f.root, rec.Handle); err == nil {
		t.Errorf("the record of a staging cut short is still there\n%s", out)
	}
}

// Of a document session that started and whose record doesn't give its id, niwa
// can't tell whether it's open, so a pass keeps it. What discard names as the
// way out ends that: with the instance gone, the next pass clears the record.
func TestOpenElsewhere_ADocumentWithNoSessionID(t *testing.T) {
	for name, id := range map[string]string{"no id": "", "an id niwa can't use": "../x"} {
		t.Run(name, func(t *testing.T) {
			f := newDocDraftEnv(t)
			f.dropSession(t)
			f.rec.SessionID, f.rec.ShortID = id, ""
			if err := watch.SaveStagedRecord(f.root, f.rec); err != nil {
				t.Fatal(err)
			}
			prune := func() string {
				var out bytes.Buffer
				pruneStagedDocument(t.Context(), &out, f.root, f.rec.Handle, f.rec, f.jobsDir,
					removalpass.NewOnReapStep(f.root, &out), removalpass.NewRemovalGate(f.root, removeStepWatchDiscard, &out))
				return out.String()
			}
			said := prune()
			f.assertWhole(t, said)
			assertKeptOpen(t, said, sessionhold.ReasonOpenElsewhereUnknown)

			d := &discarder{ctx: t.Context(), root: f.root}
			way := "niwa destroy --force " + filepath.Base(f.rec.InstancePath) + " from the workspace root, which deletes unpushed work"
			for by, why := range map[string]string{"the pass": said, "discard": d.unusableSessionWhy(f.rec)} {
				if !strings.Contains(why, way) {
					t.Errorf("%s doesn't say %q:\n%s", by, way, why)
				}
			}
			if err := os.RemoveAll(f.rec.InstancePath); err != nil {
				t.Fatal(err)
			}
			said = prune()
			if _, err := watch.LoadStagedRecord(f.root, f.rec.Handle); err == nil {
				t.Errorf("the record is still there with its instance gone\n%s", said)
			}
		})
	}
}
