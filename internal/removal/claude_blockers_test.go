package removal

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// The vet goes on past an entry it refuses, so one failure names them all, in
// name order, and still names the first one as its path.
func TestVetJobDirNamesEveryBlocker(t *testing.T) {
	f := newVetFixture(t)
	outside := f.outside(t, "outside")
	pipe := filepath.Join(f.jobDir, "apipe")
	link := filepath.Join(f.jobDir, "scratch", "link")
	deep := filepath.Join(f.jobDir, "zdir", "deeper")
	if err := os.MkdirAll(deep, 0o700); err != nil {
		t.Fatal(err)
	}
	last := filepath.Join(deep, "pipe")
	for _, p := range []string{pipe, last} {
		if err := syscall.Mkfifo(p, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	err := VetJobDir(context.Background(), f.jobs, f.home, f.id, f.id)
	ve := vetErr(t, err)
	if ve.Path != pipe {
		t.Errorf("the vet's path is %s, want the first entry, %s", ve.Path, pipe)
	}
	way := VetRemedy(err)
	at := 0
	for _, p := range []string{pipe, link, last} {
		i := strings.Index(way[at:], "`rm "+p+"`")
		if i < 0 {
			t.Fatalf("the way out doesn't name `rm %s` in order:\n%s", p, way)
		}
		at += i
	}
	if VetClass(err) != KeepHeld {
		t.Errorf("the vet's class is %v, want held", VetClass(err))
	}
}
