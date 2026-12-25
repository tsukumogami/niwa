package watch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/workspace"
	"golang.org/x/sys/unix"
)

// KotoStoresDirName is the directory under a workspace's host directory
// (~/.niwa/w-<key>/) that holds one koto store per staged document session.
const KotoStoresDirName = "watch-koto"

// KotoStoreDeniedNames are koto's trust and identity files, as koto 0.49
// through 0.51 keep them at the top of its home. A staged document session may write its
// store's live/ directory but none of these inside it: with them it could
// trust a template of its own or sign an answer to its own question. A name
// ending in "/" is a directory, denied with everything under it; ".host-id.*"
// is a glob over the files koto writes beside host-id.
var KotoStoreDeniedNames = []string{"config.toml", "trust.toml", "owner/", "host-id", ".host-id.*", "prompt-uses/"}

// KotoStoreSeedName is the one denied name niwa writes itself: koto's user
// config, which Create seeds in live/ before the session launches. koto
// 0.49 through 0.51 reads <KOTO_HOME>/config.toml whenever the path exists
// and exits 1 when it can't be read, and Claude Code's sandbox enforces
// denyWrite on a path that doesn't exist by mounting an unreadable
// placeholder there. A seeded file exists, so the sandbox binds it read-only
// instead and koto reads it. The other denied names need no seed: koto reads
// trust.toml, host-id, owner/ and prompt-uses/ as absent when they can't be
// read.
const KotoStoreSeedName = "config.toml"

// kotoStoreSeed is the seeded config: comments only, so koto reads it as an
// empty user config and takes its defaults. It holds nothing secret and
// nothing that names the developer, the host or a remote store.
var kotoStoreSeed = []byte("# Written by niwa watch before a staged document session launched.\n" +
	"# koto reads this as an empty user config. The session can't write it.\n")

// The koto versions KotoStoreDeniedNames was written for: from
// KotoMinVersion up to, and not including, KotoMaxVersion. Staging refuses an
// installed koto outside the range, since a koto that keeps its trust or
// identity somewhere new would leave that file writable. Every koto release in
// the range (0.49.0, 0.50.0, 0.51.0) was checked against the list in koto's
// source at its tag, so KotoMaxVersion stops just past the newest of them.
// The range would also admit a later patch of an older minor, such as 0.50.1,
// which nobody has checked; that gap is accepted, since koto releases forward
// from its newest version. Before raising KotoMaxVersion, check the new
// release the same way. The nightly koto-range workflow opens an issue once
// koto releases past it.
const (
	KotoMinVersion = "0.49.0"
	KotoMaxVersion = "0.51.1"
)

// KotoStore is the koto store a staged document session keeps its workflow
// state in, and the paths around it the session must not read.
type KotoStore struct {
	// Live is ~/.niwa/w-<key>/watch-koto/<handle>/live/, the session's
	// KOTO_HOME and its one write path outside its instance.
	Live string
	// StoresRoot is ~/.niwa/w-<key>/watch-koto/, every handle's store. It is
	// read-denied apart from Live, which covers every other handle's store
	// and this handle's decided/.
	StoresRoot string
	// KotoHome is the developer's own koto home, read-denied.
	KotoHome string
}

// handleForm is the form niwa mints handles in. A handle is checked against
// it before it is joined into a path.
var handleForm = regexp.MustCompile(`^[a-z0-9][a-z0-9+_.-]{0,127}$`)

// ValidHandle reports whether h has the form niwa mints handles in and is
// safe to join into a path.
func ValidHandle(h string) bool {
	return handleForm.MatchString(h) && !strings.Contains(h, "..")
}

// documentHandleForm is the form a document session's handle is minted in:
// the instance slug sanitizeInstanceSlug makes of "doc-<topic>" (doc_, then
// the topic with each dash as an underscore, at most 40 runes in all and
// never ending in an underscore), a dash, and the dispatch token's 8 hex
// digits.
var documentHandleForm = regexp.MustCompile(`^doc_[a-z0-9_]{1,36}-[0-9a-f]{8}$`)

// ValidDocumentHandle reports whether h is a handle niwa mints for a staged
// document session. niwa watch decide checks it before the handle is joined
// into any path or any file is read.
func ValidDocumentHandle(h string) bool {
	if !documentHandleForm.MatchString(h) {
		return false
	}
	// The form fixes the last nine bytes as "-<8hex>"; the slug before them
	// never ends in an underscore.
	if strings.HasSuffix(h[:len(h)-9], "_") {
		return false
	}
	return ValidHandle(h) && isSafeHandle(h)
}

// DraftsDirName is the directory under a workspace's host directory that
// holds one export per accepted document, and ScratchDirName the one niwa
// watch decide keeps its snapshots and koto workflow directories in while it
// runs.
const (
	DraftsDirName  = "watch-drafts"
	ScratchDirName = "watch-scratch"
)

// DraftsDir is where niwa watch decide exports an accepted draft's docs/
// tree: ~/.niwa/w-<key>/watch-drafts/<handle>/. Nothing is created.
func DraftsDir(home, workspaceRoot, handle string) (string, error) {
	if !ValidHandle(handle) {
		return "", fmt.Errorf("drafts directory: handle %q isn't one niwa mints", handle)
	}
	return filepath.Join(hostdir.WorkspaceDir(home, workspaceRoot), DraftsDirName, handle), nil
}

// ScratchDir is the workspace's decide scratch directory,
// ~/.niwa/w-<key>/watch-scratch/. Nothing is created.
func ScratchDir(home, workspaceRoot string) string {
	return filepath.Join(hostdir.WorkspaceDir(home, workspaceRoot), ScratchDirName)
}

// NewKotoStore names the koto store for handle in the workspace at
// workspaceRoot. home is the developer's home directory and kotoHome the
// developer's koto home (KOTO_HOME, or ~/.koto when unset). Nothing is
// created.
func NewKotoStore(home, workspaceRoot, kotoHome, handle string) (KotoStore, error) {
	if !ValidHandle(handle) {
		return KotoStore{}, fmt.Errorf("koto store: handle %q isn't one niwa mints", handle)
	}
	root := filepath.Join(hostdir.WorkspaceDir(home, workspaceRoot), KotoStoresDirName)
	s := KotoStore{Live: filepath.Join(root, handle, "live"), StoresRoot: root, KotoHome: kotoHome}
	return s, s.validate()
}

// DeveloperKotoHome is the koto home the developer's own koto uses: KOTO_HOME
// when getenv has it, and ~/.koto otherwise.
func DeveloperKotoHome(getenv func(string) string, home string) string {
	if v := getenv("KOTO_HOME"); v != "" && filepath.IsAbs(v) {
		return filepath.Clean(v)
	}
	return filepath.Join(home, ".koto")
}

func (s KotoStore) validate() error {
	for name, p := range map[string]string{"live": s.Live, "stores root": s.StoresRoot, "koto home": s.KotoHome} {
		if p == "" || !filepath.IsAbs(p) || filepath.Clean(p) != p {
			return fmt.Errorf("koto store: the %s path %q must be absolute and clean", name, p)
		}
	}
	if !withinDir(s.Live, s.StoresRoot) || s.Live == s.StoresRoot {
		return fmt.Errorf("koto store: %s isn't under %s", s.Live, s.StoresRoot)
	}
	return nil
}

// Dir is the handle's store directory, holding live/ and decided/.
func (s KotoStore) Dir() string { return filepath.Dir(s.Live) }

// Decided is the store's decided/ directory: the copy of live/ niwa watch
// decide records the decision and the answer in. The staged session's
// sandbox never names it, so nothing the session runs can write it.
func (s KotoStore) Decided() string { return filepath.Join(s.Dir(), "decided") }

// IsDeniedStoreName reports whether rel, a path relative to a store's live/
// directory, is one of KotoStoreDeniedNames or under one of its directories.
func IsDeniedStoreName(rel string) bool { return isDeniedStoreName(rel) }

// Create makes the store's directories, each private to the developer, and
// seeds live/ with koto's user config (KotoStoreSeedName). A missing ~/.niwa
// is created 0700 first; an existing one is left as it is.
func (s KotoStore) Create() error {
	niwaDir := filepath.Dir(filepath.Dir(s.StoresRoot))
	if err := os.MkdirAll(niwaDir, 0o700); err != nil {
		return fmt.Errorf("creating the koto store: %w", err)
	}
	for _, d := range []string{filepath.Dir(s.StoresRoot), s.StoresRoot, s.Dir(), s.Live} {
		if err := hostdir.EnsurePrivateDir(d); err != nil {
			return fmt.Errorf("creating the koto store: %w", err)
		}
	}
	if err := s.seedConfig(); err != nil {
		return fmt.Errorf("creating the koto store: %w", err)
	}
	return nil
}

// seedConfig writes kotoStoreSeed to live/config.toml, read-only, so the
// path exists before the sandbox is set up. The file is created, never
// opened through a link; one already there passes only when it is the seed.
func (s KotoStore) seedConfig() error {
	path := filepath.Join(s.Live, KotoStoreSeedName)
	fd, err := unix.Open(path, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o400)
	if errors.Is(err, unix.EEXIST) {
		if !isKotoStoreSeedFile(path) {
			return fmt.Errorf("%s is already there and isn't the config niwa seeds", path)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("seeding %s: %w", path, err)
	}
	f := os.NewFile(uintptr(fd), path)
	if _, err := f.Write(kotoStoreSeed); err != nil {
		_ = f.Close()
		return fmt.Errorf("seeding %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("seeding %s: %w", path, err)
	}
	return nil
}

// HasSeed reports whether live/ holds the config Create seeds, checked as
// isKotoStoreSeedFile checks it. It writes nothing. A store without it was
// staged by a niwa older than the seed, or its config.toml was changed: its
// session's koto can't read its config, and niwa never seeds an existing
// store after the fact, since a late seed would look like one written at
// staging.
func (s KotoStore) HasSeed() bool {
	return isKotoStoreSeedFile(filepath.Join(s.Live, KotoStoreSeedName))
}

// UnseededStoreReason says why a document session whose store fails HasSeed
// can't go on, and what clears it. Every such store was staged before
// niwa watch decide's settings check took its current form too, so decide
// refuses the session whatever its config holds: as staged-earlier, or as
// store-tampered when its settings changed since.
func (s KotoStore) UnseededStoreReason() string {
	// The store's directory is named for the session's handle.
	return "its koto store " + s.Live + " has no config seed, so it was staged by a niwa older than the seed and its session can't run koto or be decided; have a person run niwa watch discard " + filepath.Base(s.Dir()) + " from a terminal to clear it"
}

// isKotoStoreSeedFile reports whether path is the config Create seeds: a
// regular file with no other hard links, holding exactly kotoStoreSeed. The
// final component is never followed.
func isKotoStoreSeedFile(path string) bool {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return false
	}
	return seedMatches(os.NewFile(uintptr(fd), path))
}

// IsKotoStoreSeedAt reports whether the entry name in the directory open as
// dirfd, at rel relative to a store's live/ directory, is the config Create
// seeds, checked as isKotoStoreSeedFile checks it. A store copy uses it to
// leave the seed out rather than refuse it as a denied name; anything else
// under that name is still refused.
func IsKotoStoreSeedAt(dirfd int, name, rel string) bool {
	if rel != KotoStoreSeedName {
		return false
	}
	fd, err := unix.Openat(dirfd, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return false
	}
	return seedMatches(os.NewFile(uintptr(fd), name))
}

// seedMatches checks an open file against the seed and closes it.
func seedMatches(f *os.File) bool {
	defer f.Close()
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return false
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 || st.Size != int64(len(kotoStoreSeed)) {
		return false
	}
	buf := make([]byte, len(kotoStoreSeed)+1)
	n, _ := io.ReadFull(f, buf)
	return n == len(kotoStoreSeed) && bytes.Equal(buf[:n], kotoStoreSeed)
}

// Remove deletes the handle's store directory, live/ and decided/ with it.
// It is never called on a decided handle: the decision lives in decided/.
func (s KotoStore) Remove() error {
	return os.RemoveAll(s.Dir())
}

// RemoveLive deletes the store's live/ directory and nothing else, so a
// decided handle keeps its decided/ copy. niwa watch decide seals live/
// read-only once a decision is recorded, so the owner's write bits are put
// back on live/ and every directory under it first; links are never
// followed. A missing live/ is already removed and is no error.
func (s KotoStore) RemoveLive() error {
	if err := s.validate(); err != nil {
		return err
	}
	fi, err := os.Lstat(s.Live)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("removing %s: %w", s.Live, err)
	}
	if fi.Mode()&fs.ModeSymlink != 0 || !fi.IsDir() {
		// Not the directory Create made: remove the entry itself, never what
		// a link points at.
		if err := os.Remove(s.Live); err != nil {
			return fmt.Errorf("removing %s: %w", s.Live, err)
		}
		return nil
	}
	// A sealed directory can't be listed or emptied until its owner can
	// write and search it again, so each directory is opened up before the
	// walk descends into it.
	err = filepath.WalkDir(s.Live, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 || !d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return os.Chmod(path, info.Mode().Perm()|0o700)
	})
	if err != nil {
		return fmt.Errorf("restoring write access to %s: %w", s.Live, err)
	}
	if err := os.RemoveAll(s.Live); err != nil {
		return fmt.Errorf("removing %s: %w", s.Live, err)
	}
	return nil
}

// deniedPaths is KotoStoreDeniedNames under Live, without the directory
// marker.
func (s KotoStore) deniedPaths() []any {
	out := make([]any, 0, len(KotoStoreDeniedNames))
	for _, n := range KotoStoreDeniedNames {
		out = append(out, filepath.Join(s.Live, strings.TrimSuffix(n, "/")))
	}
	return out
}

// filesystemStanza is the sandbox's filesystem block for the store: Live is
// the one added write path, koto's trust and identity files in it and the
// instance's own .niwa/ (instanceStateDenyWrite) are write-denied, and the
// developer's koto home and every store but Live are read-denied.
func (s KotoStore) filesystemStanza(instancePath string) map[string]any {
	return map[string]any{
		"allowWrite": []any{s.Live},
		"denyWrite":  append(s.deniedPaths(), instanceStateDenyWrite(instancePath)...),
		"denyRead":   []any{s.KotoHome, s.StoresRoot},
		"allowRead":  []any{s.Live},
	}
}

// instanceStateDenyWrite is the instance's own .niwa directory, the one
// path inside the instance the sandbox refuses Bash: its instance.json
// holds the managed-file hashes the removal rule trusts, so a session that
// wrote it could make its own work pass as niwa's. The sandbox lets Bash
// write its working directory, the instance, so only a deny carves .niwa
// out. When the instance path goes through a symlink, the resolved
// directory is listed too, so the deny holds whichever spelling the sandbox
// compares. niwa writes .niwa from its own process, outside the sandbox.
func instanceStateDenyWrite(instancePath string) []any {
	out := []any{filepath.Join(instancePath, workspace.StateDir)}
	if real, err := filepath.EvalSymlinks(instancePath); err == nil && real != filepath.Clean(instancePath) {
		out = append(out, filepath.Join(real, workspace.StateDir))
	}
	return out
}

// reviewFilesystemStanza is a sandboxed review's filesystem block: no added
// write or read path, only the deny on the instance's .niwa/.
func reviewFilesystemStanza(instancePath string) map[string]any {
	return map[string]any{"denyWrite": instanceStateDenyWrite(instancePath)}
}

// verifyFilesystemStanza checks the sandbox's filesystem block: exactly
// reviewFilesystemStanza for a review, which holds no write path outside its
// instance, and exactly the store's for a document session. Both deny the
// instance's .niwa/ to Bash.
func verifyFilesystemStanza(got any, instancePath string, store *KotoStore) error {
	wantStanza, whose := reviewFilesystemStanza(instancePath), "a review's (only the instance's .niwa write-denied)"
	if store != nil {
		wantStanza, whose = store.filesystemStanza(instancePath), "the koto store's"
	}
	// Compare through JSON, so a document read back from disk and the one
	// built here agree on their types.
	want, _ := json.Marshal(wantStanza)
	have, err := json.Marshal(got)
	if err != nil {
		return fmt.Errorf("review settings check: sandbox.filesystem can't be read: %w", err)
	}
	var w, h any
	_ = json.Unmarshal(want, &w)
	_ = json.Unmarshal(have, &h)
	if !reflect.DeepEqual(w, h) {
		return fmt.Errorf("review settings check: sandbox.filesystem isn't %s (want %s, got %s)", whose, want, have)
	}
	return nil
}

// isDeniedStoreName reports whether rel, a path relative to a store's live/
// directory, is one of KotoStoreDeniedNames or under one of its directories.
// The comparison ignores case, as the instance settings check does.
func isDeniedStoreName(rel string) bool {
	if rel == "." || rel == "" {
		return false
	}
	first := strings.Split(rel, string(os.PathSeparator))[0]
	for _, n := range KotoStoreDeniedNames {
		name := strings.TrimSuffix(n, "/")
		if strings.ContainsAny(name, "*?[") {
			if ok, _ := filepath.Match(strings.ToLower(name), strings.ToLower(first)); ok {
				return true
			}
			continue
		}
		if strings.EqualFold(first, name) {
			return true
		}
	}
	return false
}

// classifyStoreWrite decides a write that classifyWrite found outside the
// instance against the store's live/ directory: inside it and on no denied
// name is writeInside; a denied name is writeStoreDenied; anywhere else under
// the stores root is writeStoreOther; a target it can't resolve is
// writeUnresolvable, one with other hard links writeHardLinked; anything else
// stays writeOutside.
//
// The stores root is taken as <root>/<handle>/live's grandparent, the layout
// NewKotoStore makes. The read guard gets the same root as --stores-root, so
// a layout change must move both.
//
// As in classifyWrite, the path as written and the resolved path
// are both checked, and a file with other hard links is refused. A ".." is
// judged in both spellings (bothSpellings): a denied name in either refuses,
// and the write is allowed only when every spelling lands in live/.
func classifyStoreWrite(target, live string) writeClass {
	spellings, err := bothSpellings(target)
	if err != nil {
		return writeUnresolvable
	}
	// The same ranking as classifyWrite (stricterWrite), except that a denied
	// name on any spelling is reported as writeStoreDenied, so its refusal
	// names koto's files rather than a generic hard deny.
	class := writeInside
	for _, s := range spellings {
		c := classifyCleanStoreWrite(s, live)
		if c == writeStoreDenied {
			return c
		}
		class = stricterWrite(class, c)
	}
	return class
}

// classifyCleanStoreWrite is classifyStoreWrite for one absolute, cleaned
// spelling of the target.
func classifyCleanStoreWrite(target, live string) writeClass {
	live = filepath.Clean(live)
	liveReal, ok := resolveDeepestExisting(live)
	if !ok {
		return writeUnresolvable
	}
	targetReal, ok := resolveDeepestExisting(target)
	if !ok {
		return writeUnresolvable
	}
	for _, pair := range [][2]string{{target, live}, {target, liveReal}, {targetReal, liveReal}} {
		if withinDir(pair[0], pair[1]) {
			rel, _ := filepath.Rel(pair[1], pair[0])
			if isDeniedStoreName(rel) {
				return writeStoreDenied
			}
		}
	}
	if !withinDir(targetReal, liveReal) || targetReal == liveReal {
		// Anywhere else under the stores root (this handle's decided/, another
		// handle's store, live/ itself) is a hard deny in both postures, never
		// an operator ask: decide trusts a decided/ that holds a decision, so a
		// write there would let the session approve its own draft. live/ sits
		// at <stores root>/<handle>/live.
		roots := filepath.Dir(filepath.Dir(live))
		rootsReal, ok := resolveDeepestExisting(roots)
		if !ok {
			return writeUnresolvable
		}
		// Compared without regard to case, as the read guard compares it, so
		// another spelling of decided/ on a case-insensitive volume is
		// refused too rather than falling to an outside ask.
		for _, pair := range [][2]string{{target, roots}, {targetReal, rootsReal}} {
			if withinFold(pair[0], pair[1]) {
				return writeStoreOther
			}
		}
		return writeOutside
	}
	if hasOtherHardLinks(targetReal) {
		return writeHardLinked
	}
	return writeInside
}

// ErrKotoVersion is returned when the installed koto is outside the range
// KotoStoreDeniedNames was written for, or its version can't be read.
var ErrKotoVersion = errors.New("koto version outside the supported range")

// kotoVersionLine matches `koto 0.49.0 (...)`.
var kotoVersionLine = regexp.MustCompile(`^koto (\d+)\.(\d+)\.(\d+)(?:[-+ ]|$)`)

// KotoVersionFunc reads the installed koto's version line. A package
// variable so tests can stand in for koto.
var KotoVersionFunc = func(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "koto", "version").Output()
	return strings.TrimSpace(string(out)), err
}

// CheckKotoVersion refuses an installed koto outside [KotoMinVersion,
// KotoMaxVersion). The error names the installed version and the range.
func CheckKotoVersion(ctx context.Context) error {
	line, err := KotoVersionFunc(ctx)
	if err != nil {
		return fmt.Errorf("%w: couldn't read the installed koto's version (%v); a document session needs koto >= %s and < %s", ErrKotoVersion, err, KotoMinVersion, KotoMaxVersion)
	}
	installed, ok := parseVersion(line)
	if !ok {
		return fmt.Errorf("%w: couldn't read the installed koto's version from %q; a document session needs koto >= %s and < %s", ErrKotoVersion, SanitizeErrorLine(line), KotoMinVersion, KotoMaxVersion)
	}
	lo, _ := parseVersion("koto " + KotoMinVersion)
	hi, _ := parseVersion("koto " + KotoMaxVersion)
	if compareVersion(installed, lo) < 0 || compareVersion(installed, hi) >= 0 {
		return fmt.Errorf("%w: installed koto is %d.%d.%d; a document session needs koto >= %s and < %s, the versions its store's deny list was written for", ErrKotoVersion, installed[0], installed[1], installed[2], KotoMinVersion, KotoMaxVersion)
	}
	return nil
}

// KotoReviewNeedMinVersion is the oldest koto a review's need can be raised
// with: the first release whose wait takes --ended-by-host. On an older koto,
// or none, a finished review reads NeedUnavailable with
// NeedReasonKotoVersion, and niwa makes no other koto call for it.
const KotoReviewNeedMinVersion = "0.56.0"

// KotoMeetsReviewNeedVersion reports whether the installed koto is at least
// KotoReviewNeedMinVersion. A koto that's missing, or whose version can't be
// read, doesn't.
func KotoMeetsReviewNeedVersion(ctx context.Context) bool {
	line, err := KotoVersionFunc(ctx)
	if err != nil {
		return false
	}
	installed, ok := parseVersion(line)
	if !ok {
		return false
	}
	floor, _ := parseVersion("koto " + KotoReviewNeedMinVersion)
	return compareVersion(installed, floor) >= 0
}

func parseVersion(line string) ([3]int, bool) {
	m := kotoVersionLine.FindStringSubmatch(strings.TrimSpace(line))
	if m == nil {
		return [3]int{}, false
	}
	var v [3]int
	for i := 0; i < 3; i++ {
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return [3]int{}, false
		}
		v[i] = n
	}
	return v, true
}

func compareVersion(a, b [3]int) int {
	for i := 0; i < 3; i++ {
		if a[i] != b[i] {
			if a[i] < b[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}
