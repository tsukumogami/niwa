package hostlog

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

// The file and directory checks and a single writer's rotation are also
// covered through internal/admission's record tests.

// TestAppendFromSeveralWriters: writers that append at once, over several
// rotations, leave only whole lines, in files no bigger than the limit and one
// line, and the newest generation is never replaced by an empty one.
func TestAppendFromSeveralWriters(t *testing.T) {
	const writers, each, limit = 8, 50, 4096
	path := filepath.Join(t.TempDir(), ".niwa", "x.log")
	line := func(w, i int) string {
		return fmt.Sprintf("%d %d %s\n", w, i, strings.Repeat(string(rune('a'+w)), 100))
	}
	var wg sync.WaitGroup
	for w := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range each {
				if err := Append(path, limit, []byte(line(w, i)), hostdir.OwnedByUser); err != nil {
					t.Errorf("writer %d: %v", w, err)
				}
			}
		}()
	}
	wg.Wait()

	known := map[string]bool{}
	for w := range writers {
		for i := range each {
			known[line(w, i)] = true
		}
	}
	for _, p := range []string{path, path + ".1"} {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		// Every writer can pass the size check before the last of them writes.
		if most := limit + writers*len(line(0, 10)); len(data) == 0 || len(data) > most {
			t.Errorf("%s holds %d bytes, want 1 to %d", filepath.Base(p), len(data), most)
		}
		for _, l := range strings.SplitAfter(string(data), "\n") {
			if l != "" && !known[l] {
				t.Errorf("%s holds a line no writer wrote whole: %q", filepath.Base(p), l)
			}
			delete(known, l)
		}
	}
}

// TestAppendRefusesALink: nothing is written through a link at the log.
func TestAppendRefusesALink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("kept\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "x.log")
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if err := Append(path, 1<<20, []byte("line\n"), hostdir.OwnedByUser); err == nil {
		t.Error("a link at the log was written through")
	}
	if data, _ := os.ReadFile(target); string(data) != "kept\n" {
		t.Errorf("the link's target holds %q", data)
	}
}
