package cli

import (
	"errors"
	"io/fs"
	"testing"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// A resumed session's mapping keeps the dispatch id dispatch gave it, whether
// Claude Code runs it under the same session id or a new one.
// callerplace.handedByKeyedSession compares an older lineage entry with the
// mapping as it is now, so it rests on this.
func TestResumeKeepsTheMappingsDispatchID(t *testing.T) {
	for _, tc := range []struct{ name, runsAs string }{
		{"same session id", resumeTestSessionID},
		{"new session id", lifecycleNewID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLifecycleResumeFixture(t)
			if err := workspace.WriteSessionMapping(f.root, workspace.SessionMapping{
				SessionID:    resumeTestSessionID,
				InstanceName: resumeTestInstance,
				InstancePath: f.instancePath(),
				Ephemeral:    true,
				Origin:       workspace.MappingOriginDispatch,
				DispatchID:   resumeTestDispatchID,
			}); err != nil {
				t.Fatal(err)
			}
			captureAs(t, tc.runsAs)

			if _, stderr, err := runResumeJSON(t, resumeTestInstance); err != nil {
				t.Fatalf("resume: %v\nstderr:\n%s", err, stderr)
			}

			m, err := workspace.ReadSessionMapping(f.root, tc.runsAs)
			if err != nil {
				t.Fatalf("no mapping under %s: %v", tc.runsAs, err)
			}
			if m.SessionID != tc.runsAs || m.DispatchID != resumeTestDispatchID || m.Origin != workspace.MappingOriginDispatch {
				t.Errorf("mapping = %+v, want session %s, dispatch %s, written by dispatch", m, tc.runsAs, resumeTestDispatchID)
			}
			if tc.runsAs != resumeTestSessionID {
				if _, err := workspace.ReadSessionMapping(f.root, resumeTestSessionID); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("the mapping under the old id is still there (%v)", err)
				}
			}
		})
	}
}
