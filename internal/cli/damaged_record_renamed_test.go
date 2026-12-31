package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Somebody renamed an instance by hand, a damaged session record still gives its old
// path, and no readable record names either. The renamed instance stays, also once a
// new instance has the old name, with or without a job entry under the old path. The
// new one stays as well, since the record may be of either.
func TestDamagedRecord_ARenamedInstanceStays(t *testing.T) {
	for _, again := range []bool{false, true} {
		for _, job := range []bool{false, true} {
			t.Run(fmt.Sprintf("a new one under the old name %v, a job entry %v", again, job), func(t *testing.T) {
				root := setupHookWorkspace(t, true)
				now := time.Now()
				old := now.Add(-2 * removalpass.DispatchBackstopTTL)
				before := makeReapInstance(t, root, dispInstOld)
				writeDispatchMarkerAt(t, before, old)
				renamed := filepath.Join(root, dispInstYoung)
				if err := os.Rename(before, renamed); err != nil {
					t.Fatal(err)
				}
				stay := []string{renamed}
				if again {
					stay = append(stay, makeReapInstance(t, root, dispInstOld))
					writeDispatchMarkerAt(t, before, old)
				}
				record := filepath.Join(workspace.SessionsDir(root), besideID+".json")
				if err := os.MkdirAll(filepath.Dir(record), 0o700); err != nil {
					t.Fatal(err)
				}
				writeTestFile(t, record, damagedRecordAt(besideID, before, old))
				jobs := t.TempDir()
				if job {
					writeJobStateCwd(t, jobs, besideID[:8], before)
				}

				destroyed := stubDestroyAll(t)
				if _, err := reapBackstop(root, jobs, now); err != nil {
					t.Fatal(err)
				}
				if len(*destroyed) != 0 {
					t.Errorf("the pass removed %v", *destroyed)
				}
				// What cleanup, destroy, reset and retire refuse with.
				mappings, unread, err := workspace.ReadSessionStore(root)
				if err != nil {
					t.Fatal(err)
				}
				for i, inst := range stay {
					want := besideID + ".json is damaged and may name any instance, this one too"
					switch {
					case i == 1:
						want = besideID + ".json is damaged and may name this instance"
					case again:
						want = besideID + ".json is damaged (older than its instance) and may name any instance"
					}
					why := removalpass.UnreadMayName(mappings, unread, inst)
					if !strings.Contains(why, want) {
						t.Errorf("%s: got %q", filepath.Base(inst), why)
					}
				}
			})
		}
	}
}
