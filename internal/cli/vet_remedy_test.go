package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// longLinkVetFailure runs the real vet, as destroy and cleanup run it, over
// a job directory holding a link deep enough that the failure's text runs
// past the 400-byte bound on it, and returns the failure and the way out it
// names.
func longLinkVetFailure(t *testing.T) (error, string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "home")
	jobs := filepath.Join(home, ".claude", "jobs")
	// Not under tmp, where cleanup would remove the link itself.
	deep := filepath.Join(jobs, "abcdef12", "scratch")
	for i := 0; i < 6; i++ {
		deep = filepath.Join(deep, strings.Repeat("d", 60))
	}
	if err := os.MkdirAll(deep, 0o700); err != nil {
		t.Fatal(err)
	}
	for d := deep; d != base; d = filepath.Dir(d) {
		if err := os.Chmod(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// A link to a directory: the vet refuses it, as it does every link that
	// doesn't end at a regular file inside the job directory.
	if err := os.Symlink(".", filepath.Join(deep, "link")); err != nil {
		t.Fatal(err)
	}

	cc := &removalpass.ClaudeCalls{Home: home, JobsRoot: jobs}
	err = removalpass.VetBeforeRemoval(context.Background(), cc, []removalpass.ClaudeSessionRow{{ID: "abcdef12", SessionID: "abcdef12"}})
	if err == nil {
		t.Fatal("the vet passed a job directory holding a link")
	}
	if len(err.Error()) <= 400 {
		t.Fatalf("the failure is %d bytes; the test needs one past the 400-byte bound", len(err.Error()))
	}
	way := removal.VetRemedy(err)
	if way == "" || !strings.Contains(way, "`, which removes only the link, not what it points to") {
		t.Fatalf("the failure named the way out %q", way)
	}
	return err, way
}

// TestDestroyVetRefusalKeepsTheWayOutPastTheScrubBound: a job directory
// holding a link deep enough that the vet's failure runs past the 400-byte
// bound destroy puts on it still stops destroy with the whole way out, after
// the bounded text.
func TestDestroyVetRefusalKeepsTheWayOutPastTheScrubBound(t *testing.T) {
	err, way := longLinkVetFailure(t)
	got := destroyVetRefusal(err).Error()
	if !strings.HasPrefix(got, "nothing was destroyed: the job directory of Claude session abcdef12 failed its check: a symbolic link at ") {
		t.Fatalf("destroy stopped with %q", got)
	}
	if !strings.HasSuffix(got, ". "+way) {
		t.Fatalf("destroy stopped with %q; want it to end with the whole way out %q", got, way)
	}
}

// TestCleanupVetRefusalKeepsTheWayOutPastTheScrubBound: the same failure
// refuses cleanup state-unknown with nothing removed, and the refusal gives
// the whole way out, after the bounded text, in both the error and the JSON
// document. Only the check the failure kept from being made comes after it.
func TestCleanupVetRefusalKeepsTheWayOutPastTheScrubBound(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	vetErr, way := longLinkVetFailure(t)
	f.vetErr = vetErr

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	wr, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, retaskStateUnknown)
	if !strings.Contains(wr.Detail, "so niwa won't ask Claude Code to remove session ") || !strings.Contains(wr.Detail, "; nothing was removed. ") {
		t.Errorf("cleanup refused with %q", wr.Detail)
	}
	notChecked := "not checked: " + cleanupCheckJobWork + " (the job directory failed its check)"
	if want := ". " + way + "\n" + notChecked; !strings.HasSuffix(wr.Detail, want) {
		t.Errorf("cleanup refused with %q; want it to end with %q", wr.Detail, want)
	}
	if want := ". " + way + "; " + notChecked; !strings.HasSuffix(doc.Detail, want) {
		t.Errorf("the refusal document's detail is %q; want it to end with %q", doc.Detail, want)
	}
	assertCleanupKeptAll(t, f, tgtAlpha)
}
