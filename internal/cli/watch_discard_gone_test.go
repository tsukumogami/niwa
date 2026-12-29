package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionhold"
	"github.com/tsukumogami/niwa/internal/testutil/holderstub"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const wentOn = "found no sessions folder of Claude Code, and went on with "

// withoutProcessRecords is a review on a machine where Claude Code writes no
// process records. Its instance and its job entry are gone; its twin's aren't.
func withoutProcessRecords(t *testing.T) *settleReview {
	t.Helper()
	s := newSettleReview(t)
	for _, dir := range []string{s.rec.InstancePath, s.jobDir, s.sessionsDir()} {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func (s *settleReview) sessionsDir() string {
	return filepath.Join(filepath.Dir(s.jobsDir), "sessions")
}

// assertRecordKept discards the review and has its record stay at step.
func (s *settleReview) assertRecordKept(t *testing.T, step, word string) clidoc.WatchDiscardReview {
	t.Helper()
	res, errOut, code := s.discardJSON(t, s.rec.Handle)
	if code != 1 || res.Outcome != clidoc.WatchKept || res.Step != step || !recordThere(s.root, s.rec.Handle) {
		t.Fatalf("exit %d, %+v; want its record kept at the %s step\n%s", code, res, step, errOut)
	}
	if !strings.Contains(res.Reason, word) || !strings.Contains(res.Reason, "; then run discard again") {
		t.Errorf("the reason doesn't say %q or no next step: %s", word, res.Reason)
	}
	if strings.Contains(errOut, wentOn) {
		t.Errorf("it says it went on:\n%s", errOut)
	}
	return res
}

// Where niwa can't tell for want of Claude Code's sessions folder, a person can
// have the record of a review go once its instance is gone, and not before. A
// pass keeps the record.
func TestOpenElsewhere_DiscardWithoutProcessRecords(t *testing.T) {
	s := withoutProcessRecords(t)
	s.pass(t)
	if !recordThere(s.root, s.rec.Handle) {
		t.Fatal("a pass removed the record")
	}

	res, errOut, code := s.discardJSON(t, s.rec.Handle)
	if code != 0 || res.Outcome != clidoc.WatchDiscarded || recordThere(s.root, s.rec.Handle) {
		t.Fatalf("exit %d, %+v; want it discarded\n%s", code, res, errOut)
	}
	if line := "niwa watch: " + wentOn + stagedLabel(s.rec) + " (handle " + s.rec.Handle + ") because its instance is gone"; !strings.Contains(errOut, line) {
		t.Errorf("no line %q:\n%s", line, errOut)
	}

	s.rec, s.free = s.free, s.rec
	s.assertRecordKept(t, clidoc.DiscardStepChecks, sessionhold.ReasonOpenElsewhereUnknown)
	if !exists(s.rec.InstancePath) || len(s.claude.stops)+len(s.claude.rms) != 0 {
		t.Error("the review whose instance is there was changed")
	}
}

// beforeTheRecordGoes runs do once, right after the session step's listing. That
// comes after the last change to koto, and only the record is left then.
func (s *settleReview) beforeTheRecordGoes(t *testing.T, do func()) {
	t.Helper()
	list, done := removalpass.ListClaudeSessionsFunc, false
	t.Cleanup(func() { removalpass.ListClaudeSessionsFunc = list })
	removalpass.ListClaudeSessionsFunc = func(ctx context.Context) ([]removalpass.ClaudeSessionRow, error) {
		rows, err := list(ctx)
		if !done && s.koto.count("wait clear") > 0 {
			done = true
			do()
		}
		return rows, err
	}
}

// With the sessions folder there, niwa can tell that nobody has the session of a
// review open whose instance is gone. It asks once more before the record goes.
func TestOpenElsewhere_DiscardAsksAgainForAGoneInstance(t *testing.T) {
	for state, word := range openStates {
		t.Run(state, func(t *testing.T) {
			s := withoutProcessRecords(t)
			if err := os.MkdirAll(s.sessionsDir(), 0o700); err != nil {
				t.Fatal(err)
			}
			var holder *holderstub.Process
			s.beforeTheRecordGoes(t, func() { holder = openedBy(t, state, s.jobsDir, s.rec.SessionID) })
			res := s.assertRecordKept(t, clidoc.DiscardStepInstance, word+": ")
			if !strings.HasSuffix(res.Reason, "; then run discard again (its instance is gone; its record stays)") {
				t.Errorf("reason: %s", res.Reason)
			}
			holder.End()
			res, errOut, code := s.discardJSON(t, s.rec.Handle)
			if code != 0 || res.Outcome != clidoc.WatchDiscarded || recordThere(s.root, s.rec.Handle) || strings.Contains(errOut, wentOn) {
				t.Errorf("exit %d, %+v; want it discarded with no line that it went on\n%s", code, res, errOut)
			}
		})
	}
}

// Each condition is asked before anything changes, and again right before the
// record goes.
func TestOpenElsewhere_DiscardAsksAgainBeforeTheRecordGoes(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*testing.T, *settleReview)
		word   string
	}{
		"a program opens the session": {func(t *testing.T, s *settleReview) {
			if err := os.MkdirAll(s.sessionsDir(), 0o700); err != nil {
				t.Fatal(err)
			}
			openedBy(t, "held", s.jobsDir, s.rec.SessionID)
		}, sessionhold.ReasonOpenElsewhere + ": quit pid "},
		"the instance is back": {func(t *testing.T, s *settleReview) {
			if err := os.MkdirAll(s.rec.InstancePath, 0o700); err != nil {
				t.Fatal(err)
			}
		}, sessionhold.ReasonOpenElsewhereUnknown},
		"the job entry is back": {func(t *testing.T, s *settleReview) {
			writeJobStateFile(t, s.jobsDir, s.rec.ShortID, s.rec.SessionID, s.rec.InstancePath, map[string]any{"state": "done"})
		}, sessionhold.ReasonOpenElsewhereUnknown},
		"another session's record names the folder": {func(t *testing.T, s *settleReview) {
			other, err := workspace.ReadSessionMapping(s.root, s.rec.SessionID)
			if err != nil {
				t.Fatal(err)
			}
			other.SessionID = "cafe1234-0000-4000-8000-000000000003"
			if err := workspace.WriteSessionMapping(s.root, other); err != nil {
				t.Fatal(err)
			}
		}, "cafe1234-0000-4000-8000-000000000003"},
	} {
		t.Run(name+"/before the first change", func(t *testing.T) {
			if name == "the instance is back" {
				t.Skip("an older check refuses a folder there that is no instance")
			}
			s := withoutProcessRecords(t)
			tc.change(t, s)
			calls := len(s.koto.calls)
			s.assertRecordKept(t, clidoc.DiscardStepChecks, tc.word)
			if len(s.koto.calls) != calls {
				t.Errorf("koto was called: %v", s.koto.calls[calls:])
			}
		})
		t.Run(name+"/before the record goes", func(t *testing.T) {
			s := withoutProcessRecords(t)
			s.beforeTheRecordGoes(t, func() { tc.change(t, s) })
			s.assertRecordKept(t, clidoc.DiscardStepInstance, tc.word)
			if _, err := workspace.ReadSessionMapping(s.root, s.rec.SessionID); err != nil {
				t.Errorf("its mapping is gone: %v", err)
			}
		})
	}
}

// The way out the guide gives: niwa destroy takes the job entry of the review's
// stopped session along with the instance, so discard can finish.
func TestOpenElsewhere_DestroyThenDiscardWithoutProcessRecords(t *testing.T) {
	s := newSettleReview(t)
	if err := os.RemoveAll(s.sessionsDir()); err != nil {
		t.Fatal(err)
	}
	s.assertRecordKept(t, clidoc.DiscardStepChecks, sessionhold.ReasonOpenElsewhereUnknown)
	s.claude.setState(t, s.rec.ShortID, "done")

	if err, errOut := runDestroyQuiet(t, []string{filepath.Base(s.rec.InstancePath)}); err != nil {
		t.Fatalf("destroy: %v\n%s", err, errOut)
	}
	if !pathGone(s.rec.InstancePath) || !pathGone(s.jobDir) || !recordThere(s.root, s.rec.Handle) {
		t.Fatalf("want the instance and the job entry gone and the record there")
	}
	s.assertDiscarded(t, s.rec)
}
