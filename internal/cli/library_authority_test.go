package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa"
	"github.com/tsukumogami/niwa/internal/authcheck"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/testutil/fixturews"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The command prints what the one entry point to the check hands back.
func TestAuthorityCheckAsksTheOneEntryPoint(t *testing.T) {
	w := fixturews.New(t)
	w.Use(t)
	check := authcheck.Check
	t.Cleanup(func() { authcheck.Check = check })
	authcheck.Check = func(ctx context.Context, id string, found workspace.FoundInstance, points []string) (authority.CheckDoc, error) {
		doc, err := check(ctx, id, found, points)
		doc.Reason = "marker-from-the-test"
		return doc, err
	}
	r := runAuthorityCmd(t, w.Root, "check", "--json", "--session", w.Stopped.ID, "-C", w.Stopped.Dir).mustSucceed(t)
	if !strings.Contains(r.stdout, "marker-from-the-test") {
		t.Errorf("the command printed\n%s\nwant the marker", r.stdout)
	}
}

// A session resumed under a new id is found by the agent's own record of it,
// which niwa looks for in the home the user database names. An outside
// program can't be pointed at another, so this asks in process.
func TestLibraryAuthorityOfAResumedSession(t *testing.T) {
	w := fixturews.New(t)
	w.Use(t)
	s := w.Stopped
	resumedRecordDir(t, s.ID, resumedSessionID, s.Dir)
	for _, points := range [][]string{nil, {"merge-pr", "close", "cut-release"}} {
		args := []string{"check", "--json", "--session", resumedSessionID, "-C", s.Dir}
		for _, p := range points {
			args = append(args, "--point", p)
		}
		want := runAuthorityCmd(t, w.Root, args...).mustSucceed(t)
		if !strings.Contains(want.stdout, `"binding": "resumed"`) {
			t.Fatalf("the command printed\n%s\nwant the session bound as resumed", want.stdout)
		}
		a, err := niwa.SessionAuthority(t.Context(), s.Dir, resumedSessionID, niwa.AuthorityOptions{Points: points})
		if err != nil {
			t.Fatal(err)
		}
		var got strings.Builder
		if err := a.WriteJSON(&got); err != nil {
			t.Fatal(err)
		}
		if got.String() != want.stdout {
			t.Errorf("the library's document is\n%s\nand the command's\n%s", got.String(), want.stdout)
		}
		if a.State != niwa.AuthorityBound || a.DispatchID != s.DispatchID || len(a.Points) != len(points) {
			t.Errorf("got %+v", *a)
		}
	}
}
