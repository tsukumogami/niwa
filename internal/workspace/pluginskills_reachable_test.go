package workspace

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/github"
)

// TestMarketplaceReachable_CompareDirection drives the plugin store's
// reachability check through the real GitHub client against a compare
// endpoint that answers as GitHub does: the status of compare/{base}...{head}
// describes head relative to base. A commit in the source's history behind a
// tip is reachable; a commit stacked on a tip that only a fork holds, or one
// that diverged from every tip, is not. The check must ask "is the commit an
// ancestor of the tip" (commit...tip reads "ahead"), so a fork commit on top of
// a tip (commit...tip reads "behind") is refused.
func TestMarketplaceReachable_CompareDirection(t *testing.T) {
	const (
		tip      = "1111111111111111111111111111111111111111"
		ancestor = "2222222222222222222222222222222222222222"
		forkOnly = "3333333333333333333333333333333333333333"
		forked   = "4444444444444444444444444444444444444444"
	)
	// status[base...head] as GitHub reports it.
	status := map[string]string{
		ancestor + "..." + tip: "ahead", // the tip has commits the ancestor lacks
		tip + "..." + ancestor: "behind",
		forkOnly + "..." + tip: "behind", // the fork commit sits on top of the tip
		tip + "..." + forkOnly: "ahead",
		forked + "..." + tip:   "diverged",
		tip + "..." + forked:   "diverged",
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ref, ok := strings.CutPrefix(r.URL.Path, "/repos/acme/skills/compare/")
		s, known := status[ref]
		if !ok || !known {
			t.Errorf("unexpected request %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"status": s})
	}))
	t.Cleanup(srv.Close)

	orig := lsRemoteOutput
	lsRemoteOutput = func(*exec.Cmd) ([]byte, error) {
		return []byte(tip + "\tHEAD\n" + tip + "\trefs/heads/main\n"), nil
	}
	t.Cleanup(func() { lsRemoteOutput = orig })

	reachable := marketplaceReachable(&github.APIClient{HTTPClient: srv.Client(), BaseURL: srv.URL})
	for _, tc := range []struct {
		name   string
		commit string
		want   bool
	}{
		{"the tip itself", tip, true},
		{"an ancestor of the tip", ancestor, true},
		{"a fork-only commit on top of the tip", forkOnly, false},
		{"a commit diverged from the tip", forked, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := reachable(context.Background(), "acme", "skills", tc.commit)
			if err != nil {
				t.Fatalf("reachable: %v", err)
			}
			if got != tc.want {
				t.Errorf("reachable(%s) = %v, want %v", tc.commit, got, tc.want)
			}
		})
	}
}
