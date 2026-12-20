package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/watch"
)

// stageDraftReview stages reviewRowRecord in a fresh workspace root, with
// body as its draft when body isn't empty, and returns the root and record.
func stageDraftReview(t *testing.T, body string) (string, watch.StagedRecord) {
	t.Helper()
	root := canonicalTempDir(t)
	inst := filepath.Join(root, "ws-review")
	if err := os.MkdirAll(inst, 0o755); err != nil {
		t.Fatal(err)
	}
	rec := reviewRowRecord(inst)
	if body != "" {
		writeReviewDraft(t, inst, body, time.Now())
	}
	if err := watch.SaveStagedRecord(root, rec); err != nil {
		t.Fatal(err)
	}
	return root, rec
}

// runWatchDraftFor runs the command against roots and returns its standard
// output and error stream and its error.
func runWatchDraftFor(t *testing.T, jsonOut bool, roots []string, name string) (string, string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	err := watchDraftCommand(&out, &errOut, jsonOut, roots, name, time.Now())
	if jsonOut && err != nil {
		if _, noDraft := err.(*watchExitError); !noDraft {
			err = emitRefusalIfJSON(true, &out, verbWatchDraft, watchDraftRequest([]string{name}), err)
		}
	}
	return out.String(), errOut.String(), err
}

// TestWatchDraftPrintsTheDraftByEveryName: the handle, the session id and the
// short id each print the draft, cleaned, and exit 0.
func TestWatchDraftPrintsTheDraftByEveryName(t *testing.T) {
	root, rec := stageDraftReview(t, "a\x1b[1mb\r\nc\td\n\x1b]0;title\x07Looks good.\u202e\n")
	for _, name := range []string{rec.Handle, rec.SessionID, rec.ShortID} {
		out, _, err := runWatchDraftFor(t, false, []string{root}, name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if out != "ab\nc\td\nLooks good.\n" {
			t.Fatalf("%s printed %q", name, out)
		}
	}
}

// TestWatchDraftJSON: --json prints the document with the listing's facts and
// the cleaned text.
func TestWatchDraftJSON(t *testing.T) {
	root, rec := stageDraftReview(t, "Looks \x1b[31mgood\x1b[0m.\n")
	out, _, err := runWatchDraftFor(t, true, []string{root}, rec.Handle)
	if err != nil {
		t.Fatal(err)
	}
	var doc clidoc.WatchDraft
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	want := clidoc.WatchDraft{
		Schema: clidoc.KindWatchDraft, Request: "acme/widget#7", URL: "https://github.com/acme/widget/pull/7",
		Title: "Fix the widget", DraftedCommit: reviewRowHeadA, HeadCommit: reviewRowHeadA,
		State: watch.StateFresh, HasDraft: true, Text: "Looks good.\n",
	}
	if doc != want {
		t.Fatalf("doc = %+v\nwant  %+v", doc, want)
	}
	if strings.Contains(out, `"cut"`) {
		t.Errorf("a draft under the limit carries cut: %s", out)
	}
	if strings.Index(out, `"schema"`) != 1 {
		t.Errorf("schema isn't the first key: %s", out)
	}
}

// TestWatchDraftNoDraft: with no draft the text form says so on the error
// stream and exits 1; --json prints the fields with empty text and has_draft
// false and exits 1, printing no refusal.
func TestWatchDraftNoDraft(t *testing.T) {
	root, rec := stageDraftReview(t, "")
	out, _, err := runWatchDraftFor(t, false, []string{root}, rec.Handle)
	var wxe *watchExitError
	if !errors.As(err, &wxe) || wxe.code != 1 || wxe.err == nil || !strings.Contains(wxe.err.Error(), "has no draft") {
		t.Fatalf("err = %v, want exit 1 saying there is no draft", err)
	}
	if out != "" {
		t.Fatalf("the text form printed %q on standard output", out)
	}

	out, _, err = runWatchDraftFor(t, true, []string{root}, rec.Handle)
	if !errors.As(err, &wxe) || wxe.code != 1 || wxe.err != nil {
		t.Fatalf("err = %v, want a silent exit 1", err)
	}
	var doc clidoc.WatchDraft
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if doc.Schema != clidoc.KindWatchDraft || doc.HasDraft || doc.Text != "" || doc.Request != "acme/widget#7" || doc.State != watch.StateFresh {
		t.Fatalf("doc = %+v", doc)
	}
	if !strings.Contains(out, `"text":""`) || !strings.Contains(out, `"has_draft":false`) {
		t.Fatalf("the document leaves out text or has_draft: %s", out)
	}
}

// TestWatchDraftUnreadable: a draft that is there but can't be read is
// refused with draft-unreadable and exit 8, in text and under --json, never
// printed as no draft or an empty one; the message names the review and
// carries none of the draft.
func TestWatchDraftUnreadable(t *testing.T) {
	root, rec := stageDraftReview(t, "SECRET-DRAFT-BYTES\n")
	failDraftReads(t)

	out, errOut, err := runWatchDraftFor(t, false, []string{root}, rec.Handle)
	var xe *exitCodeError
	if !errors.As(err, &xe) || xe.code != clidoc.ExitDraftUnreadable || clidoc.ExitDraftUnreadable != 8 {
		t.Fatalf("err = %v, want exit 8", err)
	}
	if _, noDraft := err.(*watchExitError); noDraft {
		t.Fatalf("err = %v reads as no draft", err)
	}
	var rr refusalReasoner
	if !errors.As(err, &rr) || rr.RefusalReason() != clidoc.ReasonDraftUnreadable {
		t.Fatalf("err = %v, want reason %s", err, clidoc.ReasonDraftUnreadable)
	}
	if !strings.Contains(err.Error(), rec.Handle) || !strings.Contains(err.Error(), "can't be read") {
		t.Errorf("the refusal %q doesn't name the review or say the draft can't be read", err)
	}
	if out != "" || errOut != "" {
		t.Errorf("the text form printed %q / %q", out, errOut)
	}
	if strings.Contains(err.Error(), "SECRET") {
		t.Errorf("the refusal quotes the draft: %q", err)
	}

	out, _, err = runWatchDraftFor(t, true, []string{root}, rec.Handle)
	if !errors.As(err, &xe) || xe.code != clidoc.ExitDraftUnreadable {
		t.Fatalf("--json err = %v, want exit 8", err)
	}
	var doc clidoc.Refusal
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if doc.Schema != clidoc.KindRefusal || doc.Reason != clidoc.ReasonDraftUnreadable || doc.Command != verbWatchDraft {
		t.Fatalf("refusal = %+v, want reason %s", doc, clidoc.ReasonDraftUnreadable)
	}
	if strings.Contains(out, "SECRET") || strings.Contains(out, clidoc.KindWatchDraft) {
		t.Fatalf("--json printed the draft or a draft document: %s", out)
	}
}

// TestWatchDraftOutOfDate: when the head moved past the drafted commit the
// out-of-date line naming both commits comes first, on standard output, and
// the state is stale; a halted review whose head moved gets the line too.
func TestWatchDraftOutOfDate(t *testing.T) {
	for _, halted := range []bool{false, true} {
		root := canonicalTempDir(t)
		inst := filepath.Join(root, "ws-review")
		if err := os.MkdirAll(inst, 0o755); err != nil {
			t.Fatal(err)
		}
		rec := reviewRowRecord(inst)
		rec.HeadCommit = reviewRowHeadB
		if halted {
			rec.ContinuationHalted = "the continuation halted"
		}
		writeReviewDraft(t, inst, "Looks good.\n", time.Now())
		if err := watch.SaveStagedRecord(root, rec); err != nil {
			t.Fatal(err)
		}
		out, _, err := runWatchDraftFor(t, false, []string{root}, rec.Handle)
		if err != nil {
			t.Fatal(err)
		}
		first, rest, _ := strings.Cut(out, "\n")
		if !strings.HasPrefix(first, "draft is out of date:") || !strings.Contains(first, reviewRowHeadA) || !strings.Contains(first, reviewRowHeadB) {
			t.Fatalf("halted %v: first line %q", halted, first)
		}
		if rest != "Looks good.\n" {
			t.Fatalf("halted %v: after the line %q", halted, rest)
		}
		jout, _, err := runWatchDraftFor(t, true, []string{root}, rec.Handle)
		if err != nil {
			t.Fatal(err)
		}
		var doc clidoc.WatchDraft
		if err := json.Unmarshal([]byte(jout), &doc); err != nil {
			t.Fatal(err)
		}
		wantState := watch.StateStale
		if halted {
			wantState = watch.StateHalted
		}
		if doc.State != wantState || doc.HeadCommit != reviewRowHeadB || doc.DraftedCommit != reviewRowHeadA {
			t.Fatalf("halted %v: doc = %+v", halted, doc)
		}
	}
}

// TestWatchDraftUnknownAndAmbiguous: a name no review has is unknown-target,
// a name two workspaces' reviews share is ambiguous-target naming both
// workspaces; both exit 2, and under --json print the refusal document.
func TestWatchDraftUnknownAndAmbiguous(t *testing.T) {
	rootA, rec := stageDraftReview(t, "A\n")
	rootB := canonicalTempDir(t)
	instB := filepath.Join(rootB, "ws-review")
	if err := os.MkdirAll(instB, 0o755); err != nil {
		t.Fatal(err)
	}
	recB := reviewRowRecord(instB)
	if err := watch.SaveStagedRecord(rootB, recB); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, arg, reason string
		roots             []string
		says              []string
	}{
		{name: "unknown", arg: "watch_nope", reason: retaskUnknownTarget, roots: []string{rootA}},
		{name: "ambiguous", arg: rec.Handle, reason: retaskAmbiguousTarget, roots: []string{rootA, rootB}, says: []string{rootA, rootB, "acme/widget#7"}},
		{name: "ambiguous by session id", arg: rec.SessionID, reason: retaskAmbiguousTarget, roots: []string{rootB, rootA}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := runWatchDraftFor(t, false, tc.roots, tc.arg)
			var xe *exitCodeError
			if !errors.As(err, &xe) || xe.code != 2 {
				t.Fatalf("err = %v, want exit 2", err)
			}
			for _, s := range tc.says {
				if !strings.Contains(err.Error(), s) {
					t.Errorf("the refusal %q doesn't name %q", err, s)
				}
			}
			out, _, _ := runWatchDraftFor(t, true, tc.roots, tc.arg)
			var doc clidoc.Refusal
			if err := json.Unmarshal([]byte(out), &doc); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			if doc.Schema != clidoc.KindRefusal || doc.Reason != tc.reason || doc.Command != verbWatchDraft {
				t.Fatalf("refusal = %+v, want reason %s", doc, tc.reason)
			}
		})
	}
	// The same workspace listed twice is one workspace, not two matches.
	if _, _, err := runWatchDraftFor(t, false, []string{rootA, rootA}, rec.Handle); err != nil {
		t.Fatalf("a root listed twice: %v", err)
	}
}

// TestWatchDraftNameUsage: an empty name or one that starts with '-' is a
// usage error.
func TestWatchDraftNameUsage(t *testing.T) {
	root, _ := stageDraftReview(t, "A\n")
	for _, name := range []string{"", "-x"} {
		_, _, err := runWatchDraftFor(t, false, []string{root}, name)
		var ur *usageRefusal
		if !errors.As(err, &ur) {
			t.Fatalf("%q: err = %v, want a usage refusal", name, err)
		}
	}
}

// TestWatchDraftIgnoresDocumentSessions: a document session's record never
// matches a review name.
func TestWatchDraftIgnoresDocumentSessions(t *testing.T) {
	root, rec := stageDraftReview(t, "A\n")
	_, found, err := resolveReview([]string{root}, verbWatchDraft, rec.Handle)
	if err != nil || !found {
		t.Fatalf("the review didn't resolve: %v", err)
	}
	if _, found, _ := resolveReview([]string{root}, verbWatchDraft, "watch_not_staged"); found {
		t.Fatal("an unstaged name resolved")
	}
}
