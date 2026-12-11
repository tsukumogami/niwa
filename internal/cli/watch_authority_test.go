package cli

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// stageWatchReview stages one review in a fresh workspace whose config
// carries authorityTOML, and returns the review instance.
func stageWatchReview(t *testing.T, authorityTOML string) (root, inst string, fakes *watchCharFakes) {
	t.Helper()
	root, home := setupWatchCharEnv(t)
	fakes = installWatchCharFakes(t)
	stubWatchTrust(t, home, false)
	if authorityTOML != "" {
		writeTestFile(t, filepath.Join(root, config.ConfigDir, config.ConfigFile), "[workspace]\nname = \"test-ws\"\n"+authorityTOML)
	}
	client := newPullHeadServer(t)
	cmd, _, _ := newWatchCharCmd()
	if err := stageReview(cmd, root, root, "", client, watchCharPR, reviewPlan{}); err != nil {
		t.Fatalf("stageReview: %v", err)
	}
	if len(fakes.launches) != 1 {
		t.Fatalf("launches = %d, want 1", len(fakes.launches))
	}
	return root, fakes.provisioned.path, fakes
}

func readReviewRecord(t *testing.T, inst string) authority.Record {
	t.Helper()
	rec, found, err := workspace.ReadAuthorityRecord(inst)
	if err != nil || !found {
		t.Fatalf("review instance %s has no usable authority record (found %v, err %v)", inst, found, err)
	}
	return rec
}

// A session niwa watch starts has an authority record holding the
// workspace's declared root share, narrower than the ceiling, and `niwa
// authority show` in its instance reads the level and grant with sources
// naming the root share.
func TestWatchStage_RecordsDeclaredRootShare(t *testing.T) {
	_, inst, _ := stageWatchReview(t, `
[authority]
level = "autonomous"
ceiling = ["merge-pr", "close-issue"]

[authority.root]
level = "supervised"
grant = ["close-issue"]
`)
	rec := readReviewRecord(t, inst)
	if rec.Level != authority.Supervised || rec.LevelSource != authority.LayerRootShare {
		t.Errorf("level %s from %s, want supervised from root-share", rec.Level, rec.LevelSource)
	}
	want := []authority.GrantEntry{{Authority: authority.CloseIssue, Sources: []authority.Source{"root-share:workspace"}}}
	if !reflect.DeepEqual(rec.Grant, want) {
		t.Errorf("grant %v, want %v", rec.Grant, want)
	}
	if rec.RootShare == nil || rec.RootShare.AppliedBy != authority.RootAppliedWatch || rec.RootShare.Source != authority.RootShareWorkspace {
		t.Errorf("root share %+v", rec.RootShare)
	}
	if rec.ParentDispatchID != "" || rec.ParentSessionID != "" || rec.ParentDispatchSource != authority.ParentSourceNone || !authority.ValidDispatchID(rec.DispatchID) {
		t.Errorf("identity: dispatch %q parent session %q parent dispatch %q from %s", rec.DispatchID, rec.ParentSessionID, rec.ParentDispatchID, rec.ParentDispatchSource)
	}

	show := runAuthorityCmd(t, inst, "show").mustSucceed(t)
	for _, line := range []string{
		"level: supervised from root-share\n",
		"grant: close-issue (root-share workspace)\n",
		"root share: workspace root share applied by watch (level supervised, grant close-issue)\n",
	} {
		if !strings.Contains(show.stdout, line) {
			t.Errorf("niwa authority show lacks %q:\n%s", line, show.stdout)
		}
	}
}

// A workspace that declares no root share gives a watch-started session the
// documented default, the ceilings, and the record names it as the default.
func TestWatchStage_RecordsDefaultRootShare(t *testing.T) {
	_, inst, _ := stageWatchReview(t, `
[authority]
level = "supervised"
ceiling = ["close-issue"]
`)
	rec := readReviewRecord(t, inst)
	if rec.Level != authority.Supervised || rec.LevelSource != authority.LayerRootShare {
		t.Errorf("level %s from %s", rec.Level, rec.LevelSource)
	}
	want := []authority.GrantEntry{{Authority: authority.CloseIssue, Sources: []authority.Source{"root-share:default"}}}
	if !reflect.DeepEqual(rec.Grant, want) {
		t.Errorf("grant %v, want %v", rec.Grant, want)
	}
	if rec.RootShare == nil || rec.RootShare.Source != authority.RootShareDefault {
		t.Errorf("root share %+v, want the default", rec.RootShare)
	}
	show := runAuthorityCmd(t, inst, "show").mustSucceed(t)
	if !strings.Contains(show.stdout, "root share: default root share applied by watch (level supervised, grant close-issue)\n") {
		t.Errorf("niwa authority show:\n%s", show.stdout)
	}
}

// A workspace with no [authority] at all still gets a record: the built-in
// level and no grant, from the default root share.
func TestWatchStage_RecordsRootShareWithNoAuthorityConfig(t *testing.T) {
	_, inst, _ := stageWatchReview(t, "")
	rec := readReviewRecord(t, inst)
	if rec.Level != authority.Autonomous || len(rec.Grant) != 0 || rec.RootShare == nil || rec.RootShare.Source != authority.RootShareDefault {
		t.Errorf("record %+v", rec)
	}
}

// A policy that can't be resolved fails the stage before launch, and the
// rollback removes the instance: no review runs without a record.
func TestWatchStage_InvalidAuthorityConfigFailsStage(t *testing.T) {
	root, home := setupWatchCharEnv(t)
	fakes := installWatchCharFakes(t)
	stubWatchTrust(t, home, false)
	writeTestFile(t, filepath.Join(root, config.ConfigDir, config.ConfigFile), "[workspace]\nname = \"test-ws\"\n[authority.root]\nlevel = \"boss\"\n")
	cmd, _, _ := newWatchCharCmd()
	err := stageReview(cmd, root, root, "", newPullHeadServer(t), watchCharPR, reviewPlan{})
	if err == nil || !strings.Contains(err.Error(), "resolving the review's root share") || !strings.Contains(err.Error(), `[authority.root] level "boss"`) {
		t.Fatalf("err = %v", err)
	}
	if len(fakes.launches) != 0 {
		t.Errorf("launched %d sessions with no record", len(fakes.launches))
	}
	if len(*fakes.destroyed) != 1 {
		t.Errorf("destroyed %v, want the failed stage's instance", *fakes.destroyed)
	}
}

// A failed record write fails the stage before launch.
func TestWatchStage_RecordWriteFailureFailsStage(t *testing.T) {
	root, home := setupWatchCharEnv(t)
	fakes := installWatchCharFakes(t)
	stubWatchTrust(t, home, false)
	prev := writeWatchAuthorityRecordFunc
	t.Cleanup(func() { writeWatchAuthorityRecordFunc = prev })
	boom := errors.New("disk full")
	writeWatchAuthorityRecordFunc = func(_ io.Writer, _, _ string) error { return boom }
	cmd, _, _ := newWatchCharCmd()
	if err := stageReview(cmd, root, root, "", newPullHeadServer(t), watchCharPR, reviewPlan{}); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if len(fakes.launches) != 0 {
		t.Errorf("launched %d sessions", len(fakes.launches))
	}
	if _, err := os.Stat(workspace.AuthorityRecordPath(fakes.provisioned.path)); err == nil {
		t.Error("a record exists after the write failed")
	}
}
