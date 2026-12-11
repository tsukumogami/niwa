package livegate

import (
	"os"
	"runtime"
	"testing"
)

func TestMain(m *testing.M) {
	os.Exit(Main(m))
}

// shortDir is a private directory standing in for os.TempDir(), short enough
// for NewRoot's socket-path check. t.TempDir() names can be too long, and so
// can os.TempDir() itself: macOS sets TMPDIR under /var/folders, past the
// limit once the root's layout is added. So on Unix it lives under /tmp.
func shortDir(t *testing.T) string {
	t.Helper()
	base := ""
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat("/tmp"); err == nil && fi.IsDir() {
			base = "/tmp"
		}
	}
	d, err := os.MkdirTemp(base, "lg")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(d) })
	return d
}
