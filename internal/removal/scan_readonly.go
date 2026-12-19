package removal

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// ReadOnlyScan makes the scan's calls write nothing into the repositories
// they read. Right now that is the one call that writes objects: a
// merge-tree --write-tree, which stores the tree it merges and, when git
// already has that tree, touches the stored file's modification time. With
// the mode on, such a call runs against a private copy of the repository's
// objects under the pass's scratch directory, which is where it writes and
// what it freshens. The answer is the same: the copy holds every object the
// repository does. niwa destroy, which removes what it judges, leaves the
// mode off.
func (e *Env) ReadOnlyScan() { e.readOnlyScan = true }

var looseDirName = regexp.MustCompile(`^[0-9a-f]{2}$`)

// scanObjectsCopy returns the objects directory a read-only scan's
// merge-tree runs against for the repository r: a copy of the repository's
// own, made once per pass.
func (e *Env) scanObjectsCopy(ctx context.Context, r repoDirs, dir string) (string, error) {
	cmd, err := e.gitCommand(ctx, r, callOpts{dir: dir}, "rev-parse", "--path-format=absolute", "--git-path", "objects")
	if err != nil {
		return "", err
	}
	out, err := run(cmd)
	if err != nil {
		return "", fmt.Errorf("finding the repository's objects: %v", err)
	}
	src := strings.TrimSpace(string(out))
	if !filepath.IsAbs(src) {
		return "", fmt.Errorf("finding the repository's objects: %q is not absolute", src)
	}

	e.scanCopyMu.Lock()
	defer e.scanCopyMu.Unlock()
	if dst, ok := e.scanCopies[src]; ok {
		return dst, nil
	}
	if e.Scratch == nil {
		if e.ScratchErr != nil {
			return "", fmt.Errorf("scratch directory unusable: %v", e.ScratchErr)
		}
		return "", errors.New("no scratch directory")
	}
	if err := e.Scratch.check(); err != nil {
		return "", err
	}
	if _, err := os.Lstat(filepath.Join(src, "info", "alternates")); err == nil {
		return "", errors.New("the repository borrows objects from another; a read-only scan can't copy them")
	}
	e.Scratch.mu.Lock()
	e.Scratch.storeSeq++
	n := e.Scratch.storeSeq
	e.Scratch.mu.Unlock()
	dst := filepath.Join(e.Scratch.Dir, "objects-"+strconv.Itoa(n))
	if err := os.Mkdir(dst, 0o700); err != nil {
		return "", fmt.Errorf("creating the scratch copy of the objects: %w", err)
	}
	if err := copyObjects(ctx, src, dst); err != nil {
		os.RemoveAll(dst)
		return "", err
	}
	if e.scanCopies == nil {
		e.scanCopies = map[string]string{}
	}
	e.scanCopies[src] = dst
	return dst, nil
}

// copyObjects copies the loose objects and packs under src into dst, reading
// src and writing only dst, up to storeCap bytes.
func copyObjects(ctx context.Context, src, dst string) error {
	var total int64
	for _, top := range []string{"pack"} {
		if err := os.MkdirAll(filepath.Join(dst, top), 0o700); err != nil {
			return err
		}
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return fmt.Errorf("reading the repository's objects: %w", err)
	}
	for _, ent := range entries {
		name := ent.Name()
		if !ent.IsDir() || !(looseDirName.MatchString(name) || name == "pack") {
			continue
		}
		if err := os.MkdirAll(filepath.Join(dst, name), 0o700); err != nil {
			return err
		}
		files, err := os.ReadDir(filepath.Join(src, name))
		if err != nil {
			return fmt.Errorf("reading the repository's objects: %w", err)
		}
		for _, f := range files {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !f.Type().IsRegular() {
				continue
			}
			n, err := copyFile(filepath.Join(src, name, f.Name()), filepath.Join(dst, name, f.Name()))
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					continue // gone since the listing: packed or pruned meanwhile
				}
				return fmt.Errorf("copying the repository's objects: %w", err)
			}
			total += n
			if total > storeCap {
				return errors.New("the repository's objects are too large to copy for a read-only scan")
			}
		}
	}
	return nil
}

func copyFile(from, to string) (int64, error) {
	in, err := os.Open(from)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return n, err
}
