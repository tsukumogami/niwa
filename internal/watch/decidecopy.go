package watch

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// The copies niwa watch decide makes. A staged document session can write
// its instance and its store's live/ directory until decide stops it, and
// anything it left there is read by decide afterwards: the store is copied
// into a scratch snapshot and into decided/, and an accepted draft's docs/
// tree is exported. Each copy is made by descriptor, never by name: every
// directory is opened relative to the one before it with O_NOFOLLOW, so a
// link the session planted is never followed, and every file is checked with
// fstat to be the regular, singly linked file the walk saw. The copies are
// capped, so a session can't make decide fill the disk.

const (
	// CopyMaxFiles is the most entries, files and directories together, a
	// copy or a tree check takes.
	CopyMaxFiles = 4096
	// CopyMaxBytes is the most file content a copy takes.
	CopyMaxBytes = 64 << 20
	// copyMaxDepth bounds how deep a copy walks.
	copyMaxDepth = 128
)

var (
	// ErrCopyLimit is a copy or a tree check over CopyMaxFiles, CopyMaxBytes
	// or the depth bound.
	ErrCopyLimit = errors.New("copy-limit")
	// ErrTampered is a tree holding what a store or an export may not: a
	// link, a file with other hard links, a non-regular file where one is
	// refused, a denied name, or an entry that changed under the walk.
	ErrTampered = errors.New("store-tampered")
)

// CopyOptions says how CopyTree copies.
type CopyOptions struct {
	// FileMode and DirMode are the modes new files and directories are
	// created with; the umask applies. A store copy uses 0600 and 0700, the
	// export 0666 and 0777 so it gets the developer's default modes.
	FileMode, DirMode os.FileMode
	// SkipNonRegular skips links, fifos, sockets and devices instead of
	// refusing them. The export sets it; a store copy refuses them.
	SkipNonRegular bool
	// DeniedNames, when set, refuses an entry whose path relative to the
	// copied tree it reports. A store copy sets it to IsDeniedStoreName.
	DeniedNames func(rel string) bool
	// LeaveOut, when set, is asked before DeniedNames about each entry, with
	// the directory open as dirfd, the entry's name in it and its path
	// relative to the copied tree. An entry it reports is neither copied nor
	// refused. A store copy sets it to IsKotoStoreSeedAt, so the config
	// niwa seeds stays out of the copy and nothing else under its name gets
	// past DeniedNames.
	LeaveOut func(dirfd int, name, rel string) bool
}

// CopyStats counts what CopyTree did: regular files copied, their bytes, and
// entries skipped under SkipNonRegular.
type CopyStats struct {
	Files   int
	Bytes   int64
	Skipped int
}

// CopyTree copies the tree at base/rel into dst. base is a path niwa names
// itself and is opened as it is; each component of rel is opened with
// O_NOFOLLOW, so a rel component that is a link is ErrTampered, and a
// missing one is an error wrapping fs.ErrNotExist. dst must not exist: it is
// created with DirMode, and on any error it is removed again.
func CopyTree(base, rel, dst string, o CopyOptions) (CopyStats, error) {
	src, err := openUnder(base, rel)
	if err != nil {
		return CopyStats{}, err
	}
	defer unix.Close(src)
	if err := os.Mkdir(dst, o.DirMode); err != nil {
		return CopyStats{}, fmt.Errorf("creating %s: %w", dst, err)
	}
	c := &treeCopy{o: o}
	if err := c.copyDir(src, dst, "", 0); err != nil {
		_ = os.RemoveAll(dst)
		return c.stats, err
	}
	return c.stats, nil
}

// openUnder opens base, then each component of rel relative to the one
// before with O_DIRECTORY|O_NOFOLLOW, and returns the last descriptor.
func openUnder(base, rel string) (int, error) {
	fd, err := unix.Open(base, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, &fs.PathError{Op: "open", Path: base, Err: err}
	}
	rel = filepath.Clean(rel)
	if rel == "." || rel == "" {
		return fd, nil
	}
	if filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, "../") {
		unix.Close(fd)
		return -1, fmt.Errorf("copy: %q isn't a path under %s", rel, base)
	}
	at := base
	for _, part := range strings.Split(rel, "/") {
		at = filepath.Join(at, part)
		next, err := openDirNoFollow(fd, part)
		unix.Close(fd)
		if err != nil {
			if errors.Is(err, unix.ENOENT) {
				return -1, &fs.PathError{Op: "open", Path: at, Err: fs.ErrNotExist}
			}
			if errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENOTDIR) {
				return -1, fmt.Errorf("%w: %s is a link or not a directory", ErrTampered, at)
			}
			return -1, &fs.PathError{Op: "open", Path: at, Err: err}
		}
		fd = next
	}
	return fd, nil
}

func openDirNoFollow(dirfd int, name string) (int, error) {
	return unix.Openat(dirfd, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
}

// readNames lists a directory descriptor's entries, sorted, without
// consuming the descriptor.
func readNames(fd int) ([]string, error) {
	dup, err := unix.Dup(fd)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(dup), "dir")
	defer f.Close()
	names, err := f.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	return names, nil
}

type treeCopy struct {
	o       CopyOptions
	stats   CopyStats
	entries int
}

func (c *treeCopy) copyDir(srcfd int, dst, rel string, depth int) error {
	if depth > copyMaxDepth {
		return fmt.Errorf("%w: %s is more than %d directories deep", ErrCopyLimit, rel, copyMaxDepth)
	}
	names, err := readNames(srcfd)
	if err != nil {
		return fmt.Errorf("%w: reading %s: %v", ErrTampered, displayRel(rel), err)
	}
	for _, name := range names {
		r := filepath.Join(rel, name)
		if c.o.LeaveOut != nil && c.o.LeaveOut(srcfd, name, r) {
			continue
		}
		if c.o.DeniedNames != nil && c.o.DeniedNames(r) {
			return fmt.Errorf("%w: %s is a name the store may not hold", ErrTampered, r)
		}
		var st unix.Stat_t
		if err := unix.Fstatat(srcfd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			return fmt.Errorf("%w: %s changed during the copy: %v", ErrTampered, r, err)
		}
		kind := st.Mode & unix.S_IFMT
		if kind != unix.S_IFDIR && kind != unix.S_IFREG {
			if c.o.SkipNonRegular {
				c.stats.Skipped++
				continue
			}
			return fmt.Errorf("%w: %s is a link or another non-regular file", ErrTampered, r)
		}
		c.entries++
		if c.entries > CopyMaxFiles {
			return fmt.Errorf("%w: more than %d entries", ErrCopyLimit, CopyMaxFiles)
		}
		target := filepath.Join(dst, name)
		if kind == unix.S_IFDIR {
			fd, err := openDirNoFollow(srcfd, name)
			if err != nil {
				return fmt.Errorf("%w: %s changed during the copy: %v", ErrTampered, r, err)
			}
			err = c.enterDir(fd, &st, target, r, depth)
			unix.Close(fd)
			if err != nil {
				return err
			}
			continue
		}
		if st.Nlink > 1 {
			return fmt.Errorf("%w: %s has other hard links", ErrTampered, r)
		}
		if err := c.copyFile(srcfd, name, &st, target, r); err != nil {
			return err
		}
	}
	return nil
}

func (c *treeCopy) enterDir(fd int, seen *unix.Stat_t, target, rel string, depth int) error {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil || st.Ino != seen.Ino || st.Dev != seen.Dev {
		return fmt.Errorf("%w: %s changed during the copy", ErrTampered, rel)
	}
	if err := os.Mkdir(target, c.o.DirMode); err != nil {
		return fmt.Errorf("copy: creating %s: %w", target, err)
	}
	return c.copyDir(fd, target, rel, depth+1)
}

func (c *treeCopy) copyFile(dirfd int, name string, seen *unix.Stat_t, target, rel string) error {
	fd, err := unix.Openat(dirfd, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("%w: %s changed during the copy: %v", ErrTampered, rel, err)
	}
	in := os.NewFile(uintptr(fd), rel)
	defer in.Close()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil || st.Ino != seen.Ino || st.Dev != seen.Dev ||
		st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink > 1 {
		return fmt.Errorf("%w: %s changed during the copy", ErrTampered, rel)
	}
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, c.o.FileMode)
	if err != nil {
		return fmt.Errorf("copy: creating %s: %w", target, err)
	}
	// The read is bounded by what is left of the cap plus one byte, so a
	// file that grows during the copy still hits the cap.
	left := int64(CopyMaxBytes) - c.stats.Bytes
	n, err := io.Copy(out, io.LimitReader(in, left+1))
	cerr := out.Close()
	c.stats.Bytes += n
	if err != nil {
		return fmt.Errorf("copy: %s: %w", rel, err)
	}
	if cerr != nil {
		return fmt.Errorf("copy: %s: %w", target, cerr)
	}
	if c.stats.Bytes > CopyMaxBytes {
		return fmt.Errorf("%w: more than %d bytes", ErrCopyLimit, CopyMaxBytes)
	}
	c.stats.Files++
	return nil
}

func displayRel(rel string) string {
	if rel == "" {
		return "the top directory"
	}
	return rel
}

// CheckStoreTree walks a store directory without following links and reads
// no file contents but the seeded config's. A link, a non-regular file, a
// file with other hard links or a denied name is ErrTampered, except for the
// config Create seeds when it is still exactly that file, and so is any
// entry under a session's ctx/koto/aimed/ or ctx/koto/copies/ directory: an
// answer, reversal or settle already aimed at a question, or a copy of one. More
// than CopyMaxFiles entries is ErrCopyLimit.
func CheckStoreTree(dir string) error {
	fi, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrTampered, err)
	}
	if !fi.IsDir() {
		return fmt.Errorf("%w: %s is a link or not a directory", ErrTampered, dir)
	}
	count := 0
	return filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("%w: %v", ErrTampered, err)
		}
		if path == dir {
			return nil
		}
		rel, _ := filepath.Rel(dir, path)
		if rel == KotoStoreSeedName && isKotoStoreSeedFile(path) {
			return nil
		}
		if isDeniedStoreName(rel) {
			return fmt.Errorf("%w: %s is a name the store may not hold", ErrTampered, rel)
		}
		count++
		if count > CopyMaxFiles {
			return fmt.Errorf("%w: more than %d entries", ErrCopyLimit, CopyMaxFiles)
		}
		if aimedEntry(rel) {
			return fmt.Errorf("%w: %s is aimed at a question already", ErrTampered, rel)
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("%w: %s is a link or another non-regular file", ErrTampered, rel)
		}
		info, err := d.Info()
		if err != nil {
			return fmt.Errorf("%w: %s: %v", ErrTampered, rel, err)
		}
		if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Nlink > 1 {
			return fmt.Errorf("%w: %s has other hard links", ErrTampered, rel)
		}
		return nil
	})
}

// aimedEntry reports whether rel is an entry under a session's
// ctx/koto/aimed/, or under its ctx/koto/copies/, where koto 0.59 and later
// keep a copy of what was aimed at a question, whatever their letter case.
func aimedEntry(rel string) bool {
	parts := strings.Split(foldCase(rel), string(os.PathSeparator))
	return len(parts) >= 6 && parts[0] == "sessions" && parts[2] == "ctx" && parts[3] == "koto" &&
		(parts[4] == "aimed" || parts[4] == "copies")
}

// foldCase is s in one letter case. Upper case first also takes the letters
// outside ASCII that fold to a plain one: U+017F to s and U+212A to k.
func foldCase(s string) string { return strings.ToLower(strings.ToUpper(s)) }

// RewriteTemplatePaths points each copied workflow's template_path, in its
// workflow_initialized event, at the copy's own template cache, so koto reads
// the copy with the copy's template. In a store copied out of live/ that path
// still points into live/cache/. finalDir is where koto finds the cache when it
// needs a template: copyDir itself for a copy that is read where it was made,
// and the copy's later name for one that is renamed after its checks. A path
// under liveDir/cache/ becomes the same path under finalDir/cache/. A bare file
// name is left as it is, since koto looks for it in the session's own folder,
// which the copy has too, and so is an empty path, which names no template.
// Any other path is ErrTampered, as is an event the rewrite can't change in
// exactly one place, and a line that isn't exactly one event, unless it is the
// last and stops part way through its first. Every other byte of the log stays
// as it was.
func RewriteTemplatePaths(copyDir, liveDir, finalDir string) error {
	files, err := storeLogs(copyDir)
	if err != nil {
		return err
	}
	from := filepath.Clean(liveDir) + "/cache/"
	to := filepath.Clean(finalDir) + "/cache/"
	for _, f := range files {
		if err := rewriteTemplatePath(f, from, to); err != nil {
			return err
		}
	}
	return nil
}

// storeLogs lists the koto logs in the store at dir, whatever the letter case of
// their names. A store with no sessions/ has none; a folder that can't be read
// is ErrTampered.
func storeLogs(dir string) ([]string, error) {
	sessions := filepath.Join(dir, "sessions")
	entries, err := os.ReadDir(sessions)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: %v", ErrTampered, err)
	}
	var logs []string
	for _, s := range entries {
		if !s.IsDir() {
			continue
		}
		files, err := os.ReadDir(filepath.Join(sessions, s.Name()))
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrTampered, err)
		}
		for _, f := range files {
			if name := foldCase(f.Name()); strings.HasPrefix(name, "koto-") && strings.HasSuffix(name, ".state.jsonl") {
				logs = append(logs, filepath.Join(sessions, s.Name(), f.Name()))
			}
		}
	}
	return logs, nil
}

func rewriteTemplatePath(file, from, to string) error {
	data, err := os.ReadFile(file)
	if err != nil {
		return fmt.Errorf("%w: reading %s: %v", ErrTampered, file, err)
	}
	lines := bytes.Split(data, []byte("\n"))
	var header map[string]json.RawMessage
	if err := json.Unmarshal(lines[0], &header); err != nil {
		return fmt.Errorf("%w: %s has no readable header: %v", ErrTampered, file, err)
	}
	last := len(lines) - 1
	for last > 0 && len(bytes.TrimSpace(lines[last])) == 0 {
		last--
	}
	changed := false
	for i := 1; i <= last; i++ {
		if len(bytes.TrimSpace(lines[i])) == 0 {
			continue
		}
		if i == last && brokeOff(lines[i]) {
			// koto drops such a line.
			break
		}
		tp, found, err := initTemplatePath(lines[i])
		if err != nil {
			return fmt.Errorf("%w: line %d of %s isn't an event: %v", ErrTampered, i+1, file, err)
		}
		if !found || tp == "" || bareFileName(tp) {
			continue
		}
		if !strings.HasPrefix(tp, from) || strings.Contains(tp[len(from):], "..") {
			return fmt.Errorf("%w: %s names a template outside the store's cache", ErrTampered, file)
		}
		want := to + tp[len(from):]
		oldJSON := jsonString(tp)
		if bytes.Count(lines[i], oldJSON) != 1 {
			return fmt.Errorf("%w: the template path in %s can't be rewritten", ErrTampered, file)
		}
		lines[i] = bytes.Replace(lines[i], oldJSON, jsonString(want), 1)
		if got, _, err := initTemplatePath(lines[i]); err != nil || got != want {
			return fmt.Errorf("%w: the template path in %s can't be rewritten", ErrTampered, file)
		}
		changed = true
	}
	if !changed {
		return nil
	}
	return os.WriteFile(file, bytes.Join(lines, []byte("\n")), 0o600)
}

// brokeOff reports whether line ends part way through its first JSON value, as a
// line does whose writer was stopped. A line with a whole value and more after
// it is not one: koto reads several events written on one last line.
func brokeOff(line []byte) bool {
	var first json.RawMessage
	err := json.NewDecoder(bytes.NewReader(bytes.TrimSpace(line))).Decode(&first)
	return errors.Is(err, io.ErrUnexpectedEOF)
}

// initTemplatePath reads one line of a koto log. found is true for a
// workflow_initialized event, and path is then the template it names, empty when
// it names none. An event with no template_path is an error, as it is for koto.
// The keys are matched exactly, as koto matches them.
func initTemplatePath(line []byte) (path string, found bool, err error) {
	var event, payload map[string]json.RawMessage
	if err := json.Unmarshal(bytes.TrimSpace(line), &event); err != nil {
		return "", false, err
	}
	var kind string
	if err := json.Unmarshal(event["type"], &kind); err != nil {
		return "", false, fmt.Errorf("its type: %w", err)
	}
	if kind != "workflow_initialized" {
		return "", false, nil
	}
	if err := json.Unmarshal(event["payload"], &payload); err != nil {
		return "", false, fmt.Errorf("its payload: %w", err)
	}
	named, ok := payload["template_path"]
	if !ok {
		return "", false, errors.New("it has no template_path")
	}
	if err := json.Unmarshal(named, &path); err != nil {
		return "", false, fmt.Errorf("its template_path: %w", err)
	}
	return path, true, nil
}

// bareFileName reports whether p names a file and no folder.
func bareFileName(p string) bool {
	return p != "." && p != ".." && !strings.ContainsRune(p, '/')
}

// jsonString is s as a JSON string literal without HTML escaping, the way
// koto writes it.
func jsonString(s string) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return bytes.TrimSuffix(b.Bytes(), []byte("\n"))
}

// SealTree makes dir and everything under it read-only: directories 0500,
// files 0400, children before their parents. Each entry is opened with
// O_NOFOLLOW and changed through its descriptor, so a link is never followed
// and is left as it is. Sealing a sealed tree changes nothing.
func SealTree(dir string) error {
	var paths []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		paths = append(paths, path)
		return nil
	})
	if err != nil {
		return fmt.Errorf("sealing %s: %w", dir, err)
	}
	for i := len(paths) - 1; i >= 0; i-- {
		if err := sealOne(paths[i]); err != nil {
			return fmt.Errorf("sealing %s: %w", paths[i], err)
		}
	}
	return nil
}

func sealOne(path string) error {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		if !errors.Is(err, unix.EACCES) {
			return err
		}
		// An entry its owner can't read (mode 0200, say) is changed by name,
		// after an lstat confirms it is still not a link.
		fi, lerr := os.Lstat(path)
		if lerr != nil {
			return lerr
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			return nil
		}
		return os.Chmod(path, sealMode(fi.IsDir()))
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return err
	}
	return unix.Fchmod(fd, uint32(sealMode(st.Mode&unix.S_IFMT == unix.S_IFDIR)))
}

func sealMode(dir bool) os.FileMode {
	if dir {
		return 0o500
	}
	return 0o400
}
