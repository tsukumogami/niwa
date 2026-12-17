package cli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
)

// withoutRemote moves the clone's remote away and returns a function that
// puts it back.
func withoutRemote(t *testing.T, clone string) (restore func()) {
	t.Helper()
	remote := strings.TrimPrefix(strings.TrimSpace(passGitOut(t, clone, "remote", "get-url", "origin")), "file://")
	if err := os.Rename(remote, remote+".away"); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := os.Rename(remote+".away", remote); err != nil {
			t.Fatal(err)
		}
	}
}

// A clean clone of its default branch whose remote can't be reached is kept
// as could-not-check, not as unpushed work: the text and the document name
// the failed check, count no commits, offer a retry and never offer --force
// or --discard-unpushed. A commit the remote's tracking refs don't hold
// still refuses as held, and a reachable remote lets the instance go.
func TestCleanupUnreachableRemoteIsCouldNotCheckNotUnpushed(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	clone := cleanupCloneInto(t, f.inst)
	restore := withoutRemote(t, clone)

	// The document.
	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, clidoc.ReasonCheckFailed)
	var raw map[string]json.RawMessage
	if jerr := json.Unmarshal([]byte(out), &raw); jerr != nil {
		t.Fatal(jerr)
	}
	if got := string(raw["removal_answer"]); got != `"could-not-check"` {
		t.Errorf("removal_answer = %s, want could-not-check", got)
	}
	if len(doc.Checks) == 0 {
		t.Fatalf("refusal checks = %+v, want the failed check", doc.Checks)
	}
	for _, c := range doc.Checks {
		if c.Check == "" || c.Attempted == "" || c.Reason == "" {
			t.Errorf("check %+v leaves check, attempted or reason empty", c)
		}
	}
	if len(doc.Losses) != 0 {
		t.Errorf("losses = %+v, want none: nothing was found", doc.Losses)
	}
	// The detail carries no way out that lets work go: the could-not-check
	// answer's way out is running the command again.
	for _, forbidden := range []string{"discard", "--force", "unpushed"} {
		if strings.Contains(doc.Detail, forbidden) {
			t.Errorf("refusal detail has %q: %s", forbidden, doc.Detail)
		}
	}
	assertCleanupKeptAll(t, f, tgtAlpha)

	// The text.
	_, _, err = f.run(t, tgtAlpha.sessionID)
	var he *handRefusalError
	if !errors.As(err, &he) {
		t.Fatalf("error = %v (%T), want the hand refusal", err, err)
	}
	text := he.refusal.Text(true)
	for _, want := range []string{"could not check", "couldn't reach origin", "run the command again", "fix or remove it in the repository's git configuration"} {
		if !strings.Contains(text, want) {
			t.Errorf("refusal text lacks %q:\n%s", want, text)
		}
	}
	for _, forbidden := range []string{"unpushed", "--force", "--" + cleanupDiscardUnpushedFlag, "not on any remote", "commits not"} {
		if strings.Contains(text, forbidden) {
			t.Errorf("refusal text has %q:\n%s", forbidden, text)
		}
	}

	// One local commit the remote doesn't hold, remote still unreachable.
	writeTestFile(t, filepath.Join(clone, "more.txt"), "more\n")
	passGit(t, clone, "add", "more.txt")
	passGit(t, clone, "commit", "-q", "-m", "local work")
	out, _, err = f.run(t, "--json", tgtAlpha.sessionID)
	_, doc = assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupUnpushedWork)
	if !cleanupHasLoss(doc.Losses, "app", "local-only") {
		t.Fatalf("losses = %+v, want a local-only loss in app", doc.Losses)
	}
	short := strings.TrimSpace(passGitOut(t, clone, "rev-parse", "--short=7", "HEAD"))
	if !strings.Contains(out, short) {
		t.Errorf("document doesn't name the commit %s: %s", short, out)
	}
	if !strings.Contains(out, `"removal_answer":"held"`) {
		t.Errorf("document lacks removal_answer held: %s", out)
	}

	// Pushed, with the remote back: removed.
	restore()
	passGit(t, clone, "push", "-q", "origin", "main")
	if _, _, err := f.run(t, "--json", tgtAlpha.sessionID); err != nil {
		t.Fatalf("cleanup with a reachable remote and nothing unpushed: %v", err)
	}
	if _, err := os.Lstat(f.inst); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the instance directory is still there: %v", err)
	}
}
