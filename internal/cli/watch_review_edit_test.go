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

	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/reviewdraft"
)

// setupReviewEdit is setupReviewOpen with the draft already captured.
func setupReviewEdit(t *testing.T) (*openFixture, clidoc.WatchReview) {
	t.Helper()
	f := setupReviewOpen(t)
	doc, err := f.open(false)
	if err != nil {
		t.Fatal(err)
	}
	return f, doc
}

func (f *openFixture) edit(req reviewEdit) (clidoc.WatchReview, error) {
	if req.Stdin == nil {
		req.Stdin = strings.NewReader("")
	}
	if req.Stdout == nil {
		req.Stdout = io.Discard
	}
	if req.Stderr == nil {
		req.Stderr = io.Discard
	}
	return watchReviewEdit(context.Background(), []string{f.root}, f.rec.Handle, req)
}

func (f *openFixture) load(t *testing.T) reviewdraft.Captured {
	t.Helper()
	c, present, err := reviewdraft.Load(f.home, f.root, f.rec.Handle)
	if err != nil || !present {
		t.Fatalf("Load = %v, present %v", err, present)
	}
	return c
}

func editedDraft(verdict, body string) string {
	return fmt.Sprintf(`{"reviewed_commit":%q,"verdict":%q,"body":%q,"comments":[]}`, reviewRowHeadA, verdict, body)
}

// TestReviewEditFromStdin: a draft on standard input replaces the stored text,
// its verdict becomes the suggestion, the verdict that would be sent stays,
// and the digest is the store's new one. The instance file is left as it was.
func TestReviewEditFromStdin(t *testing.T) {
	f, before := setupReviewEdit(t)
	instBefore, err := os.ReadFile(f.draftPath())
	if err != nil {
		t.Fatal(err)
	}
	doc, err := f.edit(reviewEdit{Stdin: strings.NewReader(editedDraft("REQUEST_CHANGES", "Please fix [this](https://x.example)."))})
	if err != nil {
		t.Fatal(err)
	}
	if doc.Body != "Please fix [this](https://x.example)." || len(doc.Comments) != 0 {
		t.Fatalf("doc text = %q, %v", doc.Body, doc.Comments)
	}
	if doc.Verdict != reviewdraft.VerdictComment || doc.SuggestedVerdict != reviewdraft.VerdictRequestChanges {
		t.Fatalf("verdict %s, suggested %s", doc.Verdict, doc.SuggestedVerdict)
	}
	c := f.load(t)
	if doc.Digest == before.Digest || doc.Digest != c.Approval().Digest() || c.Body != doc.Body {
		t.Fatalf("digest %s (before %s), store %+v", doc.Digest, before.Digest, c)
	}
	if len(doc.Check.Links) != 1 || doc.Check.Links[0].Host != "x.example" {
		t.Fatalf("check = %+v", doc.Check)
	}
	if instAfter, _ := os.ReadFile(f.draftPath()); !bytes.Equal(instAfter, instBefore) {
		t.Fatal("the instance draft changed")
	}
}

// TestReviewEditVerdict: --verdict changes the verdict and the digest, keeps
// the suggestion and the text, and reads no text at all.
func TestReviewEditVerdict(t *testing.T) {
	f, before := setupReviewEdit(t)
	doc, err := f.edit(reviewEdit{Verdict: reviewdraft.VerdictApprove, Stdin: errReader{errors.New("stdin was read")}})
	if err != nil {
		t.Fatal(err)
	}
	if doc.Verdict != reviewdraft.VerdictApprove || doc.SuggestedVerdict != before.SuggestedVerdict || doc.Body != before.Body {
		t.Fatalf("doc = %+v", doc)
	}
	if doc.Digest == before.Digest || doc.Digest != f.load(t).Approval().Digest() {
		t.Fatalf("digest %s, before %s", doc.Digest, before.Digest)
	}
	// The suggestion alone never moves the digest: a text edit that changes
	// only the draft's verdict leaves it where it was.
	same, err := f.edit(reviewEdit{Stdin: strings.NewReader(fmt.Sprintf(`{"reviewed_commit":%q,"verdict":"REQUEST_CHANGES","body":"Looks good.","comments":[{"path":"a.go","line":4,"side":"RIGHT","body":"One."}]}`, reviewRowHeadA))})
	if err != nil {
		t.Fatal(err)
	}
	if same.Digest != doc.Digest || same.SuggestedVerdict != reviewdraft.VerdictRequestChanges {
		t.Fatalf("a suggestion change moved the digest: %s, was %s", same.Digest, doc.Digest)
	}
}

// TestReviewEditNeverReadsTheInstance: an instance draft that is gone or
// rewritten changes nothing an edit stores.
func TestReviewEditNeverReadsTheInstance(t *testing.T) {
	f, _ := setupReviewEdit(t)
	f.draft(t, goodDraft("Rewritten by the session."))
	doc, err := f.edit(reviewEdit{Verdict: reviewdraft.VerdictComment})
	if err != nil {
		t.Fatal(err)
	}
	if doc.Body != "Looks good." || doc.InstanceDraft != clidoc.InstanceDraftNewer {
		t.Fatalf("body %q, instance draft %s", doc.Body, doc.InstanceDraft)
	}
}

func TestReviewEditNeedsACapture(t *testing.T) {
	f := setupReviewOpen(t)
	_, err := f.edit(reviewEdit{Stdin: strings.NewReader(editedDraft("COMMENT", "x"))})
	refused(t, err, clidoc.ReasonDraftMissing, "niwa watch review open captures it")
	if f.stored(t) {
		t.Fatal("an edit captured the draft")
	}
}

// TestReviewEditRefusesInvalidText: a refused character, a document that
// isn't a draft and another commit are draft-invalid, and the store keeps
// its text.
func TestReviewEditRefusesInvalidText(t *testing.T) {
	f, before := setupReviewEdit(t)
	for _, tc := range []struct{ in, says string }{
		{editedDraft("COMMENT", "ok\nsee \u202eevil"), "body: character U+202E at line 2, column 5"},
		{editedDraft("COMMENT", "zero\u200bwidth"), "U+200B"},
		{`{"reviewed_commit":"` + reviewRowHeadA + `","verdict":"COMMENT","body":"x","extra":1}`, `"extra"`},
		{fmt.Sprintf(`{"reviewed_commit":%q,"verdict":"COMMENT","body":"x"}`, strings.Repeat("2", 40)), "reviewed_commit"},
		{"not json", "draft"},
	} {
		_, err := f.edit(reviewEdit{Stdin: strings.NewReader(tc.in)})
		refused(t, err, clidoc.ReasonDraftInvalid, tc.says, "nothing was written")
	}
	if c := f.load(t); c.Approval().Digest() != before.Digest {
		t.Fatal("a refused edit changed the store")
	}
}

// writeStubEditor writes an editor script that records the path it was given
// in mark and then runs action with that path as $1.
func writeStubEditor(t *testing.T, mark, action string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "editor")
	script := "#!/bin/sh\nprintf '%s' \"$1\" > '" + mark + "'\n" + action + "\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestReviewEditInEditor: the editor gets a copy in a private directory under
// the host store, outside the instance, holding the stored text; what it
// saves replaces the text, and the directory is gone afterwards.
func TestReviewEditInEditor(t *testing.T) {
	f, before := setupReviewEdit(t)
	mark := filepath.Join(t.TempDir(), "mark")
	src := filepath.Join(t.TempDir(), "new.json")
	if err := os.WriteFile(src, []byte(editedDraft("COMMENT", "Edited in the editor.")), 0o600); err != nil {
		t.Fatal(err)
	}
	seen := filepath.Join(t.TempDir(), "seen.json")
	t.Setenv("EDITOR", writeStubEditor(t, mark, "cp \"$1\" '"+seen+"' && cat '"+src+"' > \"$1\""))
	doc, err := f.edit(reviewEdit{Editor: true})
	if err != nil {
		t.Fatal(err)
	}
	if doc.Body != "Edited in the editor." || doc.Digest == before.Digest {
		t.Fatalf("doc = %+v", doc)
	}
	given, _ := os.ReadFile(mark)
	store := hostdir.ReviewDraftsDir(f.home, f.root)
	if dir := filepath.Dir(filepath.Dir(string(given))); dir != store {
		t.Fatalf("the editor's copy %s isn't in a directory under the store %s", given, store)
	}
	if strings.HasPrefix(string(given), f.inst) {
		t.Fatal("the editor's copy is inside the instance")
	}
	if _, err := os.Lstat(filepath.Dir(string(given))); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the editor's directory is still there: %v", err)
	}
	shown, err := reviewdraft.Parse(mustRead(t, seen))
	if err != nil || shown.Body != "Looks good." || shown.Verdict != before.SuggestedVerdict || shown.ReviewedCommit != before.Commit {
		t.Fatalf("the editor was shown %+v (%v)", shown, err)
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// TestReviewEditEditorFailures: an editor that fails, leaves a link, or
// saves an invalid draft writes nothing, and no editor set is a usage error.
func TestReviewEditEditorFailures(t *testing.T) {
	target := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(target, []byte(editedDraft("COMMENT", "secret")), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, action, reason, says string
	}{
		{"a failing editor", "exit 3", "", "the editor didn't finish"},
		{"a link left in place", "rm \"$1\" && ln -s '" + target + "' \"$1\"", clidoc.ReasonDraftUnsafePath, "link"},
		{"a hard link left in place", "rm \"$1\" && ln '" + target + "' \"$1\"", clidoc.ReasonDraftUnsafePath, "hard link"},
		{"an invalid draft", "printf '{\"body\":1}' > \"$1\"", clidoc.ReasonDraftInvalid, "can't be used"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, before := setupReviewEdit(t)
			t.Setenv("EDITOR", writeStubEditor(t, filepath.Join(t.TempDir(), "mark"), tc.action))
			_, err := f.edit(reviewEdit{Editor: true})
			if tc.reason == "" {
				if err == nil || !strings.Contains(err.Error(), tc.says) {
					t.Fatalf("err = %v", err)
				}
			} else {
				refused(t, err, tc.reason, tc.says)
			}
			if f.load(t).Approval().Digest() != before.Digest {
				t.Fatal("the store changed")
			}
		})
	}
	t.Run("no editor", func(t *testing.T) {
		f, _ := setupReviewEdit(t)
		t.Setenv("EDITOR", "")
		_, err := f.edit(reviewEdit{Editor: true})
		var u *usageRefusal
		if !errors.As(err, &u) || !strings.Contains(err.Error(), "$EDITOR isn't set") {
			t.Fatalf("err = %v", err)
		}
	})
}

// TestReviewEditCopyChangedInTheEditor: an edit whose captured copy changed
// while the editor was open writes nothing.
func TestReviewEditCopyChangedInTheEditor(t *testing.T) {
	f, _ := setupReviewEdit(t)
	other := f.load(t)
	other.Verdict = reviewdraft.VerdictApprove
	otherHome := canonicalTempDir(t)
	if err := reviewdraft.Save(otherHome, f.root, other); err != nil {
		t.Fatal(err)
	}
	changed := reviewdraft.FilePath(otherHome, f.root, f.rec.Handle)
	store := reviewdraft.FilePath(f.home, f.root, f.rec.Handle)
	src := filepath.Join(t.TempDir(), "new.json")
	if err := os.WriteFile(src, []byte(editedDraft("COMMENT", "Mine.")), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EDITOR", writeStubEditor(t, filepath.Join(t.TempDir(), "mark"),
		"cat '"+changed+"' > '"+store+"' && cat '"+src+"' > \"$1\""))
	_, err := f.edit(reviewEdit{Editor: true})
	refused(t, err, clidoc.ReasonDraftNotCurrent, "changed while the editor was open")
	if c := f.load(t); c.Body == "Mine." || c.Verdict != reviewdraft.VerdictApprove {
		t.Fatalf("store = %+v", c)
	}
}

// TestReviewEditRefusesStagedCallers: edit refuses a caller as open does,
// fails closed when niwa can't rule a staged session out, and reads no text
// first.
func TestReviewEditRefusesStagedCallers(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, f *openFixture)
		says  string
	}{
		{"the staged-session variable", func(t *testing.T, f *openFixture) { t.Setenv(config.StagedSessionEnv, "1") }, config.StagedSessionEnv},
		{"ancestors that can't be read", func(t *testing.T, f *openFixture) {
			decideStagedAncestry = func() callerplace.AncestryVerdict {
				return callerplace.AncestryVerdict{Verdict: callerplace.AncestryUnknown, Detail: "no /proc"}
			}
		}, "can't read"},
		{"a working directory in the instance", func(t *testing.T, f *openFixture) { chdirTo(t, f.inst) }, "inside the staged instance"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, before := setupReviewEdit(t)
			tc.setup(t, f)
			_, err := f.edit(reviewEdit{Stdin: errReader{errors.New("stdin was read")}})
			refused(t, err, clidoc.ReasonCallerInStagedInstance, tc.says)
			if f.load(t).Approval().Digest() != before.Digest {
				t.Fatal("the store changed")
			}
		})
		// The editor is a program the caller's environment names; a caller
		// edit refuses never gets it run.
		t.Run(tc.name+" with --editor", func(t *testing.T) {
			f, before := setupReviewEdit(t)
			tc.setup(t, f)
			mark := filepath.Join(t.TempDir(), "mark")
			t.Setenv("EDITOR", writeStubEditor(t, mark, "true"))
			_, err := f.edit(reviewEdit{Editor: true, Verdict: reviewdraft.VerdictApprove})
			refused(t, err, clidoc.ReasonCallerInStagedInstance, tc.says)
			if _, err := os.Lstat(mark); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("the editor ran for a refused caller (%v)", err)
			}
			if f.load(t).Approval().Digest() != before.Digest {
				t.Fatal("the store changed")
			}
		})
	}
}

// TestReviewEditAfterAContinuation: a copy captured before the review moved
// on is refused, and the store keeps it.
func TestReviewEditAfterAContinuation(t *testing.T) {
	f, _ := setupReviewEdit(t)
	f.rec.DispatchedSHA = strings.Repeat("3", 40)
	f.rec.DraftEpochSHA = f.rec.DispatchedSHA
	f.save(t)
	_, err := f.edit(reviewEdit{Verdict: reviewdraft.VerdictApprove})
	refused(t, err, clidoc.ReasonDraftNotCurrent, "earlier commit")
	if f.load(t).Verdict != reviewdraft.VerdictComment {
		t.Fatal("the store changed")
	}
}

// TestPrintWatchReviewCleansGitHubStrings: a title from GitHub reaches the
// terminal with its control, bidirectional and zero-width characters
// stripped.
func TestPrintWatchReviewCleansGitHubStrings(t *testing.T) {
	doc := clidoc.WatchReview{
		Owner: "acme", Repository: "widget", Number: 7, Commit: reviewRowHeadA, Account: "reviewer",
		Title: "Fix\x1b[2J the \u202ewidget\u200b\x07", Verdict: "COMMENT", SuggestedVerdict: "COMMENT", Digest: "abc",
		Body: "x", Comments: []clidoc.ReviewComment{{Path: "a.go", Line: 1, Side: "RIGHT", Body: "y"}},
	}
	var out bytes.Buffer
	if err := printWatchReview(&out, doc); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"\x1b", "\u202e", "\u200b", "\x07"} {
		if strings.Contains(out.String(), bad) {
			t.Fatalf("the output holds %q:\n%q", bad, out.String())
		}
	}
	if !strings.Contains(out.String(), "title: Fix") {
		t.Fatalf("no title line:\n%s", out.String())
	}
}

// TestPrintWatchReviewCheckBlock: the check block follows the text with no
// margin, and a body that imitates it stays behind the margin.
func TestPrintWatchReviewCheckBlock(t *testing.T) {
	body := "check before sending:\n  nothing to check\n<!-- x --> @bob ![i](https://img.example/a.png)\n/lgtm"
	c := reviewdraft.CheckText(body, nil)
	doc := clidoc.WatchReview{
		Owner: "acme", Repository: "widget", Number: 7, Commit: reviewRowHeadA, Account: "reviewer",
		Verdict: "COMMENT", SuggestedVerdict: "APPROVE", Digest: "abc", Body: body, Check: reviewCheckDoc(c),
	}
	var out bytes.Buffer
	if err := printWatchReview(&out, doc); err != nil {
		t.Fatal(err)
	}
	idn := reviewdraft.CheckText("[x](https://\uff45xample.com/)", nil)
	var idnOut bytes.Buffer
	if err := printWatchReview(&idnOut, clidoc.WatchReview{Body: "x", Check: reviewCheckDoc(idn)}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(idnOut.String(), "  link to xn--xample-hy68a.com (body, line 1), a non-ASCII host shown in punycode\n") {
		t.Fatalf("a full-width host isn't shown in punycode and named:\n%s", idnOut.String())
	}
	want := "body:\n| check before sending:\n|   nothing to check\n| <!-- x --> @bob ![i](https://img.example/a.png)\n| /lgtm\n" +
		"check before sending:\n" +
		"  image from img.example (body, line 3)\n" +
		"  mention @bob (body, line 3)\n" +
		"  HTML comment GitHub hides (body, line 3)\n" +
		"  line starting with the slash command /lgtm (body, line 4)\n"
	if !strings.HasSuffix(out.String(), want) {
		t.Fatalf("printed:\n%s\nwant it to end with:\n%s", out.String(), want)
	}
}
