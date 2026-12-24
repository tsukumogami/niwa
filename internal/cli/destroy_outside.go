package cli

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// What outsideFiles notes for a directory with a .git entry, and how its note
// for a path it couldn't read starts.
const (
	outsideRepository = "repository"
	outsideUnreadable = "unreadable: "
)

// outsideFiles is what lies in dir outside every work tree, by path: each file
// with its size, mode and times, and each directory with a .git entry, which it
// doesn't go into. The comparison of the known repositories covers those, and a
// repository cloned since shows as a path that wasn't there. niwa's own .niwa
// is left out: a removal writes there itself. What can't be read is noted as
// such, and compares like anything else.
func outsideFiles(dir string) map[string]string {
	out := map[string]string{}
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		rel, relErr := filepath.Rel(dir, p)
		if relErr != nil {
			return relErr
		}
		if err != nil {
			out[rel] = outsideUnreadable + errText(err)
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if rel == workspace.StateDir {
				return fs.SkipDir
			}
			if _, err := os.Lstat(filepath.Join(p, ".git")); err == nil {
				out[rel] = outsideRepository
				return fs.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			out[rel] = outsideUnreadable + errText(err)
			return nil
		}
		out[rel] = fmt.Sprintf("%s %d %d", info.Mode(), info.Size(), info.ModTime().UnixNano())
		return nil
	})
	return out
}

// outsideWork names each path in now that is new or changed since was. One
// that is gone is no work to lose.
func outsideWork(was, now map[string]string) []string {
	var out []string
	for p, v := range now {
		if old, ok := was[p]; !ok {
			out = append(out, filepath.ToSlash(p)+" (new)")
		} else if old != v {
			out = append(out, filepath.ToSlash(p))
		}
	}
	sort.Strings(out)
	return out
}
