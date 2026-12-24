package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/admission"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The machine's admission record under the gates. Each test points HOME at its
// own directory, so the record is ~/.niwa/admission.log there and no test
// writes another's.

// recordHome points HOME at a fresh directory and returns the record's path.
func recordHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	return filepath.Join(home, ".niwa", admission.RecordFileName)
}

// breakRecord makes the record's path a directory, so every write to it fails.
func breakRecord(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
}

// recordLines decodes the record's lines; a missing file has none.
func recordLines(t *testing.T, path string) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var lines []map[string]any
	for _, raw := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		var line map[string]any
		if err := json.Unmarshal([]byte(raw), &line); err != nil {
			t.Fatalf("a record line is not one JSON object: %v\n%q", err, raw)
		}
		lines = append(lines, line)
	}
	return lines
}

// oneRecordLine requires the record to hold exactly one line with the given
// command and event, the sandbox reading of 10 GiB and the floor of 1000000
// GiB from the machine, and no path.
func oneRecordLine(t *testing.T, path, command, event string) {
	t.Helper()
	lines := recordLines(t, path)
	if len(lines) != 1 {
		t.Fatalf("the record holds %d lines, want 1: %v", len(lines), lines)
	}
	l := lines[0]
	for k, want := range map[string]any{
		"command":         command,
		"event":           event,
		"resource":        "disk",
		"available_bytes": float64(10 << 30),
		"floor_gib":       float64(1000000),
		"floor_from":      "machine",
	} {
		if l[k] != want {
			t.Errorf("%s = %v, want %v", k, l[k], want)
		}
	}
	if _, ok := l["time"].(string); !ok || len(l) != 7 {
		t.Errorf("the line holds the wrong keys: %v", l)
	}
	for _, v := range l {
		if s, ok := v.(string); ok && strings.Contains(s, "/") {
			t.Errorf("the line holds a path: %v", l)
		}
	}
}

func TestRecord_DispatchRefusalLeavesOneLine(t *testing.T) {
	path := recordHome(t)
	stubFree(t, 10<<30, nil)
	if err := admitLaunch(&bytes.Buffer{}, gateConfig(1000000), t.TempDir(), false); err == nil {
		t.Fatal("a short reading must refuse")
	}
	oneRecordLine(t, path, "dispatch", "refused")
}

func TestRecord_CreateRefusalAndBypassLeaveOneLineEach(t *testing.T) {
	stubFree(t, 10<<30, nil)
	machineConfigWith(t, "[global.admission]\ndisk_floor_gib = 1000000\n")
	root := workspaceWithFloor(t, 0)

	path := recordHome(t)
	if err := admitCreate(&bytes.Buffer{}, wsConfigPath(root), root, false); err == nil {
		t.Fatal("a short reading must refuse a create")
	}
	oneRecordLine(t, path, "create", "refused")

	path = recordHome(t)
	if err := admitCreate(&bytes.Buffer{}, wsConfigPath(root), root, true); err != nil {
		t.Fatalf("a bypassed create must go ahead: %v", err)
	}
	oneRecordLine(t, path, "create", "bypassed")
}

func TestRecord_DispatchBypassUnderTheFloorLeavesOneLine(t *testing.T) {
	path := recordHome(t)
	stubFree(t, 10<<30, nil)
	if err := admitLaunch(&bytes.Buffer{}, gateConfig(1000000), t.TempDir(), true); err != nil {
		t.Fatal(err)
	}
	oneRecordLine(t, path, "dispatch", "bypassed")
}

func TestRecord_WatchDeferLeavesOneLine(t *testing.T) {
	path := recordHome(t)
	stubFree(t, 10<<30, nil)
	if err := admitWatchStage(&bytes.Buffer{}, gateConfig(1000000), t.TempDir()); !errors.Is(err, errAdmissionDeferred) {
		t.Fatalf("got %v, want a deferral", err)
	}
	oneRecordLine(t, path, "watch", "deferred")
}

// A bypass over the floor, the off switch, a failed reading and a launch over
// the floor write nothing, and neither does a watch stage or a refusal-free
// create.
func TestRecord_NoLineWhenNothingHappened(t *testing.T) {
	off := gateConfig(1000000)
	disabled := false
	off.Global.Admission.Enabled = &disabled
	cases := []struct {
		name string
		free uint64
		err  error
		gc   *config.GlobalConfig
		skip bool
	}{
		{name: "bypass over the floor", free: 100 << 30, gc: gateConfig(5), skip: true},
		{name: "launch over the floor", free: 100 << 30, gc: gateConfig(5)},
		{name: "off switch", free: 10 << 30, gc: off},
		{name: "off switch with the flag", free: 10 << 30, gc: off, skip: true},
		{name: "failed reading", err: errors.New("statfs failed"), gc: gateConfig(1000000)},
		{name: "failed reading with the flag", err: errors.New("statfs failed"), gc: gateConfig(1000000), skip: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := recordHome(t)
			stubFree(t, c.free, c.err)
			if err := admitLaunch(&bytes.Buffer{}, c.gc, t.TempDir(), c.skip); err != nil {
				t.Fatalf("the launch must go ahead: %v", err)
			}
			if _, err := os.Stat(path); err == nil {
				t.Errorf("the record was created: %v", recordLines(t, path))
			}
		})
	}
}

// A failed write changes neither the verdict nor what the caller prints.
func TestRecord_FailedWriteChangesNothingForLaunchAndWatch(t *testing.T) {
	stubFree(t, 10<<30, nil)
	root := t.TempDir()
	for _, skip := range []bool{false, true} {
		healthy := recordHome(t)
		var out1 bytes.Buffer
		err1 := admitLaunch(&out1, gateConfig(1000000), root, skip)
		if lines := recordLines(t, healthy); len(lines) != 1 {
			t.Fatalf("skip=%v: the healthy run wrote %d lines, want 1", skip, len(lines))
		}

		broken := recordHome(t)
		breakRecord(t, broken)
		var out2 bytes.Buffer
		err2 := admitLaunch(&out2, gateConfig(1000000), root, skip)

		if (err1 == nil) != (err2 == nil) || (err1 != nil && err1.Error() != err2.Error()) {
			t.Errorf("skip=%v: verdict changed with a failed write:\n%v\n%v", skip, err1, err2)
		}
		if out1.String() != out2.String() {
			t.Errorf("skip=%v: output changed with a failed write:\n%q\n%q", skip, out1.String(), out2.String())
		}
	}

	healthy := recordHome(t)
	errA := admitWatchStage(&bytes.Buffer{}, gateConfig(1000000), root)
	if len(recordLines(t, healthy)) != 1 {
		t.Fatal("the healthy watch stage wrote no line")
	}
	breakRecord(t, recordHome(t))
	errB := admitWatchStage(&bytes.Buffer{}, gateConfig(1000000), root)
	if !errors.Is(errA, errAdmissionDeferred) || !errors.Is(errB, errAdmissionDeferred) || errA.Error() != errB.Error() {
		t.Errorf("a failed write changed the deferral:\n%v\n%v", errA, errB)
	}
}

func TestRecord_HookWarningLeavesOneLineAndStdoutStaysOneDocument(t *testing.T) {
	path := recordHome(t)
	machineConfigWith(t, "[global.admission]\ndisk_floor_gib = 1000000\n")
	stubFree(t, 10<<30, nil)
	root := setupHookWorkspace(t, true)

	rec, out, errOut := runPassingStart(t, root)
	if !rec.called {
		t.Fatal("the provisioner was not called")
	}
	oneInjection(t, out)
	if errOut != "" {
		t.Errorf("stderr = %q, want empty", errOut)
	}
	oneRecordLine(t, path, "hook", "warned")
}

func TestRecord_HookFailedWriteChangesNeitherPayloadNorStderr(t *testing.T) {
	machineConfigWith(t, "[global.admission]\ndisk_floor_gib = 1000000\n")
	stubFree(t, 10<<30, nil)
	root := setupHookWorkspace(t, true)

	healthy := recordHome(t)
	first, out1, err1 := runPassingStart(t, root)
	if len(recordLines(t, healthy)) != 1 {
		t.Fatal("the healthy hook wrote no line")
	}
	// The session starts again as if for the first time, in the same folder,
	// so the two outputs can be compared whole.
	if err := workspace.DeleteSessionMapping(root, testSessionID); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(first.result.Path); err != nil {
		t.Fatal(err)
	}
	broken := recordHome(t)
	breakRecord(t, broken)
	second, out2, err2 := runPassingStart(t, root)
	if !first.called || !second.called {
		t.Fatalf("provisioned: first %v, second %v; want both", first.called, second.called)
	}

	if out1 != out2 || err1 != err2 {
		t.Errorf("a failed write changed the hook's output:\nstdout %q vs %q\nstderr %q vs %q", out1, out2, err1, err2)
	}
	oneInjection(t, out2)
}

func TestRecord_HookWritesNothingWhenProvisioningFailsOrNothingIsShort(t *testing.T) {
	t.Run("provisioning fails", func(t *testing.T) {
		path := recordHome(t)
		machineConfigWith(t, "[global.admission]\ndisk_floor_gib = 1000000\n")
		stubFree(t, 10<<30, nil)
		root := setupHookWorkspace(t, true)
		jobsDir := t.TempDir()
		writeJobState(t, jobsDir, testSessionID, testSessionID, "bg")
		prev := provisionInstanceFunc
		provisionInstanceFunc = func(context.Context, string, string, string, string, int) (provisionResult, error) {
			return provisionResult{}, errors.New("clone failed")
		}
		t.Cleanup(func() { provisionInstanceFunc = prev })

		_, _, err := runStart(t, instanceHookPayload{
			HookEventName: hookEventSessionStart,
			SessionID:     testSessionID,
			Cwd:           root,
		}, jobsDir)
		if err == nil {
			t.Fatal("a failed provisioning must fail the hook")
		}
		if _, statErr := os.Stat(path); statErr == nil {
			t.Errorf("a hook whose provisioning failed wrote %v", recordLines(t, path))
		}
	})
	for name, body := range map[string]string{
		"over the floor": "[global.admission]\ndisk_floor_gib = 5\n",
		"off switch":     "[global.admission]\ndisk_floor_gib = 1000000\nenabled = false\n",
	} {
		t.Run(name, func(t *testing.T) {
			path := recordHome(t)
			machineConfigWith(t, body)
			stubFree(t, 10<<30, nil)
			root := setupHookWorkspace(t, true)
			runPassingStart(t, root)
			if _, err := os.Stat(path); err == nil {
				t.Errorf("the hook wrote %v", recordLines(t, path))
			}
		})
	}
	t.Run("failed reading", func(t *testing.T) {
		path := recordHome(t)
		machineConfigWith(t, "[global.admission]\ndisk_floor_gib = 1000000\n")
		stubFree(t, 0, errors.New("statfs failed"))
		root := setupHookWorkspace(t, true)
		runPassingStart(t, root)
		if _, err := os.Stat(path); err == nil {
			t.Errorf("the hook wrote %v", recordLines(t, path))
		}
	})
}
