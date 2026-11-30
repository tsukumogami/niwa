package cli

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/diskspace"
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
	if !strings.HasSuffix(err.Error(), "\n  launch anyway: add --skip-admission") {
		t.Fatalf("refusal must end with the launch-anyway line:\n%s", err.Error())
	}
	if out.Len() != 0 {
		t.Fatalf("a refusal prints nothing else to w, got %q", out.String())
	}
}
