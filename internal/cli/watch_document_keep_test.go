package cli

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/watch"
)

// keptDocumentLine is the one line of out that says the fixture's session was
// kept, empty when there is none.
func (f *docDraftEnv) keptDocumentLine(out string) string {
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "niwa watch: kept staged document session for ") && strings.Contains(l, "(handle "+f.rec.Handle+")") {
			return l
		}
	}
	return ""
}

func (f *docDraftEnv) assertWhole(t *testing.T, out string) {
	t.Helper()
	if inst, rec, store := f.left(t); !inst || !rec || !store {
		t.Errorf("instance %v, record %v, store %v; want the session left whole\n%s", inst, rec, store, out)
	}
}

func (f *docDraftEnv) assertGone(t *testing.T, out string) {
	t.Helper()
	if inst, rec, store := f.left(t); inst || rec || store {
		t.Errorf("instance %v, record %v, store %v left; want all gone\n%s", inst, rec, store, out)
	}
}

// open runs niwa watch open on the session, which must not attach.
func (f *docDraftEnv) open(t *testing.T) string {
	t.Helper()
	var out bytes.Buffer
	err := openStagedReview(context.Background(), &out, f.root, f.rec.Handle, &fakeWatchOpenClient{})
	if err == nil || !strings.Contains(err.Error(), "the session for acme/app:"+docPassBrief("alpha")+" is gone") {
		t.Errorf("open = %v; want it to say the session is gone", err)
	}
	return out.String()
}

// The removal rule isn't the only thing that leaves an ended document
// session's instance in place. Whatever does, its record and store stay, and
// the pass after the cause is gone takes all three.
func TestDocumentPass_KeepsTheSessionWhateverKeepsTheInstance(t *testing.T) {
	t.Run("the pre-removal command", func(t *testing.T) {
		f := newDocDraftEnv(t)
		appendWorkspaceConfig(t, f.root, "\n[session.before_remove]\ncommand = \"test -e let-go || { echo not yet; exit 1; }\"\n")
		f.dropSession(t)
		out := f.docs.mustRun(t)
		f.assertWhole(t, out)
		if line := f.keptDocumentLine(out); !strings.Contains(line, `"not yet"`) || !strings.Contains(line, "niwa watch discard") {
			t.Errorf("kept line %q lacks the command's reason or the next step\n%s", line, out)
		}
		writeTestFile(t, filepath.Join(f.root, "let-go"), "")
		f.assertGone(t, f.docs.mustRun(t))
	})
	t.Run("a destroy that fails", func(t *testing.T) {
		f := newDocDraftEnv(t)
		f.dropSession(t)
		prev := destroyInstanceFunc
		destroyInstanceFunc = func(string) error { return errors.New("device busy") }
		out := f.docs.mustRun(t)
		destroyInstanceFunc = prev
		f.assertWhole(t, out)
		if line := f.keptDocumentLine(out); !strings.Contains(line, "device busy") {
			t.Errorf("kept line %q lacks the failure\n%s", line, out)
		}
		f.assertGone(t, f.docs.mustRun(t))
	})
}

// niwa watch open on a session that ended does what a pass does: it keeps the
// session whole while the draft keeps the instance, and otherwise removes the
// store with the record rather than leave one no handle reaches.
func TestWatchOpen_EndedDocumentSession(t *testing.T) {
	f := newDocDraftEnv(t)
	writeTestFile(t, f.draft, docDraftText)
	f.dropSession(t)
	out := f.open(t)
	f.assertWhole(t, out)
	if f.keptDocumentLine(out) == "" {
		t.Errorf("open doesn't say what it kept:\n%s", out)
	}
	passGit(t, f.clone, "clean", "-qfd")
	f.assertGone(t, f.open(t))
}

// A staging cut short whose instance is kept keeps its record too, so the
// document isn't staged a second time beside it. Once the instance goes, the
// document is staged again.
func TestDocumentPass_CutShortStagingKeptIsNotStagedAgain(t *testing.T) {
	f := newDocDraftEnv(t)
	rec := f.rec
	rec.Launched = false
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
	writeTestFile(t, f.draft, docDraftText)
	f.dropSession(t)
	for pass := 1; pass <= 2; pass++ {
		out := f.docs.mustRun(t)
		f.assertWhole(t, out)
		if f.keptDocumentLine(out) == "" || f.docs.launches != 1 {
			t.Errorf("pass %d: want one kept line and no second launch\n%s", pass, out)
		}
	}
	passGit(t, f.clone, "clean", "-qfd")
	out := f.docs.mustRun(t)
	if !pathGone(f.rec.InstancePath) || f.docs.entry(t, "alpha").State != watch.DocStaged {
		t.Errorf("the document wasn't staged again once its instance went\n%s", out)
	}
}
