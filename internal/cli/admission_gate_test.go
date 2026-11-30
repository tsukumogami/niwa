package cli

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/diskspace"
	"github.com/tsukumogami/niwa/internal/workspace"
)

func gateConfig(floorGiB int) *config.GlobalConfig {
	gc := &config.GlobalConfig{}
	gc.Global.Admission = &config.AdmissionSettings{DiskFloorGiB: floorGiB}
	return gc
}

func stubFree(t *testing.T, free uint64, err error) {
	t.Helper()
	orig := diskspace.Free
	diskspace.Free = func(string) (uint64, error) { return free, err }
	t.Cleanup(func() { diskspace.Free = orig })
}

func TestAdmitWatchStageDefersUnderTheFloorWithTheVerdict(t *testing.T) {
	stubFree(t, 10<<30, nil)
	var out bytes.Buffer
	err := admitWatchStage(&out, gateConfig(1000000), t.TempDir())
	if !errors.Is(err, errAdmissionDeferred) {
		t.Fatalf("got %v, want errAdmissionDeferred", err)
	}
	var def *admissionDeferred
	if !errors.As(err, &def) || def.Verdict.FloorGiB != 1000000 || def.Verdict.AvailableGiB() != 10 || def.Verdict.FloorFrom != "machine" {
		t.Fatalf("the sentinel does not carry the verdict: %+v", def)
	}
	if got := deferLine(7, def.Verdict); got != "niwa watch: deferred PR #7: disk 10.0 GiB available, floor 1000000 GiB" {
		t.Errorf("defer line %q", got)
	}
	if out.Len() != 0 {
		t.Errorf("a deferral printed %q to the writer, want nothing", out.String())
	}
}

func TestAdmitWatchStageGoesAheadOverTheFloorOffAndOnAFailedReading(t *testing.T) {
	root := t.TempDir()
	stubFree(t, 10<<30, nil)
	var out bytes.Buffer
	if err := admitWatchStage(&out, gateConfig(5), root); err != nil || out.Len() != 0 {
		t.Errorf("over the floor: err %v, output %q", err, out.String())
	}
	off := gateConfig(1000000)
	disabled := false
	off.Global.Admission.Enabled = &disabled
	if err := admitWatchStage(&out, off, root); err != nil || out.Len() != 0 {
		t.Errorf("off switch: err %v, output %q", err, out.String())
	}
	stubFree(t, 0, errors.New("statfs failed"))
	if err := admitWatchStage(&out, gateConfig(1000000), root); err != nil {
		t.Errorf("failed reading: %v", err)
	}
	if !strings.HasPrefix(out.String(), "niwa: admission check skipped: ") {
		t.Errorf("failed reading printed %q, want the skip line", out.String())
	}
}

func TestAdmitLaunchSkipBypassesShortReading(t *testing.T) {
	stubFree(t, 10<<30, nil)
	var out bytes.Buffer
	if err := admitLaunch(&out, gateConfig(1000000), t.TempDir(), true); err != nil {
		t.Fatalf("a bypassed launch must go ahead: %v", err)
	}
	want := "niwa: admission bypassed (--skip-admission): disk 10.0 GiB available, floor 1000000 GiB\n"
	if out.String() != want {
		t.Fatalf("output = %q, want exactly %q", out.String(), want)
	}
}

func TestAdmitLaunchSkipOverFloorPrintsNothing(t *testing.T) {
	stubFree(t, 100<<30, nil)
	var out bytes.Buffer
	if err := admitLaunch(&out, gateConfig(0), t.TempDir(), true); err != nil {
		t.Fatalf("over the floor: %v", err)
	}
	if out.Len() != 0 {
		t.Fatalf("the flag over the floor prints nothing, got %q", out.String())
	}
}

func TestAdmitLaunchSkipFailedReadPrintsSkipLineOnce(t *testing.T) {
	stubFree(t, 0, errors.New("boom"))
	var out bytes.Buffer
	if err := admitLaunch(&out, gateConfig(0), t.TempDir(), true); err != nil {
		t.Fatalf("a failed read goes ahead: %v", err)
	}
	if n := strings.Count(out.String(), "admission check skipped"); n != 1 {
		t.Fatalf("skip line printed %d times:\n%s", n, out.String())
	}
	if strings.Contains(out.String(), "bypassed") {
		t.Fatalf("a failed read is not a bypass:\n%s", out.String())
	}
}

func TestAdmitLaunchRefusalEndsWithLaunchAnyway(t *testing.T) {
	stubFree(t, 10<<30, nil)
	var out bytes.Buffer
	err := admitLaunch(&out, gateConfig(1000000), t.TempDir(), false)
	if err == nil {
		t.Fatal("a short reading without the flag must refuse")
	}
	// Pins the column and order of the last two lines: each at column 0,
	// launch-anyway first, the off switch last.
	wantTail := "\nlaunch anyway: add --skip-admission\n" +
		"turn the check off on this machine: [global.admission] enabled = false"
	if !strings.HasSuffix(err.Error(), wantTail) {
		t.Fatalf("refusal must end with the two closing lines at column 0:\n%s", err.Error())
	}
	if out.Len() != 0 {
		t.Fatalf("a refusal prints nothing else to w, got %q", out.String())
	}
}

// workspaceWithFloor writes a workspace config holding the given
// [session.admission] disk_floor_gib and returns the workspace root.
func workspaceWithFloor(t *testing.T, floor int) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, workspace.StateDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf("[workspace]\nname = \"w\"\n\n[session.admission]\ndisk_floor_gib = %d\n", floor)
	if err := os.WriteFile(filepath.Join(dir, workspace.WorkspaceConfigFile), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestAdmitLaunchWorkspaceFloorRefuses(t *testing.T) {
	stubFree(t, 10<<30, nil)
	root := workspaceWithFloor(t, 1000000)
	err := admitLaunch(&bytes.Buffer{}, &config.GlobalConfig{}, root, false)
	if err == nil {
		t.Fatal("a reading under the workspace floor must refuse")
	}
	if !strings.Contains(err.Error(), "floor:    1000000 GiB (workspace)") {
		t.Fatalf("floor line must name the workspace level:\n%s", err.Error())
	}
}

func TestAdmitLaunchMachineFloorWinsOverWorkspace(t *testing.T) {
	stubFree(t, 10<<30, nil)
	root := workspaceWithFloor(t, 1000000)
	// The machine floor of 1 GiB is met, so the larger workspace floor never applies.
	if err := admitLaunch(&bytes.Buffer{}, gateConfig(1), root, false); err != nil {
		t.Fatalf("the machine floor wins when both are set: %v", err)
	}
	// And when the machine floor is the larger one, the line names the machine.
	err := admitLaunch(&bytes.Buffer{}, gateConfig(2000000), workspaceWithFloor(t, 1), false)
	if err == nil || !strings.Contains(err.Error(), "floor:    2000000 GiB (machine)") {
		t.Fatalf("floor line must name the machine level: %v", err)
	}
}

func TestAdmitLaunchWorkspaceFloorZeroIsUnset(t *testing.T) {
	stubFree(t, 10<<30, nil)
	root := workspaceWithFloor(t, 0)
	err := admitLaunch(&bytes.Buffer{}, &config.GlobalConfig{}, root, false)
	if err == nil {
		t.Fatal("10 GiB is under the 15 GiB default, so a refusal is expected")
	}
	if !strings.Contains(err.Error(), "15 GiB (built-in default") {
		t.Fatalf("0 at the workspace level means unset, so the default applies:\n%s", err.Error())
	}
}

func TestAdmitLaunchSkipUnderWorkspaceFloorNamesFloor(t *testing.T) {
	stubFree(t, 10<<30, nil)
	root := workspaceWithFloor(t, 1000000)
	var out bytes.Buffer
	if err := admitLaunch(&out, &config.GlobalConfig{}, root, true); err != nil {
		t.Fatalf("a bypassed launch must go ahead: %v", err)
	}
	want := "niwa: admission bypassed (--skip-admission): disk 10.0 GiB available, floor 1000000 GiB\n"
	if out.String() != want {
		t.Fatalf("output = %q, want %q", out.String(), want)
	}
}

func TestAdmitLaunchOffSwitchPrintsNothingAndReadsNothing(t *testing.T) {
	read := false
	orig := diskspace.Free
	diskspace.Free = func(string) (uint64, error) { read = true; return 0, errors.New("must not be read") }
	t.Cleanup(func() { diskspace.Free = orig })
	off := false
	gc := gateConfig(1000000)
	gc.Global.Admission.Enabled = &off
	for _, skip := range []bool{false, true} {
		var out bytes.Buffer
		if err := admitLaunch(&out, gc, t.TempDir(), skip); err != nil {
			t.Fatalf("skip=%v: with the check off the launch goes ahead: %v", skip, err)
		}
		if out.Len() != 0 {
			t.Fatalf("skip=%v: the off switch prints nothing, got %q", skip, out.String())
		}
	}
	if read {
		t.Fatal("the off switch must not read the disk")
	}
}

func TestAdmitLaunchWorkspaceEnabledKeyTurnsNothingOff(t *testing.T) {
	stubFree(t, 10<<30, nil)
	root := t.TempDir()
	dir := filepath.Join(root, workspace.StateDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "[workspace]\nname = \"w\"\n\n[session.admission]\nenabled = false\ndisk_floor_gib = 1000000\n"
	if err := os.WriteFile(filepath.Join(dir, workspace.WorkspaceConfigFile), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := admitLaunch(&bytes.Buffer{}, &config.GlobalConfig{}, root, false); err == nil {
		t.Fatal("a workspace can't turn the check off: the refusal must stand")
	}
}

// machineConfigWith points the machine config at a temp dir holding body.
func machineConfigWith(t *testing.T, body string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", home)
	dir := filepath.Join(home, "niwa")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func wsConfigPath(root string) string {
	return filepath.Join(root, workspace.StateDir, workspace.WorkspaceConfigFile)
}

func TestAdmitCreateRefusesUnderMachineFloor(t *testing.T) {
	stubFree(t, 10<<30, nil)
	machineConfigWith(t, "[global.admission]\ndisk_floor_gib = 1000000\n")
	root := workspaceWithFloor(t, 0)
	var out bytes.Buffer
	err := admitCreate(&out, wsConfigPath(root), root, false)
	if err == nil {
		t.Fatal("a reading under the machine floor must refuse a create")
	}
	if !strings.HasPrefix(err.Error(), "niwa: refused: free disk is under this machine's launch floor; nothing was created") {
		t.Fatalf("refusal must open with the shared line:\n%s", err.Error())
	}
	wantTail := "\nlaunch anyway: add --skip-admission\n" +
		"turn the check off on this machine: [global.admission] enabled = false"
	if !strings.HasSuffix(err.Error(), wantTail) {
		t.Fatalf("refusal must end with the two closing lines:\n%s", err.Error())
	}
	if out.Len() != 0 {
		t.Fatalf("a refusal prints nothing else to w, got %q", out.String())
	}
}

func TestAdmitCreateBypassPrintsOneLineOnWriter(t *testing.T) {
	stubFree(t, 10<<30, nil)
	machineConfigWith(t, "[global.admission]\ndisk_floor_gib = 1000000\n")
	root := workspaceWithFloor(t, 0)
	var out bytes.Buffer
	if err := admitCreate(&out, wsConfigPath(root), root, true); err != nil {
		t.Fatalf("a bypassed create must go ahead: %v", err)
	}
	want := "niwa: admission bypassed (--skip-admission): disk 10.0 GiB available, floor 1000000 GiB\n"
	if out.String() != want {
		t.Fatalf("output = %q, want %q", out.String(), want)
	}
}

func TestAdmitCreateOffSwitchPrintsNothing(t *testing.T) {
	stubFree(t, 10<<30, nil)
	machineConfigWith(t, "[global.admission]\ndisk_floor_gib = 1000000\nenabled = false\n")
	root := workspaceWithFloor(t, 0)
	for _, skip := range []bool{false, true} {
		var out bytes.Buffer
		if err := admitCreate(&out, wsConfigPath(root), root, skip); err != nil {
			t.Fatalf("skip=%v: with the check off the create goes ahead: %v", skip, err)
		}
		if out.Len() != 0 {
			t.Fatalf("skip=%v: the off switch prints nothing, got %q", skip, out.String())
		}
	}
}

func TestAdmitCreateWorkspaceFloorApplies(t *testing.T) {
	stubFree(t, 10<<30, nil)
	machineConfigWith(t, "")
	root := workspaceWithFloor(t, 1000000)
	err := admitCreate(&bytes.Buffer{}, wsConfigPath(root), root, false)
	if err == nil || !strings.Contains(err.Error(), "floor:    1000000 GiB (workspace)") {
		t.Fatalf("floor line must name the workspace level: %v", err)
	}
}

func TestAdmitCreateRefusesUnloadableWorkspaceConfigBeforeTheCheck(t *testing.T) {
	// The reading would be short, so a check that ran without the workspace
	// config would print a refusal or a bypass line. It must not run at all.
	stubFree(t, 10<<30, nil)
	machineConfigWith(t, "[global.admission]\ndisk_floor_gib = 1000000\n")
	root := workspaceWithFloor(t, -1)
	for _, skip := range []bool{false, true} {
		var out bytes.Buffer
		err := admitCreate(&out, wsConfigPath(root), root, skip)
		if err == nil {
			t.Fatalf("skip=%v: a negative workspace floor must stop the create", skip)
		}
		if !strings.Contains(err.Error(), "disk_floor_gib") || !strings.Contains(err.Error(), wsConfigPath(root)) {
			t.Fatalf("skip=%v: the error must name the key and the file: %v", skip, err)
		}
		if strings.Contains(err.Error(), "refused: free disk") || out.Len() != 0 {
			t.Fatalf("skip=%v: no refusal block or bypass line, got err %q out %q", skip, err, out.String())
		}
	}
}

func TestAdmitCreateRefusesUnloadableMachineConfigBeforeTheCheck(t *testing.T) {
	stubFree(t, 10<<30, nil)
	machineConfigWith(t, "[global.admission]\ndisk_floor_gib = -1\n")
	root := workspaceWithFloor(t, 0)
	var out bytes.Buffer
	err := admitCreate(&out, wsConfigPath(root), root, true)
	if err == nil {
		t.Fatal("a negative machine floor must stop the create")
	}
	if !strings.Contains(err.Error(), "disk_floor_gib") || !strings.Contains(err.Error(), "config.toml") {
		t.Fatalf("the error must name the key and the file: %v", err)
	}
	if out.Len() != 0 {
		t.Fatalf("no admission output on a load failure, got %q", out.String())
	}
}

func TestCreateCmd_HasSkipAdmissionFlag(t *testing.T) {
	if createCmd.Flags().Lookup("skip-admission") == nil {
		t.Fatal("niwa create must list --skip-admission")
	}
}

func TestAdmitLaunchFailedReadFailsOpenAtEveryLevel(t *testing.T) {
	stubFree(t, 0, errors.New("boom"))
	cases := map[string]struct {
		gc   *config.GlobalConfig
		root string
	}{
		"machine":   {gateConfig(1000000), t.TempDir()},
		"workspace": {&config.GlobalConfig{}, workspaceWithFloor(t, 1000000)},
		"default":   {&config.GlobalConfig{}, t.TempDir()},
	}
	for name, c := range cases {
		var out bytes.Buffer
		if err := admitLaunch(&out, c.gc, c.root, false); err != nil {
			t.Fatalf("%s: a failed read goes ahead: %v", name, err)
		}
		if n := strings.Count(out.String(), "admission check skipped"); n != 1 {
			t.Fatalf("%s: skip line printed %d times:\n%s", name, n, out.String())
		}
	}
}
