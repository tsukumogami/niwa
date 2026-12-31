package removalpass

import (
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/protect"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The sweeps that remove a session's records without its instance leave those of
// a protected one. Each case goes once with an entry and once without.
func TestSweepsKeepTheRecordsOfAProtectedInstance(t *testing.T) {
	long := 2 * workspace.RunningModeKeep
	for name, tc := range map[string]struct {
		write func(*testing.T, *heldFixture)
		read  func(*heldFixture) error
	}{
		"launch record": {func(t *testing.T, f *heldFixture) {
			must(t, workspace.WriteLaunchRecord(f.root, workspace.LaunchRecord{
				DispatchID: heldDispatch, SessionID: heldSession, Agent: "claude",
				InstanceName: filepath.Base(f.instance), WrittenAt: time.Now().Add(-2 * LaunchRecordGrace),
			}))
		}, func(f *heldFixture) error {
			_, err := workspace.ReadLaunchRecord(f.root, heldDispatch)
			return err
		}},
		"running mode": {func(t *testing.T, f *heldFixture) {
			must(t, workspace.WriteSessionMapping(f.root, workspace.SessionMapping{
				SessionID: heldSession, InstanceName: filepath.Base(f.instance), InstancePath: f.instance,
				Created: f.made, Ephemeral: true, Agent: "claude", Origin: workspace.MappingOriginDispatch, DispatchID: heldDispatch,
			}))
			must(t, workspace.RecordRunningMode(f.root, heldSession, "plan", time.Now()))
			old := time.Now().Add(-long)
			must(t, os.Chtimes(filepath.Join(workspace.RunningModeDir(f.root), heldSession+".json"), old, old))
		}, func(f *heldFixture) error {
			_, err := workspace.ReadRunningMode(f.root, heldSession)
			return err
		}},
		"holder record": {func(t *testing.T, f *heldFixture) {
			f.write(t, ended(f.hold()))
			must(t, os.RemoveAll(f.instance))
		}, func(f *heldFixture) error {
			_, err := launchreg.ReadHolder(f.root, heldSession)
			return err
		}},
	} {
		for _, protected := range []bool{true, false} {
			f := newHeldFixture(t)
			home := filepath.Dir(f.claude)
			if protected {
				facts := workspace.ProtectFacts(f.instance)
				_, err := protect.Add(home, f.root, facts, protect.Entry{
					Instance: facts.Folder, Name: facts.Name, Created: facts.Created, At: time.Now(), Reason: "only copy",
					By: attribution.Attribution{Kind: attribution.Person, Evidence: "a terminal"},
				})
				must(t, err)
			}
			tc.write(t, f)
			must(t, tc.read(f))
			SweepLaunchRecords(f.root, home, io.Discard, time.Now())
			if err := tc.read(f); (err == nil) != protected {
				t.Errorf("%s, protected %v: after the sweep: %v", name, protected, err)
			}
		}
	}
}
