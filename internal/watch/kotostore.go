package watch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

// KotoStoresDirName is the directory under a workspace's host directory
// (~/.niwa/w-<key>/) that holds one koto store per staged document session.
const KotoStoresDirName = "watch-koto"

// KotoStoreDeniedNames are koto's trust and identity files, as koto 0.49
// keeps them at the top of its home. A staged document session may write its
// store's live/ directory but none of these inside it: with them it could
// trust a template of its own or sign an answer to its own question. A name
// ending in "/" is a directory, denied with everything under it; ".host-id.*"
// is a glob over the files koto writes beside host-id.
var KotoStoreDeniedNames = []string{"config.toml", "trust.toml", "owner/", "host-id", ".host-id.*", "prompt-uses/"}

// The koto versions KotoStoreDeniedNames was written for: from
// KotoMinVersion up to, and not including, KotoMaxVersion. Staging refuses an
// installed koto outside the range, since a koto that keeps its trust or
// identity somewhere new would leave that file writable.
const (
	KotoMinVersion = "0.49.0"
	KotoMaxVersion = "0.50.0"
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

// Create makes the store's directories, each private to the developer. A
// missing ~/.niwa is created 0700 first; an existing one is left as it is.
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
	return nil
}

// Remove deletes the handle's store directory, live/ and decided/ with it.
func (s KotoStore) Remove() error {
	return os.RemoveAll(s.Dir())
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
// the one added write path, koto's trust and identity files in it are
// write-denied, and the developer's koto home and every store but Live are
// read-denied.
func (s KotoStore) filesystemStanza() map[string]any {
	return map[string]any{
		"allowWrite": []any{s.Live},
		"denyWrite":  s.deniedPaths(),
		"denyRead":   []any{s.KotoHome, s.StoresRoot},
		"allowRead":  []any{s.Live},
	}
}

// verifyFilesystemStanza checks the sandbox's filesystem block: absent for a
// review, and exactly the store's for a document session.
func verifyFilesystemStanza(got any, store *KotoStore) error {
	if store == nil {
		if got != nil {
			return fmt.Errorf("review settings check: sandbox.filesystem is set; a review session holds no write path outside its instance")
		}
		return nil
	}
	// Compare through JSON, so a document read back from disk and the one
	// built here agree on their types.
	want, _ := json.Marshal(store.filesystemStanza())
	have, err := json.Marshal(got)
	if err != nil {
		return fmt.Errorf("review settings check: sandbox.filesystem can't be read: %w", err)
	}
	var w, h any
	_ = json.Unmarshal(want, &w)
	_ = json.Unmarshal(have, &h)
	if !reflect.DeepEqual(w, h) {
		return fmt.Errorf("review settings check: sandbox.filesystem isn't the koto store's (want %s, got %s)", want, have)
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
// name is writeInside; a denied name is writeStoreDenied; anything else stays
// writeOutside. As in classifyWrite, the path as written and the resolved path
// are both checked, and a file with other hard links is refused.
func classifyStoreWrite(target, live string) writeClass {
	target = filepath.Clean(target)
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
