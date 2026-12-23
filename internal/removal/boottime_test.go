package removal

import (
	"runtime"
	"testing"
	"time"
)

// TestBootTimeIsInThePast reads this machine's start on the platforms niwa
// reads it on, and gets an error elsewhere.
func TestBootTimeIsInThePast(t *testing.T) {
	got, err := BootTime()
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		if err == nil {
			t.Fatalf("BootTime = %v on %s, want an error", got, runtime.GOOS)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if got.Unix() <= 0 || got.After(time.Now()) {
		t.Fatalf("BootTime = %v", got)
	}
}
