package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/testutil/holderstub"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// settleReview is a staged review with everything a discard changes: a running
// session, two open needs and the wait on them, a mapping and a trust grant.
// free is its twin, whose session nobody opens. looks stands in for what each
// look at the running processes finds once the review's koto wait is cleared,
// the step before its session goes, by its number from zero. Every process it
// gives is the session's own.
type settleReview struct {
	*discardEnv
	koto      *needKoto
	rec, free watch.StagedRecord
	jobDir    string
	looks     func(look int) []removal.Process
	looked    []time.Time
}

func newSettleReview(t *testing.T) *settleReview {
	t.Helper()
	d := newDiscardEnv(t, threeStagedPRs())
	d.destroyForReal()
	s := &settleReview{discardEnv: d, koto: newFakeKoto(t), rec: d.recordFor(t, 2), free: d.recordFor(t, 3)}
	stubNeedKoto(t, s.koto.run)
	// A job entry is named by the first characters of its session's id.
	for r, id := range map[*watch.StagedRecord]string{&s.rec: unrecordedID, &s.free: secondID} {
		if err := os.RemoveAll(filepath.Join(d.jobsDir, r.ShortID)); err != nil {
			t.Fatal(err)
		}
		r.SessionID, r.ShortID = id, id[:8]
		writeJobStateFile(t, d.jobsDir, r.ShortID, id, r.InstancePath, map[string]any{"state": "running"})
	}
	s.jobDir = filepath.Join(d.jobsDir, s.rec.ShortID)
	giveTwoLaneNeeds(&s.rec, s.koto)
	for _, r := range []watch.StagedRecord{s.rec, s.free} {
		saveRecord(t, d.root, r)
		if err := workspace.WriteSessionMapping(d.root, reviewMapping(r)); err != nil {
			t.Fatal(err)
		}
		if !seedReviewInstanceTrust(io.Discard, r.InstancePath, true) {
			t.Fatal("no trust was seeded for the instance")
		}
	}
	list, owns := removalpass.ListProcessesFunc, removalpass.SessionOwnsProcessFunc
	t.Cleanup(func() { removalpass.ListProcessesFunc, removalpass.SessionOwnsProcessFunc = list, owns })
	removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing {
		if s.koto.count("wait clear") == 0 {
			return &removal.Listing{}
		}
		look := len(s.looked)
		s.looked = append(s.looked, time.Now())
		if s.looks == nil {
			return &removal.Listing{}
		}
		return &removal.Listing{Procs: s.looks(look)}
	}
	removalpass.SessionOwnsProcessFunc = func(removal.Process, []string) (removal.Ownership, string) {
		return removal.OwnedBySession, ""
	}
	return s
}

// afterRm runs do once claude rm returned.
func afterRm(do func()) {
	rm := removalpass.RemoveClaudeSessionFunc // discardClaude.install restores it
	removalpass.RemoveClaudeSessionFunc = func(ctx context.Context, short string) (string, error) {
		out, err := rm(ctx, short)
		do()
		return out, err
	}
}

// worksIn is a process that works in dir.
func worksIn(dir string) []removal.Process {
	return []removal.Process{{PID: 1 << 30, Start: time.Now().Add(-time.Hour), Cwd: dir}}
}

// tree is every file below dirs with its content, lock files left out.
func tree(t *testing.T, dirs ...string) map[string]string {
	t.Helper()
	files := map[string]string{}
	for _, dir := range dirs {
		if err := filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
			if err != nil || !e.Type().IsRegular() || strings.HasSuffix(path, ".lock") {
				return err
			}
			data, err := os.ReadFile(path)
			files[path] = string(data)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	return files
}

func (s *settleReview) assertKept(t *testing.T, step string) (reason string) {
	t.Helper()
	res, errOut, code := s.discardJSON(t, s.rec.Handle)
	if code != 1 || res.Outcome != clidoc.WatchKept || res.Step != step || !exists(s.rec.InstancePath) || !recordThere(s.root, s.rec.Handle) {
		t.Fatalf("exit %d, %+v; want it kept at the %s step\n%s", code, res, step, errOut)
	}
	return res.Reason
}

func (s *settleReview) assertDiscarded(t *testing.T, rec watch.StagedRecord) {
	t.Helper()
	res, errOut, code := s.discardJSON(t, rec.Handle)
	if code != 0 || res.Outcome != clidoc.WatchDiscarded || !pathGone(rec.InstancePath) || recordThere(s.root, rec.Handle) {
		t.Errorf("exit %d, %+v; want it discarded\n%s", code, res, errOut)
	}
}

// A review whose session another program has open, or may have, is refused before
// anything of it changes, whether its folder is there or not. Its twin goes, and
// it goes too once the program has ended.
func TestOpenElsewhere_DiscardRefusesBeforeTheStop(t *testing.T) {
	for state, word := range openStates {
		for _, missing := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/folder missing %v", state, missing), func(t *testing.T) {
				s := newSettleReview(t)
				if missing {
					for _, rec := range []watch.StagedRecord{s.rec, s.free} {
						for _, dir := range []string{rec.InstancePath, filepath.Join(s.jobsDir, rec.ShortID)} {
							if err := os.RemoveAll(dir); err != nil {
								t.Fatal(err)
							}
						}
					}
				}
				holder := openedBy(t, state, s.jobsDir, s.rec.SessionID)
				dirs := []string{filepath.Dir(claudeUserConfig(t)), s.root}
				before, needs, wait := tree(t, dirs...), len(s.koto.calls), len(s.koto.wait)

				res, errOut, code := s.discardJSON(t, s.rec.Handle)
				if code != 1 || res.Outcome != clidoc.WatchKept || res.Step != clidoc.DiscardStepChecks {
					t.Fatalf("exit %d, %+v; want it kept at the checks\n%s", code, res, errOut)
				}
				assertKeptOpen(t, errOut, word)
				if !strings.Contains(res.Reason, fmt.Sprint(holder.PID)) || !strings.HasSuffix(res.Reason, "; then run discard again") {
					t.Errorf("the reason names no process or no next step: %s", res.Reason)
				}
				if len(s.claude.stops)+len(s.claude.rms) != 0 {
					t.Errorf("stops %v, rms %v; want the session left running", s.claude.stops, s.claude.rms)
				}
				if len(s.koto.calls) != needs || len(s.koto.wait) != wait {
					t.Errorf("koto was called: %v", s.koto.calls[needs:])
				}
				after := tree(t, dirs...)
				for path := range maps.Keys(after) {
					if after[path] != before[path] {
						t.Errorf("%s was written", path)
					}
					delete(before, path)
				}
				if len(before) != 0 {
					t.Errorf("removed: %v", slices.Collect(maps.Keys(before)))
				}

				s.assertDiscarded(t, s.free)
				holder.End()
				s.assertDiscarded(t, s.rec)
			})
		}
	}
}

// A program that opens the session after the first question keeps the instance,
// its record and its trust, and a second discard finishes: no need is withdrawn
// and no handled mark written a second time.
func TestOpenElsewhere_DiscardKeepsAReviewOpenedLate(t *testing.T) {
	for state, word := range openStates {
		for _, when := range []string{"during the wait", "after claude rm"} {
			t.Run(state+"/"+when, func(t *testing.T) {
				s := newSettleReview(t)
				key := resolvedKey(t, s.rec.InstancePath)
				var holder *holderstub.Process
				open := func() { holder = openedBy(t, state, s.jobsDir, s.rec.SessionID) }
				step, done, rms := clidoc.DiscardStepSession, "discard has already stopped its session", 0
				if when == "after claude rm" {
					afterRm(func() {
						if holder == nil {
							open()
						}
					})
					step, done, rms = clidoc.DiscardStepInstance, "its session is gone; its instance and record stay", 1
				} else {
					s.looks = func(look int) []removal.Process {
						if look == 0 {
							open()
							return worksIn(s.rec.InstancePath)
						}
						return nil
					}
				}
				reason := s.assertKept(t, step)
				if !strings.HasPrefix(reason, word+": ") || !strings.HasSuffix(reason, "; then run discard again ("+done+")") {
					t.Errorf("reason: %s", reason)
				}
				if len(s.claude.rms) != rms || len(s.claude.stops) != 1 {
					t.Errorf("stops %v, rms %v", s.claude.stops, s.claude.rms)
				}
				if !trustHolds(t, claudeUserConfig(t), key) {
					t.Error("the trust of an instance in use was withdrawn")
				}

				withdrawn := s.koto.count("decisions answer")
				if withdrawn != 2 {
					t.Fatalf("%d needs withdrawn, want 2", withdrawn)
				}
				handled := filepath.Join(s.root, ".niwa", "watch-handled")
				info, err := os.Stat(handled)
				if err != nil {
					t.Fatal(err)
				}
				holder.End()
				s.assertDiscarded(t, s.rec)
				if got := s.koto.count("decisions answer"); got != withdrawn {
					t.Errorf("%d needs withdrawn after the second discard, want still %d", got, withdrawn)
				}
				if again, err := os.Stat(handled); err != nil || !os.SameFile(info, again) || !again.ModTime().Equal(info.ModTime()) {
					t.Errorf("the handled marks were written again (%v)", err)
				}
			})
		}
	}
}

// A program that opens the session after claude rm from inside the instance is
// named as that program, and the instance keeps its trust.
func TestOpenElsewhere_DiscardNamesAProgramThatWorksInTheInstance(t *testing.T) {
	s := newSettleReview(t)
	key := resolvedKey(t, s.rec.InstancePath)
	removalpass.SessionOwnsProcessFunc = func(removal.Process, []string) (removal.Ownership, string) { // newSettleReview restores it
		return removal.NotOwned, "its environment holds no Claude Code session id"
	}
	var holder *holderstub.Process
	afterRm(func() {
		if holder == nil {
			holder = openedBy(t, "held", s.jobsDir, s.rec.SessionID)
			s.looks = func(int) []removal.Process { return worksIn(s.rec.InstancePath) }
		}
	})
	reason := s.assertKept(t, clidoc.DiscardStepInstance)
	if want := fmt.Sprintf("%s: quit pid %d ", openStates["held"], holder.PID); !strings.HasPrefix(reason, want) || !strings.HasSuffix(reason, "(its session is gone; its instance and record stay)") {
		t.Errorf("reason: %s", reason)
	}
	if !trustHolds(t, claudeUserConfig(t), key) {
		t.Error("the trust of an instance in use was withdrawn")
	}
	holder.End()
	s.looks = nil
	s.assertDiscarded(t, s.rec)
}

// A process of the session in the instance or its job directory is waited for.
// One that outlasts the wait keeps the review before claude rm runs, and a second
// discard finishes once it has ended.
func TestWatchDiscard_WaitsBeforeClaudeRm(t *testing.T) {
	for _, place := range []string{"the instance", "its job directory"} {
		for _, stopped := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/already stopped %v", place, stopped), func(t *testing.T) {
				setDiscardWait(t, 400*time.Millisecond)
				s := newSettleReview(t)
				if stopped {
					s.claude.setState(t, s.rec.ShortID, "done")
				}
				dir := s.rec.InstancePath
				if place != "the instance" {
					dir = s.jobDir
				}
				s.looks = func(int) []removal.Process { return worksIn(dir) }
				reason := s.assertKept(t, clidoc.DiscardStepSession)
				if !strings.Contains(reason, fmt.Sprintf("process %d, a process of its own session", 1<<30)) || !strings.Contains(reason, "; then run discard again") {
					t.Errorf("reason: %s", reason)
				}
				if strings.Contains(reason, "already stopped") == stopped {
					t.Errorf("the reason is wrong on who stopped the session: %s", reason)
				}
				if len(s.claude.rms) != 0 {
					t.Errorf("claude rm ran for %v", s.claude.rms)
				}
				first := len(s.looked)
				s.looks = func(look int) []removal.Process {
					if look-first < 2 {
						return worksIn(dir)
					}
					return nil
				}
				s.assertDiscarded(t, s.rec)
			})
		}
	}
}

// What a process of the session writes while discard waits is judged by the
// removal rule before anything goes, also for a session that was already stopped.
func TestWatchDiscard_AsksTheRuleAfterTheWait(t *testing.T) {
	for _, place := range []string{"the instance", "its job directory"} {
		for _, stopped := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/already stopped %v", place, stopped), func(t *testing.T) {
				s := newSettleReview(t)
				if stopped {
					s.claude.setState(t, s.rec.ShortID, "done")
				}
				dir, want := s.rec.InstancePath, "notes.md"
				write := func() { writeTestFile(t, filepath.Join(dir, want), "mine\n") }
				if place != "the instance" {
					dir, want = s.jobDir, "scratch"
					write = func() { unpushedWork(t, s.root, dir) }
				}
				s.looks = func(look int) []removal.Process {
					if look == 0 {
						write()
						return worksIn(dir)
					}
					return nil
				}
				if reason := s.assertKept(t, clidoc.DiscardStepSession); !strings.Contains(reason, want) {
					t.Errorf("the reason doesn't name %s: %s", want, reason)
				}
				if len(s.claude.rms) != 0 || !exists(s.jobDir) {
					t.Errorf("claude rm ran for %v", s.claude.rms)
				}
			})
		}
	}
}

// A filled build cache alone keeps no review: not when the rule is asked before
// the stop, nor after either wait, when the session's processes added to it.
func TestWatchDiscard_ABuildCacheAloneKeepsNoReview(t *testing.T) {
	s := newSettleReview(t)
	fill := func(name string) {
		writeTestFile(t, filepath.Join(watch.BuildCacheDir(s.rec.InstancePath), "c9", name), "built\n")
	}
	fill("before-d")
	s.looks = func(look int) []removal.Process {
		// Each wait looks twice, and finds a process the first time. The rule
		// looks once more after the second wait.
		if look != 0 && look != 2 {
			return nil
		}
		fill(fmt.Sprintf("look-%d-d", look))
		return worksIn(s.rec.InstancePath)
	}
	s.assertDiscarded(t, s.rec)
	if len(s.looked) != 5 {
		t.Errorf("discard looked at the processes %d times, want 5", len(s.looked))
	}
}

// The two waits share one limit, and only the time spent waiting counts: a claude
// rm that takes longer than the limit leaves the second wait what the first left.
func TestWatchDiscard_TheTwoWaitsShareOneLimit(t *testing.T) {
	if discardSettleWait != 10*time.Second {
		t.Errorf("discard waits up to %s, want ten seconds", discardSettleWait)
	}
	const limit = 3 * time.Second
	for _, ends := range []bool{true, false} {
		t.Run(fmt.Sprintf("the second process ends %v", ends), func(t *testing.T) {
			setDiscardWait(t, limit)
			s := newSettleReview(t)
			key := workspace.CanonicalPath(s.rec.InstancePath)
			if !trustHolds(t, claudeUserConfig(t), key) {
				t.Fatal("the instance has no trust to withdraw")
			}
			var began, removed time.Time
			s.looks = func(look int) []removal.Process {
				if removed.IsZero() {
					if look == 0 {
						began = time.Now()
					}
					if time.Since(began) < limit/2 {
						return worksIn(s.jobDir)
					}
					return nil
				}
				if ends && time.Since(removed) > limit/6 {
					return nil
				}
				return worksIn(s.rec.InstancePath)
			}
			afterRm(func() { time.Sleep(limit + limit/10); removed = time.Now() })
			if ends {
				s.assertDiscarded(t, s.rec)
				return
			}
			reason := s.assertKept(t, clidoc.DiscardStepInstance)
			if !strings.Contains(reason, "a process of its own session") || !strings.Contains(reason, "its session is gone") {
				t.Errorf("reason: %s", reason)
			}
			if trustHolds(t, claudeUserConfig(t), key) {
				t.Error("an instance kept for a process still has its trust")
			}
			firstLook := s.looked[slices.IndexFunc(s.looked, func(at time.Time) bool { return at.After(removed) })]
			if second := s.looked[len(s.looked)-1].Sub(firstLook); second > limit*3/4 || second < limit/6 {
				t.Errorf("the second wait took %s, want about %s", second, limit/2)
			}
		})
	}
}

// The background worker Claude Code listed before the stop is the session's own
// by its process id and start time. The same process under no listing row isn't.
func TestWatchDiscard_WaitsForTheListedWorker(t *testing.T) {
	for _, listed := range []bool{true, false} {
		t.Run(fmt.Sprintf("listed %v", listed), func(t *testing.T) {
			d, rec := stagedReview(t)
			d.destroyForReal()
			pid := hookIn(t, rec.InstancePath, 4*time.Second)
			if listed {
				d.claude.pid = pid
			}
			res, errOut, code := d.discardJSON(t, rec.Handle)
			if listed && (code != 0 || res.Outcome != clidoc.WatchDiscarded) {
				t.Errorf("exit %d, %+v; want it discarded\n%s", code, res, errOut)
			}
			if !listed && (code != 1 || !strings.Contains(res.Reason, fmt.Sprintf("process %d", pid)) || len(d.claude.rms) != 0) {
				t.Errorf("exit %d, %+v, rms %v; want it kept\n%s", code, res, d.claude.rms, errOut)
			}
		})
	}
}

// The worker's process id and start time are read before the stop: one that ends
// with the stop can't be read after it, and is still known for what it leaves.
func TestWatchDiscard_RecordsTheWorkerBeforeTheStop(t *testing.T) {
	s := newSettleReview(t)
	removalpass.SessionOwnsProcessFunc = func(removal.Process, []string) (removal.Ownership, string) { // newSettleReview restores it
		return removal.NotOwned, "its environment holds no Claude Code session id"
	}
	pid := hookIn(t, t.TempDir(), time.Minute)
	read := func() (removal.ProcessInfo, error) {
		return removal.NewProcessEnv(os.Getenv("PATH"), s.root).ReadProcess(t.Context(), pid)
	}
	worker, err := read()
	if err != nil {
		t.Fatal(err)
	}
	s.claude.pid = pid
	stop := stopSessionFunc // discardClaude.install restores it
	stopSessionFunc = func(ctx context.Context, short string) error {
		if p, err := os.FindProcess(pid); err != nil || p.Kill() != nil {
			t.Errorf("the worker couldn't be ended (%v)", err)
		}
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			if _, err := read(); err != nil {
				return stop(ctx, short)
			}
		}
		t.Error("the worker can still be read")
		return stop(ctx, short)
	}
	s.looks = func(look int) []removal.Process {
		if look == 0 {
			return []removal.Process{{PID: pid, Start: worker.Start, Cwd: s.rec.InstancePath}}
		}
		return nil
	}
	s.assertDiscarded(t, s.rec)
}

// Claude Code can run a resumed session under a second id, which only its job
// entry gives. A program that opens the session under it once claude rm has
// deleted that entry still keeps the instance.
func TestOpenElsewhere_DiscardAsksAboutTheSecondIDAfterClaudeRm(t *testing.T) {
	const second = "cafe1234-0000-4000-8000-000000000004"
	s := newSettleReview(t)
	writeJobStateFile(t, s.jobsDir, s.rec.ShortID, s.rec.SessionID, s.rec.InstancePath, map[string]any{"state": "running", "resumeSessionId": second})
	afterRm(func() { openedBy(t, "held", s.jobsDir, second) })
	if reason := s.assertKept(t, clidoc.DiscardStepInstance); !strings.HasPrefix(reason, openStates["held"]+": ") {
		t.Errorf("reason: %s", reason)
	}
	if len(s.claude.rms) != 1 {
		t.Errorf("rms %v, want one", s.claude.rms)
	}
}

// A record with no session id is discarded after a warning, and kept while
// another session of its folder is open or while a staged record can't be read.
func TestOpenElsewhere_DiscardOfARecordWithNoSessionID(t *testing.T) {
	const warning = "warning: "
	for name, tc := range map[string]struct {
		arrange func(*testing.T, *discardEnv, watch.StagedRecord)
		word    string
		// gone is whether arrange takes the instance away.
		gone bool
	}{
		"nothing open": {},
		"another session of the folder open": {func(t *testing.T, d *discardEnv, _ watch.StagedRecord) {
			openedBy(t, "held", d.jobsDir, unrecordedID)
		}, openStates["held"], false},
		"a staged record that can't be read, and none that names a session": {func(t *testing.T, d *discardEnv, _ watch.StagedRecord) {
			if err := workspace.DeleteSessionMapping(d.root, unrecordedID); err != nil {
				t.Fatal(err)
			}
			writeTestFile(t, filepath.Join(d.root, ".niwa", "watch", "review_b-0a1b2c3d.json"), "{")
		}, openStates["can't tell"], false},
		"a staged record that can't be read, and the instance gone": {func(t *testing.T, d *discardEnv, rec watch.StagedRecord) {
			if err := errors.Join(workspace.DeleteSessionMapping(d.root, unrecordedID), os.RemoveAll(rec.InstancePath)); err != nil {
				t.Fatal(err)
			}
			writeTestFile(t, filepath.Join(d.root, ".niwa", "watch", "review_b-0a1b2c3d.json"), "{")
		}, openStates["can't tell"], true},
	} {
		t.Run(name, func(t *testing.T) {
			d, rec, _ := unrecordedReview(t)
			d.dismissSession(t)
			if tc.arrange != nil {
				tc.arrange(t, d, rec)
			}
			res, errOut, code := d.discardJSON(t, rec.Handle)
			if at := strings.Index(errOut, warning); at < 0 || !strings.Contains(errOut[at:], rec.Handle) {
				t.Errorf("no warning that names the review:\n%s", errOut)
			}
			if tc.word == "" {
				if code != 0 || res.Outcome != clidoc.WatchDiscarded || !pathGone(rec.InstancePath) {
					t.Errorf("exit %d, %+v; want it discarded\n%s", code, res, errOut)
				}
				return
			}
			if code != 1 || res.Outcome != clidoc.WatchKept || !recordThere(d.root, rec.Handle) || exists(rec.InstancePath) == tc.gone {
				t.Fatalf("exit %d, %+v; want it kept\n%s", code, res, errOut)
			}
			assertKeptOpen(t, errOut, tc.word)
			if tc.word == openStates["can't tell"] && !strings.Contains(res.Reason, "review_b-0a1b2c3d") {
				t.Errorf("the reason doesn't name the record to repair: %s", res.Reason)
			}
		})
	}
}

// A review whose own record can't be read is kept.
func TestWatchDiscard_AnUnreadableRecordIsKept(t *testing.T) {
	d, rec, _ := unrecordedReview(t)
	d.dismissSession(t)
	writeTestFile(t, filepath.Join(d.root, ".niwa", "watch", rec.Handle+".json"), "{")
	for form, run := range discardForms {
		_, errOut, err := runDiscardWith(t, discardOpts{jsonOut: true}, func(r *discardRun) error { return run(r, d, rec) })
		if (err == nil && form == "by name") || !exists(rec.InstancePath) || len(*d.destroyed) != 0 {
			t.Errorf("%s: %v, destroyed %v; want it kept\n%s", form, err, *d.destroyed, errOut)
		}
	}
}
