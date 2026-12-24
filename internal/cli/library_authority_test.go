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
	authcheck.Check = func(ctx context.Context, id string, found workspace.FoundInstance, points []string, find authcheck.Finder) (authority.CheckDoc, error) {
		doc, err := check(ctx, id, found, points, find)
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
		a := asTheCommand(t, w, s.Dir, resumedSessionID, `"binding": "resumed"`, points...)
		if a.State != niwa.AuthorityBound || a.DispatchID != s.DispatchID || len(a.Points) != len(points) {
			t.Errorf("got %+v", *a)
		}
	}
}

// With CLAUDE_PROJECT_DIR at the instance's root the answer also names the
// session found above the process. This asks in process because only there can a
// test say what is above it.
func TestLibraryAuthorityAtTheInstanceRoot(t *testing.T) {
	w := fixturews.New(t)
	w.Use(t)
	dir := w.AddInstance(t, w.Root, "fixture-by-hand")
	t.Setenv("CLAUDE_PROJECT_DIR", dir)
	t.Setenv("NIWA_DISPATCH_MODE", "")
	stubBoundSessionRecord(t, lineageClaudePID, showSessionA)
	stubMachineIdentity(t, machineTestHost, nil)
	asTheCommand(t, w, dir, showSessionA, `"root_session"`)
}

// asTheCommand fails unless the library's document for session is the one the
// command prints, and that one holds text. It returns the library's answer.
func asTheCommand(t *testing.T, w *fixturews.Workspace, dir, session, text string, points ...string) *niwa.Authority {
	t.Helper()
	args := []string{"check", "--json", "--session", session, "-C", dir}
	for _, p := range points {
		args = append(args, "--point", p)
	}
	want := runAuthorityCmd(t, w.Root, args...).mustSucceed(t)
	if !strings.Contains(want.stdout, text) {
		t.Fatalf("the command printed\n%s\nwant %s in it", want.stdout, text)
	}
	a, err := niwa.SessionAuthority(t.Context(), dir, session, niwa.AuthorityOptions{Points: points})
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
	return a
}
