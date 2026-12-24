package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// decodeDoc decodes out as one JSON document into v, failing the test when
// it isn't one.
func decodeDoc(t *testing.T, out string, v any) {
	t.Helper()
	if err := json.Unmarshal([]byte(out), v); err != nil {
		t.Fatalf("output isn't one JSON document: %v\n%s", err, out)
	}
}

// TestReleaseListJSONPrintsEachRelease: release list --json prints one
// niwa.release.list/v1 document naming the instance and each release in
// the released shape, with applies.
func TestReleaseListJSONPrintsEachRelease(t *testing.T) {
	f := newReleaseGuardFixture(t)
	out, err := f.run(t, "list", filepath.Base(f.inst), "--json")
	if err != nil {
		t.Fatalf("release list --json: %v", err)
	}
	var doc struct {
		Schema   string `json:"schema"`
		Instance string `json:"instance"`
		Releases []struct {
			Repo    string `json:"repo"`
			Kind    string `json:"kind"`
			Name    string `json:"name"`
			Commit  string `json:"commit"`
			Proof   string `json:"proof"`
			Check   string `json:"check"`
			Applies *bool  `json:"applies"`
		} `json:"releases"`
	}
	decodeDoc(t, out, &doc)
	if doc.Schema != clidoc.KindReleaseList || doc.Instance != filepath.Base(f.inst) {
		t.Fatalf("document = %+v", doc)
	}
	if len(doc.Releases) != 1 {
		t.Fatalf("releases = %+v; want the one release", doc.Releases)
	}
	r := doc.Releases[0]
	if r.Repo != "tools/app" || r.Kind != "branch" || r.Name != "feature" || r.Commit != stubItemCommit ||
		r.Proof != stubPriorProof || r.Check != "checked" || r.Applies == nil {
		t.Fatalf("release = %+v", r)
	}
}

// TestReleaseWithdrawAndLogJSON: withdraw --json names the item it
// withdrew, and log --json prints an empty removals array when no removal
// was recorded.
func TestReleaseWithdrawAndLogJSON(t *testing.T) {
	f := newReleaseGuardFixture(t)
	out, err := f.run(t, "withdraw", filepath.Base(f.inst), "--repo", "tools/app", "--branch", "feature", "--json")
	if err != nil {
		t.Fatalf("release withdraw --json: %v", err)
	}
	var w releaseWithdrawDoc
	decodeDoc(t, out, &w)
	want := releaseWithdrawDoc{Schema: clidoc.KindReleaseWithdraw, Instance: filepath.Base(f.inst),
		Withdrawn: releaseItemDoc{Repo: "tools/app", Kind: "branch", Name: "feature"}}
	if w != want {
		t.Fatalf("withdraw document = %+v; want %+v", w, want)
	}

	out, err = f.run(t, "log", "--json")
	if err != nil {
		t.Fatalf("release log --json: %v", err)
	}
	var l struct {
		Schema   string            `json:"schema"`
		Removals []json.RawMessage `json:"removals"`
	}
	decodeDoc(t, out, &l)
	if l.Schema != clidoc.KindReleaseLog || l.Removals == nil || len(l.Removals) != 0 {
		t.Fatalf("log document = %s", out)
	}
}

// TestReleaseRefusalsPrintTheirDocument: a guarded add refused under
// --json prints a niwa.refusal/v1 document with release-inside-instance and
// the request, and a usage error prints usage and keeps exit code 2.
func TestReleaseRefusalsPrintTheirDocument(t *testing.T) {
	f := newReleaseGuardFixture(t)
	t.Setenv("NIWA_DISPATCH_ID", "d-1")
	inst := filepath.Base(f.inst)
	out, err := f.run(t, "add", inst, "--repo", "tools/app", "--branch", "main", "--pr", "7", "--unchecked", "--json")
	var rr *releaseRefusal
	if !errors.As(err, &rr) || rr.Word != releaseInsideInstance {
		t.Fatalf("release add = %v; want %s", err, releaseInsideInstance)
	}
	var doc clidoc.Refusal
	decodeDoc(t, out, &doc)
	if doc.Schema != clidoc.KindRefusal || doc.Command != "release add" || doc.Reason != clidoc.ReasonReleaseInsideInstance {
		t.Fatalf("refusal = %+v", doc)
	}
	for k, v := range map[string]string{"instance": inst, "repo": "tools/app", "branch": "main", "pr": "7", "unchecked": "true", "workspace": f.root} {
		if doc.Request[k] != v {
			t.Errorf("request[%s] = %q; want %q (%v)", k, doc.Request[k], v, doc.Request)
		}
	}

	out, err = f.run(t, "withdraw", inst, "--repo", "tools/app", "--json")
	var ece *exitCodeError
	if !errors.As(err, &ece) || ece.code != 2 {
		t.Fatalf("withdraw without an item = %v; want exit code 2", err)
	}
	doc = clidoc.Refusal{}
	decodeDoc(t, out, &doc)
	if doc.Command != "release withdraw" || doc.Reason != clidoc.ReasonUsage {
		t.Fatalf("usage refusal = %+v", doc)
	}

	out, err = f.run(t, "list", "--json")
	if !errors.As(err, &ece) || ece.code != 2 {
		t.Fatalf("list with no instance = %v; want exit code 2", err)
	}
	doc = clidoc.Refusal{}
	decodeDoc(t, out, &doc)
	if doc.Command != "release list" || doc.Reason != clidoc.ReasonUsage {
		t.Fatalf("usage refusal = %+v", doc)
	}
}

// TestReleaseLogDocumentNamesWhoReleasedEachItem: each removal carries its
// time in UTC, its instance and each released item with released_by; an
// item whose name fails clidoc.Clean is left out.
func TestReleaseLogDocumentNamesWhoReleasedEachItem(t *testing.T) {
	at := time.Date(2026, 11, 2, 3, 4, 5, 0, time.UTC)
	rel := release.Release{
		Item: release.Item{Repo: "tools/app", Kind: release.KindBranch, Name: "feature"}, Commit: stubItemCommit,
		Proof: "12", Checked: false, Cause: release.CauseNotGitHub,
		ReleasedBy: release.Attribution{Kind: release.AttributionPerson},
	}
	bad := rel
	bad.Item.Name = "bad\x1bname"
	doc := releaseLogDocument([]release.Removal{{Instance: "inst", RemovedAt: at, Released: []release.Release{rel, bad}}})
	if doc.Schema != clidoc.KindReleaseLog || len(doc.Removals) != 1 {
		t.Fatalf("document = %+v", doc)
	}
	r := doc.Removals[0]
	if r.RemovedAt != "2026-11-02T03:04:05Z" || r.Instance != "inst" || len(r.Released) != 1 {
		t.Fatalf("removal = %+v", r)
	}
	item := r.Released[0]
	if item.Name != "feature" || item.Check != "unchecked" || item.Cause != release.CauseNotGitHub || item.ReleasedBy != release.AttributionPerson {
		t.Fatalf("released item = %+v", item)
	}
}

// A commit the removal rule let go is in the log's document and its text
// with the reason, and a removal that let only commits go is listed.
func TestReleaseLogNamesTheCommitsLetGo(t *testing.T) {
	at := time.Date(2026, 11, 2, 3, 4, 5, 0, time.UTC)
	gone := release.LetGo{Repo: "tools/app", Commit: stubItemCommit, Subject: "work", Reason: "a held commit has the same files"}
	bad := gone
	bad.Repo = "bad\x1bname"
	recs := []release.Removal{{Instance: "inst", RemovedAt: at, LetGo: []release.LetGo{gone, bad}}}
	doc := releaseLogDocument(recs)
	if len(doc.Removals) != 1 || len(doc.Removals[0].LetGo) != 1 || doc.Removals[0].LetGo[0] != gone || doc.Removals[0].Released == nil {
		t.Fatalf("document = %+v", doc)
	}
	var b bytes.Buffer
	writeReleaseLog(&b, recs[:1])
	want := "2026-11-02T03:04:05Z  instance inst  tools/app commit " + stubItemCommit + "  let go: a held commit has the same files\n"
	if !strings.HasPrefix(b.String(), want) || strings.Contains(b.String(), "\x1b") {
		t.Errorf("text = %q; want it to start %q", b.String(), want)
	}
}

// TestRemovalRecordUnwrittenIsItsOwnReason: the refusal of a destroy,
// cleanup or worktree destroy whose removal record couldn't be written
// carries removal-record-unwritten, a word of the closed set, and keeps its
// exit code.
func TestRemovalRecordUnwrittenIsItsOwnReason(t *testing.T) {
	for _, err := range []error{
		&releaseRefusal{Verb: "destroy", Target: "inst", Word: removalpass.RemovalRecordUnwritten, Detail: "disk full"},
		&goneKeepRefusal{err: &sessionattach.ExitCodeError{Code: 1}, word: removalpass.RemovalRecordUnwritten},
	} {
		if reason, _ := refusalReasonAndDetail(err); reason != clidoc.ReasonRemovalRecordUnwritten {
			t.Errorf("reason of %T = %q; want %s", err, reason, clidoc.ReasonRemovalRecordUnwritten)
		}
	}
	var ece *sessionattach.ExitCodeError
	if !errors.As(&goneKeepRefusal{err: &sessionattach.ExitCodeError{Code: 1}, word: removalpass.RemovalRecordUnwritten}, &ece) || ece.Code != 1 {
		t.Error("the worktree destroy keep lost its exit code")
	}
}

// TestVerdictsAndRetireListWhatAReleaseLetGo: a reached unit's verdict and
// a removed unit's retire document carry released; a unit the preview
// didn't reach and a kept retire carry none.
func TestVerdictsAndRetireListWhatAReleaseLetGo(t *testing.T) {
	rel := release.Release{
		Item:   release.Item{Repo: "tools/app", Kind: release.KindDetached, Name: "tools/app-wt"},
		Commit: stubItemCommit, Proof: "https://github.com/o/app/pull/7", Checked: true,
	}
	var b bytes.Buffer
	vs := []removalpass.UnitVerdict{
		{Name: "reached", Reached: true, Verdict: removal.Verdict{Kind: removal.Reap, Released: []release.Release{rel}}},
		{Name: "unreached", Verdict: removal.Verdict{Released: []release.Release{rel}}},
	}
	if err := removalpass.PrintVerdictsJSON(&b, vs); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Units []struct {
			Instance string            `json:"instance"`
			Released []clidoc.Released `json:"released"`
		} `json:"units"`
	}
	decodeDoc(t, b.String(), &doc)
	if len(doc.Units) != 2 || len(doc.Units[0].Released) != 1 || doc.Units[0].Released[0].Kind != "detached" ||
		doc.Units[0].Released[0].Name != "tools/app-wt" || doc.Units[1].Released != nil {
		t.Fatalf("verdicts = %s", b.String())
	}

	removed := retireDocument(clidoc.Session{}, retireResult{Removed: true, Outcome: removalpass.UnitOutcome{Released: []release.Release{rel}}}, time.Now())
	if len(removed.Released) != 1 || removed.Released[0].Check != "checked" {
		t.Fatalf("removed retire released = %+v", removed.Released)
	}
	kept := retireDocument(clidoc.Session{}, retireResult{Outcome: removalpass.UnitOutcome{Released: []release.Release{rel}}}, time.Now())
	if kept.Released != nil {
		t.Fatalf("kept retire released = %+v", kept.Released)
	}
}

// TestReleaseListDocumentAgreesWithTheListLines: applies in the document is
// what the human list says for the same release.
func TestReleaseListDocumentAgreesWithTheListLines(t *testing.T) {
	rel := func(name string, kind release.Kind) release.Release {
		return release.Release{
			Item:   release.Item{Repo: "tools/app", Kind: kind, Name: name},
			Commit: stubItemCommit, Proof: "https://github.com/o/app/pull/7", Checked: true,
		}
	}
	set := release.NewSet(rel("applying", release.KindBranch), rel("moved", release.KindBranch), rel("tools/app-wt", release.KindDetached))
	branches := []removal.BasisBranch{
		{Repo: "tools/app", Name: "applying", Head: stubItemCommit},
		{Repo: "tools/app", Name: "moved", Head: stubHeadCommit},
	}
	heads := []removal.WorktreeHead{{Repo: "tools/app", Path: "tools/app-wt", Head: stubItemCommit, Detached: true}}
	doc := releaseListDocument("inst", set, branches, heads)
	got := map[string]bool{}
	for _, r := range doc.Releases {
		got[r.Name] = r.Applies
	}
	want := map[string]bool{"applying": true, "moved": false, "tools/app-wt": true}
	for k, v := range want {
		if a, ok := got[k]; !ok || a != v {
			t.Errorf("applies[%s] = %v (listed %v); want %v", k, a, ok, v)
		}
	}
}
