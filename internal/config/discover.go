package config

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/tsukumogami/niwa/internal/testfault"
)

const (
	// ConfigDir is the directory name where workspace config lives.
	ConfigDir = ".niwa"
	// ConfigFile is the workspace config filename.
	ConfigFile = "workspace.toml"

	// discoverPrevCheckMark is the testfault label checked after Discover
	// finds no config in a directory and before it looks for .niwa.prev there,
	// so a test can finish a swap between the two looks.
	discoverPrevCheckMark = "discover-prev-check"
)

// Discover walks up from startDir looking for .niwa/workspace.toml.
// It returns the absolute path to the config file and the config directory.
//
// Inside an instance it binds the instance's own workspace: every directory
// within the instance is passed over, so a repository checkout there (a
// group clone, a .niwa/worktrees checkout, or any directory below one) whose
// source carries a .niwa/workspace.toml is never taken as the workspace.
// Outside every instance the innermost .niwa/workspace.toml wins, as before.
// A directory that reaches an instance through a link the walk doesn't see
// is refused (LinkedInstanceError).
//
// A config dir an interrupted refresh left aside is put back, and a line on
// standard error says so. DiscoverTo says it elsewhere, and DiscoverReadOnly
// only looks. Where .niwa is there without a workspace.toml and .niwa.prev holds
// one, neither is moved, and the walk fails with ErrConfigAside.
func Discover(startDir string) (configPath string, configDir string, err error) {
	return DiscoverTo(os.Stderr, startDir)
}

// DiscoverTo is Discover with its one notice written to notices.
func DiscoverTo(notices io.Writer, startDir string) (configPath string, configDir string, err error) {
	return discover(startDir, func(dir string) (bool, error) { return restoreWorkspaceConfigDir(notices, dir) })
}

// ErrConfigAside: a refresh, running or interrupted, has moved the config dir
// aside, and it stays there: DiscoverReadOnly puts nothing back, and with
// another .niwa in its place nothing else does either (ConfigAsideError).
var ErrConfigAside = errors.New("a refresh has moved the workspace's configuration aside")

// DiscoverReadOnly is Discover for a caller that may change nothing, print
// nothing and wait for no lock. Where Discover would put a config dir back, it
// fails with ErrConfigAside. It doesn't name the copy in .niwa.prev: the config
// dir also holds the workspace's state, the overlay it uses among it, and a
// reader of that state takes a missing file for nothing recorded.
func DiscoverReadOnly(startDir string) (configPath string, configDir string, err error) {
	return discover(startDir, func(dir string) (bool, error) {
		if err := testfault.Maybe(discoverPrevCheckMark); err != nil {
			return false, err
		}
		if _, err := os.Stat(filepath.Join(dir, ConfigDir+PrevSuffix, ConfigFile)); err == nil {
			return false, fmt.Errorf("%s: %w", dir, ErrConfigAside)
		}
		// A refresh may have finished between the two looks, so .niwa is
		// looked for again.
		_, err := os.Stat(filepath.Join(dir, ConfigDir, ConfigFile))
		return err == nil, nil
	})
}

// discover is the walk of Discover, DiscoverTo and DiscoverReadOnly. aside is
// asked in a directory where .niwa/workspace.toml wasn't found, and reports
// whether it is there after all.
func discover(startDir string, aside func(dir string) (bool, error)) (configPath string, configDir string, err error) {
	dir, err := filepath.Abs(startDir)
	if err != nil {
		return "", "", fmt.Errorf("resolving start directory: %w", err)
	}
	if err := LinkedInstanceError(dir); err != nil {
		return "", "", err
	}
	instance := EnclosingInstance(dir)

	for {
		if instance != "" && pathWithin(dir, instance) {
			dir = filepath.Dir(dir)
			continue
		}
		candidate := filepath.Join(dir, ConfigDir, ConfigFile)
		if _, err := os.Stat(candidate); err == nil {
			return candidate, filepath.Join(dir, ConfigDir), nil
		}
		if found, err := aside(dir); err != nil {
			return "", "", err
		} else if found {
			return candidate, filepath.Join(dir, ConfigDir), nil
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}

	return "", "", fmt.Errorf("no %s/%s found in any parent of %s", ConfigDir, ConfigFile, startDir)
}

// instanceStateFile is the marker an instance holds at .niwa/instance.json.
// It mirrors workspace.StateFile, which this package can't import.
const instanceStateFile = "instance.json"

// EnclosingInstance returns the outermost instance directory dir lies in or
// is, or "" when it lies in none. An instance is a directory with a valid
// name, holding .niwa/instance.json and no .niwa/workspace.toml, directly
// under a directory holding .niwa/workspace.toml (or the .niwa.prev an
// interrupted refresh leaves). The outermost wins, so markers a repository
// checkout inside the instance carries never shadow the instance itself.
//
// It walks dir as spelled, with stat calls only, so a symlink in dir is not
// resolved. The gate's workspace.FindInstance applies the same rule to the
// resolved path, with one exception: it accepts a root holding
// .niwa/workspace.toml only, not the .niwa.prev an interrupted refresh
// leaves, so it finds no instance under such a root until the refresh
// finishes. LinkedInstanceError refuses a directory where the two walks
// would disagree on symlinks.
func EnclosingInstance(dir string) string {
	found := ""
	for d := filepath.Clean(dir); ; {
		parent := filepath.Dir(d)
		if parent == d {
			return found
		}
		if isInstanceUnder(parent, d) {
			found = d
		}
		d = parent
	}
}

// LinkedInstanceError returns an error when dir, an absolute and clean path, reaches
// an instance through a symlink in a way the walk of dir as spelled doesn't
// see: its resolved path lies in an instance, and either dir as spelled lies
// in none, or the instance it lies in, or that instance's workspace root,
// resolves somewhere else. Binding such a directory would take one
// workspace's configuration for another workspace's instance, so discovery
// refuses it. A root or an instance spelled through a link to the real one
// passes, and so does a link inside an instance that points out of every
// instance. A dir symlinks can't resolve all the way (a tail that doesn't
// exist yet, or a dangling link) is judged by its deepest ancestor that
// resolves, with the rest appended as spelled.
func LinkedInstanceError(dir string) error {
	real := EnclosingInstance(resolveExisting(filepath.Clean(dir)))
	if real == "" {
		return nil
	}
	spelled := EnclosingInstance(dir)
	if spelled != "" {
		inst, err1 := filepath.EvalSymlinks(spelled)
		root, err2 := filepath.EvalSymlinks(filepath.Dir(spelled))
		if err1 == nil && err2 == nil && inst == real && root == filepath.Dir(real) {
			return nil
		}
	}
	return fmt.Errorf("%s reaches instance %s through a link; run from its real path", dir, real)
}

// resolveExisting resolves the symlinks of p's deepest ancestor (p itself
// included) that resolves, and appends the rest of p as spelled. When no
// ancestor resolves it returns p.
func resolveExisting(p string) string {
	var tail []string
	for d := p; ; {
		if r, err := filepath.EvalSymlinks(d); err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				r = filepath.Join(r, tail[i])
			}
			return r
		}
		parent := filepath.Dir(d)
		if parent == d {
			return p
		}
		tail = append(tail, filepath.Base(d))
		d = parent
	}
}

func isInstanceUnder(root, dir string) bool {
	if !validInstanceName(filepath.Base(dir)) {
		return false
	}
	if !isRegular(filepath.Join(root, ConfigDir, ConfigFile)) &&
		!isRegular(filepath.Join(root, ConfigDir+PrevSuffix, ConfigFile)) {
		return false
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return false
	}
	if _, err := os.Stat(filepath.Join(dir, ConfigDir, instanceStateFile)); err != nil {
		return false
	}
	_, err := os.Stat(filepath.Join(dir, ConfigDir, ConfigFile))
	return err != nil
}

func isRegular(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.Mode().IsRegular()
}

// validInstanceName mirrors workspace.ValidName: no control or format
// characters and no line or paragraph separators.
func validInstanceName(name string) bool {
	for _, r := range name {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) {
			return false
		}
	}
	return true
}

// pathWithin reports whether p is dir or lies below it.
func pathWithin(p, dir string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// restoreWorkspaceConfigDir puts back dir's config dir when a refresh died
// between the swap's two renames, leaving only .niwa.prev. Every command
// starts by discovering the workspace, so without this the workspace would
// look gone until someone renamed the directory by hand. It acts only when
// .niwa.prev holds a workspace config, and reports whether .niwa now does.
//
// A restore that fails is an error rather than a reason to keep walking up:
// this directory is the workspace, and walking on could bind an enclosing
// workspace instead or report none. The one failure that isn't is a refresh
// finishing its own swap first, which leaves .niwa in place.
//
// A refresh in another process looks exactly like a dead one between its two
// renames, so the restore takes the workspace's snapshot lock first and looks
// again under it. A refresh that finished while we waited has put .niwa back,
// and there's nothing to restore.
//
// With a .niwa in place that has no workspace config, the restore moves
// nothing, and the walk stops with ConfigAsideError for the same reason a
// failed restore does.
func restoreWorkspaceConfigDir(notices io.Writer, dir string) (bool, error) {
	if err := testfault.Maybe(discoverPrevCheckMark); err != nil {
		return false, err
	}
	configDir := filepath.Join(dir, ConfigDir)
	if _, err := os.Stat(filepath.Join(dir, ConfigDir+PrevSuffix, ConfigFile)); err != nil {
		return configAfterSnapshotSwap(configDir)
	}
	release, err := AcquireSnapshotLock(configDir)
	if err != nil {
		return false, fmt.Errorf("%s is missing and %s%s, left by an interrupted config refresh, could not be put back: %w",
			configDir, configDir, PrevSuffix, err)
	}
	defer release()
	if _, err := os.Stat(filepath.Join(configDir, ConfigFile)); err == nil {
		return true, nil
	}
	restored, err := RestoreInterruptedSwap(configDir)
	if restored {
		ReportRestoredSwap(notices, configDir)
		return true, nil
	}
	// Not restored, with or without an error: a refresh may have finished its
	// own swap since the caller's stat, which leaves the workspace in place.
	if _, statErr := os.Stat(filepath.Join(configDir, ConfigFile)); statErr == nil {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("%s is missing and %s%s, left by an interrupted config refresh, could not be put back: %w",
			configDir, configDir, PrevSuffix, err)
	}
	return false, ConfigAsideError(configDir)
}

// configAfterSnapshotSwap reports whether configDir holds a workspace config
// once any refresh holding its snapshot lock lets go. The caller found neither
// .niwa nor .niwa.prev, and a refresh that finished its swap and removed its
// .prev between those two looks leaves exactly that. Without a lock file
// beside configDir no refresh has ever run there, so it reports false without
// waiting and never creates a lock file.
func configAfterSnapshotSwap(configDir string) (bool, error) {
	if _, err := os.Lstat(SnapshotLockPath(configDir)); err != nil {
		return false, nil
	}
	release, err := AcquireSnapshotLock(configDir)
	if err != nil {
		return false, fmt.Errorf("%s is missing and its config lock could not be taken to look again: %w", configDir, err)
	}
	release()
	if _, err := os.Stat(filepath.Join(configDir, ConfigFile)); err == nil {
		return true, nil
	}
	return false, nil
}

// MarkerSet describes which marker files a probe should look for at the
// source-root level of a config source. A MarkerSet is paired with a "found"
// MarkerSet (passed to RankDecider) whose fields are non-empty only for
// markers actually observed by the probe.
//
// The convention is: Rank1Dir + Rank1File together name the rank-1 marker
// (e.g., ".niwa" + "workspace.toml" → ".niwa/workspace.toml"); Rank2Path
// names the rank-2 marker at the source root (e.g., "workspace.toml").
//
// Empty Rank1Dir / Rank1File / Rank2Path in the "found" set means "the probe
// did not observe this marker." Empty directories — for example, a `.niwa/`
// dir that exists at the source root but contains no `workspace.toml` —
// MUST NOT cause HasRank1 to return true (PRD R6 / AC-D8).
type MarkerSet struct {
	Rank1Dir  string
	Rank1File string
	Rank2Path string
}

// HasRank1 reports whether the rank-1 marker was observed at the source
// root. A non-empty Rank1Dir AND a non-empty Rank1File together signal
// that the probe found `<Rank1Dir>/<Rank1File>`. An empty Rank1File means
// the probe saw the directory but not the marker file inside it; in that
// case HasRank1 returns false (PRD R6).
func (m MarkerSet) HasRank1() bool {
	return m.Rank1Dir != "" && m.Rank1File != ""
}

// HasRank2 reports whether the rank-2 marker was observed at the source
// root. Non-empty Rank2Path signals that the probe found that file at
// the root.
func (m MarkerSet) HasRank2() bool {
	return m.Rank2Path != ""
}

// DeprecationNotice is the value RankDecider returns alongside a successful
// rank-2 resolution. Callers route it through the workspace disclosure
// helper (EmitRank2Notice in internal/workspace/disclosure.go) so that the
// one-time stderr notice fires once per workspace per artifact (PRD R14).
//
// Rank is set to 2 today; the field is intentionally typed as int so future
// ranks (if any are reintroduced) can reuse the same shape without an enum
// migration.
type DeprecationNotice struct {
	Rank    int
	Markers MarkerSet
}

// OverlayConfigFile is the workspace overlay config filename.
const OverlayConfigFile = "workspace-overlay.toml"

// TeamConfigMarkerSet returns the marker set used to probe the team config
// source (the workspace's `--from` slug). Rank-1 is `.niwa/workspace.toml`;
// rank-2 is root `workspace.toml`.
func TeamConfigMarkerSet() MarkerSet {
	return MarkerSet{
		Rank1Dir:  ConfigDir,
		Rank1File: ConfigFile,
		Rank2Path: ConfigFile,
	}
}

// OverlayMarkerSet returns the marker set used to probe the auto-discovered
// workspace overlay source. Rank-1 is `.niwa/workspace-overlay.toml`;
// rank-2 is root `workspace-overlay.toml`.
func OverlayMarkerSet() MarkerSet {
	return MarkerSet{
		Rank1Dir:  ConfigDir,
		Rank1File: OverlayConfigFile,
		Rank2Path: OverlayConfigFile,
	}
}

// AmbiguousMarkersError is returned by RankDecider for the documented
// ambiguity cases (PRD R3). It carries the markers found and the markers
// expected so callers can render a user-actionable diagnostic listing both
// files.
type AmbiguousMarkersError struct {
	Found   MarkerSet
	Markers MarkerSet
}

func (e *AmbiguousMarkersError) Error() string {
	// PRD R28: include the source-resolution escape-hatch substrings
	// (`--from` and `:`) so users can self-recover by pinning an
	// explicit subpath.
	return fmt.Sprintf("ambiguous niwa config: found both %s/%s and %s at source root. "+
		"To resolve, either remove one marker from the source, or pin an explicit subpath via "+
		"`--from <owner>/<repo>:<subpath>` (e.g. `--from owner/repo:%s`).",
		e.Markers.Rank1Dir, e.Markers.Rank1File, e.Markers.Rank2Path, e.Markers.Rank1Dir)
}

// NoMarkerError is returned by RankDecider when neither rank-1 nor rank-2
// is found (PRD R4), and also when only rank-2 is found in a deployment
// where rank-2 acceptance has been turned off (forward-compat for the
// PRD-config-source-discovery R15 hard-removal release).
type NoMarkerError struct {
	Markers MarkerSet
}

func (e *NoMarkerError) Error() string {
	// PRD R28: include the source-resolution escape-hatch substrings
	// (`--from` and `:`) so users can self-recover by pinning an
	// explicit subpath against an alternate location.
	return fmt.Sprintf("no niwa config found: probed %s/%s and %s at source root. "+
		"If the config lives elsewhere in the repo, pin an explicit subpath via "+
		"`--from <owner>/<repo>:<subpath>`.",
		e.Markers.Rank1Dir, e.Markers.Rank1File, e.Markers.Rank2Path)
}

// rankTwoAcceptedTestHook lets tests exercise the forward-compat path
// where the rank-2 deprecated branch is removed. Production code MUST
// leave this nil; in that case the BEGIN/END-bracketed constant below
// wins. Tests set the hook to point at `false` to verify that rank-2
// resolution surfaces as a no-marker error when the guard is off.
//
// This hook stays unexported so callers can't accidentally bypass the
// production constant. The follow-up release that removes rank-2 deletes
// both the hook and the bracketed branch below.
var rankTwoAcceptedTestHook *bool

// RankDecider resolves the probe's findings to a resolved subpath and an
// optional deprecation notice. It implements PRD R3 / R4 / R13:
//
//   - both ranks found at the same source root: AmbiguousMarkersError
//     (PRD R3 / AC-D5). The user must remove one marker or pass an
//     explicit subpath via the slug.
//   - rank-1 found (alone): returns (Rank1Dir, nil, nil).
//   - rank-2 found (alone) AND rank-2 still accepted: returns
//     ("", &DeprecationNotice{...}, nil).
//   - neither rank found: NoMarkerError (PRD R4).
//   - only rank-2 found AND rank-2 acceptance turned off: NoMarkerError
//     (forward-compat for the deprecated-branch removal in
//     PRD-config-source-discovery R15).
//
// RankDecider is pure: it performs no I/O, reads no globals other than the
// test hook above, and modifies no state.
func RankDecider(found, markers MarkerSet) (subpath string, notice *DeprecationNotice, err error) {
	// PRD R3 / AC-D5: both markers at the same source root are
	// unconditionally ambiguous; the user must disambiguate.
	if found.HasRank1() && found.HasRank2() {
		return "", nil, &AmbiguousMarkersError{Found: found, Markers: markers}
	}

	if found.HasRank1() {
		return markers.Rank1Dir, nil, nil
	}

	// BEGIN rank-2 deprecated branch — remove in the follow-up release
	// that hard-removes rank-2 discovery per PRD-config-source-discovery R15.
	const rankTwoAccepted = true
	accepted := rankTwoAccepted
	if rankTwoAcceptedTestHook != nil {
		accepted = *rankTwoAcceptedTestHook
	}
	if accepted && found.HasRank2() {
		return "", &DeprecationNotice{Rank: 2, Markers: markers}, nil
	}
	// END rank-2 deprecated branch — PRD-config-source-discovery R15

	return "", nil, &NoMarkerError{Markers: markers}
}

// IsAmbiguousMarkers reports whether err is an *AmbiguousMarkersError.
// Provided so callers can branch on the diagnostic without depending on
// the concrete error type.
func IsAmbiguousMarkers(err error) bool {
	var target *AmbiguousMarkersError
	return errors.As(err, &target)
}

// IsNoMarker reports whether err is a *NoMarkerError.
func IsNoMarker(err error) bool {
	var target *NoMarkerError
	return errors.As(err, &target)
}
