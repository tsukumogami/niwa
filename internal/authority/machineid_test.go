package authority

import (
	"regexp"
	"runtime"
	"testing"
)

// TestMachineID: macOS gives the gethostuuid host UUID and Linux the
// contents of /etc/machine-id; every other platform gives none.
func TestMachineID(t *testing.T) {
	id, err := MachineID()
	switch runtime.GOOS {
	case "darwin":
		if err != nil {
			t.Fatalf("MachineID: %v", err)
		}
		if !regexp.MustCompile(`^[0-9A-F]{8}-[0-9A-F]{4}-[0-9A-F]{4}-[0-9A-F]{4}-[0-9A-F]{12}$`).MatchString(id) {
			t.Errorf("host UUID %q isn't in the upper-case UUID form", id)
		}
		again, err := MachineID()
		if err != nil || again != id {
			t.Errorf("a second read gave %q, %v", again, err)
		}
	case "linux":
		if err != nil {
			t.Skipf("no readable /etc/machine-id here: %v", err)
		}
		if !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(id) {
			t.Errorf("machine id %q isn't 32 hex digits", id)
		}
	default:
		if err == nil || id != "" {
			t.Errorf("MachineID = %q, %v; want no identity", id, err)
		}
	}
}
