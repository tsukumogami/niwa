package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const docDraftText = "# PRD alpha\n\nwritten by the session\n"

// docDraftEnv is one staged document session with a real clone of its
// repository, pushed and clean when it was staged. No question is open in it,
// as when a session stops because its stage needs an agent.
type docDraftEnv struct {
	*discardEnv
	docs  *docPassEnv
	rec   watch.StagedRecord
	clone string
	// draft is where the session writes the next stage's document.
	draft string
}

func newDocDraftEnv(t *testing.T) *docDraftEnv {
	t.Helper()
	docs := newDocPassEnv(t, 5, "alpha")
	docs.mustRun(t) // the baseline
	base := t.TempDir()
	seed, origin := filepath.Join(base, "seed"), filepath.Join(base, "acme", "app.git")
	passGit(t, base, "init", "-q", "-b", "main", seed)
	writeTestFile(t, filepath.Join(seed, docPassBrief("alpha")), docPassBody("Accepted"))
	passGit(t, seed, "add", ".")
	passGit(t, seed, "commit", "-q", "-m", "brief")
	passGit(t, base, "clone", "-q", "--bare", seed, origin)

	prevProvision := provisionInstanceFunc
	provisionInstanceFunc = func(ctx context.Context, root, cwd, namePrefix, sep string, workers int) (provisionResult, error) {
		res, err := prevProvision(ctx, root, cwd, namePrefix, sep, workers)
		if err != nil {
			return res, err
		}
		passGit(t, res.Path, "clone", "-q", "file://"+origin, filepath.Join(res.Path, "public", "app"))
		return res, workspace.RecordProvisionedFiles(res.Path)
	}
	t.Cleanup(func() { provisionInstanceFunc = prevProvision })
	d := &discardEnv{capPassEnv: docs.capPassEnv, claude: &discardClaude{jobsDir: docs.jobsDir}}
	d.destroyed = stubDestroyAll(t)
	d.destroyForReal()
	d.claude.install(t)
	docs.accept("alpha")
	docs.mustRun(t)
	d.captureSessions(t)

	// The removal rule proves pushed work against the URL the workspace names.
	appendWorkspaceConfig(t, docs.root, "\n[groups.public]\n\n[repos.app]\nurl = \"file://"+origin+"\"\ngroup = \"public\"\n")
	prevEnv := newRemovalEnv
	newRemovalEnv = func(r, home, pathEnv string) *removal.Env {
		return removal.NewEnv(r, home, pathEnv, removal.WithFileRemotes())
	}
	t.Cleanup(func() { newRemovalEnv = prevEnv })

	handles, err := watch.ListStagedHandles(docs.root)
	if err != nil || len(handles) != 1 {
		t.Fatalf("staged %v, %v; want one document session", handles, err)
	}
	rec, err := watch.LoadStagedRecord(docs.root, handles[0])
	if err != nil {
		t.Fatal(err)
	}
	clone := filepath.Join(rec.InstancePath, "public", "app")
	return &docDraftEnv{discardEnv: d, docs: docs, rec: rec, clone: clone, draft: filepath.Join(clone, "docs", "prds", "PRD-alpha.md")}
}

// left reports which of the session's three parts are still there.
func (f *docDraftEnv) left(t *testing.T) (instance, record, store bool) {
	t.Helper()
	handles, err := watch.ListStagedHandles(f.root)
	if err != nil {
		t.Fatal(err)
	}
	return !pathGone(f.rec.InstancePath), len(handles) == 1, !pathGone(f.rec.KotoRoot)
}

// The advice for a document session that has to be discarded, followed to its
// end. What the session wrote keeps it whole; once that is moved out, deleted
// or pushed, the same command discards the instance, the record and the store.
func TestDiscardDocument_TheDraftKeepsItUntilItIsMoved(t *testing.T) {
	for name, tc := range map[string]struct {
		write, clear func(t *testing.T, f *docDraftEnv)
		reason       string
	}{
		"an uncommitted draft": {
			write: func(t *testing.T, f *docDraftEnv) { writeTestFile(t, f.draft, docDraftText) },
			clear: func(t *testing.T, f *docDraftEnv) {
				if err := os.Rename(f.draft, filepath.Join(t.TempDir(), "PRD-alpha.md")); err != nil {
					t.Fatal(err)
				}
			},
			reason: "untracked files: docs/prds/PRD-alpha.md",
		},
		"an edit to a tracked file": {
			write: func(t *testing.T, f *docDraftEnv) {
				writeTestFile(t, filepath.Join(f.clone, docPassBrief("alpha")), "edited\n")
			},
			clear:  func(t *testing.T, f *docDraftEnv) { passGit(t, f.clone, "checkout", "-q", "--", ".") },
			reason: "modified tracked files: " + docPassBrief("alpha"),
		},
		"a draft committed on a local branch": {
			write: func(t *testing.T, f *docDraftEnv) {
				writeTestFile(t, f.draft, docDraftText)
				passGit(t, f.clone, "checkout", "-q", "-b", "docs/alpha")
				passGit(t, f.clone, "add", ".")
				passGit(t, f.clone, "commit", "-q", "-m", "draft")
			},
			clear:  func(t *testing.T, f *docDraftEnv) { passGit(t, f.clone, "push", "-q", "origin", "docs/alpha") },
			reason: "branch docs/alpha (isn't pushed)",
		},
		"a draft committed on a branch that was deleted": {
			write: func(t *testing.T, f *docDraftEnv) {
				writeTestFile(t, f.draft, docDraftText)
				passGit(t, f.clone, "checkout", "-q", "-b", "docs/alpha")
				passGit(t, f.clone, "add", ".")
				passGit(t, f.clone, "commit", "-q", "-m", "draft")
				passGit(t, f.clone, "checkout", "-q", "main")
				passGit(t, f.clone, "branch", "-q", "-D", "docs/alpha")
			},
			clear: func(t *testing.T, f *docDraftEnv) {
				passGit(t, f.clone, "push", "-q", "origin", "HEAD@{1}:refs/heads/draft")
			},
			reason: "is on no branch, tag, stash or remote",
		},
		"a note at the instance root": {
			write: func(t *testing.T, f *docDraftEnv) {
				writeTestFile(t, filepath.Join(f.rec.InstancePath, "notes.md"), "x")
			},
			clear:  func(t *testing.T, f *docDraftEnv) { os.Remove(filepath.Join(f.rec.InstancePath, "notes.md")) },
			reason: "files outside every repository: notes.md",
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newDocDraftEnv(t)
			tc.write(t, f)
			f.claude.setState(t, f.rec.ShortID, "done")

			out, err := runDiscard(t, "documents", true, "")
			if err == nil || !strings.Contains(out, tc.reason) {
				t.Errorf("err %v; want the session kept for %q:\n%s", err, tc.reason, out)
			}
			if inst, rec, store := f.left(t); !inst || !rec || !store || len(f.claude.rms) != 0 {
				t.Fatalf("instance %v, record %v, store %v, claude rm %v; want the session left whole\n%s", inst, rec, store, f.claude.rms, out)
			}

			tc.clear(t, f)
			if out, err = runDiscard(t, "documents", true, ""); err != nil {
				t.Fatalf("still kept: %v\n%s", err, out)
			}
			if inst, rec, store := f.left(t); inst || rec || store {
				t.Errorf("instance %v, record %v, store %v left; want all gone\n%s", inst, rec, store, out)
			}
		})
	}
}

// The advice warns that the command doesn't stop at one session: it takes one
// that's still running and hasn't written anything yet.
func TestDiscardDocument_TakesARunningSessionWithNothingWritten(t *testing.T) {
	f := newDocDraftEnv(t)
	out, err := runDiscard(t, "documents", true, "")
	if err != nil {
		t.Fatalf("kept: %v\n%s", err, out)
	}
	if len(f.claude.stops) != 1 {
		t.Errorf("stops %v; want the running session stopped", f.claude.stops)
	}
	if inst, rec, store := f.left(t); inst || rec || store {
		t.Errorf("instance %v, record %v, store %v left; want all gone\n%s", inst, rec, store, out)
	}
}

// The handle names no document session to niwa watch discard, which is why the
// advice gives the source.
func TestDiscardDocument_TheHandleNamesNone(t *testing.T) {
	f := newDocDraftEnv(t)
	if _, _, err := f.discardNamed(t, f.rec.Handle, discardOpts{yes: true}); err == nil || !strings.Contains(err.Error(), "no review") {
		t.Errorf("err = %v; want the handle not found", err)
	}
	if inst, rec, store := f.left(t); !inst || !rec || !store {
		t.Errorf("instance %v, record %v, store %v; want nothing touched", inst, rec, store)
	}
	for _, want := range []string{f.rec.InstancePath, "niwa watch discard --source documents", "not only this one", "still running included", "If it keeps this one"} {
		if advice := discardDocumentAdvice(f.rec); !strings.Contains(advice, want) {
			t.Errorf("the advice lacks %q: %s", want, advice)
		}
	}
}

// A later pass deletes no text the session left in its clone, while the
// session is still listed and once it's gone.
func TestDocumentPass_KeepsAnUncommittedDraft(t *testing.T) {
	f := newDocDraftEnv(t)
	writeTestFile(t, f.draft, docDraftText)
	check := func(when string) {
		t.Helper()
		if got, err := os.ReadFile(f.draft); err != nil || string(got) != docDraftText {
			t.Errorf("%s, a pass changed the draft: %q, %v", when, got, err)
		}
	}
	f.claude.setState(t, f.rec.ShortID, "done")
	f.docs.mustRun(t)
	check("with the session listed")
	if err := os.RemoveAll(filepath.Join(f.jobsDir, f.rec.ShortID)); err != nil {
		t.Fatal(err)
	}
	out := f.docs.mustRun(t)
	check("with the session gone")
	if !strings.Contains(out, "untracked files: docs/prds/PRD-alpha.md") {
		t.Errorf("the pass doesn't say the draft kept the instance:\n%s", out)
	}
}

// dropSession takes the session's job entry away, as dismissing it in Claude
// Code's agent view does.
func (f *docDraftEnv) dropSession(t *testing.T) {
	t.Helper()
	if err := os.RemoveAll(filepath.Join(f.jobsDir, f.rec.ShortID)); err != nil {
		t.Fatal(err)
	}
}

// A session that ended leaves its draft uncommitted, so the removal rule keeps
// its instance. Every later pass leaves the record and the koto store with it,
// so the handle still reaches the draft, and once the draft is moved out the
// next pass takes all three.
func TestDocumentPass_KeepsTheRecordAndStoreWithTheInstance(t *testing.T) {
	f := newDocDraftEnv(t)
	writeTestFile(t, f.draft, docDraftText)
	f.dropSession(t)
	for pass := 1; pass <= 2; pass++ {
		out := f.docs.mustRun(t)
		inst, rec, store := f.left(t)
		if !inst {
			t.Fatalf("pass %d removed the instance, draft and all:\n%s", pass, out)
		}
		if !rec || !store {
			t.Fatalf("pass %d kept the instance (record left: %v, store left: %v): a watch pass still deletes the staged record and the session's koto store\n%s", pass, rec, store, out)
		}
		line := ""
		for _, l := range strings.Split(out, "\n") {
			if strings.HasPrefix(l, "niwa watch: kept staged document session for ") {
				line = l
			}
		}
		for _, want := range []string{"(handle " + f.rec.Handle + ")", "untracked files: docs/prds/PRD-alpha.md", f.rec.InstancePath, "niwa watch discard"} {
			if !strings.Contains(line, want) {
				t.Errorf("pass %d's kept line lacks %q: %q\n%s", pass, want, line, out)
			}
		}
		if strings.Contains(out, "niwa watch: discarding") {
			t.Errorf("pass %d says it discards a session it kept:\n%s", pass, out)
		}
	}
	if listed, _ := runStagedList(t, false); !strings.Contains(listed, f.rec.Handle) {
		t.Errorf("niwa watch staged doesn't list the session:\n%s", listed)
	}

	if err := os.Remove(f.draft); err != nil {
		t.Fatal(err)
	}
	out := f.docs.mustRun(t)
	if inst, rec, store := f.left(t); inst || rec || store {
		t.Errorf("with the draft gone, instance %v, record %v, store %v left; want all gone\n%s", inst, rec, store, out)
	}
}
