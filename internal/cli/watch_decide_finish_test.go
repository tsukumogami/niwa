package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/watch"
)

const finishDecisionID = "0000000005"

// setupFinish plants a staged session whose decided/ holds an accept decision
// an earlier run recorded, with its export in place, its question still open
// and its record not marked.
func setupFinish(t *testing.T) *watchDecideFixture {
	t.Helper()
	f := setupDecide(t)
	writeDecideFile(t, filepath.Join(f.store.Decided(), "stub-decision"), finishDecisionID+" accepted")
	f.plantExport(t)
	return f
}

// markWithoutAnswer marks the record as a niwa did that passed over a failed
// read of the open questions: decided, naming no question and no answer.
func (f *watchDecideFixture) markWithoutAnswer(t *testing.T) watch.DocumentDecision {
	t.Helper()
	dec := watch.DocumentDecision{
		Handle: decideTestHandle, Repository: "acme/app", Path: f.rec.Path, Commit: f.rec.Commit,
		Outcome: watch.DecisionAccepted, KotoOutcome: "accepted",
		Decider: "person:first", Authority: "first-authority", Surface: "terminal",
		DecidedAt: "2026-12-01T08:00:00.000Z", KotoSession: f.rec.StagedSession,
		DecisionID: finishDecisionID, DecidedDir: f.store.Decided(),
	}
	marked := dec
	f.rec.Decided = &marked
	if err := watch.SaveStagedRecord(f.root, f.rec); err != nil {
		t.Fatal(err)
	}
	return dec
}

// assertUnfinished checks a run that couldn't tell whether the question is
// open answered, recorded, pinned and sealed nothing.
func (f *watchDecideFixture) assertUnfinished(t *testing.T) {
	t.Helper()
	for _, verb := range []string{"decisions record", "decisions answer", "session pin"} {
		if n := len(f.koto.callsOf(verb)); n != 0 {
			t.Errorf("koto %s ran %d times, want none", verb, n)
		}
	}
	if fi, err := os.Stat(f.store.Live); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("live/ was sealed (%v)", err)
	}
	if data, err := os.ReadFile(filepath.Join(f.store.Decided(), "stub-decision")); err != nil || string(data) != finishDecisionID+" accepted" {
		t.Errorf("the recorded decision is %q (%v)", data, err)
	}
}

// assertSealedAndPinned checks the last steps of a finished decide: live/ is
// sealed, and exactly the sessions in want are pinned.
func (f *watchDecideFixture) assertSealedAndPinned(t *testing.T, want ...string) {
	t.Helper()
	var pinned []string
	for _, c := range f.koto.callsOf("session pin") {
		pinned = append(pinned, c.Args[len(c.Args)-1])
	}
	if got, want := strings.Join(pinned, " "), strings.Join(want, " "); got != want {
		t.Errorf("pinned %q, want %q", got, want)
	}
	if fi, err := os.Stat(f.store.Live); err != nil || fi.Mode().Perm() != 0o500 {
		t.Errorf("live/ wasn't sealed (%v)", err)
	}
}

// cantTellOpen are the ways decide can't tell whether the question is still
// open, each with what the refusal says about it.
func cantTellOpen(staged string) map[string]struct {
	setup func(k *fakeDecideKoto)
	want  string
} {
	type tc = struct {
		setup func(k *fakeDecideKoto)
		want  string
	}
	prints := func(out string) func(k *fakeDecideKoto) {
		return func(k *fakeDecideKoto) { k.outOn["decisions open"] = out }
	}
	const unreadable = "koto decisions open printed a document niwa can't read"
	return map[string]tc{
		"the command fails":     {func(k *fakeDecideKoto) { k.fail["decisions open"] = 4 }, "koto decisions open failed (exit 4)"},
		"the command times out": {func(k *fakeDecideKoto) { k.errOn["decisions open"] = errors.New("timed out") }, "koto decisions open failed (timed out)"},
		"not JSON":              {prints("not json"), unreadable},
		"no list":               {prints(`{"v":1}`), unreadable},
		"an unusable id":        {prints(openQuestionJSON(staged, "q", "w", "--x", staged)), unreadable},
		"no identity":           {prints(openQuestionJSON(staged, "", "w", "0000000001", staged)), unreadable},
		"two questions":         {prints(twoQuestions(staged)), "koto lists more than one open question addressed to " + staged},
	}
}

// assertCantTell checks the refusal: its word, its cause, and that it says
// what stands, what may be open and how to try again.
func assertCantTell(t *testing.T, out string, err error, cause string) {
	t.Helper()
	if decideWord(err) != decideKotoFailed {
		t.Fatalf("err = %v, want koto-failed", err)
	}
	if !strings.Contains(out, `"reason":"koto-failed"`) {
		t.Errorf("stdout = %s, want a koto-failed refusal", out)
	}
	for _, want := range []string{
		"decision " + finishDecisionID + ", accepted, stands",
		"the question about the draft may still be open",
		cause,
		"run niwa watch decide " + decideTestHandle + " accept again to try once more",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal doesn't say %q: %v", want, err)
		}
	}
}

func TestDecideFinishSaysWhenTheQuestionMayBeOpen(t *testing.T) {
	for name, tc := range cantTellOpen("niwa-staged-" + decideTestHandle) {
		t.Run(name, func(t *testing.T) {
			f := setupFinish(t)
			tc.setup(f.koto)
			out, _, err := runDecide(t, true, decideTestHandle, "accept")
			assertCantTell(t, out, err, tc.want)
			f.assertUnfinished(t)
			if rec := f.loadRec(t); rec.Decided != nil {
				t.Fatalf("the record was marked decided: %+v", rec.Decided)
			}
			f.assertKotoEnv(t)

			// Once koto can read the question, the same command answers it, and
			// the record names it.
			clear(f.koto.fail)
			clear(f.koto.errOn)
			clear(f.koto.outOn)
			if _, _, err := runDecide(t, false, decideTestHandle, "accept"); decideWord(err) != decideAlreadyDecided {
				t.Fatalf("second run: err = %v, want already-decided", err)
			}
			answers := f.koto.callsOf("decisions answer")
			if len(answers) != 1 || argAfter(answers[0].Args, "--basis") != f.rec.StagedSession+":"+finishDecisionID {
				t.Fatalf("answers = %v, want one citing the decision", answers)
			}
			dec := f.loadRec(t).Decided
			if dec == nil || dec.DecisionID != finishDecisionID || dec.Raiser != decideTestRaiser ||
				dec.QuestionIdentity != "q-ident" || dec.AnswerID != "0000000001" {
				t.Fatalf("decision = %+v, want it to name the question and its answer", dec)
			}
			if n := len(f.koto.callsOf("decisions record")); n != 0 {
				t.Errorf("a new decision was recorded")
			}
			f.assertSealedAndPinned(t, decideTestRaiser, f.rec.StagedSession)
		})
	}
}

func TestDecideFinishWithNoOpenQuestion(t *testing.T) {
	f := setupFinish(t)
	writeDecideFile(t, filepath.Join(f.store.Decided(), "stub-answer"), "0000000006")
	stdout, stderr, err := runDecide(t, false, decideTestHandle, "accept")
	if decideWord(err) != decideAlreadyDecided {
		t.Fatalf("err = %v, want already-decided", err)
	}
	want := decideTestHandle + " was already decided: decision " + finishDecisionID + ", accepted; no new decision was recorded"
	if !strings.HasSuffix(err.Error(), want) || stdout != "" || stderr != "" {
		t.Errorf("err = %v, stdout = %q, stderr = %q; want only %q", err, stdout, stderr, want)
	}
	if n := len(f.koto.callsOf("decisions answer")); n != 0 {
		t.Errorf("a question was answered though none is open")
	}
	if dec := f.loadRec(t).Decided; dec == nil || dec.DecisionID != finishDecisionID || dec.QuestionIdentity != "" || dec.AnswerID != "" {
		t.Errorf("decision = %+v", dec)
	}
	f.assertSealedAndPinned(t, f.rec.StagedSession)
}

// A record an older niwa marked without its question.
func TestDecideFinishRepairsAMarkedRecordWithoutAnAnswer(t *testing.T) {
	t.Run("the question is open", func(t *testing.T) {
		f := setupFinish(t)
		want := f.markWithoutAnswer(t)
		if _, _, err := runDecide(t, false, decideTestHandle, "accept"); decideWord(err) != decideAlreadyDecided {
			t.Fatalf("err = %v, want already-decided", err)
		}
		want.Raiser, want.QuestionIdentity, want.AnswerID = decideTestRaiser, "q-ident", "0000000001"
		if dec := f.loadRec(t).Decided; dec == nil || *dec != want {
			t.Errorf("decision = %+v, want %+v", dec, want)
		}
		f.assertSealedAndPinned(t, decideTestRaiser, f.rec.StagedSession)
	})

	for name, tc := range cantTellOpen("niwa-staged-" + decideTestHandle) {
		t.Run("can't tell: "+name, func(t *testing.T) {
			f := setupFinish(t)
			want := f.markWithoutAnswer(t)
			tc.setup(f.koto)
			out, _, err := runDecide(t, true, decideTestHandle, "accept")
			assertCantTell(t, out, err, tc.want)
			f.assertUnfinished(t)
			if dec := f.loadRec(t).Decided; dec == nil || *dec != want {
				t.Errorf("decision = %+v, want it unchanged", dec)
			}
		})
	}

	t.Run("no question is open", func(t *testing.T) {
		f := setupFinish(t)
		want := f.markWithoutAnswer(t)
		writeDecideFile(t, filepath.Join(f.store.Decided(), "stub-answer"), "0000000006")
		if _, _, err := runDecide(t, false, decideTestHandle, "accept"); decideWord(err) != decideAlreadyDecided {
			t.Fatalf("err = %v, want already-decided", err)
		}
		if n := len(f.koto.callsOf("decisions answer")); n != 0 {
			t.Errorf("a question was answered though none is open")
		}
		if dec := f.loadRec(t).Decided; dec == nil || *dec != want {
			t.Errorf("decision = %+v, want it unchanged", dec)
		}
		f.assertSealedAndPinned(t, f.rec.StagedSession)
	})

	t.Run("the record can't be saved after the answer", func(t *testing.T) {
		f := setupFinish(t)
		want := f.markWithoutAnswer(t)
		// A directory in the record's place, from the answer on, refuses the
		// save whoever runs the test. The stand-in can't read the record then, so
		// it doesn't check the mark at a pin.
		f.koto.f = nil
		path := filepath.Join(f.root, ".niwa", "watch", decideTestHandle+".json")
		kept := filepath.Join(t.TempDir(), "record.json")
		run := decideRunKoto
		decideRunKoto = func(ctx context.Context, bin string, env kotoEnv, args ...string) ([]byte, int, error) {
			out, code, err := run(ctx, bin, env, args...)
			if kotoVerb(args) == "decisions answer" {
				if err := os.Rename(path, kept); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(path, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			return out, code, err
		}
		_, _, err := runDecide(t, false, decideTestHandle, "accept")
		if err == nil || decideWord(err) != "" {
			t.Fatalf("err = %v, want a plain failure", err)
		}
		if msg := err.Error(); !strings.Contains(msg, "the question about the draft is answered (answer 0000000001, decision "+finishDecisionID+")") ||
			!strings.Contains(msg, "couldn't be updated") || strings.Contains(msg, "may still be open") {
			t.Errorf("err = %v, want it to say the question is answered and only the record is behind", err)
		}
		f.assertSealedAndPinned(t, decideTestRaiser, f.rec.StagedSession)

		// The next run finds no open question and leaves the record's fields
		// empty.
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(kept, path); err != nil {
			t.Fatal(err)
		}
		if _, _, err := runDecide(t, false, decideTestHandle, "accept"); decideWord(err) != decideAlreadyDecided {
			t.Fatalf("second run: err = %v, want already-decided", err)
		}
		if n := len(f.koto.callsOf("decisions answer")); n != 1 {
			t.Errorf("the question was answered %d times, want once", n)
		}
		if dec := f.loadRec(t).Decided; dec == nil || *dec != want {
			t.Errorf("decision = %+v, want it unchanged", dec)
		}
	})
}

// A discard that is finished later is answered as a discard. Once the record is
// marked, either verb is told so.
func TestDecideFinishOfADiscard(t *testing.T) {
	f := setupDecide(t)
	writeDecideFile(t, filepath.Join(f.store.Decided(), "stub-decision"), finishDecisionID+" rejected")
	f.koto.fail["decisions open"] = 4
	_, _, err := runDecide(t, false, decideTestHandle, "discard")
	if decideWord(err) != decideKotoFailed || !strings.Contains(err.Error(), "decision "+finishDecisionID+", discarded, stands") ||
		!strings.Contains(err.Error(), "run niwa watch decide "+decideTestHandle+" discard again") {
		t.Fatalf("err = %v, want koto-failed about a discard", err)
	}
	clear(f.koto.fail)
	for _, verb := range []string{"discard", "accept"} {
		if _, _, err := runDecide(t, false, decideTestHandle, verb); decideWord(err) != decideAlreadyDecided {
			t.Fatalf("then %s: err = %v, want already-decided", verb, err)
		}
	}
	answers := f.koto.callsOf("decisions answer")
	if len(answers) != 1 || argAfter(answers[0].Args, "--text") != watch.DecisionDiscarded {
		t.Errorf("answers = %v, want one that says discarded", answers)
	}
	if dec := f.loadRec(t).Decided; dec == nil || dec.Outcome != watch.DecisionDiscarded || dec.KotoOutcome != "rejected" || dec.AnswerID == "" {
		t.Errorf("decision = %+v, want an answered discard", dec)
	}
}

func TestDecideFinishDoesntAskAboutAnAnsweredQuestion(t *testing.T) {
	f := setupDecide(t)
	if _, _, err := runDecide(t, false, decideTestHandle, "accept"); err != nil {
		t.Fatalf("first decide: %v", err)
	}
	first := *f.loadRec(t).Decided
	unsealDecide(f.store.Dir())
	f.koto.calls = nil
	// A read that would fail doesn't matter: nothing is asked.
	f.koto.fail["decisions open"] = 4
	if _, _, err := runDecide(t, false, decideTestHandle, "accept"); decideWord(err) != decideAlreadyDecided {
		t.Fatalf("second decide: err = %v, want already-decided", err)
	}
	if calls := f.koto.callsOf("decisions open"); len(calls) != 0 {
		t.Errorf("koto was asked for open questions: %v", calls)
	}
	f.assertSealedAndPinned(t, decideTestRaiser, f.rec.StagedSession)
	if dec := f.loadRec(t).Decided; dec == nil || *dec != first {
		t.Errorf("the decision changed: %+v, was %+v", dec, first)
	}
}
