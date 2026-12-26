package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// niwa watch discard <name>, the steps' order and the --json document, over
// the same harness as watch_discard_test.go.

// discardOpts is how a test runs discard: yes and jsonOut are the flags, and
// stdin is what a person types.
type discardOpts struct {
	yes, jsonOut bool
	stdin        string
}

// runDiscardWith runs do on a discard command with opts and returns its
// standard output, its error stream and its error.
func runDiscardWith(t *testing.T, opts discardOpts, do func(*discardRun) error) (string, string, error) {
	t.Helper()
	cmd, out, errOut := newWatchCharCmd()
	cmd.SetIn(strings.NewReader(opts.stdin))
	r := &discardRun{cmd: cmd, out: out, yes: opts.yes, jsonOut: opts.jsonOut}
	if opts.jsonOut {
		r.out = errOut
	}
	err := do(r)
	return out.String(), errOut.String(), err
}

// discardNamed runs the single form against the harness's workspace.
func (d *discardEnv) discardNamed(t *testing.T, name string, opts discardOpts) (string, string, error) {
	t.Helper()
	return runDiscardWith(t, opts, func(r *discardRun) error { return r.named([]string{d.root}, name) })
}

// discardExit is the exit code niwa gives err.
func discardExit(err error) int {
	var coded *exitCodeError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &coded):
		return coded.code
	}
	return 1
}

func decodeDiscard(t *testing.T, out string) clidoc.WatchDiscard {
	t.Helper()
	var doc clidoc.WatchDiscard
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("standard output isn't one document: %v\n%s", err, out)
	}
	if doc.Schema != clidoc.KindWatchDiscard {
		t.Errorf("schema %q", doc.Schema)
	}
	return doc
}

// destroyForReal makes the stubbed destroy remove the instance's tree.
func (d *discardEnv) destroyForReal() {
	destroyInstanceFunc = func(path string) error { // newDiscardEnv restores the original
		*d.destroyed = append(*d.destroyed, path)
		return os.RemoveAll(path)
	}
}

// TestWatchDiscardOne_ByEachName: the handle, the session id and the short id
// each discard that one review. The others are untouched, and the next pass
// doesn't stage the discarded one again.
func TestWatchDiscardOne_ByEachName(t *testing.T) {
	names := map[string]func(watch.StagedRecord) string{
		"handle":     func(r watch.StagedRecord) string { return r.Handle },
		"session id": func(r watch.StagedRecord) string { return r.SessionID },
		"short id":   func(r watch.StagedRecord) string { return r.ShortID },
	}
	for what, name := range names {
		t.Run(what, func(t *testing.T) {
			d := newDiscardEnv(t, threeStagedPRs())
			d.destroyForReal()
			rec := d.recordFor(t, 2)

			out, errOut, err := d.discardNamed(t, name(rec), discardOpts{yes: true})
			if err != nil {
				t.Fatalf("discard: %v\n%s%s", err, out, errOut)
			}
			if !strings.Contains(out, "niwa watch: discarded ") || !strings.Contains(out, "(handle "+rec.Handle+")") {
				t.Errorf("no line saying the review was discarded:\n%s", out)
			}
			if !slices.Equal(*d.destroyed, []string{rec.InstancePath}) || !slices.Equal(d.claude.rms, []string{rec.ShortID}) || !slices.Equal(d.claude.stops, []string{rec.ShortID}) {
				t.Errorf("destroyed %v, stops %v, rms %v; want only the named review's", *d.destroyed, d.claude.stops, d.claude.rms)
			}
			if got := d.stagedNumbers(t); !slices.Equal(got, []int{1, 3}) {
				t.Errorf("staged %v, want [1 3]", got)
			}
			launches := d.launches
			d.pass(t)
			if got := d.stagedNumbers(t); d.launches != launches || !slices.Equal(got, []int{1, 3}) {
				t.Errorf("the next pass staged again: launches %d -> %d, staged %v", launches, d.launches, got)
			}
		})
	}
}

// TestWatchDiscardOne_ANameThatIsntOneReview: an unknown name, an empty one
// and one two reviews share each exit 2 with nothing removed.
func TestWatchDiscardOne_ANameThatIsntOneReview(t *testing.T) {
	d := newDiscardEnv(t, threeStagedPRs())
	shared := d.recordFor(t, 2).ShortID
	rec := d.recordFor(t, 3)
	rec.ShortID = shared
	if err := watch.SaveStagedRecord(d.root, rec); err != nil {
		t.Fatal(err)
	}
	for name, reason := range map[string]string{"watch_nothing_1": retaskUnknownTarget, shared: retaskAmbiguousTarget, "": clidoc.ReasonUsage} {
		out, errOut, err := d.discardNamed(t, name, discardOpts{yes: true})
		var refusal interface{ RefusalReason() string }
		if !errors.As(err, &refusal) || refusal.RefusalReason() != reason {
			t.Errorf("%q: %v, want %s\n%s%s", name, err, reason, out, errOut)
		}
	}
	if got := d.stagedNumbers(t); len(got) != 3 || len(d.claude.stops) != 0 || len(*d.destroyed) != 0 {
		t.Errorf("a refused name changed something: staged %v, stops %v, destroyed %v", got, d.claude.stops, *d.destroyed)
	}
}

// TestWatchDiscardOne_AFailedCheckKeepsTheWholeReview: each check that fails
// exits 1 with the review whole, and the document names the checks step.
func TestWatchDiscardOne_AFailedCheckKeepsTheWholeReview(t *testing.T) {
	cases := map[string]struct {
		arrange func(t *testing.T, d *discardEnv, rec watch.StagedRecord)
		want    string
		answer  string
	}{
		"pass lock held": {
			arrange: func(t *testing.T, d *discardEnv, _ watch.StagedRecord) {
				prev := scheduleLockWait
				scheduleLockWait = time.Nanosecond
				release, err := watch.TakePassLock(watchPassHome(t), d.root, 4121, time.Now())
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { scheduleLockWait = prev; release() })
			},
			want: "pid 4121", answer: clidoc.AnswerCouldNotCheck,
		},
		"instance lock held": {
			arrange: func(t *testing.T, _ *discardEnv, rec watch.StagedRecord) {
				release, err := instancelock.Take(rec.InstancePath, "test")
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(release)
			},
			want: "another command or program", answer: clidoc.AnswerCouldNotCheck,
		},
		"instance outside the workspace": {
			arrange: func(t *testing.T, d *discardEnv, rec watch.StagedRecord) {
				rec.InstancePath = t.TempDir()
				if err := watch.SaveStagedRecord(d.root, rec); err != nil {
					t.Fatal(err)
				}
			},
			want: "its instance path isn't one of this workspace's instances", answer: clidoc.AnswerHeld,
		},
		"missing path outside the workspace": {
			arrange: func(t *testing.T, d *discardEnv, rec watch.StagedRecord) {
				rec.InstancePath = filepath.Join(d.root, "..", "elsewhere")
				if err := watch.SaveStagedRecord(d.root, rec); err != nil {
					t.Fatal(err)
				}
			},
			want: "its instance path isn't one of this workspace's instances", answer: clidoc.AnswerHeld,
		},
		"unpushed work in the job directory": {
			arrange: func(t *testing.T, d *discardEnv, rec watch.StagedRecord) {
				unpushedRepo(t, filepath.Join(d.jobsDir, rec.ShortID, "scratch"))
			},
			// The repository has no remote to check its commits against.
			want: "repository check: job:scratch: ", answer: clidoc.AnswerCouldNotCheck,
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			d, rec, jobDir := judgeFirstReview(t)
			handled, _ := os.ReadFile(filepath.Join(d.root, ".niwa", "watch-handled"))
			c.arrange(t, d, rec)

			out, errOut, err := d.discardNamed(t, rec.Handle, discardOpts{jsonOut: true})
			if discardExit(err) != 1 {
				t.Errorf("exit %d (%v), want 1", discardExit(err), err)
			}
			doc := decodeDiscard(t, out)
			if len(doc.Reviews) != 1 {
				t.Fatalf("reviews %+v", doc.Reviews)
			}
			got := doc.Reviews[0]
			if got.Outcome != clidoc.WatchKept || got.Step != clidoc.DiscardStepChecks || got.Answer != c.answer || got.Handle != rec.Handle {
				t.Errorf("review %+v, want kept at checks, %s", got, c.answer)
			}
			if !strings.Contains(got.Reason, c.want) || !strings.Contains(errOut, c.want) {
				t.Errorf("reason %q and lines lack %q:\n%s", got.Reason, c.want, errOut)
			}
			if want := []string{"session", "instance", "mapping", "record"}; !slices.Equal(got.Left, want) {
				t.Errorf("left %v, want %v", got.Left, want)
			}
			if len(d.claude.stops) != 0 {
				t.Errorf("claude stop ran for %v", d.claude.stops)
			}
			if now, _ := os.ReadFile(filepath.Join(d.root, ".niwa", "watch-handled")); string(now) != string(handled) {
				t.Errorf("the handled set changed from %q to %q", handled, now)
			}
			assertReviewWhole(t, d, rec, jobDir, errOut)
		})
	}
}

// TestWatchDiscardOne_ARecordThatChangedUnderItsHandle: the review's file
// holds a handle another review is filed under, so its steps would reach the
// other one. Neither is touched.
func TestWatchDiscardOne_ARecordThatChangedUnderItsHandle(t *testing.T) {
	d := newDiscardEnv(t, threeStagedPRs())
	rec, other := d.recordFor(t, 2), d.recordFor(t, 3)
	path := filepath.Join(d.root, ".niwa", "watch", rec.Handle+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, path, strings.Replace(string(data), `"`+rec.Handle+`"`, `"`+other.Handle+`"`, 1))

	out, errOut, err := d.discardNamed(t, rec.SessionID, discardOpts{yes: true})
	if discardExit(err) != 1 || !strings.Contains(out, "isn't the one you named") {
		t.Errorf("exit %d (%v)\n%s%s", discardExit(err), err, out, errOut)
	}
	if len(d.claude.stops) != 0 || len(*d.destroyed) != 0 {
		t.Errorf("something was removed: stops %v, destroyed %v", d.claude.stops, *d.destroyed)
	}

	// --source keeps that record too, and discards the others.
	out, _, err = runDiscardWith(t, discardOpts{yes: true}, func(r *discardRun) error { return r.source("github") })
	if discardExit(err) != 1 || !strings.Contains(out, "its record holds another handle than the one it is filed under") {
		t.Errorf("--source: exit %d (%v)\n%s", discardExit(err), err, out)
	}
	if slices.Contains(*d.destroyed, rec.InstancePath) || len(*d.destroyed) != 2 {
		t.Errorf("destroyed %v, want every instance but %s", *d.destroyed, rec.InstancePath)
	}
}

// TestWatchDiscard_StopsAtEachStepAndFinishesWhenRunAgain makes each step
// fail in turn. Nothing after the failing step runs, the record stays, the
// document names the step and what is left, and a second run finishes
// without stopping or removing the session again.
func TestWatchDiscard_StopsAtEachStepAndFinishesWhenRunAgain(t *testing.T) {
	type state struct{ session, instance, mapping bool } // still there
	cases := []struct {
		step string
		// fail makes the step fail and returns what puts it right.
		fail  func(t *testing.T, d *discardEnv, rec watch.StagedRecord) (repair func())
		after state
		left  []string
		rms   int // claude rm runs across both runs
	}{
		{
			step: clidoc.DiscardStepMarkHandled,
			fail: func(t *testing.T, d *discardEnv, _ watch.StagedRecord) func() {
				path := filepath.Join(d.root, ".niwa", "watch-handled")
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				writeTestFile(t, path, "not a handled set\x00\n")
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(path, 0o755); err != nil {
					t.Fatal(err)
				}
				return func() {
					if err := os.Remove(path); err != nil {
						t.Fatal(err)
					}
					writeTestFile(t, path, string(data))
				}
			},
			after: state{true, true, true},
			left:  []string{"session", "instance", "mapping", "record"},
			rms:   1,
		},
		{
			step: clidoc.DiscardStepSession,
			fail: func(t *testing.T, d *discardEnv, rec watch.StagedRecord) func() {
				d.claude.rmErr = map[string]error{rec.ShortID: errors.New("rm refused")}
				return func() { d.claude.rmErr = nil }
			},
			after: state{true, true, true},
			left:  []string{"session", "instance", "mapping", "record"},
			rms:   2,
		},
		{
			step: clidoc.DiscardStepInstance,
			fail: func(t *testing.T, d *discardEnv, _ watch.StagedRecord) func() {
				destroyInstanceFunc = func(string) error { return errors.New("directory not empty") }
				return d.destroyForReal
			},
			after: state{false, true, true},
			left:  []string{"instance", "mapping", "record"},
			rms:   1,
		},
		{
			step: clidoc.DiscardStepMapping,
			fail: func(t *testing.T, _ *discardEnv, _ watch.StagedRecord) func() {
				prev := deleteSessionMappingFunc
				deleteSessionMappingFunc = func(string, string) error { return errors.New("read-only file system") }
				restore := func() { deleteSessionMappingFunc = prev }
				t.Cleanup(restore)
				return restore
			},
			after: state{false, false, true},
			left:  []string{"mapping", "record"},
			rms:   1,
		},
		{
			step: clidoc.DiscardStepRecord,
			fail: func(t *testing.T, _ *discardEnv, _ watch.StagedRecord) func() {
				prev := deleteStagedRecordFunc
				deleteStagedRecordFunc = func(string, string) error { return errors.New("read-only file system") }
				restore := func() { deleteStagedRecordFunc = prev }
				t.Cleanup(restore)
				return restore
			},
			after: state{false, false, false},
			left:  []string{"record"},
			rms:   1,
		},
	}
	forms := map[string]func(d *discardEnv, handle string) func(*discardRun) error{
		"one": func(d *discardEnv, handle string) func(*discardRun) error {
			return func(r *discardRun) error { return r.named([]string{d.root}, handle) }
		},
		"source": func(*discardEnv, string) func(*discardRun) error {
			return func(r *discardRun) error { return r.source("github") }
		},
	}
	for _, c := range cases {
		for form, run := range forms {
			t.Run(c.step+"/"+form, func(t *testing.T) {
				d, rec, jobDir := judgeFirstReview(t)
				d.destroyForReal()
				repair := c.fail(t, d, rec)
				do := run(d, rec.Handle)

				out, errOut, err := runDiscardWith(t, discardOpts{jsonOut: true}, do)
				if discardExit(err) != 1 {
					t.Fatalf("exit %d (%v), want 1\n%s", discardExit(err), err, errOut)
				}
				doc := decodeDiscard(t, out)
				if len(doc.Reviews) != 1 || doc.Reviews[0].Outcome != clidoc.WatchKept || doc.Reviews[0].Step != c.step ||
					!slices.Equal(doc.Reviews[0].Left, c.left) || doc.Reviews[0].Reason == "" {
					t.Errorf("reviews %+v, want one kept at %s with %v left", doc.Reviews, c.step, c.left)
				}
				got := state{session: !pathGone(jobDir), instance: !pathGone(rec.InstancePath)}
				if _, err := workspace.ReadSessionMapping(d.root, rec.SessionID); err == nil {
					got.mapping = true
				}
				if got != c.after {
					t.Errorf("after the failure: %+v still there, want %+v", got, c.after)
				}
				if staged := d.stagedNumbers(t); !slices.Equal(staged, []int{1}) {
					t.Fatalf("the record is gone: %v", staged)
				}

				repair()
				out, errOut, err = runDiscardWith(t, discardOpts{jsonOut: true}, do)
				if err != nil {
					t.Fatalf("the second run: %v\n%s", err, errOut)
				}
				if doc := decodeDiscard(t, out); len(doc.Reviews) != 1 || doc.Reviews[0].Outcome != clidoc.WatchDiscarded {
					t.Errorf("the second run's reviews: %+v", doc.Reviews)
				}
				if !pathGone(jobDir) || !pathGone(rec.InstancePath) || len(d.stagedNumbers(t)) != 0 {
					t.Errorf("the second run left something: staged %v", d.stagedNumbers(t))
				}
				if _, err := workspace.ReadSessionMapping(d.root, rec.SessionID); err == nil {
					t.Error("the second run left the mapping")
				}
				if len(d.claude.rms) != c.rms {
					t.Errorf("claude rm ran %d times, want %d", len(d.claude.rms), c.rms)
				}
			})
		}
	}
}

// TestWatchDiscard_TheLastCheckKeepsTheRecord: the rule passes the review
// until its session is gone, and then keeps the instance for what appeared in
// it. The instance, the mapping and the record all stay (issue 1335).
func TestWatchDiscard_TheLastCheckKeepsTheRecord(t *testing.T) {
	d, rec, _ := judgeFirstReview(t)
	rm := removalpass.RemoveClaudeSessionFunc
	removalpass.RemoveClaudeSessionFunc = func(ctx context.Context, short string) (string, error) {
		writeTestFile(t, filepath.Join(rec.InstancePath, "notes.txt"), "written while the session ended\n")
		return rm(ctx, short)
	}

	out, errOut, err := d.discardNamed(t, rec.Handle, discardOpts{jsonOut: true})
	if discardExit(err) != 1 {
		t.Errorf("exit %d (%v), want 1\n%s", discardExit(err), err, errOut)
	}
	doc := decodeDiscard(t, out)
	if len(doc.Reviews) != 1 || doc.Reviews[0].Step != clidoc.DiscardStepInstance || doc.Reviews[0].Answer != clidoc.AnswerHeld ||
		!strings.Contains(doc.Reviews[0].Reason, "the removal rule kept its instance") || !strings.Contains(doc.Reviews[0].Reason, "notes.txt") {
		t.Errorf("reviews %+v, want one held at the instance step for notes.txt", doc.Reviews)
	}
	if !strings.Contains(errOut, "left: instance, mapping, record") {
		t.Errorf("the kept line doesn't say what is left:\n%s", errOut)
	}
	if len(*d.destroyed) != 0 || !slices.Equal(d.claude.rms, []string{rec.ShortID}) {
		t.Errorf("destroyed %v, rms %v", *d.destroyed, d.claude.rms)
	}
	assertRecordAndMapping(t, d, rec)
}

// TestWatchDiscard_MarksThePullRequestAtItsLatestHead: a review that took a
// follow-up is marked at the head the last pass saw, not the one it was
// staged against.
func TestWatchDiscard_MarksThePullRequestAtItsLatestHead(t *testing.T) {
	d, rec, _ := judgeFirstReview(t)
	head := strings.Repeat("ab", 20)
	rec.HeadCommit = head
	if err := watch.SaveStagedRecord(d.root, rec); err != nil {
		t.Fatal(err)
	}
	if out, _, err := d.discardNamed(t, rec.Handle, discardOpts{yes: true}); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	data, err := os.ReadFile(filepath.Join(d.root, ".niwa", "watch-handled"))
	if err != nil || !strings.Contains(string(data), "acme/widget#1@"+head) {
		t.Errorf("handled set %q (%v), want #1 at %s", data, err, head)
	}
}

// TestWatchDiscardOne_Asks: at a terminal the question names the handle, the
// request, the title and the draft, and only yes goes on. Off a terminal,
// without --yes, nothing is discarded and the exit is 2.
func TestWatchDiscardOne_Asks(t *testing.T) {
	d, rec, jobDir := judgeFirstReview(t)
	rec.Title = "Fix the widget"
	if err := watch.SaveStagedRecord(d.root, rec); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(rec.InstancePath, watch.DefaultDraftRelPath), keptRestageDraft)

	for _, tty := range []struct{ in, err bool }{{false, true}, {true, false}} {
		IsStdinTTY = func() bool { return tty.in }
		IsStderrTTY = func() bool { return tty.err }
		out, errOut, err := d.discardNamed(t, rec.Handle, discardOpts{stdin: "yes\n"})
		if discardExit(err) != 2 || !strings.Contains(err.Error(), "--yes") || !strings.Contains(err.Error(), "Nothing was discarded") {
			t.Errorf("terminals %+v: exit %d, %v\n%s%s", tty, discardExit(err), err, out, errOut)
		}
	}
	IsStdinTTY = func() bool { return true }
	IsStderrTTY = func() bool { return true }
	for _, answer := range []string{"no\n", "y\n", ""} {
		out, errOut, err := d.discardNamed(t, rec.Handle, discardOpts{stdin: answer})
		if err != nil || !strings.Contains(out, "nothing was discarded") {
			t.Errorf("answer %q: %v\n%s%s", answer, err, out, errOut)
		}
		for _, want := range []string{rec.Handle, "acme/widget#1", "Fix the widget", "It has a draft"} {
			if !strings.Contains(errOut, want) {
				t.Errorf("the question lacks %q: %s", want, errOut)
			}
		}
	}
	if len(d.claude.stops) != 0 {
		t.Errorf("claude stop ran for %v", d.claude.stops)
	}
	assertReviewWhole(t, d, rec, jobDir, "")

	out, errOut, err := d.discardNamed(t, rec.Handle, discardOpts{stdin: "yes\n"})
	if err != nil || len(d.stagedNumbers(t)) != 0 || strings.Count(errOut, "Discard the staged review") != 1 {
		t.Errorf("yes: %v, staged %v\n%s%s", err, d.stagedNumbers(t), out, errOut)
	}
}

// TestWatchDiscardJSON_Source: --json asks nothing, prints one document for
// every review of the source and goes on past the one it keeps.
func TestWatchDiscardJSON_Source(t *testing.T) {
	d := newDiscardEnv(t, threeStagedPRs())
	kept := d.recordFor(t, 2)
	writeTestFile(t, filepath.Join(kept.InstancePath, "notes.txt"), "work\n")

	out, errOut, err := runDiscardWith(t, discardOpts{jsonOut: true}, func(r *discardRun) error { return r.source("github") })
	if discardExit(err) != 1 {
		t.Errorf("exit %d (%v), want 1\n%s", discardExit(err), err, errOut)
	}
	got := map[string]string{}
	for _, r := range decodeDiscard(t, out).Reviews {
		got[r.Request] = r.Outcome
		if r.Outcome == clidoc.WatchDiscarded && (r.Step != "" || r.Reason != "" || r.Left != nil) {
			t.Errorf("a discarded review has kept members: %+v", r)
		}
	}
	if len(got) != 3 || got["acme/widget#1"] != clidoc.WatchDiscarded || got["acme/widget#2"] != clidoc.WatchKept || got["acme/widget#3"] != clidoc.WatchDiscarded {
		t.Errorf("outcomes %v", got)
	}
	if strings.Contains(errOut, "Type yes") {
		t.Errorf("--json asked:\n%s", errOut)
	}
	if staged := d.stagedNumbers(t); !slices.Equal(staged, []int{2}) {
		t.Errorf("staged %v, want [2]", staged)
	}
}

// TestWatchDiscardJSON_SourceUnderAHeldPassLock: the document lists every
// review of the source as kept.
func TestWatchDiscardJSON_SourceUnderAHeldPassLock(t *testing.T) {
	d := newDiscardEnv(t, threeStagedPRs())
	prev := scheduleLockWait
	scheduleLockWait = time.Nanosecond
	t.Cleanup(func() { scheduleLockWait = prev })
	release, err := watch.TakePassLock(watchPassHome(t), d.root, 4121, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	out, _, err := runDiscardWith(t, discardOpts{jsonOut: true}, func(r *discardRun) error { return r.source("github") })
	if discardExit(err) != 1 || !strings.Contains(err.Error(), "nothing was discarded") {
		t.Errorf("exit %d (%v)", discardExit(err), err)
	}
	doc := decodeDiscard(t, out)
	if len(doc.Reviews) != 3 {
		t.Errorf("reviews %+v, want three", doc.Reviews)
	}
	for _, r := range doc.Reviews {
		if r.Outcome != clidoc.WatchKept || r.Step != clidoc.DiscardStepChecks || !strings.Contains(r.Reason, "pid 4121") {
			t.Errorf("review %+v", r)
		}
	}
	if got := d.stagedNumbers(t); len(got) != 3 || len(d.claude.stops) != 0 {
		t.Errorf("staged %v, stops %v", got, d.claude.stops)
	}
}

// TestWatchDiscardJSON_NothingStaged: the list is empty, not missing.
func TestWatchDiscardJSON_NothingStaged(t *testing.T) {
	newDiscardEnv(t, nil)
	out, _, err := runDiscardWith(t, discardOpts{jsonOut: true}, func(r *discardRun) error { return r.source("github") })
	if err != nil || !strings.Contains(out, `"reviews":[]`) {
		t.Errorf("%v: %s", err, out)
	}
}

// TestWatchDiscardArgs: a command line names exactly one of a review and a
// source.
func TestWatchDiscardArgs(t *testing.T) {
	cases := []struct {
		names  int
		source bool
		ok     bool
	}{{1, false, true}, {0, true, true}, {0, false, false}, {1, true, false}, {2, false, false}, {2, true, false}}
	for _, c := range cases {
		err := watchDiscardArgsError(c.names, c.source)
		var usage *usageRefusal
		if c.ok != (err == nil) || (!c.ok && (!errors.As(err, &usage) || discardExit(err) != 2)) {
			t.Errorf("%d names, --source %v: %v", c.names, c.source, err)
		}
	}
}
