package workspace

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/tsukumogami/niwa/internal/claudetrust"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/mounts"
	"github.com/tsukumogami/niwa/internal/pluginrecord"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/reviewhead"
	"github.com/tsukumogami/niwa/internal/stagedremove"
	"github.com/tsukumogami/niwa/internal/wake"
)

// ResolveInstanceTarget determines the absolute path of the target instance
// for a destroy operation.
//
// If nameArg is non-empty, the workspace root is discovered from cwd, all
// instances are enumerated, and the one whose InstanceName matches nameArg is
// returned. If nameArg is empty, the instance containing cwd is returned via
// DiscoverInstance.
func ResolveInstanceTarget(cwd, nameArg string) (string, error) {
	if nameArg != "" {
		return resolveInstanceByName(cwd, nameArg)
	}

	dir, err := DiscoverInstance(cwd)
	if err != nil {
		return "", fmt.Errorf("resolving current instance: %w", err)
	}
	return dir, nil
}

// resolveInstanceByName finds an instance by its InstanceName within the
// workspace discovered from cwd.
func resolveInstanceByName(cwd, name string) (string, error) {
	_, configDir, err := config.Discover(cwd)
	if err != nil {
		return "", fmt.Errorf("finding workspace root: %w", err)
	}

	workspaceRoot := filepath.Dir(configDir)
	instances, err := EnumerateInstances(workspaceRoot)
	if err != nil {
		return "", fmt.Errorf("enumerating instances: %w", err)
	}

	for _, dir := range instances {
		state, loadErr := LoadState(dir)
		if loadErr != nil {
			continue
		}
		if state.InstanceName == name {
			return dir, nil
		}
	}
	// A directory holding only an empty .niwa/ has no marker to match: a
	// removal stopped at its last steps. It is found by its base name.
	if left, lerr := EnumerateLeftovers(workspaceRoot); lerr == nil {
		for _, dir := range left {
			if filepath.Base(dir) == name {
				return dir, nil
			}
		}
	}

	// Build list of available names for the error message.
	var available []string
	for _, dir := range instances {
		state, loadErr := LoadState(dir)
		if loadErr != nil {
			continue
		}
		available = append(available, state.InstanceName)
	}

	if len(available) == 0 {
		return "", fmt.Errorf("instance %q not found: no instances exist in workspace", name)
	}
	return "", fmt.Errorf("instance %q not found, available instances: %s", name, strings.Join(available, ", "))
}

// ValidateInstanceDir checks that dir is a valid instance directory suitable
// for destruction. It verifies that .niwa/instance.json exists (confirming it
// is an instance) and that .niwa/workspace.toml does NOT exist (confirming it
// is not a workspace root). A .niwa.prev beside .niwa marks a workspace root
// too, whose workspace.toml may be in there, and gives config.ErrConfigAside.
//
// A directory holding only an empty .niwa/ is a half-removed leftover and
// is accepted too (IsLeftoverShape); the caller's instance lock stands in
// for the lock test the enumerator makes. .niwa/ and instance.json are
// read with Lstat: a symlink at either is refused, never followed.
func ValidateInstanceDir(dir string) error {
	instancePath := filepath.Join(dir, StateDir, StateFile)
	if info, err := os.Lstat(filepath.Join(dir, StateDir)); err == nil && info.Mode()&fs.ModeSymlink != 0 {
		return fmt.Errorf("not an instance directory: %s is a symlink, which niwa won't follow", filepath.Join(dir, StateDir))
	}
	info, err := os.Lstat(instancePath)
	if err != nil {
		if IsLeftoverShape(dir) {
			return nil
		}
		return fmt.Errorf("not an instance directory: %s does not exist", instancePath)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("not an instance directory: %s is not a regular file, and niwa won't follow a link", instancePath)
	}

	workspacePath := filepath.Join(dir, config.ConfigDir, config.ConfigFile)
	if _, err := os.Stat(workspacePath); err == nil {
		return fmt.Errorf("refusing to destroy workspace root: %s exists", workspacePath)
	}

	// No instance has a .niwa.prev: only a workspace root's .niwa is refreshed.
	return config.ConfigAsideError(filepath.Join(dir, StateDir))
}

// destroyOptions holds the resolved configuration for a destroy operation.
type destroyOptions struct {
	// reporter, when set, receives plugin-record prune output and Claude
	// trust withdrawal warnings. nil is silent.
	reporter *Reporter

	// pluginRecordBaseDir overrides the home directory used to locate Claude
	// Code's plugin registry. Empty means the real ~/.claude. It exists for
	// tests, which point the prune at a t.TempDir.
	pluginRecordBaseDir string
}

// DestroyOption configures a DestroyInstance call.
type DestroyOption func(*destroyOptions)

// WithDestroyReporter routes plugin-record prune output and Claude trust
// withdrawal warnings through reporter so a removal or a skip is never silent.
func WithDestroyReporter(r *Reporter) DestroyOption {
	return func(o *destroyOptions) { o.reporter = r }
}

// WithPluginRecordBaseDir overrides the home directory used to locate the Claude
// Code plugin registry. It exists for tests.
func WithPluginRecordBaseDir(dir string) DestroyOption {
	return func(o *destroyOptions) { o.pluginRecordBaseDir = dir }
}

// RemovalStartedError is a destroy whose removal of the directory began and
// failed part way: some of the instance may be gone. Every other error
// Remove returns comes before anything in the directory is deleted.
type RemovalStartedError struct {
	// Step names what was being removed when it stopped: a top-level entry
	// or clone by its path, "the contents of .niwa/", "instance.json" or
	// "the instance directory". Empty when the caller didn't say.
	Step string
	Err  error
}

func (e *RemovalStartedError) Error() string {
	if e.Step != "" {
		return fmt.Sprintf("removing instance directory, at %s: %v", e.Step, e.Err)
	}
	return fmt.Sprintf("removing instance directory: %v", e.Err)
}

func (e *RemovalStartedError) Unwrap() error { return e.Err }

// DestroyInstance validates that dir is a proper instance directory directly
// under workspaceRoot, prunes the Claude Code plugin records owned by that
// instance root, withdraws the Claude trust grant its state records, and then
// removes the directory entirely.
//
// dir must be a real directory, never a symlink, and its parent, resolved,
// must be workspaceRoot, resolved: anything else is refused with an error
// and nothing is deleted. A caller passes the root it resolved for the
// command, never one derived from dir.
//
// The prune and the withdrawal run BEFORE os.RemoveAll so both match against
// an instance root that still exists, making ownership unambiguous. Both are
// fail-safe: a missing or malformed registry or config file is reported and
// ignored, never failing the teardown (a file niwa does not own must not block
// a destroy the user asked for).
func DestroyInstance(workspaceRoot, dir string, opts ...DestroyOption) error {
	p, err := PrepareDestroy(workspaceRoot, dir, opts...)
	if err != nil {
		return err
	}
	// Before the marker is written: a refusal leaves the instance as it was.
	if err := refuseMounted(dir); err != nil {
		return err
	}
	// A removal marks the marker removing before it deletes anything, so a
	// stop leaves a directory listed as half-removed. A route that already
	// flipped (beginRemoval) finds it so. A directory with no marker (an
	// empty .niwa/ left by a removal) has nothing to flip.
	// A marker that can't be read can't be flipped; the commands refuse such
	// a directory before they get here, so a caller that gets here anyway
	// has asked for the removal, which goes on in the same order.
	if _, statErr := os.Lstat(statePath(dir)); statErr == nil {
		if _, err := LoadState(dir); err == nil {
			if _, err := MarkRemoving(dir); err != nil {
				return fmt.Errorf("marking %s as being removed: %w", filepath.Base(dir), err)
			}
		}
	}
	return p.Remove(dir)
}

// DestroyPlan is a destroy checked and resolved while the instance is still
// whole, before the first deletion. The plugin-record prune and the Claude
// trust withdrawal key on the instance's path: the records and grants name
// it. Every trust key that needs the path to exist is resolved here, before
// anything is removed.
type DestroyPlan struct {
	root  string
	dir   string
	info  fs.FileInfo
	o     destroyOptions
	trust trustWithdrawal
	// hookNiwa is InstanceState.HookNiwa, read here because the state file is
	// gone by the time the link is removed.
	hookNiwa bool
}

// PrepareDestroy checks dir as DestroyInstance does (a real directory,
// never a symlink, directly under the resolved workspaceRoot, holding an
// instance and not a workspace root) and resolves the trust keys its
// withdrawal needs. It changes nothing.
func PrepareDestroy(workspaceRoot, dir string, opts ...DestroyOption) (*DestroyPlan, error) {
	info, err := checkInstancePlace(workspaceRoot, dir)
	if err != nil {
		return nil, err
	}
	if err := ValidateInstanceDir(dir); err != nil {
		return nil, err
	}
	var o destroyOptions
	for _, opt := range opts {
		opt(&o)
	}
	state, err := LoadState(dir)
	return &DestroyPlan{
		root:     workspaceRoot,
		dir:      dir,
		info:     info,
		o:        o,
		trust:    resolveClaudeTrust(dir),
		hookNiwa: err == nil && state.HookNiwa,
	}, nil
}

// refuseMounted is the refusal to remove dir while something is mounted in it
// or while the mounts can't be read. It wraps mounts.Under's error.
func refuseMounted(dir string) error {
	if err := mounts.Under(dir); err != nil {
		return fmt.Errorf("refusing to remove %s: %w", dir, err)
	}
	return nil
}

// Dir is the instance's own path, the one the plan was prepared on.
func (p *DestroyPlan) Dir() string { return p.dir }

// Root is the workspace root the plan checked the instance against.
func (p *DestroyPlan) Root() string { return p.root }

// Remove prunes the plugin records and withdraws the trust grants the plan
// resolved for the instance's original path, then removes the directory at
// at: the instance's own path, which is the only path the pass passes now.
// at must be a real directory directly under the workspace root, still holding an
// instance, and the same directory the plan checked (the same device and
// inode), with nothing mounted in it; anything else is refused and nothing is
// deleted.
func (p *DestroyPlan) Remove(at string) error {
	if filepath.Clean(at) != filepath.Clean(p.dir) {
		if err := realDirIn(p.root, at); err != nil {
			return fmt.Errorf("refusing to destroy: %w", err)
		}
	}
	info, err := checkInstancePlace(p.root, at)
	if err != nil {
		return err
	}
	if !os.SameFile(info, p.info) {
		return fmt.Errorf("refusing to destroy %s: it is not the directory that was checked", at)
	}
	// Read before the validation: what arrives in a half-removed directory after
	// this look makes the validation refuse it, or its removal stop.
	leftover := IsLeftoverShape(at)
	if err := ValidateInstanceDir(at); err != nil {
		return err
	}
	if err := refuseMounted(at); err != nil {
		return err
	}

	// Prune the records and withdraw the trust grant this instance owns
	// before removing the directory. An instance prepared under
	// leave_user_config gets neither.
	p.trust.pruneRecords(p.dir, p.o.reporter, p.o.pluginRecordBaseDir)
	p.trust.apply(p.o.reporter)

	remove := removeInOrder
	if leftover {
		remove = removeLeftover
	}
	if err := remove(at); err != nil {
		return err
	}
	removeInstanceLedger(p.root, p.dir, p.o.reporter)
	removeInstanceReleases(p.root, p.dir, p.o.reporter)
	removeInstanceWakeRecords(p.root, p.dir, p.o.reporter)
	if p.hookNiwa {
		removeInstanceHookNiwa(p.root, p.dir, p.o.reporter)
	}
	return nil
}

// removeLeftover removes a half-removed directory: the empty .niwa/ and then the
// directory, each only while it is an empty directory. What arrived since the look
// at it stays.
func removeLeftover(dir string) error {
	for _, d := range []struct{ step, path string }{{"the empty " + StateDir + "/", filepath.Join(dir, StateDir)}, {"the instance directory", dir}} {
		if err := unix.Rmdir(d.path); err != nil {
			return &RemovalStartedError{Step: d.step, Err: &fs.PathError{Op: "rmdir", Path: d.path, Err: err}}
		}
	}
	return nil
}

// removeInstanceWakeRecords removes the wake record of every session mapped
// to the instance at dir, once the directory is gone: nothing can wake into a
// missing instance. It runs only after the directory's removal succeeded,
// never before, so a removal that stops part way never loses a live wake; a
// stop between the two leaves a record for a missing instance, which the
// wake pass spends as lost if it was claimed. The reap, destroy, cleanup
// and reset reach here holding the instance's lock, which a wake record's
// write takes. The rollbacks after a failed dispatch or resume and a
// discarded watch review don't hold it; they remove an instance no wake can
// be under way in (no launch succeeded there, and the wake pass skips
// reviews), and a wake that raced one would only leave a record for a
// missing instance, the same state a stop above leaves. The mappings live
// under the workspace root, so they are read after the directory is gone,
// and a path's canonical form is the same after it is deleted. A failure is
// reported and never fails the destroy.
func removeInstanceWakeRecords(root, dir string, r *Reporter) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		if r != nil {
			r.Warn("could not find the home directory to remove the wake records of %s: %v", filepath.Base(dir), err)
		}
		return
	}
	mappings, err := ListSessionMappings(root)
	if err != nil {
		if r != nil {
			r.Warn("could not read the session store to remove the wake records of %s: %v", filepath.Base(dir), err)
		}
		return
	}
	want := CanonicalPath(dir)
	lock := wake.HeldInstanceLock(dir)
	for _, m := range mappings {
		if m.InstancePath == "" || CanonicalPath(m.InstancePath) != want || !ValidSessionID(m.SessionID) {
			continue
		}
		if err := wake.RemoveRecord(home, lock, m.SessionID); err != nil && r != nil {
			r.Warn("could not remove the wake record of session %s: %v", m.SessionID, err)
		}
	}
}

// removeInOrder deletes the instance at dir in the order that leaves a
// directory a retry can finish: each clone and other top-level entry
// through staging (renamed whole into .niwa/removing/, then deleted from
// there), the contents of .niwa/ other than instance.json, instance.json,
// the empty .niwa/ and the instance directory. A link is never followed.
// Any failure is a RemovalStartedError naming the step.
func removeInOrder(dir string) error {
	fail := func(step string, err error) error { return &RemovalStartedError{Step: step, Err: err} }
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fail("reading the instance directory", err)
	}
	for _, e := range entries {
		if e.Name() == StateDir {
			continue
		}
		if err := removeTopLevel(dir, e.Name()); err != nil {
			return err
		}
	}
	niwaDir := filepath.Join(dir, StateDir)
	if info, err := os.Lstat(niwaDir); err == nil {
		if !info.IsDir() || info.Mode()&fs.ModeSymlink != 0 {
			return fail(StateDir, errors.New(niwaDir+" is not a real directory"))
		}
		inner, err := os.ReadDir(niwaDir)
		if err != nil {
			return fail("the contents of "+StateDir+"/", err)
		}
		for _, e := range inner {
			if e.Name() == StateFile {
				continue
			}
			if err := stagedremove.RemoveEntry(dir, StateDir+"/"+e.Name()); err != nil {
				return fail(StateDir+"/"+e.Name(), err)
			}
		}
		if info, err := os.Lstat(statePath(dir)); err == nil {
			if !info.Mode().IsRegular() {
				return fail(StateFile, errors.New(statePath(dir)+" is not a regular file"))
			}
			if err := os.Remove(statePath(dir)); err != nil {
				return fail(StateFile, err)
			}
		}
		if err := os.Remove(niwaDir); err != nil {
			return fail("the empty "+StateDir+"/", err)
		}
	}
	if err := os.Remove(dir); err != nil {
		return fail("the instance directory", err)
	}
	return nil
}

// removeTopLevel removes the top-level entry name of the instance at dir. A
// directory that holds a .git entry is a clone and goes whole; any other
// directory is a group, each entry in it going on its own before the group
// directory; every other entry goes whole.
func removeTopLevel(dir, name string) error {
	fail := func(step string, err error) error { return &RemovalStartedError{Step: step, Err: err} }
	path := filepath.Join(dir, name)
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return fail(name, err)
	}
	if info.IsDir() && info.Mode()&fs.ModeSymlink == 0 {
		if _, gitErr := os.Lstat(filepath.Join(path, ".git")); gitErr != nil {
			children, err := os.ReadDir(path)
			if err != nil {
				return fail(name, err)
			}
			for _, c := range children {
				if err := stageAndRemove(dir, name+"/"+c.Name()); err != nil {
					return err
				}
			}
			if err := os.Remove(path); err != nil {
				return fail(name, err)
			}
			return nil
		}
	}
	return stageAndRemove(dir, name)
}

// stageAndRemove renames the entry rel into staging and deletes it there.
func stageAndRemove(dir, rel string) error {
	staged, err := stagedremove.StageEntry(dir, rel)
	if err != nil {
		if _, lerr := os.Lstat(filepath.Join(dir, rel)); errors.Is(lerr, fs.ErrNotExist) {
			return nil // gone since it was listed
		}
		return &RemovalStartedError{Step: rel, Err: err}
	}
	if err := stagedremove.RemoveStaged(dir, staged); err != nil {
		return &RemovalStartedError{Step: rel, Err: err}
	}
	return nil
}

// removeInstanceReleases removes the release file niwa kept for the instance
// at dir once the instance is gone, beside its ledger. A failure is reported
// and never fails the destroy: a leftover file is bound to the removed
// instance's creation time, so it releases nothing in a later instance of
// the same name.
func removeInstanceReleases(root, dir string, r *Reporter) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return
	}
	if err := release.Remove(home, root, filepath.Base(dir)); err != nil && r != nil {
		r.Warn("could not remove the releases of %s: %v", filepath.Base(dir), err)
	}
	if err := reviewhead.Remove(home, root, filepath.Base(dir)); err != nil && r != nil {
		r.Warn("could not remove the review-head record of %s: %v", filepath.Base(dir), err)
	}
	// The settings file a watched session was launched with can hold the model
	// credential, so a caller with no reporter gets the warning too.
	if err := hostdir.RemoveWatchSettings(home, root, filepath.Base(dir)); err != nil {
		if r == nil {
			r = NewWarningReporter(os.Stderr)
		}
		r.Warn("could not remove the settings file of the session in %s: %v", filepath.Base(dir), err)
	}
}

// removeInstanceHookNiwa removes the folder with the link the hooks of the
// instance at dir ran niwa by, for an instance whose state said it had one. A
// failure is reported and never fails the destroy: a folder left behind is
// bound to the removed instance's creation time, so a later instance of the
// same name doesn't use it.
func removeInstanceHookNiwa(root, dir string, r *Reporter) {
	if err := RemoveHookNiwa(root, filepath.Base(dir)); err != nil && r != nil {
		r.Warn("could not remove the link to the niwa the hooks of %s ran: %v", filepath.Base(dir), err)
	}
}

// removeInstanceLedger removes the ledger niwa kept for the instance at dir
// once the instance is gone: it vouches for records in a directory that no
// longer exists. A failure is reported and never fails the destroy; the
// ledger reader ignores and removes a ledger whose instance is gone.
func removeInstanceLedger(root, dir string, r *Reporter) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return
	}
	if err := hostdir.RemoveLedger(home, root, filepath.Base(dir)); err != nil && r != nil {
		r.Warn("could not remove the ledger of %s: %v", filepath.Base(dir), err)
	}
}

// checkInstancePlace refuses a destroy of dir unless dir is a real
// directory, never a symlink, whose parent, resolved, is workspaceRoot,
// resolved. It returns what Lstat saw at dir.
func checkInstancePlace(workspaceRoot, dir string) (fs.FileInfo, error) {
	if workspaceRoot == "" {
		return nil, fmt.Errorf("refusing to destroy %s: no workspace root was given", dir)
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, fmt.Errorf("refusing to destroy %s: %w", dir, err)
	}
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		return nil, fmt.Errorf("refusing to destroy %s: it is a symlink", dir)
	case !info.IsDir():
		return nil, fmt.Errorf("refusing to destroy %s: it is not a directory", dir)
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("refusing to destroy %s: %w", dir, err)
	}
	root, err := filepath.EvalSymlinks(workspaceRoot)
	if err != nil {
		return nil, fmt.Errorf("refusing to destroy %s: the workspace root can't be resolved: %w", dir, err)
	}
	if root, err = filepath.Abs(root); err != nil {
		return nil, fmt.Errorf("refusing to destroy %s: %w", dir, err)
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(absDir))
	if err != nil {
		return nil, fmt.Errorf("refusing to destroy %s: its parent can't be resolved: %w", dir, err)
	}
	if filepath.Clean(parent) != filepath.Clean(root) {
		return nil, fmt.Errorf("refusing to destroy %s: it is not directly under the workspace root %s", dir, workspaceRoot)
	}
	return info, nil
}

// prunePluginRecords removes the Claude Code plugin records whose projectPath is
// owned by instanceRoot, reporting what it removed through reporter. It is
// fail-safe by contract: any error locating, parsing, or rewriting the foreign-
// owned registry is reported (when a reporter is set) and otherwise swallowed,
// so a destroy never fails on registry trouble.
func prunePluginRecords(instanceRoot string, reporter *Reporter, baseDir string) {
	var pruneOpts []pluginrecord.PruneOption
	if baseDir != "" {
		pruneOpts = append(pruneOpts, pluginrecord.WithPruneBaseDir(baseDir))
	}

	report, err := pluginrecord.Prune(pluginrecord.InstanceOwned(instanceRoot), pruneOpts...)
	if err != nil {
		if reporter != nil {
			reporter.Warn("skipping plugin-record cleanup for %s: %v",
				filepath.Base(instanceRoot), err)
		}
		return
	}

	if report.Removed > 0 && reporter != nil {
		reporter.Log("pruned %d plugin record(s) across %d plugin(s) for %s",
			report.Removed, len(report.PerPlugin), filepath.Base(instanceRoot))
	}
}

// withdrawClaudeTrust removes the Claude Code trust entries, or only their
// flags, that instanceDir's state records niwa as having written: the
// instance root's and each repository directory's. Only recorded grants are
// acted on: an entry with no record is the developer's own and is left
// alone. The expected keys are computed here, while the directories still
// exist, so a record naming any other path is refused rather than followed.
// A repository grant's expected key is the resolved path of
// <instanceDir>/<recorded path>; a recorded path that is absolute, contains
// "..", or resolves outside the instance is refused, and one whose directory
// is already gone has no expected key, so its entry is left and the warning
// says the directory no longer exists and to remove the entry by hand.
//
// It is fail-safe by contract: a missing state file means there is nothing to
// withdraw, and a state file that can't be read, a root that can't be
// resolved, or a refused or skipped withdrawal is reported (when a reporter
// is set) and otherwise swallowed, so a destroy never fails on trust cleanup.
// A nil reporter drops the warning, as prunePluginRecords does; every CLI
// route passes one.
func withdrawClaudeTrust(instanceDir string, reporter *Reporter) {
	resolveClaudeTrust(instanceDir).apply(reporter)
}

// WithdrawClaudeTrust withdraws the Claude Code trust grants instanceDir's
// state records, as a destroy does right before it removes the directory,
// and leaves the instance itself in place. It is for an instance the
// removal rule keeps when its caller would have destroyed it, so a kept
// instance doesn't stay trusted: the watch's discard and failed-stage
// rollback of a review instance. The state keeps its records, so a later
// destroy runs the same withdrawal again and finds nothing left to remove.
// Only WithDestroyReporter among the options applies; warnings go to its
// reporter, as a destroy's do.
func WithdrawClaudeTrust(instanceDir string, opts ...DestroyOption) {
	var o destroyOptions
	for _, opt := range opts {
		opt(&o)
	}
	withdrawClaudeTrust(instanceDir, o.reporter)
}

// trustWithdrawal is withdrawClaudeTrust's work with every key resolved
// while the instance is at its own path, so it can be applied after the
// directory was renamed: a key is the path resolved, which needs the path
// to exist.
type trustWithdrawal struct {
	// name is the instance's directory name, for warnings.
	name string
	// leave reports that the instance state records [claude]
	// leave_user_config, or, when the state can't be read, that the
	// workspace config sets it: nothing is withdrawn, and the destroy prunes
	// no plugin record either, so the developer's Claude Code config is left
	// as it is.
	leave bool
	// leaveUnread reports that leave was read from the workspace config
	// because the state couldn't be read. The destroy then says the records
	// it left can be removed by hand.
	leaveUnread bool
	// stateErr is why the state couldn't be read, when it exists.
	stateErr error
	root     *claudetrust.Grant
	key      string
	keyErr   error
	repos    []repoTrustWithdrawal
}

// repoTrustWithdrawal is one repository directory's recorded grant with
// its key resolved.
type repoTrustWithdrawal struct {
	rel    string
	g      *claudetrust.Grant
	key    string
	keyErr error
}

// resolveClaudeTrust reads instanceDir's state and resolves the key of
// every grant it records. A state that records leave_user_config resolves
// to nothing to withdraw, with leave set. A state that can't be read can't
// say whether the setting was on, so the workspace config at the instance's
// parent, the workspace root, says it instead. It changes nothing.
func resolveClaudeTrust(instanceDir string) trustWithdrawal {
	t := trustWithdrawal{name: filepath.Base(instanceDir)}
	state, err := LoadState(instanceDir)
	if err != nil {
		// The state is about to be removed with the instance, so a grant it
		// records can't be withdrawn later either.
		if !errors.Is(err, fs.ErrNotExist) {
			t.stateErr = err
		}
		if WorkspaceConfigLeavesUserConfig(filepath.Dir(instanceDir)) {
			t.leave = true
			t.leaveUnread = true
		}
		return t
	}
	if state == nil {
		return t
	}
	if state.LeaveUserConfig {
		t.leave = true
		return t
	}
	repos := sortedGrantPaths(state.ClaudeTrustRepos)
	if state.ClaudeTrust == nil && len(repos) == 0 {
		return t
	}
	t.root = state.ClaudeTrust
	t.key, t.keyErr = claudeTrustKey(instanceDir)
	for _, rel := range repos {
		r := repoTrustWithdrawal{rel: rel, g: state.ClaudeTrustRepos[rel]}
		if t.keyErr == nil {
			r.key, r.keyErr = repoTrustKey(instanceDir, t.key, rel)
		}
		t.repos = append(t.repos, r)
	}
	return t
}

// WorkspaceConfigLeavesUserConfig reports whether the workspace config at
// <workspaceRoot>/.niwa/workspace.toml sets [claude] leave_user_config. The
// overlay isn't read. A config that is missing or can't be loaded reads as
// false.
func WorkspaceConfigLeavesUserConfig(workspaceRoot string) bool {
	result, err := config.Load(filepath.Join(workspaceRoot, config.ConfigDir, config.ConfigFile))
	return err == nil && result.Config.LeavesUserConfig()
}

// pruneRecords prunes the Claude Code plugin records instanceRoot owns,
// unless the instance was prepared under leave_user_config. When that was
// read from the workspace config because the state couldn't be read, it
// says the records were left and can be removed by hand.
func (t trustWithdrawal) pruneRecords(instanceRoot string, reporter *Reporter, baseDir string) {
	if t.leaveUnread {
		if reporter != nil {
			reporter.Warn("instance %s: its state can't be read and the workspace config sets [claude] leave_user_config, so its Claude Code plugin-install records were left in place; remove any that point into it from installed_plugins.json by hand", t.name)
		}
		return
	}
	if t.leave {
		return
	}
	prunePluginRecords(instanceRoot, reporter, baseDir)
}

// apply withdraws the grants t resolved, warning through reporter for each
// one left in place.
func (t trustWithdrawal) apply(reporter *Reporter) {
	warn := func(format string, a ...any) {
		if reporter != nil {
			reporter.Warn("instance %s: "+format, append([]any{t.name}, a...)...)
		}
	}
	if t.stateErr != nil {
		warn("any Claude trust entry the instance state records was left in place: %v", t.stateErr)
		return
	}
	if g := t.root; g != nil {
		if t.keyErr != nil {
			warn("Claude trust entry %q in %s left in place: the instance root could not be resolved: %v", g.Key, g.ConfigFile, t.keyErr)
		} else if w := claudetrust.Withdraw(g, t.key, claudetrust.Destroy); w != "" {
			warn("%s", w)
		}
	}
	for _, r := range t.repos {
		if t.keyErr != nil {
			warn("Claude trust entry %q in %s left in place: the instance root could not be resolved: %v", r.g.Key, r.g.ConfigFile, t.keyErr)
			continue
		}
		// The same per-directory ladder apply uses (settleRepoGrant), with
		// the key resolved beforehand, so a recorded directory that is gone
		// gets apply's wording rather than a key mismatch.
		var w string
		switch {
		case errors.Is(r.keyErr, errRepoTrustPathRefused):
			w = fmt.Sprintf("Claude trust entry %q in %s left in place: refusing the record for repository %q: %v", r.g.Key, r.g.ConfigFile, r.rel, r.keyErr)
		case r.keyErr == nil && r.key == "":
			w = repoGoneWarning(r.g, r.rel)
		default:
			_, w = settleGrant(r.g, r.key, r.keyErr, claudetrust.Destroy)
		}
		if w != "" {
			warn("%s", w)
		}
	}
}

// claudeTrustKey computes the projects key withdrawClaudeTrust checks a record
// against. It is a variable so a test can make the root unresolvable.
var claudeTrustKey = claudetrust.Key
