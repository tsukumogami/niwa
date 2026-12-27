package cli

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// TestDispatch_ReadsItsDispatchersRecordOnce: the launch record names the
// calling session the dispatch found first, also when that session's record
// is gone by the time the launch record is written.
func TestDispatch_ReadsItsDispatchersRecordOnce(t *testing.T) {
	for name, inInstance := range map[string]bool{"at the workspace root": false, "in an instance": true} {
		t.Run(name, func(t *testing.T) {
			resetParentFrom(t)
			root, f := authorityWorkspace(t, r8aExample, "")
			twoDispatchedSessions(t, root)
			inst := filepath.Join(root, "test-ws-caller")
			agentSessionEnv(t, callerRecordDir(t, callerSessionID, inst))
			t.Setenv("CLAUDE_CODE_SESSION_ID", callerSessionID)
			t.Setenv("NIWA_CALLER_KEY", callerTestKey)
			if inInstance {
				chdir(t, inst)
			}
			provision := provisionInstanceFunc
			provisionInstanceFunc = func(ctx context.Context, root, a, b, c string, n int) (provisionResult, error) {
				if err := os.Remove(filepath.Join(workspace.SessionsDir(root), callerSessionID+".json")); err != nil {
					t.Error(err)
				}
				return provision(ctx, root, a, b, c, n)
			}

			if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
				t.Fatalf("dispatch: %v\n%s", err, stderr)
			}
			launch, err := workspace.ReadLaunchRecord(root, readRecord(t, f).DispatchID)
			if err != nil {
				t.Fatal(err)
			}
			if a := launch.Attribution; a == nil || a.Session != callerSessionID || a.Evidence != callerplace.EvidenceCallerKey {
				t.Errorf("attribution = %+v, want session %s: one dispatch reads the calling session's record once", a, callerSessionID)
			}
		})
	}
}
