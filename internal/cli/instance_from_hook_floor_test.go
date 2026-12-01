package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/diskspace"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The SessionStart provisioner under the launch floor: it warns in the
// session's context and provisions anyway. These tests stub the free-disk
// reading and fake the provisioner, as the other hook tests do.

const hookFloorHeading = "niwa: warning: free disk is under this machine's launch floor; the instance was provisioned anyway"

// countFree stubs the free-disk reading and counts how many times it is read.
func countFree(t *testing.T, free uint64, err error) *int {
	t.Helper()
	orig := diskspace.Free
	n := new(int)
	diskspace.Free = func(string) (uint64, error) {
		*n++
		return free, err
	}
	t.Cleanup(func() { diskspace.Free = orig })
	return n
}

// hookWorkspaceWithWayOut rewrites the hook workspace's config to carry a
// [session.admission] way_out hint. wayOut is a TOML basic-string body.
func hookWorkspaceWithWayOut(t *testing.T, root, wayOut string) {
	t.Helper()
	body := "[workspace]\nname = \"test-ws\"\n\n[session.admission]\nway_out = \"" + wayOut + "\"\n"
	path := filepath.Join(root, config.ConfigDir, config.ConfigFile)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// runPassingStart runs the hook for a passing background worker and returns
// the provisioner record, stdout and stderr.
func runPassingStart(t *testing.T, root string) (rec *provisionRecord, stdout, stderr string) {
	// stubProvision returns an anonymous struct pointer; provisionRecord is the
	// same type under a name.
	t.Helper()
	jobsDir := t.TempDir()
	writeJobState(t, jobsDir, testSessionID, testSessionID, "bg")
	r := stubProvision(t, "# instance guidance\n")
	out, errOut, err := runStart(t, instanceHookPayload{
		HookEventName: hookEventSessionStart,
		SessionID:     testSessionID,
		Cwd:           root,
	}, jobsDir)
	if err != nil {
		t.Fatalf("runInstanceHookStart: %v", err)
	}
	return r, out, errOut
}

// provisionRecord is the shape stubProvision returns.
type provisionRecord = struct {
	called       bool
	gotName      string
	gotWorkspace string
	result       provisionResult
}

// oneInjection requires out to be exactly one JSON document and returns its
// additionalContext.
func oneInjection(t *testing.T, out string) string {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(out))
	var inj sessionStartInjection
	if err := dec.Decode(&inj); err != nil {
		t.Fatalf("stdout is not a JSON document: %v\n%q", err, out)
	}
	if dec.More() {
		t.Fatalf("stdout holds more than one JSON document:\n%q", out)
	}
	return inj.HookSpecificOutput.AdditionalContext
}

func TestSessionStart_UnderFloor_WarnsAndProvisions(t *testing.T) {
	// Words, not one long run: the scrubber redacts a run of base64-looking
	// characters, which would shorten the hint instead of cutting it.
	long := strings.Repeat("word ", 80)
	cases := []struct {
		name   string
		wayOut string // TOML basic-string body; empty sets no hint
		over   bool   // the hint carries control characters and runs over the cap
	}{
		{name: "no hint"},
		{name: "a hint", wayOut: "see docs/cleanup.md for caches"},
		{name: "a hint with control characters that runs over the cap", over: true,
			wayOut: `red \u001b[31mtext\u001b[0m` + `\u0007 bell ` + long},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			machineConfigWith(t, "[global.admission]\ndisk_floor_gib = 1000000\n")
			stubFree(t, 10<<30, nil)
			root := setupHookWorkspace(t, true)
			if tc.wayOut != "" {
				hookWorkspaceWithWayOut(t, root, tc.wayOut)
			}

			rec, out, errOut := runPassingStart(t, root)
			if !rec.called {
				t.Fatal("the provisioner was not called under the floor")
			}
			if _, err := workspace.ReadSessionMapping(root, testSessionID); err != nil {
				t.Fatalf("no session mapping under the floor: %v", err)
			}
			if errOut != "" {
				t.Errorf("stderr = %q, want empty", errOut)
			}
			ctx := oneInjection(t, out)
			if n := strings.Count(ctx, hookFloorHeading); n != 1 {
				t.Fatalf("heading appears %d times, want once:\n%s", n, ctx)
			}
			for _, want := range []string{
				"resource: disk, volume holding " + root,
				"reading:  10.0 GiB available",
				"floor:    1000000 GiB (machine)",
				"niwa reap --verdict-only",
				"cd " + rec.result.Path,
				"# instance guidance",
			} {
				if !strings.Contains(ctx, want) {
					t.Errorf("additionalContext missing %q:\n%s", want, ctx)
				}
			}
			if strings.Contains(ctx, "refused") {
				t.Errorf("the warning must not read as a refusal:\n%s", ctx)
			}

			// The warning is the heading, the resource, reading and floor
			// lines, the hint when there is one, and the closing line. The
			// hint is the line between the floor line and the closing one.
			lines := strings.Split(ctx, "\n")
			floorAt := -1
			for i, line := range lines {
				if strings.HasPrefix(line, "  floor:") {
					floorAt = i
					break
				}
			}
			if floorAt < 0 || floorAt+1 >= len(lines) {
				t.Fatalf("no floor line in the context:\n%s", ctx)
			}
			next := lines[floorAt+1]
			hasHint := !strings.Contains(next, "niwa reap --verdict-only")
			if strings.ContainsAny(ctx, "\x1b\a") {
				t.Errorf("control characters reached the context:\n%q", ctx)
			}
			switch {
			case tc.wayOut == "":
				if hasHint {
					t.Errorf("no hint was set but the warning carries %q", next)
				}
			case !hasHint:
				t.Errorf("the hint is missing from the warning:\n%s", ctx)
			case tc.over:
				hint := strings.TrimSpace(next)
				if n := utf8.RuneCountInString(hint); n > wayOutHintMax {
					t.Errorf("hint is %d characters, want at most %d", n, wayOutHintMax)
				}
				if !strings.HasSuffix(hint, "...") {
					t.Errorf("an over-long hint must end in '...': %q", hint)
				}
				if !strings.HasPrefix(hint, "red text") {
					t.Errorf("the escapes should be stripped and the text kept: %q", hint)
				}
			default:
				if strings.TrimSpace(next) != tc.wayOut {
					t.Errorf("hint line = %q, want %q", next, tc.wayOut)
				}
			}
		})
	}
}

// With the check off, or over the floor, the payload is the one the hook built
// before the check existed.
func TestSessionStart_OffSwitchAndOverFloor_PayloadUnchanged(t *testing.T) {
	cases := []struct {
		name    string
		machine string
		free    uint64
	}{
		{name: "off switch", machine: "[global.admission]\nenabled = false\ndisk_floor_gib = 1000000\n", free: 10 << 30},
		{name: "over the floor", machine: "[global.admission]\ndisk_floor_gib = 1\n", free: 10 << 30},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			machineConfigWith(t, tc.machine)
			reads := countFree(t, tc.free, nil)
			root := setupHookWorkspace(t, true)

			rec, out, errOut := runPassingStart(t, root)
			if !rec.called {
				t.Fatal("the provisioner was not called")
			}
			if errOut != "" {
				t.Errorf("stderr = %q, want empty", errOut)
			}
			want, err := buildSessionStartInjection(rec.result.Path, nil, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if out != string(want) {
				t.Errorf("payload differs from the one without the check\n got: %q\nwant: %q", out, want)
			}
			if tc.name == "off switch" && *reads != 0 {
				t.Errorf("the off switch read the disk %d times, want none", *reads)
			}
		})
	}
}

func TestSessionStart_FailedReading_SkipLineOnStderrOnly(t *testing.T) {
	machineConfigWith(t, "[global.admission]\ndisk_floor_gib = 1000000\n")
	countFree(t, 0, errors.New("statfs failed"))
	root := setupHookWorkspace(t, true)

	rec, out, errOut := runPassingStart(t, root)
	if !rec.called {
		t.Fatal("the provisioner was not called after a failed reading")
	}
	if n := strings.Count(errOut, "niwa: admission check skipped: could not read free disk on "); n != 1 {
		t.Errorf("stderr holds %d skip lines, want one:\n%s", n, errOut)
	}
	ctx := oneInjection(t, out)
	if strings.Contains(ctx, "admission") || strings.Contains(ctx, "launch floor") {
		t.Errorf("a failed reading must add nothing to the context:\n%s", ctx)
	}
	want, err := buildSessionStartInjection(rec.result.Path, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if out != string(want) {
		t.Errorf("payload differs from the one without the check\n got: %q\nwant: %q", out, want)
	}
}

// A machine config that doesn't load means no check and no refusal; the hook
// provisions as it did before.
func TestSessionStart_UnloadableMachineConfig_NoCheck(t *testing.T) {
	for name, body := range map[string]string{
		"negative floor": "[global.admission]\ndisk_floor_gib = -1\n",
		"not toml":       "this is not valid toml\n",
	} {
		t.Run(name, func(t *testing.T) {
			machineConfigWith(t, body)
			reads := countFree(t, 1, nil)
			root := setupHookWorkspace(t, true)

			rec, out, errOut := runPassingStart(t, root)
			if !rec.called {
				t.Fatal("the provisioner was not called with an unloadable machine config")
			}
			if *reads != 0 {
				t.Errorf("an unloadable machine config read the disk %d times, want none", *reads)
			}
			if strings.Contains(errOut, "admission") {
				t.Errorf("stderr mentions admission: %q", errOut)
			}
			want, err := buildSessionStartInjection(rec.result.Path, nil, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if out != string(want) {
				t.Errorf("payload differs from the one without the check\n got: %q\nwant: %q", out, want)
			}
		})
	}
}

// A hook that declines, or finds a dispatch mapping, reads no disk.
func TestSessionStart_DeclinedGuardAndDispatchMapping_ReadNoDisk(t *testing.T) {
	t.Run("declined guard", func(t *testing.T) {
		machineConfigWith(t, "[global.admission]\ndisk_floor_gib = 1000000\n")
		reads := countFree(t, 10<<30, nil)
		root := setupHookWorkspace(t, false /* ephemeral mode off */)
		jobsDir := t.TempDir()
		writeJobState(t, jobsDir, testSessionID, testSessionID, "bg")
		rec := stubProvision(t, "guidance")

		out, errOut, err := runStart(t, instanceHookPayload{
			HookEventName: hookEventSessionStart,
			SessionID:     testSessionID,
			Cwd:           root,
		}, jobsDir)
		if err != nil {
			t.Fatalf("runInstanceHookStart: %v", err)
		}
		if rec.called || out != "" || errOut != "" {
			t.Errorf("a declined guard must do nothing: called=%v stdout=%q stderr=%q", rec.called, out, errOut)
		}
		if *reads != 0 {
			t.Errorf("a declined guard read the disk %d times, want none", *reads)
		}
	})
	t.Run("dispatch mapping", func(t *testing.T) {
		machineConfigWith(t, "[global.admission]\ndisk_floor_gib = 1000000\n")
		reads := countFree(t, 10<<30, nil)
		root := setupHookWorkspace(t, true)
		jobsDir := t.TempDir()
		writeJobState(t, jobsDir, testSessionID, testSessionID, "bg")
		rec := stubProvision(t, "guidance")
		m := workspace.SessionMapping{
			SessionID:    testSessionID,
			InstanceName: "dispatched",
			InstancePath: filepath.Join(root, "dispatched"),
			Origin:       workspace.MappingOriginDispatch,
		}
		if err := workspace.WriteSessionMapping(root, m); err != nil {
			t.Fatal(err)
		}

		if _, _, err := runStart(t, instanceHookPayload{
			HookEventName: hookEventSessionStart,
			SessionID:     testSessionID,
			Cwd:           root,
		}, jobsDir); err != nil {
			t.Fatalf("runInstanceHookStart: %v", err)
		}
		if rec.called {
			t.Error("a dispatch-written mapping must end the hook before provisioning")
		}
		if *reads != 0 {
			t.Errorf("a dispatch mapping read the disk %d times, want none", *reads)
		}
	})
}

func TestAdmitHookStart_ReturnsTheShortVerdictAndWarning(t *testing.T) {
	machineConfigWith(t, "[global.admission]\ndisk_floor_gib = 1000000\n")
	stubFree(t, 10<<30, nil)
	root := t.TempDir()
	var w strings.Builder
	v, warning, short := admitHookStart(&w, root)
	if !short {
		t.Fatal("a reading under the floor must come back short")
	}
	if v.Input != "disk" || v.FloorGiB != 1000000 || !v.Short {
		t.Errorf("verdict = %+v", v)
	}
	if !strings.HasPrefix(warning, hookFloorHeading+"\n") {
		t.Errorf("warning does not open with the heading:\n%s", warning)
	}
	if w.Len() != 0 {
		t.Errorf("nothing but a skip line may be written, got %q", w.String())
	}
}

func TestAdmitHookStart_OverTheFloorAndOffReturnNothing(t *testing.T) {
	stubFree(t, 10<<30, nil)
	for name, body := range map[string]string{
		"over the floor": "[global.admission]\ndisk_floor_gib = 1\n",
		"off":            "[global.admission]\nenabled = false\ndisk_floor_gib = 1000000\n",
	} {
		t.Run(name, func(t *testing.T) {
			machineConfigWith(t, body)
			v, warning, short := admitHookStart(&strings.Builder{}, t.TempDir())
			if short || warning != "" || v.Input != "" {
				t.Errorf("got %+v %q %v, want nothing", v, warning, short)
			}
		})
	}
}

func TestAdmissionDeferredError_NamesTheVerdictInput(t *testing.T) {
	stubFree(t, 10<<30, nil)
	err := admitWatchStage(&strings.Builder{}, gateConfig(1000000), t.TempDir())
	var def *admissionDeferred
	if !errors.As(err, &def) {
		t.Fatalf("got %v, want *admissionDeferred", err)
	}
	def.Verdict.Input = "inodes"
	want := fmt.Sprintf("%s: inodes %.1f GiB available, floor 1000000 GiB", errAdmissionDeferred, def.Verdict.AvailableGiB())
	if def.Error() != want {
		t.Errorf("Error() = %q, want %q", def.Error(), want)
	}
}
