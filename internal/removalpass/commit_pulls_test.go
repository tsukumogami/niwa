package removalpass

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// testCommit is a made-up commit id, another for each n.
func testCommit(n int) string { return fmt.Sprintf("%040x", n+1) }

func noCommitPulls(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `[]`) }

// askCommits asks fg about n commits, and the first one again, and returns how
// many it answered. A question that isn't answered has to be the stop.
func askCommits(t *testing.T, fg workspace.Forge, n int) (answered int, last error) {
	t.Helper()
	for i := range n {
		_, err := fg.CommitPulls(context.Background(), "acme", "widget", testCommit(i))
		switch {
		case err == nil:
			answered++
		case !errors.Is(err, workspace.ErrForgeStopped):
			t.Fatalf("commit %d: %v, want the stop", i, err)
		}
		last = err
	}
	if _, err := fg.CommitPulls(context.Background(), "ACME", "widget", testCommit(0)); (err == nil) != (answered > 0) {
		t.Errorf("the first commit asked about again: %v", err)
	}
	return answered, last
}

// The questions about commits have the shipped limit in a removal by hand and
// share the run's in a verdict-only one, and both stop at a refusal that covers
// every question.
func TestCommitPulls_WhereTheAskingStops(t *testing.T) {
	for _, c := range []struct {
		name           string
		answer         http.HandlerFunc
		limit          int
		sent, answered int
		reason, text   string
	}{
		{"the limit", noCommitPulls, 5, 5, 5, clidoc.LookupStopLimit, "the limit of 5 requests to GitHub was reached"},
		{"a rate limit", rateLimited, 5, 1, 0, clidoc.LookupStopRateLimit, "GitHub's rate limit was reached"},
		{"a refused login", refusing(401, "Bad credentials"), 5, 1, 0, clidoc.LookupStopCredentials, "GitHub refused the login"},
	} {
		t.Run(c.name+", by hand", func(t *testing.T) {
			gh := newFakeGitHub(t, c.answer)
			prev := VerdictRequestLimit
			t.Cleanup(func() { VerdictRequestLimit = prev })
			VerdictRequestLimit = c.limit
			answered, last := askCommits(t, NewDestroyForge(testToken), 8)
			if sent := len(gh.asked()); sent != c.sent || answered != c.answered {
				t.Errorf("sent %d and answered %d, want %d and %d", sent, answered, c.sent, c.answered)
			}
			if last == nil || !strings.HasSuffix(last.Error(), ": "+c.text) {
				t.Errorf("the last error is %v, want it to say %q", last, c.text)
			}
		})
		t.Run(c.name+", verdicts only", func(t *testing.T) {
			gh := newFakeGitHub(t, c.answer)
			l := newPullLookups(c.limit)
			answered, last := askCommits(t, l.forge("ws-a", testToken), 8)
			if sent := len(gh.asked()); sent != c.sent || answered != c.answered {
				t.Errorf("sent %d and answered %d, want %d and %d", sent, answered, c.sent, c.answered)
			}
			// The run says why once, so a branch's own line doesn't.
			if last != workspace.ErrForgeStopped {
				t.Errorf("the last error is %v, want the bare stop", last)
			}
			if s := l.stop(); s == nil || s.Reason != c.reason || !slices.Equal(s.NotChecked, []string{"ws-a"}) {
				t.Errorf("stop = %+v, want %s naming ws-a", s, c.reason)
			}
		})
	}
}

// A failure about one commit stops nothing, and is no answer.
func TestCommitPulls_AFailureOfOneQuestion(t *testing.T) {
	gh := newFakeGitHub(t, refusing(502, "bad gateway"))
	l := newPullLookups(VerdictRequestLimit)
	for name, fg := range map[string]workspace.Forge{"by hand": NewDestroyForge(testToken), "verdicts only": l.forge("ws-a", testToken)} {
		for i := range 2 {
			if _, err := fg.CommitPulls(context.Background(), "acme", "widget", testCommit(i)); err == nil || errors.Is(err, workspace.ErrForgeStopped) {
				t.Errorf("%s, commit %d: %v, want its own failure", name, i, err)
			}
		}
	}
	if n := len(gh.asked()); n != 4 {
		t.Errorf("sent %d requests, want 4", n)
	}
	if s := l.stop(); s != nil {
		t.Errorf("the run stopped: %+v", s)
	}
}
