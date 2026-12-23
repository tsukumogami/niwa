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
// watch default, level strict and no grant, under ceilings that would allow
// more, and the record names the watch default as its source.
func TestWatchStage_RecordsDefaultRootShare(t *testing.T) {
	_, inst, _ := stageWatchReview(t, `
[authority]
level = "autonomous"
ceiling = ["merge-pr", "close-issue", "cut-release"]
`)
	rec := readReviewRecord(t, inst)
	if rec.Level != authority.Strict || rec.LevelSource != authority.LayerRootShare {
		t.Errorf("level %s from %s, want strict from root-share", rec.Level, rec.LevelSource)
	}
	if len(rec.Grant) != 0 {
		t.Errorf("grant %v, want none", rec.Grant)
	}
	if rec.RootShare == nil || rec.RootShare.Source != authority.RootShareWatchDefault {
		t.Errorf("root share %+v, want the watch default", rec.RootShare)
	}
	show := runAuthorityCmd(t, inst, "show").mustSucceed(t)
	if !strings.Contains(show.stdout, "root share: watch-default root share applied by watch (level strict, grant none)\n") {
		t.Errorf("niwa authority show:\n%s", show.stdout)
	}
}

// A workspace with no [authority] at all gets the watch default too.
func TestWatchStage_RecordsRootShareWithNoAuthorityConfig(t *testing.T) {
	_, inst, _ := stageWatchReview(t, "")
	rec := readReviewRecord(t, inst)
	if rec.Level != authority.Strict || len(rec.Grant) != 0 || rec.RootShare == nil || rec.RootShare.Source != authority.RootShareWatchDefault {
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

// A review niwa watch stages carries no pass-on right, even when the root
// share grants every authority the ceiling allows: its record has no
// pass_on member in the instance copy or at the workspace root, and `niwa
// authority show` names nothing it may pass on, in text or JSON.
func TestWatchStage_ReviewCarriesNoPassOnRight(t *testing.T) {
	root, inst, _ := stageWatchReview(t, `
[authority]
level = "autonomous"
ceiling = ["merge-pr", "close-issue", "cut-release"]

[authority.root]
level = "autonomous"
grant = ["merge-pr", "close-issue", "cut-release"]
`)
	rec := readReviewRecord(t, inst)
	if rec.PassOn != nil {
		t.Errorf("the review's record carries the right %v", rec.PassOn)
	}
	data, err := os.ReadFile(workspace.AuthorityRecordPath(inst))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "pass_on") {
		t.Errorf("the review's instance record has a pass_on member:\n%s", data)
	}
	// A review has no parent and no lineage entry; when a root copy is
	// there at all, it carries no right either.
	if copyData, err := os.ReadFile(workspace.AuthorityCopyPath(root, rec.DispatchID)); err == nil {
		if strings.Contains(string(copyData), "pass_on") {
			t.Errorf("the review's root copy has a pass_on member:\n%s", copyData)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}

	show := runAuthorityCmd(t, inst, "show").mustSucceed(t)
	if strings.Contains(show.stdout, "May pass on:") {
		t.Errorf("niwa authority show names something the review may pass on:\n%s", show.stdout)
	}
	js := runAuthorityCmd(t, inst, "show", "--json").mustSucceed(t)
	if strings.Contains(js.stdout, "pass_on") {
		t.Errorf("niwa authority show --json carries a pass-on member:\n%s", js.stdout)
	}
}
