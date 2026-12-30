package cli

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/watch"
)

// storeTree is every entry under dir with its mode and, for a file, its bytes.
func storeTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		entry := fi.Mode().String()
		if fi.Mode().IsRegular() {
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			entry += " " + string(data)
		}
		tree[p] = entry
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

// runCantList runs decide where koto can't list decided/'s decisions, and
// checks that it says so and leaves decided/, the export, live/, the session
// and the record alone.
func (f *watchDecideFixture) runCantList(t *testing.T, cause string) {
	t.Helper()
	stops := 0
	prev := stopSessionFunc
	stopSessionFunc = func(context.Context, string) error { stops++; return nil }
	defer func() { stopSessionFunc = prev }()
	f.koto.calls = nil
	decided, export, live := storeTree(t, f.store.Decided()), storeTree(t, f.exportDir(t)), storeTree(t, f.store.Live)
	rec := f.loadRec(t).Decided

	out, _, err := runDecide(t, true, decideTestHandle, "accept")
	if decideWord(err) != decideKotoFailed || !strings.Contains(out, `"reason":"koto-failed"`) {
		t.Fatalf("err = %v, stdout = %s, want koto-failed", err, out)
	}
	for _, want := range []string{
		"niwa can't tell whether a decision is already recorded in " + f.store.Decided(),
		cause,
		"nothing was removed, stopped or recorded",
		"fix that and run niwa watch decide " + decideTestHandle + " accept again",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal doesn't say %q: %v", want, err)
		}
	}
	if !maps.Equal(decided, storeTree(t, f.store.Decided())) {
		t.Errorf("decided/ changed")
	}
	if !maps.Equal(export, storeTree(t, f.exportDir(t))) {
		t.Errorf("the export changed")
	}
	if !maps.Equal(live, storeTree(t, f.store.Live)) {
		t.Errorf("live/ changed")
	}
	if stops != 0 || len(f.kills) != 0 {
		t.Errorf("the session was stopped (%d stops, kills %v)", stops, f.kills)
	}
	if n := len(f.koto.calls); n != 1 {
		t.Errorf("koto ran %d times, want only the failed list: %v", n, f.koto.calls)
	}
	now := f.loadRec(t).Decided
	if (now == nil) != (rec == nil) || (now != nil && *now != *rec) {
		t.Errorf("the record's decision = %+v, was %+v", now, rec)
	}
}

func TestDecideCantListTheDecisions(t *testing.T) {
	for name, tc := range map[string]struct {
		setup func(k *fakeDecideKoto)
		want  string
	}{
		"the command fails":       {func(k *fakeDecideKoto) { k.fail["decisions list"] = 4 }, "koto decisions list exited 4"},
		"the command times out":   {func(k *fakeDecideKoto) { k.errOn["decisions list"] = errors.New("timed out") }, "timed out"},
		"not JSON":                {func(k *fakeDecideKoto) { k.outOn["decisions list"] = "not json" }, "a document niwa can't read"},
		"no list in the document": {func(k *fakeDecideKoto) { k.outOn["decisions list"] = `{"v":1}` }, "a document niwa can't read"},
		// What koto prints, with exit 0, for a decision file it can't read.
		"a decision koto can't read": {func(k *fakeDecideKoto) {
			k.outOn["decisions list"] = `{"decisions":[{"detail":"can't be opened as a regular file: Permission denied\u001b[2J","id":"` + finishDecisionID + `","reason":"integrity","session":"s","status":"unreadable"}],"session":"s","v":1}`
		}, "koto can't read decision " + finishDecisionID + ": can't be opened as a regular file: Permission denied[2J; nothing"},
		"a decisions folder koto can't read": {func(k *fakeDecideKoto) {
			k.outOn["decisions list"] = `{"decisions":[{"detail":"Permission denied","id":null,"reason":"integrity","session":"s","status":"unreadable"}],"session":"s","v":1}`
		}, "koto can't read a decision: Permission denied"},
		"one of two koto can't read": {func(k *fakeDecideKoto) {
			k.outOn["decisions list"] = `{"v":1,"decisions":[{"id":"000000000001","decision":{"id":"000000000001","outcome":"accepted"}},{"id":"000000000002","status":"unreadable"}]}`
		}, "koto lists decision 000000000002 without an outcome niwa knows"},
		"an unusable id": {func(k *fakeDecideKoto) {
			k.outOn["decisions list"] = `{"v":1,"decisions":[{"id":"--x","decision":{"id":"--x","outcome":"accepted"}}]}`
		}, "a decision id niwa can't use"},
	} {
		for _, marked := range []bool{false, true} {
			label := name
			if marked {
				label += ", record marked"
			}
			t.Run(label, func(t *testing.T) {
				f := setupFinish(t)
				f.plantStagedState(t, f.store.Decided())
				writeDecideFile(t, filepath.Join(f.exportDir(t), "briefs", "BRIEF-alpha.md"), "# Exported\n")
				if marked {
					f.markWithoutAnswer(t)
				}
				tc.setup(f.koto)
				f.runCantList(t, tc.want)
				f.assertKotoEnv(t)
			})
		}
	}
}

// The open questions can't be read in the first run and the decisions can't be
// listed in the second. The third finishes the decision the first left.
func TestDecideKeepsItsDecisionAcrossTwoFailures(t *testing.T) {
	f := setupFinish(t)
	f.plantStagedState(t, f.store.Decided())
	writeDecideFile(t, filepath.Join(f.exportDir(t), "briefs", "BRIEF-alpha.md"), "# Exported\n")

	f.koto.fail["decisions open"] = 4
	out, _, err := runDecide(t, true, decideTestHandle, "accept")
	assertCantTell(t, out, err, "koto decisions open failed (exit 4)")

	clear(f.koto.fail)
	f.koto.fail["decisions list"] = 4
	f.runCantList(t, "koto decisions list exited 4")

	clear(f.koto.fail)
	if _, _, err := runDecide(t, false, decideTestHandle, "accept"); decideWord(err) != decideAlreadyDecided {
		t.Fatalf("third run: err = %v, want already-decided", err)
	}
	if n := len(f.koto.callsOf("decisions answer")); n != 1 {
		t.Errorf("the question was answered %d times, want once", n)
	}
	dec := f.loadRec(t).Decided
	if dec == nil || dec.DecisionID != finishDecisionID || dec.QuestionIdentity != "q-ident" || dec.AnswerID == "" || dec.ExportPath != f.exportDir(t) {
		t.Errorf("decision = %+v, want the first run's, answered and exported", dec)
	}
}

func (f *watchDecideFixture) stagedDir(store string) string {
	return filepath.Join(store, "sessions", f.rec.StagedSession)
}

func (f *watchDecideFixture) stateFile(store string) string {
	return filepath.Join(f.stagedDir(store), "koto-"+f.rec.StagedSession+".state.jsonl")
}

// plantStagedState gives the staged session in store its state file.
func (f *watchDecideFixture) plantStagedState(t *testing.T, store string) {
	t.Helper()
	writeDecideFile(t, f.stateFile(store), `{"schema_version":1}`+"\n")
}

// setupBrokenCopy plants a decided/ whose copy stopped before the staged
// session's state file, and a koto that fails to list a session without one,
// as koto does.
func setupBrokenCopy(t *testing.T) *watchDecideFixture {
	t.Helper()
	f := setupDecide(t)
	f.plantStagedState(t, f.store.Live)
	writeDecideFile(t, filepath.Join(f.store.Decided(), "cache", "t.json"), "{}")
	writeDecideFile(t, filepath.Join(f.exportDir(t), "left-over.md"), "left over\n")
	run := decideRunKoto
	decideRunKoto = func(ctx context.Context, bin string, env kotoEnv, args ...string) ([]byte, int, error) {
		out, code, err := run(ctx, bin, env, args...)
		if kotoVerb(args) == "decisions list" {
			if _, serr := os.Stat(f.stateFile(env.KotoHome)); serr != nil {
				return []byte(`{"error":"no state file found"}`), 2, nil
			}
		}
		return out, code, err
	}
	return f
}

func TestDecideStartsOverAfterABrokenCopy(t *testing.T) {
	for name, setup := range map[string]func(t *testing.T, f *watchDecideFixture){
		"before the sessions": func(*testing.T, *watchDecideFixture) {},
		"inside the staged session": func(t *testing.T, f *watchDecideFixture) {
			writeDecideFile(t, filepath.Join(f.stagedDir(f.store.Decided()), "ctx", "manifest.json"), "{}")
		},
		"with an empty decisions folder": func(t *testing.T, f *watchDecideFixture) {
			if err := os.MkdirAll(filepath.Join(f.stagedDir(f.store.Decided()), "ctx", "koto", "decisions"), 0o700); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := setupBrokenCopy(t)
			setup(t, f)
			if _, _, err := runDecide(t, false, decideTestHandle, "accept"); err != nil {
				t.Fatalf("decide: %v", err)
			}
			if dec := f.loadRec(t).Decided; dec == nil || dec.Outcome != watch.DecisionAccepted || dec.AnswerID == "" {
				t.Errorf("decision = %+v, want a new, answered one", dec)
			}
			if n := len(f.koto.callsOf("decisions record")); n != 1 {
				t.Errorf("decisions record ran %d times, want 1", n)
			}
			if _, err := os.Lstat(filepath.Join(f.exportDir(t), "left-over.md")); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the unfinished export is still there (%v)", err)
			}
		})
	}
}

// A state file that is missing isn't enough to remove decided/: whatever niwa
// can't rule out as a decision keeps it.
func TestDecideKeepsACopyThatMayHoldADecision(t *testing.T) {
	link := func(t *testing.T, target, path string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
	}
	for name, setup := range map[string]func(t *testing.T, f *watchDecideFixture, staged, decisions string){
		"a decision file": func(t *testing.T, _ *watchDecideFixture, _, decisions string) {
			writeDecideFile(t, filepath.Join(decisions, "000000000001"), "{}")
		},
		"decisions is a file": func(t *testing.T, _ *watchDecideFixture, _, decisions string) {
			writeDecideFile(t, decisions, "")
		},
		"decisions is a link to nothing": func(t *testing.T, _ *watchDecideFixture, _, decisions string) {
			link(t, "gone", decisions)
		},
		"a link on the way to the decisions": func(t *testing.T, _ *watchDecideFixture, staged, _ string) {
			link(t, "gone", filepath.Join(staged, "ctx"))
		},
		"the state file is a link to nothing": func(t *testing.T, f *watchDecideFixture, _, _ string) {
			link(t, "gone", f.stateFile(f.store.Decided()))
		},
		"the session is a link to nothing": func(t *testing.T, _ *watchDecideFixture, staged, _ string) {
			link(t, "gone", staged)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := setupBrokenCopy(t)
			staged := f.stagedDir(f.store.Decided())
			setup(t, f, staged, filepath.Join(staged, "ctx", "koto", "decisions"))
			f.runCantList(t, "koto decisions list exited 2")
		})
	}
}

func TestDecideKeepsACopyWhoseDecisionsCantBeRead(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a folder whatever its mode")
	}
	f := setupBrokenCopy(t)
	decisions := filepath.Join(f.stagedDir(f.store.Decided()), "ctx", "koto", "decisions")
	writeDecideFile(t, filepath.Join(decisions, "000000000001"), "{}")
	if err := os.Chmod(decisions, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(decisions, 0o700) })
	_, _, err := runDecide(t, false, decideTestHandle, "accept")
	if decideWord(err) != decideKotoFailed {
		t.Fatalf("err = %v, want koto-failed", err)
	}
	if err := os.Chmod(decisions, 0o700); err != nil {
		t.Fatalf("decided/ was removed: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(decisions, "000000000001")); err != nil || string(data) != "{}" {
		t.Errorf("the decision file is %q (%v)", data, err)
	}
	if _, err := os.Lstat(filepath.Join(f.exportDir(t), "left-over.md")); err != nil {
		t.Errorf("the export was removed: %v", err)
	}
}

// A marked record says that a decision was recorded, so nothing is redone even
// when decided/ looks like a broken copy.
func TestDecideRedoesNothingForAMarkedRecordWithABrokenCopy(t *testing.T) {
	f := setupBrokenCopy(t)
	rec := f.loadRec(t)
	rec.Decided = &watch.DocumentDecision{Handle: decideTestHandle, Outcome: watch.DecisionAccepted, DecisionID: finishDecisionID}
	if err := watch.SaveStagedRecord(f.root, rec); err != nil {
		t.Fatal(err)
	}
	before := storeTree(t, f.store.Decided())
	_, _, err := runDecide(t, false, decideTestHandle, "accept")
	if err == nil || !strings.Contains(err.Error(), "holds no decision; nothing is redone") {
		t.Fatalf("err = %v, want that nothing is redone", err)
	}
	if !maps.Equal(before, storeTree(t, f.store.Decided())) {
		t.Errorf("decided/ changed")
	}
	if n := len(f.koto.callsOf("decisions record")); n != 0 {
		t.Errorf("a decision was recorded")
	}
}
