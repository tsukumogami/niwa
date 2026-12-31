package removalpass

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Where the instance's authority record names its dispatch, only the session of that
// dispatch was started for it: another launch record can have the name of an
// instance that is gone.
func TestUnrecordedSession_OfTheInstancesOwnDispatch(t *testing.T) {
	f := newHeldFixture(t)
	f.mapSession(t, f.instance, heldSession, heldDispatch)
	f.mapSession(t, f.instance, otherSession, otherDispatch)
	must(t, os.Remove(filepath.Join(workspace.SessionsDir(f.root), otherSession+".json")))
	prev := ListClaudeSessionsFunc
	t.Cleanup(func() { ListClaudeSessionsFunc = prev })
	ListClaudeSessionsFunc = func(context.Context) ([]ClaudeSessionRow, error) {
		return []ClaudeSessionRow{{ID: otherSession[:8], SessionID: otherSession}}, nil
	}
	for dispatch, kept := range map[string]bool{otherDispatch: true, thirdDispatch: false} {
		rec := authority.RootRecord(authority.Policy{})
		rec.DispatchID = dispatch
		must(t, workspace.WriteAuthorityRecord(f.instance, rec))
		if got := dispatchOf(f.instance); got != dispatch {
			t.Fatalf("the instance's authority record names dispatch %q, want %q", got, dispatch)
		}
		why := UnrecordedSessionWhy(context.Background(), f.root, f.instance)
		if strings.Contains(why, otherSession) != kept {
			t.Errorf("with the authority record of dispatch %s: %q, want it kept: %v", dispatch, why, kept)
		}
	}
}
