package cli

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/release"
)

func TestReleaseRefusalNamesItsWord(t *testing.T) {
	err := releaseRefuse("inst", release.ReasonNotMerged, "pull request %d isn't merged", 8)
	var rr refusalReasoner
	if !errors.As(err, &rr) || rr.RefusalReason() != release.ReasonNotMerged {
		t.Fatalf("the refusal's word is lost: %v", err)
	}
	if !strings.Contains(err.Error(), "release-not-merged: pull request 8 isn't merged") {
		t.Fatalf("Error() = %q", err.Error())
	}
}

func TestReleaseForgeErrKeepsTheStatus(t *testing.T) {
	err := releaseForgeErr(&github.StatusError{StatusCode: 404, Message: "not found"})
	var se *release.StatusError
	if !errors.As(err, &se) || se.Code != 404 {
		t.Fatalf("releaseForgeErr = %v", err)
	}
	if releaseForgeErr(nil) != nil {
		t.Fatal("a nil error became an error")
	}
}

func TestWriteReleaseLogPrintsOneLinePerReleasedItem(t *testing.T) {
	var b bytes.Buffer
	writeReleaseLog(&b, nil)
	if !strings.Contains(b.String(), "no removal") {
		t.Fatalf("empty log = %q", b.String())
	}
	b.Reset()
	writeReleaseLog(&b, []release.Removal{{
		Instance:  "inst",
		RemovedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		Released: []release.Release{{
			Item:       release.Item{Repo: "tools/app", Kind: release.KindBranch, Name: "feature"},
			Commit:     strings.Repeat("a", 40),
			Proof:      "https://github.com/o/app/pull/7",
			Checked:    true,
			ReleasedBy: release.Attribution{Kind: release.AttributionUnknown},
		}},
	}})
	line := b.String()
	for _, want := range []string{"instance inst", "tools/app branch feature", strings.Repeat("a", 40), "pull/7", "checked"} {
		if !strings.Contains(line, want) {
			t.Errorf("log line %q doesn't hold %q", line, want)
		}
	}
}
