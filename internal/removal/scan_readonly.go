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

// ReadOnlyScan makes the scan's calls write nothing inside the workspace
// root. Right now that is the one call that writes objects: a merge-tree
// --write-tree, which stores the tree it merges and, when git already has
// that tree, touches the stored file's modification time. With the mode on,
// such a call runs against a private copy of the repository's objects under
// the pass's scratch directory, which is where it writes and what it
// freshens. The answer is the same: the copy holds every object the
// repository does. Its alternates inside the root are copied in; the ones
// outside it (a host mirror) stay alternates of the copy, so git may refresh
// the mirror's object modification times: the guarantee is that nothing
// inside the workspace root is written, not that nothing anywhere is. niwa
// destroy, which removes what it judges, leaves the mode off.
func (e *Env) ReadOnlyScan() { e.readOnlyScan = true }

var looseDirName = regexp.MustCompile(`^[0-9a-f]{2}$`)

// scanObjectsCopy returns the objects directory a read-only scan's
// merge-tree runs against for the repository r: a copy of the repository's
// own, made once per pass on the first merge-tree and kept until Env.Close
// removes the scratch directory. A repository over storeCap, or one whose
// objects can't be read or copied, fails the call; the scan then reports the
// repository as could-not-check, so the unit is kept. An alternate git
// itself skips is skipped.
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
	e.Scratch.mu.Lock()
	e.Scratch.storeSeq++
	n := e.Scratch.storeSeq
	e.Scratch.mu.Unlock()
	dst := filepath.Join(e.Scratch.Dir, "objects-"+strconv.Itoa(n))
	if err := os.Mkdir(dst, 0o700); err != nil {
		return "", fmt.Errorf("creating the scratch copy of the objects: %w", err)
	}
	var borrowed []string
	if err := e.copyWithAlternates(ctx, src, dst, 0, &borrowed); err != nil {
		os.RemoveAll(dst)
		return "", err
	}
	if len(borrowed) > 0 {
		// What lies outside the workspace root (a host mirror, say) stays
		// an alternate of the copy: it isn't in any instance, and git reads
		// it, with its own alternates, as it does for the repository.
		if err := os.MkdirAll(filepath.Join(dst, "info"), 0o700); err != nil {
			os.RemoveAll(dst)
			return "", err
		}
		data := strings.Join(borrowed, "\n") + "\n"
		if err := os.WriteFile(filepath.Join(dst, "info", "alternates"), []byte(data), 0o600); err != nil {
			os.RemoveAll(dst)
			return "", err
		}
	}
	if e.scanCopies == nil {
		e.scanCopies = map[string]string{}
	}
	e.scanCopies[src] = dst
	return dst, nil
}

// maxAlternateDepth is how many levels of alternates git follows (it ignores
// deeper ones, with a warning, and goes on).
const maxAlternateDepth = 6

// copyWithAlternates copies src's objects into dst, then follows src's
// alternates: one inside the workspace root is copied into dst too (and its
// own alternates followed), one outside is added to borrowed. An alternate
// git skips (a path that doesn't exist, a line it can't unquote, a store
// nested too deep) is skipped here too, so the copy holds what git sees in the
// repository itself. Only a failure of the copy (an object it can't read, the
// cap, a cancelled context) is an error, which keeps the unit.
func (e *Env) copyWithAlternates(ctx context.Context, src, dst string, depth int, borrowed *[]string) error {
	if depth > maxAlternateDepth {
		return nil // git ignores stores nested this deep, with a warning
	}
	if err := copyObjects(ctx, src, dst); err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join(src, "info", "alternates"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("reading the repository's alternates: %w", err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "\"") {
			// git reads a quoted line as a C-style quoted path.
			unq, err := strconv.Unquote(line)
			if err != nil {
				continue // git can't unquote it and goes on without it
			}
			line = unq
		}
		if !filepath.IsAbs(line) {
			line = filepath.Join(src, line)
		}
		alt, err := filepath.EvalSymlinks(line)
		if errors.Is(err, fs.ErrNotExist) {
			continue // git warns that it can't normalize the path and goes on
		}
		if err != nil {
			return fmt.Errorf("resolving the repository's alternate %s: %w", line, err)
		}
		st, err := os.Stat(alt)
		if errors.Is(err, fs.ErrNotExist) || (err == nil && !st.IsDir()) {
			continue // not an object directory: git warns and goes on
		}
		if err != nil {
			return fmt.Errorf("reading the repository's alternate %s: %w", alt, err)
		}
		if within(alt, canonical(e.Root)) {
			if err := e.copyWithAlternates(ctx, alt, dst, depth+1, borrowed); err != nil {
				return err
			}
			continue
		}
		*borrowed = append(*borrowed, alt)
	}
	return nil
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
	if errors.Is(err, fs.ErrExist) {
		return 0, nil // the same object or pack, already copied
	}
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return n, err
}
