package watch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRecordSessionRoleKeepsTheDocumentedWord: a record's role reads as it is
// written when it is pr-reviewer, and a role word this niwa doesn't know,
// written into the file by hand, reads pr-reviewer rather than reaching the
// listing.
func TestRecordSessionRoleKeepsTheDocumentedWord(t *testing.T) {
	for _, stored := range []string{"", SessionRolePRReviewer, "director", "pr-reviewer\x1b[31m"} {
		if got := RecordSessionRole(StagedRecord{SessionRole: stored}); got != SessionRolePRReviewer {
			t.Errorf("role %q reads %q, want %q", stored, got, SessionRolePRReviewer)
		}
	}
}

// TestOldShapeRecordReadsDefaults: a staged review written before the review
// facts existed still loads, and reads the role, commits, mode and need an
// older record stands for.
func TestOldShapeRecordReadsDefaults(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, stagedRecordsRelDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	old := `{"handle":"watch_acme_widget_1","owner":"acme","repo":"widget","number":1,` +
		`"url":"https://github.com/acme/widget/pull/1","draft_path":"/x/d.md","instance_path":"/x",` +
		`"dispatched_sha":"aaaa","state":"fresh"}`
	if err := os.WriteFile(filepath.Join(dir, "watch_acme_widget_1.json"), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	rec, err := LoadStagedRecord(root, "watch_acme_widget_1")
	if err != nil {
		t.Fatalf("loading an old-shape record: %v", err)
	}
	if got := RecordSessionRole(rec); got != SessionRolePRReviewer {
		t.Errorf("role = %q, want %q", got, SessionRolePRReviewer)
	}
	if rec.Title != "" {
		t.Errorf("title = %q, want empty", rec.Title)
	}
	if got := RecordDraftedCommit(rec); got != "aaaa" {
		t.Errorf("drafted commit = %q, want the dispatched sha", got)
	}
	if got := RecordHeadCommit(rec); got != "aaaa" {
		t.Errorf("head commit = %q, want the dispatched sha", got)
	}
	if RecordMode(rec) != ModeAuto || RecordModeSetBy(rec) != ModeSetByNotRecorded {
		t.Errorf("mode = %q set by %q, want auto, not-recorded", RecordMode(rec), RecordModeSetBy(rec))
	}
	if need, reason := RecordNeed(rec); need != NeedNone || reason != "" {
		t.Errorf("need = %q (%q), want none", need, reason)
	}
	if got := ReviewRowState(rec); got != StateFresh {
		t.Errorf("row state = %q, want fresh", got)
	}
}

// TestRecordModeWords: the mode readers give only the documented words,
// whatever an edited record holds.
func TestRecordModeWords(t *testing.T) {
	for _, tc := range []struct{ mode, setBy, wantSetBy string }{
		{ModeAuto, ModeSetByWatch, ModeSetByWatch},
		{"", "", ModeSetByNotRecorded},
		{"manual", "the person", ModeSetByNotRecorded},
		{"auto\x1b[31m", "watch\u202e", ModeSetByNotRecorded},
	} {
		rec := StagedRecord{Mode: tc.mode, ModeSetBy: tc.setBy}
		if got := RecordMode(rec); got != ModeAuto {
			t.Errorf("mode %q reads %q, want auto", tc.mode, got)
		}
		if got := RecordModeSetBy(rec); got != tc.wantSetBy {
			t.Errorf("set by %q reads %q, want %q", tc.setBy, got, tc.wantSetBy)
		}
	}
}

// TestValidGitHubOwnerAndRepo: an owner or repository holding anything
// outside GitHub's shape is refused.
func TestValidGitHubOwnerAndRepo(t *testing.T) {
	for _, s := range []string{"acme", "a-b-1", strings.Repeat("a", 39)} {
		if !ValidGitHubOwner(s) {
			t.Errorf("owner %q refused", s)
		}
	}
	for _, s := range []string{"", "a/b", "a.b", "a b", "a\x1b", strings.Repeat("a", 40)} {
		if ValidGitHubOwner(s) {
			t.Errorf("owner %q accepted", s)
		}
	}
	for _, s := range []string{"widget", "a.b_c-1", ".github", strings.Repeat("a", 100)} {
		if !ValidGitHubRepo(s) {
			t.Errorf("repo %q refused", s)
		}
	}
	for _, s := range []string{"", ".", "..", "a/b", "a b", "a\u202e", strings.Repeat("a", 101)} {
		if ValidGitHubRepo(s) {
			t.Errorf("repo %q accepted", s)
		}
	}
}

func TestReviewRowState(t *testing.T) {
	for _, tc := range []struct {
		name string
		rec  StagedRecord
		want string
	}{
		{name: "same commits", rec: StagedRecord{DispatchedSHA: "a", DraftedCommit: "a", HeadCommit: "a"}, want: StateFresh},
		{name: "head moved", rec: StagedRecord{DispatchedSHA: "a", DraftedCommit: "a", HeadCommit: "b"}, want: StateStale},
		{name: "delivered but not drafted", rec: StagedRecord{DispatchedSHA: "b", DraftedCommit: "a", HeadCommit: "b"}, want: StateStale},
		{name: "halted wins", rec: StagedRecord{DispatchedSHA: "a", DraftedCommit: "a", HeadCommit: "a", ContinuationHalted: "b"}, want: StateHalted},
		{name: "recorded stale word doesn't count", rec: StagedRecord{DispatchedSHA: "a", DraftedCommit: "a", HeadCommit: "a", State: StateStale}, want: StateFresh},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ReviewRowState(tc.rec); got != tc.want {
				t.Errorf("ReviewRowState = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestKotoMeetsReviewNeedVersion(t *testing.T) {
	saved := KotoVersionFunc
	t.Cleanup(func() { KotoVersionFunc = saved })
	for line, want := range map[string]bool{
		"koto 0.56.0":       true,
		"koto 0.56.0 (abc)": true,
		"koto 0.56.1":       true,
		"koto 0.57.0":       true,
		"koto 1.0.0":        true,
		"koto 0.55.9":       false,
		"koto 0.51.1":       false,
		"not koto":          false,
		"":                  false,
	} {
		KotoVersionFunc = func(context.Context) (string, error) { return line, nil }
		if got := KotoMeetsReviewNeedVersion(context.Background()); got != want {
			t.Errorf("%q: meets = %v, want %v", line, got, want)
		}
	}
	KotoVersionFunc = func(context.Context) (string, error) { return "", errors.New("exec: koto: not found") }
	if KotoMeetsReviewNeedVersion(context.Background()) {
		t.Error("a missing koto meets the review need version")
	}
}
