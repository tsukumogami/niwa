package removal

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// FilePrint is every file of an instance and its job directory as one read
// saw them, by path: the size, the modification time, the mode and which file
// it is, never the content. It notices what the second look can't once a flag
// waived the findings: a waived file that changed, a new file in a waived
// folder, and anything in the job directory.
type FilePrint struct {
	files map[string]fs.FileInfo
}

// ReadFilePrint reads the files of the instance at instance, "" for none, and
// of each directory in jobDirs. It leaves out what niwa and Claude Code write
// there themselves, and the git directories in the instance, which the second
// look compares by ref, log and index: a before_remove command may fetch into
// them. A directory it can't read is an error, never a shorter list.
func ReadFilePrint(ctx context.Context, instance string, jobDirs []string) (FilePrint, error) {
	p := FilePrint{files: map[string]fs.FileInfo{}}
	if instance != "" {
		if err := p.read(ctx, instance, func(rel string, d fs.DirEntry) bool {
			if d.IsDir() && isGitEntry(d.Name()) {
				return true
			}
			name, ok := strings.CutPrefix(rel, niwaDirName+"/")
			return ok && (niwaGeneratedName(name) || dispatchCapture(name))
		}); err != nil {
			return FilePrint{}, err
		}
	}
	for _, dir := range jobDirs {
		if err := p.read(ctx, dir, func(rel string, _ fs.DirEntry) bool { return jobGenerated[rel] }); err != nil {
			return FilePrint{}, err
		}
	}
	return p, nil
}

func (p FilePrint) read(ctx context.Context, root string, skip func(rel string, d fs.DirEntry) bool) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err == nil {
			err = ctx.Err()
		}
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if path != root && skip(filepath.ToSlash(rel), d) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		p.files[path] = info
		return nil
	})
}

// Paths returns every path of p, in order.
func (p FilePrint) Paths() []string {
	out := make([]string, 0, len(p.files))
	for path := range p.files {
		out = append(out, path)
	}
	sort.Strings(out)
	return out
}

// FilesUnder is the part of files, in order, that path holds as a directory,
// or path itself when it holds none.
func FilesUnder(files []string, path string) []string {
	dir := path + string(filepath.Separator)
	from := sort.SearchStrings(files, dir)
	to := from
	for to < len(files) && strings.HasPrefix(files[to], dir) {
		to++
	}
	if from == to {
		return []string{path}
	}
	return files[from:to]
}

// NewSince returns the paths p has that before hasn't, or has otherwise, in
// order. A file that is gone isn't one: a removal can't lose it any more.
func (p FilePrint) NewSince(before FilePrint) []string {
	var out []string
	for path, now := range p.files {
		was, ok := before.files[path]
		if !ok || was.Size() != now.Size() || was.Mode() != now.Mode() || !was.ModTime().Equal(now.ModTime()) || !os.SameFile(was, now) {
			out = append(out, path)
		}
	}
	sort.Strings(out)
	return out
}

// NameSome joins the first few names and counts the rest, as a check's
// evidence does.
func NameSome(names []string) string { return nameSome(names) }
