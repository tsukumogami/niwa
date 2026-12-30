package cli

import (
	"context"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/watch"
)

// finishSection is the section of docs/guides/watch-reviews.md that says what a
// person can do about an interrupted decide. Every refusal to finish one names
// it.
const finishSection = "Finishing an interrupted decide"

// decidingDir is where decide builds its copy of the store before the copy
// takes the name decided/.
func (f *watchDecideFixture) decidingDir() string {
	return filepath.Join(f.store.Dir(), "deciding")
}

// plantDeciding leaves a deciding/ as an interrupted decide would.
func (f *watchDecideFixture) plantDeciding(t *testing.T) {
	t.Helper()
	writeDecideFile(t, filepath.Join(f.decidingDir(), "leftover"), "x")
}

// plantExport puts an export in place for the fixture's draft.
func (f *watchDecideFixture) plantExport(t *testing.T) {
	t.Helper()
	writeDecideFile(t, filepath.Join(f.exportDir(t), "briefs", "BRIEF-alpha.md"), "# Alpha\n")
}

// runRefusedFinish runs decide on an interrupted one that verb may not
// finish. It checks that the refusal names decided/ and the guide's section and
// says each of wants, and that the store, the export, the record and the
// session are as they were.
func (f *watchDecideFixture) runRefusedFinish(t *testing.T, verb string, wants ...string) {
	t.Helper()
	export := func() map[string]string {
		if pathGone(f.exportDir(t)) {
			return nil
		}
		return storeTree(t, f.exportDir(t))
	}
	stops := 0
	prevStop := stopSessionFunc
	stopSessionFunc = func(context.Context, string) error { stops++; return nil }
	defer func() { stopSessionFunc = prevStop }()
	storeBefore, exportBefore := storeTree(t, f.store.Dir()), export()
	f.koto.calls = nil

	out, _, err := runDecide(t, true, decideTestHandle, verb)
	if decideWord(err) != decideFailed || !strings.Contains(out, `"reason":"failed"`) {
		t.Fatalf("decide %s: err = %v, stdout = %s, want a failed refusal", verb, err, out)
	}
	for _, want := range append(wants, f.store.Decided(), finishSection) {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal doesn't say %q: %v", want, err)
		}
	}
	if !maps.Equal(storeBefore, storeTree(t, f.store.Dir())) {
		t.Errorf("the koto store changed")
	}
	if !maps.Equal(exportBefore, export()) {
		t.Errorf("the export changed")
	}
	if rec := f.loadRec(t); rec.Decided != nil {
		t.Errorf("the record was marked decided: %+v", rec.Decided)
	}
	if stops != 0 || len(f.kills) != 0 {
		t.Errorf("the session was stopped (%d stops, kills %v)", stops, f.kills)
	}
	for _, c := range f.koto.calls {
		if v := kotoVerb(c.Args); v != "decisions list" && v != "decisions open" {
			t.Errorf("koto %v ran, want reads only", c.Args)
		}
	}
}

// decide builds and checks its copy in deciding/. Once every check has passed
// the copy is renamed to decided/, and the decision, the answer and the pins
// are written there.
func TestDecideRenamesTheCheckedCopy(t *testing.T) {
	f := setupDecide(t)
	reads := map[string]int{}
	run := decideRunKoto
	decideRunKoto = func(ctx context.Context, bin string, env kotoEnv, args ...string) ([]byte, int, error) {
		switch verb := kotoVerb(args); verb {
		case "status", "decisions list", "decisions open":
			// The question and its asker are first looked for in a snapshot,
			// whose state names its template in the snapshot. The copy's state
			// names it where the copy will be.
			usedAt := env.KotoHome
			if env.KotoHome == f.decidingDir() {
				usedAt = f.store.Decided()
				reads[verb]++
				if !pathGone(f.store.Decided()) {
					t.Errorf("decided/ was there before koto %s had read the copy", verb)
				}
			}
			state := filepath.Join(env.KotoHome, "sessions", decideTestRaiser, "koto-"+decideTestRaiser+".state.jsonl")
			data, err := os.ReadFile(state)
			if want := usedAt + "/cache/t.json"; err != nil || !strings.Contains(string(data), want) {
				t.Errorf("the state in %s is %q (%v), want it to name %s", env.KotoHome, data, err, want)
			}
		case "decisions record", "decisions answer", "session pin":
			if env.KotoHome != f.store.Decided() {
				t.Errorf("koto %s ran in %s, want decided/", verb, env.KotoHome)
			}
			if !pathGone(f.decidingDir()) {
				t.Errorf("deciding/ was still there at koto %s", verb)
			}
		}
		return run(ctx, bin, env, args...)
	}

	if _, _, err := runDecide(t, false, decideTestHandle, "accept"); err != nil {
		t.Fatalf("decide: %v", err)
	}
	for _, verb := range []string{"decisions list", "decisions open"} {
		if reads[verb] == 0 {
			t.Errorf("koto %s never read the copy in deciding/", verb)
		}
	}
	if len(f.koto.callsOf("status")) == 0 {
		t.Errorf("koto status never read the snapshot")
	}
	if !pathGone(f.decidingDir()) {
		t.Errorf("deciding/ is left behind")
	}
	if dec := f.loadRec(t).Decided; dec == nil || dec.DecidedDir != f.store.Decided() {
		t.Errorf("decision = %+v, want it to name decided/", dec)
	}
	f.assertKotoEnv(t)
}

// A deciding/ holds nothing decide relies on: the next run removes it, and so
// does the run whose own checks fail.
func TestDecideRemovesAnUnfinishedCopy(t *testing.T) {
	t.Run("the next decide starts over", func(t *testing.T) {
		f := setupDecide(t)
		f.plantDeciding(t)
		writeDecideFile(t, filepath.Join(f.decidingDir(), "stub-decision"), "0000000009 rejected")
		if _, _, err := runDecide(t, false, decideTestHandle, "accept"); err != nil {
			t.Fatalf("decide: %v", err)
		}
		if !pathGone(f.decidingDir()) || !pathGone(filepath.Join(f.store.Decided(), "leftover")) {
			t.Errorf("the unfinished copy is still there")
		}
		if n := len(f.koto.callsOf("decisions record")); n != 1 {
			t.Errorf("decisions record ran %d times, want 1", n)
		}
		if dec := f.loadRec(t).Decided; dec == nil || dec.Outcome != watch.DecisionAccepted || dec.DecisionID == "0000000009" {
			t.Errorf("decision = %+v, want this run's own accept", dec)
		}
	})

	t.Run("beside a finished decision", func(t *testing.T) {
		f := setupDecide(t)
		if _, _, err := runDecide(t, false, decideTestHandle, "accept"); err != nil {
			t.Fatalf("first decide: %v", err)
		}
		first := *f.loadRec(t).Decided
		unsealDecide(f.store.Dir())
		decided := storeTree(t, f.store.Decided())
		f.plantDeciding(t)
		if _, _, err := runDecide(t, false, decideTestHandle, "accept"); decideWord(err) != decideAlreadyDecided {
			t.Fatalf("second decide: err = %v, want already-decided", err)
		}
		if !pathGone(f.decidingDir()) {
			t.Errorf("deciding/ is still there")
		}
		if !maps.Equal(decided, storeTree(t, f.store.Decided())) {
			t.Errorf("decided/ changed")
		}
		if dec := f.loadRec(t).Decided; dec == nil || *dec != first {
			t.Errorf("the decision changed: %+v, was %+v", dec, first)
		}
	})

	t.Run("a check of the copy fails", func(t *testing.T) {
		f := setupDecide(t)
		f.koto.fail["decisions list"] = 4
		if _, _, err := runDecide(t, false, decideTestHandle, "accept"); decideWord(err) != decideKotoFailed {
			t.Fatalf("err = %v, want koto-failed", err)
		}
		if !pathGone(f.decidingDir()) {
			t.Errorf("deciding/ is left behind")
		}
		f.assertNothingRecorded(t)
	})
}

// The copy takes the name decided/ only while nothing else has it. An empty
// directory counts, though a rename would replace it without an error.
func TestDecideRefusesADecidedThatAppears(t *testing.T) {
	f := setupDecide(t)
	run := decideRunKoto
	decideRunKoto = func(ctx context.Context, bin string, env kotoEnv, args ...string) ([]byte, int, error) {
		if env.KotoHome == f.decidingDir() && kotoVerb(args) == "decisions open" {
			if err := os.Mkdir(f.store.Decided(), 0o700); err != nil {
				t.Error(err)
			}
		}
		return run(ctx, bin, env, args...)
	}
	_, _, err := runDecide(t, false, decideTestHandle, "accept")
	if decideWord(err) != decideStoreTampered || !strings.Contains(err.Error(), f.store.Decided()+" appeared during the decide") {
		t.Fatalf("err = %v, want store-tampered naming decided/", err)
	}
	f.assertNothingRecorded(t)
}

// An interrupted decide is finished by the verb it recorded. The other verb
// changes nothing and is told the recorded outcome, and how to finish it if that
// outcome is the person's decision.
func TestDecideFinishesOnlyWithTheRecordedVerb(t *testing.T) {
	for _, tc := range []struct{ koto, outcome, verb, other string }{
		{"accepted", watch.DecisionAccepted, "accept", "discard"},
		{"rejected", watch.DecisionDiscarded, "discard", "accept"},
	} {
		t.Run(tc.outcome, func(t *testing.T) {
			f := setupDecide(t)
			writeDecideFile(t, filepath.Join(f.store.Decided(), "stub-decision"), finishDecisionID+" "+tc.koto)
			if tc.verb == "accept" {
				f.plantExport(t)
			}
			f.runRefusedFinish(t, tc.other, finishDecisionID, finishHint(tc.outcome, tc.verb))

			if _, _, err := runDecide(t, false, decideTestHandle, tc.verb); decideWord(err) != decideAlreadyDecided {
				t.Fatalf("decide %s: err = %v, want already-decided", tc.verb, err)
			}
			if dec := f.loadRec(t).Decided; dec == nil || dec.DecisionID != finishDecisionID || dec.Outcome != tc.outcome || dec.KotoOutcome != tc.koto {
				t.Errorf("decision = %+v, want the recorded one", dec)
			}
			if n := len(f.koto.callsOf("decisions record")); n != 0 {
				t.Errorf("a new decision was recorded")
			}
		})
	}
}

// An accept isn't finished without its export: the draft's files are what the
// person publishes from.
func TestDecideFinishesAnAcceptWithItsExport(t *testing.T) {
	setup := func(t *testing.T) *watchDecideFixture {
		f := setupDecide(t)
		writeDecideFile(t, filepath.Join(f.store.Decided(), "stub-decision"), finishDecisionID+" accepted")
		return f
	}

	t.Run("no export", func(t *testing.T) {
		f := setup(t)
		f.runRefusedFinish(t, "accept", finishDecisionID, watch.DecisionAccepted, f.exportDir(t))

		f.plantExport(t)
		if _, _, err := runDecide(t, false, decideTestHandle, "accept"); decideWord(err) != decideAlreadyDecided {
			t.Fatalf("with the export: err = %v, want already-decided", err)
		}
		if dec := f.loadRec(t).Decided; dec == nil || dec.ExportPath != f.exportDir(t) {
			t.Errorf("decision = %+v, want it to name the export", dec)
		}
	})

	t.Run("a file in the export's place", func(t *testing.T) {
		f := setup(t)
		writeDecideFile(t, f.exportDir(t), "x")
		f.runRefusedFinish(t, "accept", finishDecisionID, watch.DecisionAccepted, f.exportDir(t))
	})

	t.Run("a link in the export's place", func(t *testing.T) {
		f := setup(t)
		if err := os.MkdirAll(filepath.Dir(f.exportDir(t)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(t.TempDir(), f.exportDir(t)); err != nil {
			t.Fatal(err)
		}
		f.runRefusedFinish(t, "accept", finishDecisionID, watch.DecisionAccepted, f.exportDir(t))
	})
}

// twoDecisions is a koto decisions list with two decisions in it.
const twoDecisions = `{"v":1,"decisions":[` +
	`{"id":"0000000005","status":"in-effect","decision":{"id":"0000000005","kind":"accept","outcome":"accepted","time":"2026-12-14T10:00:00.000Z"}},` +
	`{"id":"0000000006","status":"in-effect","decision":{"id":"0000000006","kind":"accept","outcome":"accepted","time":"2026-12-14T10:01:00.000Z"}}]}`

// decide records exactly one decision, so it finishes a store that lists
// exactly one.
func TestDecideRefusesMoreThanOneDecision(t *testing.T) {
	t.Run("the record isn't marked", func(t *testing.T) {
		f := setupFinish(t)
		f.koto.outOn["decisions list"] = twoDecisions
		for _, verb := range []string{"accept", "discard"} {
			f.runRefusedFinish(t, verb, "more than one decision")
		}
	})

	// A marked record is finished, whatever else the store lists.
	t.Run("the record is marked", func(t *testing.T) {
		f := setupFinish(t)
		want := f.markWithoutAnswer(t)
		writeDecideFile(t, filepath.Join(f.store.Decided(), "stub-answer"), "0000000007")
		f.koto.outOn["decisions list"] = twoDecisions
		if _, _, err := runDecide(t, false, decideTestHandle, "accept"); decideWord(err) != decideAlreadyDecided {
			t.Fatalf("err = %v, want already-decided", err)
		}
		if dec := f.loadRec(t).Decided; dec == nil || *dec != want {
			t.Errorf("decision = %+v, want it unchanged", dec)
		}
	})
}

// A decide an older niwa left unfinished is finished by the verb it recorded.
// The store is laid out as that niwa leaves it: decided/ is a copy of live/
// with koto's own form of log and the decision added, an accept has its export,
// the question is open and the record isn't marked.
func TestDecideFinishesAnOlderNiwasDecide(t *testing.T) {
	for _, tc := range []struct{ koto, outcome, verb string }{
		{"accepted", watch.DecisionAccepted, "accept"},
		{"rejected", watch.DecisionDiscarded, "discard"},
	} {
		t.Run(tc.outcome, func(t *testing.T) {
			f := setupDecide(t)
			for _, session := range []string{decideTestRaiser, f.rec.StagedSession} {
				writeDecideFile(t, filepath.Join(f.store.Live, "sessions", session, "koto-"+session+".state.jsonl"),
					`{"schema_version":1,"workflow":"`+session+`"}`+"\n"+
						`{"seq":1,"type":"workflow_initialized","payload":{"template_path":"`+f.store.Live+`/cache/t.json","variables":{}}}`+"\n")
			}
			if _, err := watch.CopyTree(f.store.Dir(), "live", f.store.Decided(), storeCopyOptions()); err != nil {
				t.Fatal(err)
			}
			writeDecideFile(t, filepath.Join(f.store.Decided(), "stub-decision"), finishDecisionID+" "+tc.koto)
			if tc.verb == "accept" {
				f.plantExport(t)
			}

			if _, _, err := runDecide(t, false, decideTestHandle, tc.verb); decideWord(err) != decideAlreadyDecided {
				t.Fatalf("decide %s: err = %v, want already-decided", tc.verb, err)
			}
			dec := f.loadRec(t).Decided
			if dec == nil || dec.DecisionID != finishDecisionID || dec.Outcome != tc.outcome || dec.AnswerID == "" {
				t.Fatalf("decision = %+v, want the recorded one with its answer", dec)
			}
			if exported := dec.ExportPath != ""; exported != (tc.verb == "accept") {
				t.Errorf("the decision's export path is %q", dec.ExportPath)
			}
			if n := len(f.koto.callsOf("decisions record")); n != 0 {
				t.Errorf("a new decision was recorded")
			}
			f.assertSealedAndPinned(t, decideTestRaiser, f.rec.StagedSession)
		})
	}
}

// printedDecideCommand is the niwa command said gives to run again.
func printedDecideCommand(t *testing.T, said string) []string {
	t.Helper()
	_, rest, found := strings.Cut(said, "; run ")
	line, _, ended := strings.Cut(rest, " again to finish")
	args := strings.Fields(line)
	if !found || !ended || len(args) == 0 || args[0] != "niwa" {
		t.Fatalf("no niwa command to run again in: %s", said)
	}
	return args[1:]
}

// runPrinted runs a printed command's arguments the way niwa reads them: it
// finds the subcommand, parses its flags and checks its arguments. The root
// command's own hooks don't run.
func runPrinted(t *testing.T, args []string) error {
	t.Helper()
	cmd, rest, err := rootCmd.Find(args)
	if err != nil || cmd != watchDecideCmd {
		t.Fatalf("niwa %v runs %v (%v), want niwa watch decide", args, cmd.CommandPath(), err)
	}
	if err := cmd.ParseFlags(rest); err != nil {
		t.Fatalf("niwa %v: %v", args, err)
	}
	if err := cmd.ValidateArgs(cmd.Flags().Args()); err != nil {
		t.Fatalf("niwa %v is refused: %v", args, err)
	}
	before := cmd.Context()
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetContext(context.Background())
	defer func() {
		cmd.SetOut(nil)
		cmd.SetErr(nil)
		cmd.SetContext(before)
		_ = cmd.ParseFlags(nil)
	}()
	return cmd.RunE(cmd, cmd.Flags().Args())
}

// Where decide has recorded the decision but not finished, it prints the
// command to run again. That command has the recorded outcome's verb, also
// after a run with the other one, and as printed it finishes the decide.
func TestDecideNamesTheVerbToRunAgain(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads and writes a folder whatever its mode")
	}
	// atAnswer changes a folder's mode once the decision is recorded, and
	// returns what puts it back.
	atAnswer := func(t *testing.T, dir string, mode os.FileMode) func() {
		run := decideRunKoto
		decideRunKoto = func(ctx context.Context, bin string, env kotoEnv, args ...string) ([]byte, int, error) {
			if kotoVerb(args) == "decisions answer" {
				if err := os.Chmod(dir, mode); err != nil {
					t.Error(err)
				}
			}
			return run(ctx, bin, env, args...)
		}
		mend := func() {
			decideRunKoto = run
			if err := os.Chmod(dir, 0o700); err != nil {
				t.Error(err)
			}
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
		return mend
	}
	for _, tc := range []struct {
		name, says string
		// breaks makes the step fail and returns what mends it.
		breaks func(t *testing.T, f *watchDecideFixture) func()
		// done reports whether the step is done.
		done func(t *testing.T, f *watchDecideFixture) bool
	}{
		{
			"the record can't be saved", "couldn't be marked",
			func(t *testing.T, f *watchDecideFixture) func() {
				return atAnswer(t, filepath.Join(f.root, ".niwa", "watch"), 0o500)
			},
			func(t *testing.T, f *watchDecideFixture) bool { return f.loadRec(t).Decided != nil },
		},
		{
			"koto can't pin", "koto couldn't pin",
			func(_ *testing.T, f *watchDecideFixture) func() {
				f.koto.fail["session pin"] = 1
				return func() {
					delete(f.koto.fail, "session pin")
					f.koto.calls = nil
				}
			},
			func(_ *testing.T, f *watchDecideFixture) bool {
				return f.koto.fail["session pin"] == 0 && len(f.koto.callsOf("session pin")) == 2
			},
		},
		{
			"live/ can't be sealed", "live/ couldn't be sealed",
			func(t *testing.T, f *watchDecideFixture) func() {
				return atAnswer(t, filepath.Join(f.store.Live, "sessions"), 0)
			},
			func(t *testing.T, f *watchDecideFixture) bool {
				fi, err := os.Stat(f.store.Live)
				if err != nil {
					t.Fatal(err)
				}
				return fi.Mode().Perm() == 0o500
			},
		},
	} {
		for verb, other := range map[string]string{"accept": "discard", "discard": "accept"} {
			t.Run(tc.name+", "+verb, func(t *testing.T) {
				f := setupDecide(t)
				mend := tc.breaks(t, f)
				_, said, err := runDecide(t, false, decideTestHandle, verb)
				if err != nil {
					said += err.Error()
				}
				if !strings.Contains(said, tc.says) {
					t.Fatalf("decide said %q, want it to say %q", said, tc.says)
				}
				if tc.done(t, f) {
					t.Fatalf("the step is done already")
				}
				printed := printedDecideCommand(t, said)
				if got := printed[len(printed)-1]; got != verb {
					t.Errorf("the printed command has the verb %s, want %s", got, verb)
				}
				if f.loadRec(t).Decided != nil {
					// A marked record is finished with either verb.
					_, said, err := runDecide(t, false, decideTestHandle, other)
					if decideWord(err) != decideAlreadyDecided || !strings.Contains(said, tc.says) {
						t.Fatalf("decide %s: err = %v, said %q; want already-decided and %q", other, err, said, tc.says)
					}
					printed = printedDecideCommand(t, said)
					if got := printed[len(printed)-1]; got != verb {
						t.Errorf("after a run with %s the printed command has the verb %s, want %s", other, got, verb)
					}
				}
				mend()
				if err := runPrinted(t, printed); decideWord(err) != decideAlreadyDecided {
					t.Fatalf("the printed command: err = %v, want already-decided", err)
				}
				if !tc.done(t, f) {
					t.Errorf("the printed command didn't finish the step")
				}
				want := map[string]string{"accept": watch.DecisionAccepted, "discard": watch.DecisionDiscarded}[verb]
				if dec := f.loadRec(t).Decided; dec == nil || dec.Outcome != want {
					t.Errorf("decision = %+v, want %s", dec, want)
				}
			})
		}
	}
}

// The copy is checked as live/ is: an entry aimed at a question is refused.
func TestCopyDecidedChecksTheCopy(t *testing.T) {
	f := setupDecide(t)
	writeDecideFile(t, filepath.Join(f.store.Live, "sessions", decideTestRaiser, "ctx", "koto", "aimed", "a1"), "{}")
	d := &decideRun{ctx: context.Background(), rec: f.rec, store: f.store}
	err := d.copyDecided(openQuestion{})
	if decideWord(err) != decideStoreTampered || !strings.Contains(err.Error(), "checking deciding/") {
		t.Fatalf("err = %v, want store-tampered from the check of deciding/", err)
	}
	if !pathGone(f.store.Decided()) {
		t.Errorf("the copy took the name decided/")
	}
}
