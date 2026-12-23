package gate

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestProtectedPathsBuiltOncePerLine: the list of protected paths is built
// once for a line, however many files its globs match and however many paths
// it names. Building it resolves every path on it, which for a glob of 1000
// files cost most of the gate's time limit. The lookups of one path on the
// list are counted, so the host's speed doesn't matter.
func TestProtectedPathsBuiltOncePerLine(t *testing.T) {
	env, inst := protectFixture(t)
	for i := range MaxGlobMatches {
		writeFile(t, filepath.Join(inst, "cache", fmt.Sprintf("f%d.o", i)), "")
	}
	onList := filepath.Join("home", ".niwa")
	lookups := 0
	lstatLink = func(p string) (os.FileInfo, error) {
		if strings.HasSuffix(p, onList) {
			lookups++
		}
		return os.Lstat(p)
	}
	t.Cleanup(func() { lstatLink = os.Lstat })
	count := func(cmd string) int {
		lookups = 0
		if ops := gateWrites(cmd, inst, env); len(ops) != 0 {
			t.Errorf("%s: gave %v, want no operation", cmd, ops)
		}
		return lookups
	}

	once := count("rm cache/f1.o")
	if once == 0 {
		t.Fatalf("no lookup of %s seen, so this test counts nothing", onList)
	}
	for _, cmd := range []string{
		"rm cache/*.o",
		"rm " + filepath.Join(inst, "cache") + "/*.o",
		"rm cache/f1*.o cache/f2*.o && rm cache/f3*.o",
		"rm cache/f1.o cache/f2.o cache/f3.o cache/f4.o",
		"cd cache && rm f1.o *2.o && cd .. && rm cache/f3.o",
	} {
		if got := count(cmd); got != once {
			t.Errorf("%s: looked %s up %d times, want %d as for one file", cmd, onList, got, once)
		}
	}
}
