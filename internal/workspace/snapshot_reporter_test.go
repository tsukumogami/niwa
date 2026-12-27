package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/secret"
)

// TestSwapSnapshotAtomic_KeepsWhatItRestored: a collecting reporter keeps the
// line that says a snapshot was put back.
func TestSwapSnapshotAtomic_KeepsWhatItRestored(t *testing.T) {
	dir := t.TempDir()
	target, staging := filepath.Join(dir, ".niwa"), filepath.Join(dir, ".niwa.next")
	for _, d := range []string{target + config.PrevSuffix, staging} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	reporter := NewCollectingReporter()
	if err := SwapSnapshotAtomic(target, staging, reporter); err != nil {
		t.Fatal(err)
	}
	want := "niwa: " + config.RestoredSwapNotice(target)
	if got := reporter.Collected().Warnings; len(got) != 1 || got[0] != want {
		t.Errorf("collected %q, want %q", got, want)
	}
}

// sourceWithCredential is a config source URL with a made-up credential.
const sourceWithCredential = "https://made-up-user:made-up-pw@github.com/org/repo.git"

// sourceShown reports whether text names the source and holds neither half of
// its credential.
func sourceShown(text string) bool {
	return strings.Contains(text, "https://github.com/org/repo.git") &&
		!strings.Contains(text, "made-up-user") && !strings.Contains(text, "made-up-pw")
}

// TestEnsureConfigSnapshot_HidesTheSourceURLsCredential: neither the kept
// warning nor an error of a refresh holds the user name or password in the
// source URL, and the marker keeps the URL.
func TestEnsureConfigSnapshot_HidesTheSourceURLsCredential(t *testing.T) {
	ctx := childoutput.Apart(context.Background())
	dir := filepath.Join(t.TempDir(), ".niwa")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	mustWriteMarker(t, dir, Provenance{
		SourceURL: sourceWithCredential, Owner: "org", Repo: "repo",
		ResolvedCommit: "cached-oid", FetchedAt: time.Now(), FetchMechanism: FetchMechanismGitHubTarball,
	})

	unreachable := &github.StatusError{StatusCode: 403, Message: "github: HeadCommit returned 403"}
	reporter := NewCollectingReporter()
	fetcher := &fakeFetcher{headErrs: []error{unreachable}, headStatuses: []int{403}}
	if err := EnsureConfigSnapshot(ctx, dir, fetcher, reporter); err != nil {
		t.Fatal(err)
	}
	if kept := reporter.Collected().Warnings; len(kept) != 1 || !sourceShown(kept[0]) {
		t.Errorf("warnings = %q", kept)
	}

	err := EnsureConfigSnapshot(ctx, dir, &fakeFetcher{commitOID: "new-oid", fetchErr: errors.New("no route")}, reporter)
	if err == nil || !sourceShown(err.Error()) {
		t.Errorf("error = %v", err)
	}
	if prov, err := ReadProvenance(dir); err != nil || prov.SourceURL != sourceWithCredential {
		t.Errorf("the marker holds %q, %v", prov.SourceURL, err)
	}
}

// TestMaterializeFromSource_HidesTheSourceURLsCredential is the same for a
// first fetch, whose URL is registered for what a later child prints, too.
func TestMaterializeFromSource_HidesTheSourceURLsCredential(t *testing.T) {
	red := secret.NewRedactor()
	ctx := secret.WithRedactor(childoutput.Apart(context.Background()), red)
	src, err := ParseSourceURL("org/repo")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), ".niwa")
	_, err = MaterializeFromSource(ctx, src, sourceWithCredential, dir, config.MarkerSet{}, nil, nil)
	if err == nil || !sourceShown(err.Error()) {
		t.Errorf("without a fetch client: %v", err)
	}
	if got := red.Scrub("made-up-user made-up-pw"); got != "*** ***" {
		t.Errorf("a later child's output reads %q", got)
	}
}

// TestEnsureOverlaySnapshot_HidesTheURLsCredential: a URL that can't be read as
// a source is quoted without its user information.
func TestEnsureOverlaySnapshot_HidesTheURLsCredential(t *testing.T) {
	ctx := childoutput.Apart(context.Background())
	_, _, err := EnsureOverlaySnapshot(ctx, "https://made-up-user:made-up-pw@host/org", filepath.Join(t.TempDir(), "x"), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "https://host/org") || strings.Contains(err.Error(), "made-up") {
		t.Errorf("error = %v", err)
	}
}
