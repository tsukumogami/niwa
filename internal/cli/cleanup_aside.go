package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Claude Code keeps a session's entry while the worktree path it recorded for
// the session still exists, and niwa's WorktreeCreate hook makes that path a
// linked worktree inside the instance, which cleanup removes only after the
// entry. So for the length of the claude rm call cleanup moves each linked
// worktree it will remove aside, within its own parent directory, and puts it
// back afterwards however the call returned. A journal in the instance's
// .niwa directory records every move before the first one, so a run that
// stops part way leaves something the next run puts back.

const (
	// asideJournalName is the journal's name in the instance's .niwa
	// directory.
	asideJournalName = "cleanup-aside.json"
	// asideSuffix is what a moved-aside worktree's name adds to its original
	// name, followed by -2 to -99 when the plain name is taken.
	asideSuffix = ".cleanup-aside"
	// asideMaxSuffix is the last number a moved-aside name tries.
	asideMaxSuffix = 99
	// asideJournalVersion is the only journal format this niwa reads.
	asideJournalVersion = 1
	// asideJournalMaxBytes and asideJournalMaxPairs bound a journal a run
	// will act on.
	asideJournalMaxBytes = 64 << 10
	asideJournalMaxPairs = 64
	// asideMaxListedPairs bounds the pairs a refusal names; the rest are
	// counted.
	asideMaxListedPairs = 8
	// asideMaxPathBytes bounds each path a refusal names, after scrubbing.
	asideMaxPathBytes = 300
)

// asideRenameFunc is the no-replace rename every move makes, relative to a
// parent directory descriptor. A variable so a test can fail a move.
var asideRenameFunc = workspace.RenameNoReplaceAt

// asideNamePattern matches a name that looks like a moved-aside worktree:
// anything followed by .cleanup-aside or .cleanup-aside-<n>.
var asideNamePattern = regexp.MustCompile(`^.+\.cleanup-aside(-[0-9]+)?$`)

// asidePair is one worktree's original path and the path it is moved aside
// to, both absolute and in the same parent directory.
type asidePair struct {
	Original string `json:"original"`
	Aside    string `json:"aside"`
}

// asideJournal is the journal's format.
type asideJournal struct {
	Version int         `json:"version"`
	Pairs   []asidePair `json:"pairs"`
}

// asideSet is the worktrees one cleanup run moves aside around claude rm.
type asideSet struct {
	instance string
	journal  string
	pairs    []asidePair
}

// asideMoveError is a move aside that didn't finish: claude rm doesn't run.
// what says which step failed; notBack is every pair that couldn't be put
// back afterwards, which the journal still lists.
type asideMoveError struct {
	what    string
	notBack []asidePair
}

func (e *asideMoveError) Error() string { return e.what }

// asideRecoverError is a recovery that stopped the run before its checks,
// with the refusal's detail.
type asideRecoverError struct {
	detail string
}

func (e *asideRecoverError) Error() string { return e.detail }

// asideJournalPath is the journal's path in instance.
func asideJournalPath(instance string) string {
	return filepath.Join(instance, workspace.StateDir, asideJournalName)
}

// asideName is base's moved-aside name with number n: the plain suffix for
// 1, the suffix and -n from 2 on.
func asideName(base string, n int) string {
	if n <= 1 {
		return base + asideSuffix
	}
	return base + asideSuffix + "-" + strconv.Itoa(n)
}

// asideNumber is the number of name as base's moved-aside name, and false
// when name isn't one: base with .cleanup-aside, or with .cleanup-aside-<n>
// for n from 2 to 99.
func asideNumber(base, name string) (int, bool) {
	rest, ok := strings.CutPrefix(name, base+asideSuffix)
	if !ok {
		return 0, false
	}
	if rest == "" {
		return 1, true
	}
	digits, ok := strings.CutPrefix(rest, "-")
	if !ok || digits == "" || digits[0] == '0' {
		return 0, false
	}
	n, err := strconv.Atoi(digits)
	if err != nil || n < 2 || n > asideMaxSuffix {
		return 0, false
	}
	return n, true
}

// planAside picks the moved-aside path of every worktree in worktrees, inside
// instance: the first of <name>.cleanup-aside, then -2 to -99, that nothing is
// at and no other pair takes. Running out of names is an error, and nothing
// moves. A worktree inside another one's tree in worktrees gets no pair of
// its own: moving the one holding it moves it too, so its path is gone for
// the length of the call all the same, and putting that one back brings it
// back.
func planAside(instance string, worktrees []removal.Worktree) (*asideSet, error) {
	s := &asideSet{instance: instance, journal: asideJournalPath(instance)}
	for _, w := range worktrees {
		if asideHeldBy(w, worktrees) {
			continue
		}
		original := filepath.Clean(w.WorkTree)
		aside, ok := s.freeName(original, 0)
		if !ok {
			return nil, fmt.Errorf("no free name was left to move worktree %s aside", asideShow(original))
		}
		s.pairs = append(s.pairs, asidePair{Original: original, Aside: aside})
	}
	return s, nil
}

// asideHeldBy reports whether w's work tree is inside the work tree of
// another worktree of ws.
func asideHeldBy(w removal.Worktree, ws []removal.Worktree) bool {
	tree := filepath.Clean(w.WorkTree)
	for _, o := range ws {
		outer := filepath.Clean(o.WorkTree)
		if outer != tree && strings.HasPrefix(tree, outer+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// freeName is the first moved-aside path of original numbered after after
// that nothing is at and no pair of s takes.
func (s *asideSet) freeName(original string, after int) (string, bool) {
	parent, base := filepath.Dir(original), filepath.Base(original)
	for n := after + 1; n <= asideMaxSuffix; n++ {
		p := filepath.Join(parent, asideName(base, n))
		if s.takes(p) {
			continue
		}
		if _, err := os.Lstat(p); errors.Is(err, fs.ErrNotExist) {
			return p, true
		}
	}
	return "", false
}

// takes reports whether a pair of s already names p.
func (s *asideSet) takes(p string) bool {
	for _, q := range s.pairs {
		if q.Original == p || q.Aside == p {
			return true
		}
	}
	return false
}

// moveAside writes the journal, then moves each worktree aside with a
// no-replace rename relative to its parent directory. A moved-aside name that
// something took since planAside gets the next free one, written to the
// journal before the rename. When the journal can't be written nothing moves;
// when a move fails the worktrees already moved are put back. Either way it
// returns an *asideMoveError and claude rm must not run. With no worktrees it
// writes nothing.
func (s *asideSet) moveAside() error {
	if s == nil || len(s.pairs) == 0 {
		return nil
	}
	if err := writeAsideJournal(s.instance, s.pairs); err != nil {
		return &asideMoveError{what: "the journal of the worktrees to move aside couldn't be written in the instance's .niwa directory"}
	}
	fail := func(what string) error {
		notBack, _ := s.restore()
		return &asideMoveError{what: what, notBack: notBack}
	}
	for i := range s.pairs {
		p := &s.pairs[i]
		parent := filepath.Dir(p.Original)
		fd, err := asideOpenParent(s.instance, parent)
		if err != nil {
			return fail(fmt.Sprintf("the directory holding worktree %s couldn't be opened", asideShow(p.Original)))
		}
		for {
			err = asideRenameFunc(fd, filepath.Base(p.Original), fd, filepath.Base(p.Aside))
			if !errors.Is(err, fs.ErrExist) {
				break
			}
			n, _ := asideNumber(filepath.Base(p.Original), filepath.Base(p.Aside))
			next, ok := s.freeName(p.Original, n)
			if !ok {
				break
			}
			p.Aside = next
			if werr := writeAsideJournal(s.instance, s.pairs); werr != nil {
				unix.Close(fd)
				return fail("the journal of the worktrees to move aside couldn't be rewritten in the instance's .niwa directory")
			}
		}
		unix.Close(fd)
		if err != nil {
			return fail(fmt.Sprintf("worktree %s couldn't be moved aside", asideShow(p.Original)))
		}
	}
	return nil
}

// restore puts every pair back, trying each one even when an earlier one
// fails, and returns the pairs not back. It takes no context, so a cancelled
// or timed-out claude rm doesn't stop it. With every pair back it removes the
// journal, and err reports a journal it couldn't remove; with some not back it
// rewrites the journal to list only those, and err reports a rewrite that
// failed (the journal then still lists every pair, which a rerun handles).
func (s *asideSet) restore() (notBack []asidePair, err error) {
	if s == nil || len(s.pairs) == 0 {
		return nil, nil
	}
	for _, p := range s.pairs {
		if !asidePutBack(s.instance, p) {
			notBack = append(notBack, p)
		}
	}
	if len(notBack) > 0 {
		return notBack, writeAsideJournal(s.instance, notBack)
	}
	if err := os.Remove(s.journal); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	return nil, nil
}

// asidePutBack puts p back and reports whether its worktree is at its
// original path afterwards: a moved-aside path that exists with the original
// free is renamed back, and an original that exists with the moved-aside path
// absent is already back. A pair whose two paths both exist, or are both
// absent, or whose parent can't be opened, isn't back.
func asidePutBack(instance string, p asidePair) bool {
	fd, err := asideOpenParent(instance, filepath.Dir(p.Original))
	if err != nil {
		return false
	}
	defer unix.Close(fd)
	original, aside := filepath.Base(p.Original), filepath.Base(p.Aside)
	asideAt, originalAt := asideExistsAt(fd, aside), asideExistsAt(fd, original)
	switch {
	case asideAt && !originalAt:
		return asideRenameFunc(fd, aside, fd, original) == nil
	case !asideAt && originalAt:
		return true
	}
	return false
}

// asideExistsAt reports whether anything is at name in the directory open at
// fd, without following a link. Anything but a plain absence counts as there.
func asideExistsAt(fd int, name string) bool {
	var st unix.Stat_t
	err := unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW)
	return !errors.Is(err, unix.ENOENT)
}

// errAsideParentMissing is asideOpenParent's error for a parent directory, or
// one between it and the instance, that isn't there.
var errAsideParentMissing = errors.New("the directory isn't there")

// asideOpenParent opens parent, a directory at or under instance, one path
// element at a time from the instance down, each with O_NOFOLLOW, so a link
// anywhere between the instance and the parent, or one swapped in after a
// check, fails the open instead of leading outside the instance. A parent
// that isn't there gives errAsideParentMissing.
func asideOpenParent(instance, parent string) (int, error) {
	rel, err := filepath.Rel(instance, parent)
	if err != nil || filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return -1, fmt.Errorf("%s isn't inside the instance", parent)
	}
	const flags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
	fd, err := unix.Open(instance, flags, 0)
	if err != nil {
		return -1, err
	}
	if rel == "." {
		return fd, nil
	}
	for _, elem := range strings.Split(rel, string(filepath.Separator)) {
		next, err := unix.Openat(fd, elem, flags, 0)
		unix.Close(fd)
		if errors.Is(err, unix.ENOENT) {
			return -1, errAsideParentMissing
		}
		if err != nil {
			return -1, err
		}
		fd = next
	}
	return fd, nil
}

// writeAsideJournal writes pairs as instance's journal: to a temporary file
// made with O_EXCL and mode 0600 in the .niwa directory, flushed, renamed into
// place, and followed by a flush of the directory, so after a crash the
// journal is either absent or complete. A .niwa that is a link isn't written
// through.
func writeAsideJournal(instance string, pairs []asidePair) error {
	dir := filepath.Join(instance, workspace.StateDir)
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s isn't a directory", dir)
	}
	data, err := json.Marshal(asideJournal{Version: asideJournalVersion, Pairs: pairs})
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".cleanup-aside-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, filepath.Join(dir, asideJournalName)); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// recoverAside puts back what a previous run left moved aside in instance,
// before any check reads the instance. It first sweeps the instance's
// .niwa/worktrees for a directory with a moved-aside name that no journal
// pair lists, and refuses naming it: the unpushed-work scan can't see a moved
// worktree, so a lost journal mustn't let one go with the instance. A journal
// that isn't safe to act on refuses naming only the journal. Otherwise each
// pair is put back the way asidePutBack does it; with every pair back the
// journal is removed and the run goes on, and with some not back the journal
// is rewritten to list only those and the run refuses naming both paths of
// each. Any refusal is an *asideRecoverError, and nothing is removed.
func recoverAside(instance string) error {
	unlisted := asideSweep(instance)
	journal := asideJournalPath(instance)
	if _, err := os.Lstat(journal); errors.Is(err, fs.ErrNotExist) {
		if len(unlisted) > 0 {
			return asideUnlistedRefusal(unlisted[0])
		}
		return nil
	}
	pairs, ok := readAsideJournal(instance, journal)
	if !ok {
		return &asideRecoverError{detail: fmt.Sprintf("a previous cleanup left the journal %s, which niwa won't act on: it can't be read, doesn't parse, or names a path it doesn't trust; nothing was moved or removed. Put back by hand any worktree it lists, delete it, then run niwa cleanup again", asideShow(journal))}
	}
	listed := map[string]bool{}
	for _, p := range pairs {
		listed[p.Aside] = true
	}
	for _, u := range unlisted {
		if !listed[u] {
			return asideUnlistedRefusal(u)
		}
	}
	var notBack []asidePair
	for _, p := range pairs {
		if !asidePutBack(instance, p) {
			notBack = append(notBack, p)
		}
	}
	if len(notBack) > 0 {
		if err := writeAsideJournal(instance, notBack); err != nil {
			return &asideRecoverError{detail: fmt.Sprintf("a previous cleanup left worktrees moved aside that can't be put back, and the journal %s couldn't be rewritten; nothing was removed: %s. Rename each back by hand, delete the journal, then run niwa cleanup again", asideShow(journal), asidePairsText(notBack))}
		}
		return &asideRecoverError{detail: fmt.Sprintf("a previous cleanup left worktrees moved aside that can't be put back, so nothing was removed: %s. The journal %s lists them; rename each back by hand, delete the journal, then run niwa cleanup again", asidePairsText(notBack), asideShow(journal))}
	}
	if err := os.Remove(journal); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return &asideRecoverError{detail: fmt.Sprintf("a previous cleanup's worktrees are back in place, but its journal %s couldn't be removed; nothing was removed. Delete it, then run niwa cleanup again", asideShow(journal))}
	}
	return nil
}

// asideUnlistedRefusal is recovery's refusal of entry, a moved-aside
// directory no journal lists.
func asideUnlistedRefusal(entry string) error {
	return &asideRecoverError{detail: fmt.Sprintf("%s looks like a worktree a previous cleanup moved aside, but no journal lists it, so nothing was moved or removed. Rename it back to its original name or remove it, then run niwa cleanup again", asideShow(entry))}
}

// asideSweep is every directory in instance's .niwa/worktrees whose name
// looks moved aside, by path. A file or a link with such a name isn't a moved
// worktree and isn't listed.
func asideSweep(instance string) []string {
	dir := filepath.Join(instance, workspace.StateDir, "worktrees")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.Type()&fs.ModeType == fs.ModeDir && asideNamePattern.MatchString(e.Name()) {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out
}

// readAsideJournal reads and checks the journal at path in instance, and
// reports false for one it won't act on: anything but a regular file opened
// without following a link, more than 64 KiB, one that doesn't parse or
// isn't version 1, more than 64 pairs, or a pair that fails asidePairSafe.
func readAsideJournal(instance, path string) ([]asidePair, bool) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, false
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > asideJournalMaxBytes {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(f, asideJournalMaxBytes+1))
	if err != nil || len(data) > asideJournalMaxBytes {
		return nil, false
	}
	var j asideJournal
	if err := json.Unmarshal(data, &j); err != nil {
		return nil, false
	}
	if j.Version != asideJournalVersion || len(j.Pairs) > asideJournalMaxPairs {
		return nil, false
	}
	for _, p := range j.Pairs {
		if !asidePairSafe(instance, p) {
			return nil, false
		}
	}
	return j.Pairs, true
}

// asidePairSafe reports whether recovery may act on p: both paths absolute
// and clean, in one parent directory at or under instance with no link
// between the instance and the parent, and the moved-aside name the original
// name plus .cleanup-aside or .cleanup-aside-<n>. A parent that isn't there
// passes, since the pair then can't be put back and refuses as missing.
func asidePairSafe(instance string, p asidePair) bool {
	for _, q := range []string{p.Original, p.Aside} {
		if !filepath.IsAbs(q) || filepath.Clean(q) != q {
			return false
		}
	}
	parent := filepath.Dir(p.Original)
	if filepath.Dir(p.Aside) != parent {
		return false
	}
	base := filepath.Base(p.Original)
	if base == "." || base == ".." || base == string(filepath.Separator) {
		return false
	}
	if _, ok := asideNumber(base, filepath.Base(p.Aside)); !ok {
		return false
	}
	fd, err := asideOpenParent(instance, parent)
	if errors.Is(err, errAsideParentMissing) {
		return true
	}
	if err != nil {
		return false
	}
	unix.Close(fd)
	return true
}

// asidePairsText names each pair's moved-aside and original path, at most
// asideMaxListedPairs of them, with a count of the rest.
func asidePairsText(pairs []asidePair) string {
	var parts []string
	for i, p := range pairs {
		if i == asideMaxListedPairs {
			parts = append(parts, fmt.Sprintf("and %d more", len(pairs)-i))
			break
		}
		parts = append(parts, fmt.Sprintf("worktree %s is at %s", asideShow(p.Original), asideShow(p.Aside)))
	}
	return strings.Join(parts, "; ")
}

// asideShow is path as a refusal names it: scrubbed and cut to a bound.
func asideShow(path string) string {
	return removal.ScrubEvidence(path, asideMaxPathBytes)
}
