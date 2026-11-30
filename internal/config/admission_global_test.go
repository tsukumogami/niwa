package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGlobalAdmissionEnabled(t *testing.T) {
	cases := []struct {
		name string
		toml string
		want bool
	}{
		{"absent", "", true},
		{"table without key", "[global.admission]\ndisk_floor_gib = 5\n", true},
		{"true", "[global.admission]\nenabled = true\n", true},
		{"false", "[global.admission]\nenabled = false\n", false},
	}
	for _, c := range cases {
		gc, err := ParseGlobalConfig([]byte(c.toml))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := gc.AdmissionEnabled(); got != c.want {
			t.Errorf("%s: AdmissionEnabled = %v, want %v", c.name, got, c.want)
		}
	}
	var nilCfg *GlobalConfig
	if !nilCfg.AdmissionEnabled() {
		t.Error("a nil config leaves the check on")
	}
}

func TestGlobalAdmissionFloorZeroIsUnset(t *testing.T) {
	gc, err := ParseGlobalConfig([]byte("[global.admission]\ndisk_floor_gib = 0\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := gc.AdmissionDiskFloorGiB(); got != 0 {
		t.Errorf("floor = %d, want 0 (unset)", got)
	}
}

func TestGlobalAdmissionNegativeFloorRefusedAtLoad(t *testing.T) {
	_, err := ParseGlobalConfig([]byte("[global.admission]\ndisk_floor_gib = -5\n"))
	if err == nil || !strings.Contains(err.Error(), "disk_floor_gib") {
		t.Fatalf("a negative floor must be refused naming the key: %v", err)
	}

	path := filepath.Join(t.TempDir(), "config.toml")
	if werr := os.WriteFile(path, []byte("[global.admission]\ndisk_floor_gib = -5\n"), 0o600); werr != nil {
		t.Fatal(werr)
	}
	if _, err := LoadGlobalConfigFrom(path); err == nil ||
		!strings.Contains(err.Error(), "disk_floor_gib") || !strings.Contains(err.Error(), path) {
		t.Fatalf("loading the file must refuse it naming the key and the file: %v", err)
	}
}

func TestWorkspaceAdmissionNegativeFloorNamesFileOnLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workspace.toml")
	body := "[workspace]\nname = \"w\"\n\n[session.admission]\ndisk_floor_gib = -3\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil ||
		!strings.Contains(err.Error(), "disk_floor_gib") || !strings.Contains(err.Error(), path) {
		t.Fatalf("loading the file must refuse it naming the key and the file: %v", err)
	}
}
