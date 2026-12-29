package cli

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// registeringElsewhere is a program's registration of sessionID in an instance
// of its own under root, prepared and never registered in.
func registeringElsewhere(t *testing.T, root, sessionID string) launchreg.Registering {
	t.Helper()
	dir := filepath.Join(root, "ws-of-a-program")
	key, err := launchreg.NewCallerKey()
	for _, err := range []error{
		err,
		workspace.MarkProvisioning(dir, time.Now(), false),
		workspace.RestoreLifecycle(dir, workspace.LifecycleReady),
		launchreg.WritePending(dir),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	return launchreg.Registering{
		Root: root, Instance: workspace.CanonicalPath(dir), SessionID: sessionID,
		DispatchID: "00000000-0000-4000-8000-00000000000b", CallerKey: key,
		Agent: string(agent.AgentClaude), Program: "a-program", CopyID: "copy-1",
	}
}

// assertNoHold fails the test when the registration left a record.
func assertNoHold(t *testing.T, r launchreg.Registering) {
	t.Helper()
	if h, err := launchreg.ReadHolder(r.Root, r.SessionID); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the refused registration left the holder record %+v, %v", h, err)
	}
	if m, err := workspace.ReadSessionMapping(r.Root, r.SessionID); err == nil && m.DispatchID == r.DispatchID {
		t.Errorf("the refused registration left the session record %+v", m)
	}
}

// duringTheWake runs act once, the next time Claude Code's sessions are listed. A
// wake lists them after it has asked about a hold and before it stops or starts
// anything.
func duringTheWake(t *testing.T, act func()) {
	t.Helper()
	list := removalpass.ListClaudeSessionsFunc
	did := false
	swapFor(t, &removalpass.ListClaudeSessionsFunc, func(ctx context.Context) ([]removalpass.ClaudeSessionRow, error) {
		if !did {
			did = true
			act()
		}
		return list(ctx)
	})
	t.Cleanup(func() {
		if !did {
			t.Error("the sessions were never listed, so nothing was tried during the wake")
		}
	})
}

// A program registers a session for another instance while a retask is between
// its question about a hold and the stop. The session runs under an id only
// Claude Code has recorded.
func TestRegisterDuringARetaskOfAnUnrecordedID(t *testing.T) {
	rf := newRetaskFixture(t, resumedRetaskSetup(t))
	r := registeringElsewhere(t, rf.root, retaskResumedSID)
	duringTheWake(t, func() {
		if err := launchreg.Register(t.Context(), r); err == nil {
			t.Error("the registration went ahead during the wake, so one session can have two processes")
		}
	})
	if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
		t.Fatalf("the retask: %v\n%s", err, stderr)
	}
	rf.assertWokeAs(t, retaskResumedSID, resumeTestSessionID)
	assertNoHold(t, r)
}
