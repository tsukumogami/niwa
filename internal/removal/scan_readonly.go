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

// EnableReadOnlyScan makes the scan's calls write nothing inside the workspace
// root. Right now that is the one call that writes objects: a merge-tree
// --write-tree, which stores the tree it merges and, when git already has
// that tree, touches the stored file's modification time. With the mode on,
// such a call runs against a private copy of the repository's objects under
// the pass's scratch directory, which is where it writes and what it
// freshens. The answer is the same: the copy holds every object the
// repository does. Its alternates inside the root are copied in; the ones
// outside it (a host mirror) stay alternates of the copy, so git may refresh
// the mirror's object modification times (a mirror whose own chain leads back
// inside the root is copied, so no store of the workspace is read in place):
// the guarantee is that nothing inside the workspace root is written, not
// that nothing anywhere is. niwa
// destroy, which removes what it judges, leaves the mode off.
func (e *Env) EnableReadOnlyScan() { e.readOnlyScan = true }

var looseDirName = regexp.MustCompile(`^[0-9a-f]{2}$`)

// scanObjectsCopy returns the objects directory a read-only scan's
// merge-tree runs against for the repository r: a copy of the repository's
// own, made once per pass on the first merge-tree and kept until Env.Close
// removes the scratch directory. The cap is one byte counter across the
// repository's own objects and every alternate copied for it, so it is per
// chain, not per store. A repository over storeCap, or one whose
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
	var total int64
	if err := e.copyWithAlternates(ctx, src, dst, 0, &total, &borrowed); err != nil {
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

// maxAlternateDepth is how many levels of alternates git follows, with the
// repository's own object store at depth 0: a store at depth 7 is ignored,
// with a warning, and git goes on. It is what git's "depth > 5" cuts off,
// since git counts the repository's alternates from 0.
const maxAlternateDepth = 6

// resolveAlternates is the object directories src's info/alternates names
// that git would use: a line that is blank, a comment, quoted with an escape
// git doesn't accept, a path that doesn't exist or one that isn't a directory
// is skipped, as git warns and goes on. A relative path is relative to src. A
// failure to read what exists is an error.
func resolveAlternates(src string) ([]string, error) {
	data, err := os.ReadFile(filepath.Join(src, "info", "alternates"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading the repository's alternates: %w", err)
	}
	var out []string
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "\"") {
			unq, ok := unquoteC(line)
			if !ok {
				continue
			}
			line = unq
		}
		if !filepath.IsAbs(line) {
			line = filepath.Join(src, line)
		}
		alt, err := filepath.EvalSymlinks(line)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("resolving the repository's alternate %s: %w", line, err)
		}
		st, err := os.Stat(alt)
		if errors.Is(err, fs.ErrNotExist) || (err == nil && !st.IsDir()) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("reading the repository's alternate %s: %w", alt, err)
		}
		out = append(out, alt)
	}
	return out, nil
}

// unquoteC reads a whole line git quotes as a C-style string: double quotes
// around it, the escapes \a \b \f \n \r \t \v \\ \" and a three-digit octal
// \ooo (first digit 0 to 3). Any other escape, a missing closing quote or text
// after it is not accepted, and git skips the line.
func unquoteC(line string) (string, bool) {
	if len(line) < 2 || line[0] != '"' || line[len(line)-1] != '"' {
		return "", false
	}
	in := line[1 : len(line)-1]
	var out []byte
	for i := 0; i < len(in); i++ {
		c := in[i]
		switch {
		case c == '"':
			return "", false
		case c != '\\':
			out = append(out, c)
		default:
			i++
			if i >= len(in) {
				return "", false
			}
			switch e := in[i]; {
			case e == 'a':
				out = append(out, '\a')
			case e == 'b':
				out = append(out, '\b')
			case e == 'f':
				out = append(out, '\f')
			case e == 'n':
				out = append(out, '\n')
			case e == 'r':
				out = append(out, '\r')
			case e == 't':
				out = append(out, '\t')
			case e == 'v':
				out = append(out, '\v')
			case e == '\\' || e == '"':
				out = append(out, e)
			case e >= '0' && e <= '3':
				if i+2 >= len(in) || in[i+1] < '0' || in[i+1] > '7' || in[i+2] < '0' || in[i+2] > '7' {
					return "", false
				}
				out = append(out, (e-'0')<<6|(in[i+1]-'0')<<3|(in[i+2]-'0'))
				i += 2
			default:
				return "", false
			}
		}
	}
	return string(out), true
}

// chainWithin reports whether a store under dir, to n levels, lies inside
// root.
func chainWithin(dir, root string, n int) (bool, error) {
	if n == 0 {
		return false, nil
	}
	kids, err := resolveAlternates(dir)
	if err != nil {
		return false, err
	}
	for _, k := range kids {
		if within(k, root) {
			return true, nil
		}
		if in, err := chainWithin(k, root, n-1); in || err != nil {
			return in, err
		}
	}
	return false, nil
}

// alternateHeight is how many levels of alternates lie under dir, to at most
// n, by the same rules.
func alternateHeight(dir string, n int) (int, error) {
	if n == 0 {
		return 0, nil
	}
	kids, err := resolveAlternates(dir)
	if err != nil {
		return 0, err
	}
	h := 0
	for _, k := range kids {
		kh, err := alternateHeight(k, n-1)
		if err != nil {
			return 0, err
		}
		if kh+1 > h {
			h = kh + 1
		}
	}
	return h, nil
}

// copyWithAlternates copies src's objects into dst, then follows src's
// alternates, src being at depth (the repository's own store is 0). An
// alternate inside the workspace root is copied into dst too, and its own
// alternates followed. One outside it is borrowed, left as an alternate of
// the copy, only when its whole chain fits git's limit counted from the copy
// as well as from the repository (depth + its height <= maxAlternateDepth):
// git then follows exactly the stores it follows for the repository. A chain
// that git would cut off for the repository, or follow past the cut for the
// copy, is copied instead, to the depth git follows it. What git skips (see
// resolveAlternates, and a store nested past maxAlternateDepth) is skipped
// here too, so the copy holds what git sees in the repository itself. Only a
// failure of the copy (an object it can't read, the cap, a cancelled
// context) is an error, which keeps the unit. total counts every byte copied
// for the repository, against one cap.
func (e *Env) copyWithAlternates(ctx context.Context, src, dst string, depth int, total *int64, borrowed *[]string) error {
	if depth > maxAlternateDepth {
		return nil
	}
	if err := copyObjects(ctx, src, dst, total); err != nil {
		return err
	}
	alts, err := resolveAlternates(src)
	if err != nil {
		return err
	}
	for _, alt := range alts {
		level := depth + 1
		if level > maxAlternateDepth {
			continue
		}
		if !within(alt, canonical(e.Root)) {
			h, err := alternateHeight(alt, maxAlternateDepth+2)
			if err != nil {
				return err
			}
			// A chain that leads back inside the root is copied too, so
			// git never reads (and freshens) a store of the workspace.
			inside, err := chainWithin(alt, canonical(e.Root), maxAlternateDepth+2)
			if err != nil {
				return err
			}
			if !inside && level+h <= maxAlternateDepth {
				*borrowed = append(*borrowed, alt)
				continue
			}
		}
		if err := e.copyWithAlternates(ctx, alt, dst, level, total, borrowed); err != nil {
			return err
		}
	}
	return nil
}

// copyObjects copies the loose objects and packs under src into dst, reading
// src and writing only dst; total, shared across a repository's whole chain,
// is held to storeCap bytes.
func copyObjects(ctx context.Context, src, dst string, total *int64) error {
	if err := os.MkdirAll(filepath.Join(dst, "pack"), 0o700); err != nil {
		return err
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
			*total += n
			if *total > storeCap {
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
