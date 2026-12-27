package workspace

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tsukumogami/niwa/internal/config"
)

// CwdClass discriminates where the user is running niwa from, used by
// commands (notably destroy) that behave differently inside an instance,
// at the workspace root, and outside any niwa workspace.
type CwdClass int

const (
	// CwdInsideInstance: cwd is an instance directory or any subdirectory
	// of one (but NOT inside one of that instance's worktrees). Both
	// WorkspaceRoot and InstanceDir are populated.
	CwdInsideInstance CwdClass = iota

	// CwdAtWorkspaceRoot: cwd is the workspace root itself, or a directory
	// that counts as the root: anything in the root's own .niwa/, and, in a
	// single-instance layout where the root is the instance, every directory
	// under it (isBelowRoot is false for all of these). WorkspaceRoot is
	// populated; InstanceDir is empty.
	CwdAtWorkspaceRoot

	// CwdInsideWorktree: cwd is inside one of an instance's session
	// worktrees (a directory under <instanceRoot>/.niwa/worktrees/). This
	// is the most specific class: an instance subtree contains its worktree
	// subtrees, so worktree detection runs before the inside-instance
	// fallback. WorkspaceRoot, InstanceDir, and WorktreeDir are all
	// populated.
	CwdInsideWorktree

	// CwdOutside: cwd is neither inside a workspace nor at one. Both
	// path fields are empty.
	CwdOutside

	// CwdBelowWorkspaceRoot: cwd is a directory inside the workspace root
	// that is not an instance, a worktree, or the root (such as a
	// half-provisioned instance left by an interrupted create).
	// WorkspaceRoot is populated; InstanceDir is empty.
	//
	// It is a class of its own, not a flavor of CwdAtWorkspaceRoot, so a
	// command that switches on CwdAtWorkspaceRoot to take the whole
	// workspace's scope can't match it by accident: a case nobody wrote
	// falls to the narrower default. Commands that act on every instance
	// refuse it (RefuseBelowRoot); read-only commands that want the root
	// name both classes.
	CwdBelowWorkspaceRoot
)

// String returns a human-readable representation of the class. Used in
// tests and error messages.
func (c CwdClass) String() string {
	switch c {
	case CwdInsideInstance:
		return "inside-instance"
	case CwdAtWorkspaceRoot:
		return "at-workspace-root"
	case CwdInsideWorktree:
		return "inside-worktree"
	case CwdOutside:
		return "outside"
	case CwdBelowWorkspaceRoot:
		return "below-workspace-root"
	default:
		return fmt.Sprintf("unknown(%d)", int(c))
	}
}

// CwdClassification is the result of ClassifyCwd. WorkspaceRoot and
// InstanceDir are absolute paths; both are empty when Class is CwdOutside.
//
// (The struct is named CwdClassification rather than Classify to avoid
// collision with the existing workspace.Classify function that groups
// repos.)
type CwdClassification struct {
	Class         CwdClass
	WorkspaceRoot string // populated for every class but CwdOutside (and an orphan instance)
	InstanceDir   string // populated for CwdInsideInstance and CwdInsideWorktree
	WorktreeDir   string // populated for CwdInsideWorktree only (the worktree root)
}

// RefuseBelowRoot is the scope rule for commands that can act on every
// instance in a workspace (apply, destroy). Such a command runs from exactly
// three kinds of directory: an instance, a worktree, or the workspace root
// itself (including the root's own .niwa/). From any other directory under the root it returns an error naming
// that directory, and it never falls back to the root's scope: a script that
// loops over directories under the root and lands in one that isn't an
// instance would otherwise act on the whole workspace. It returns nil for
// every other classification, including CwdOutside, which callers report in
// their own words.
func (c CwdClassification) RefuseBelowRoot(cwd, command string) error {
	if c.Class != CwdBelowWorkspaceRoot {
		return nil
	}
	msg := fmt.Sprintf("%s: %s is inside workspace %s but is not an instance, a worktree, or the workspace root; "+
		"refusing to act from here, because from this directory the command would take the whole workspace's scope. "+
		"Run it inside an instance, or at %s itself",
		command, cwd, c.WorkspaceRoot, c.WorkspaceRoot)
	if top := filepath.Join(c.WorkspaceRoot, topLevelEntry(c.WorkspaceRoot, cwd)); looksLikeInterruptedCreate(top) {
		msg += fmt.Sprintf(". %s looks like an instance whose creation was interrupted: it has no %s and niwa does not manage it; remove it by hand",
			top, filepath.Join(StateDir, StateFile))
	}
	return errors.New(msg)
}

// looksLikeInterruptedCreate reports whether dir carries what a create leaves
// when it stops before finishing: Applier.Create writes the instance
// .gitignore right after making the directory and writes .niwa/instance.json
// last. A directory without that .gitignore was never an instance, so the
// refusal doesn't suggest it was one; that includes the rare create killed
// between making the directory and writing the .gitignore, which then gets no
// hint. A dot-directory never is. The missing instance.json the hint mentions
// needs no check: a directory that has one classifies as an instance and never
// reaches the refusal.
func looksLikeInterruptedCreate(dir string) bool {
	if strings.HasPrefix(filepath.Base(dir), ".") {
		return false
	}
	data, err := os.ReadFile(filepath.Join(dir, ".gitignore"))
	return err == nil && instanceGitignorePatterns(data)[instanceGitignorePattern]
}

// isBelowRoot reports whether abs is a directory under root that does not
// count as the root. The root's own config dir (<root>/.niwa and anything in
// it) counts as the root: it holds the root's configuration, and editing it
// there and then applying is ordinary use. So does every directory in a
// single-instance layout, where the root is itself the instance and its repos
// sit directly under it; those directories are inside the instance, the same
// judgement the worktree commands make (IsSingleInstanceLayout). Everything
// else under the root that is not an instance or a worktree does not.
func isBelowRoot(root, abs string) bool {
	top := topLevelEntry(root, abs)
	if top == "" || top == StateDir {
		return false
	}
	return !IsSingleInstanceLayout(root)
}

// topLevelEntry returns the first path element of path below root, or "" when
// path is not strictly below root.
func topLevelEntry(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return ""
	}
	return strings.SplitN(filepath.ToSlash(rel), "/", 2)[0]
}

// ClassifyCwd discriminates a cwd into one of five classes:
//   - CwdInsideWorktree: cwd is inside a session worktree
//     (<instanceRoot>/.niwa/worktrees/<name>/...). Most specific.
//   - CwdInsideInstance: cwd is inside an instance but not one of its
//     worktrees (DiscoverInstance succeeds)
//   - CwdAtWorkspaceRoot: cwd is the workspace root, or counts as it
//     (config.Discover succeeds, DiscoverInstance fails, isBelowRoot false)
//   - CwdBelowWorkspaceRoot: cwd is inside the workspace root but is not an
//     instance, a worktree, or the root (isBelowRoot true)
//   - CwdOutside: neither (both helpers fail)
//
// It does not error on missing-niwa-workspace conditions — those produce
// CwdOutside with empty paths. It does error on filesystem-resolution
// failures (e.g., bad permissions) so callers can distinguish "cwd is
// fine, just outside niwa" from "I couldn't even read cwd." It errors too
// (config.ErrConfigAside) at a workspace root whose .niwa has no
// workspace.toml while the .niwa.prev beside it does, and below one: that root
// is neither an instance nor outside a workspace. A cwd inside one of its
// instances classifies as inside that instance, with no workspace root.
//
// Used by `niwa destroy` to dispatch into mode-specific runners and by
// `niwa apply` to resolve its subtree scope.
func ClassifyCwd(cwd string) (CwdClassification, error) {
	abs, err := filepath.Abs(cwd)
	if err != nil {
		return CwdClassification{}, fmt.Errorf("resolving cwd: %w", err)
	}
	// A cwd that reaches an instance through a link the walks below don't
	// see would get a class from one workspace and an instance from another.
	if err := config.LinkedInstanceError(abs); err != nil {
		return CwdClassification{}, err
	}

	// Inside a worktree? This is the most specific case and must be checked
	// before the inside-instance fallback: a worktree lives under an
	// instance's .niwa/worktrees/ subtree, so DiscoverInstance(abs) would
	// otherwise resolve up to the parent instance and misclassify a worktree
	// cwd as inside-instance.
	if worktreeDir, instanceDir, ok := discoverWorktree(abs); ok {
		_, configDir, configErr := config.Discover(abs)
		var workspaceRoot string
		if configErr == nil {
			workspaceRoot = filepath.Dir(configDir)
		}
		return CwdClassification{
			Class:         CwdInsideWorktree,
			WorkspaceRoot: workspaceRoot,
			InstanceDir:   instanceDir,
			WorktreeDir:   worktreeDir,
		}, nil
	}

	// Inside an instance? Next most specific case.
	//
	// A workspace root carries its own .niwa/instance.json (init persists
	// init-time state there for `niwa create` to read), so DiscoverInstance
	// resolves the root to itself. That must NOT classify as inside-instance:
	// treating the root as instance-0 is exactly the bug that made `niwa apply`
	// at the root clone repos directly under it. When the discovered directory
	// is a workspace root (carries .niwa/workspace.toml), fall through to the
	// workspace-root case below — the root is never an instance.
	if instanceDir, err := DiscoverInstance(abs); err == nil && !IsWorkspaceRoot(instanceDir) {
		// We expect to also find the workspace root by walking further up
		// (instances live under workspace roots). If config.Discover
		// fails here, it's an unusual layout (orphan instance) — treat
		// it as inside-instance with no workspace root, so the caller
		// can decide whether that's an error.
		_, configDir, configErr := config.Discover(abs)
		// A root whose workspace.toml is in .niwa.prev has only its state file
		// to go by here, and is no more an instance than any other root.
		if errors.Is(configErr, config.ErrConfigAside) && config.ConfigAsideError(filepath.Join(instanceDir, StateDir)) != nil {
			return CwdClassification{}, configErr
		}
		var workspaceRoot string
		if configErr == nil {
			workspaceRoot = filepath.Dir(configDir)
		}
		return CwdClassification{
			Class:         CwdInsideInstance,
			WorkspaceRoot: workspaceRoot,
			InstanceDir:   instanceDir,
		}, nil
	}

	// At or inside a workspace root? config.Discover succeeds when
	// .niwa/workspace.toml exists at or above cwd.
	_, configDir, err := config.Discover(abs)
	if err == nil {
		root := filepath.Dir(configDir)
		class := CwdAtWorkspaceRoot
		if isBelowRoot(root, abs) {
			class = CwdBelowWorkspaceRoot
		}
		return CwdClassification{
			Class:         class,
			WorkspaceRoot: root,
		}, nil
	}
	if errors.Is(err, config.ErrConfigAside) {
		return CwdClassification{}, err
	}

	// Outside both.
	return CwdClassification{Class: CwdOutside}, nil
}

// FoundInstance is an instance FindInstance found: the instance directory and
// the workspace root that holds it, both with symlinks resolved.
type FoundInstance struct {
	Instance      string
	WorkspaceRoot string
}

// findInstanceStat is the only filesystem call FindInstance makes besides
// resolving symlinks. It is a variable so a test can count and police the
// calls; production uses os.Stat.
var findInstanceStat = os.Stat

// FindInstance returns the instance containing dir: the outermost directory
// at or above dir, symlinks resolved first, that a workspace root enumerates
// as one of its instances (a valid-named child of a directory holding
// .niwa/workspace.toml that carries its own .niwa/instance.json and is not
// itself a workspace root). ok is false when dir is in no such instance; err
// is set only when dir can't be resolved.
//
// It answers "whose authority record applies here", so it differs from
// ClassifyCwd, which is left as it is, in three ways:
//
//   - Symlinks are resolved before the walk, so a path that reaches an
//     instance through a link finds that instance, and one that leaves every
//     instance through a link finds none.
//   - A candidate must sit directly under a workspace root. A .niwa marker
//     planted in a cloned repository therefore never becomes the answer.
//   - The outermost candidate wins, so even a repository that plants a whole
//     fake workspace root inside the instance can't shadow the real one.
//
// It only stats paths. It loads no config and reads no file, so a hook can
// call it with nothing to parse and nothing that can block. A niwa worktree
// of an instance lives under that instance's .niwa/worktrees, so the walk
// finds the instance from inside one.
func FindInstance(dir string) (FoundInstance, bool, error) {
	return findInstance(dir, "")
}

// FindInstanceUnder is FindInstance for a caller that has loaded
// workspaceRoot's workspace.toml: that directory counts as a workspace root
// without another look at the file, so the answer rests on the same reading.
func FindInstanceUnder(workspaceRoot, dir string) (FoundInstance, bool, error) {
	known, err := filepath.EvalSymlinks(workspaceRoot)
	if err != nil {
		return FoundInstance{}, false, fmt.Errorf("resolving %s: %w", workspaceRoot, err)
	}
	return findInstance(dir, known)
}

// findInstance is FindInstance with known, a resolved path or "", taken as a
// workspace root.
func findInstance(dir, known string) (FoundInstance, bool, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return FoundInstance{}, false, fmt.Errorf("resolving %s: %w", dir, err)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return FoundInstance{}, false, fmt.Errorf("resolving %s: %w", dir, err)
	}
	var found FoundInstance
	ok := false
	for d := resolved; ; {
		parent := filepath.Dir(d)
		if parent == d {
			break
		}
		if (parent == known || isWorkspaceRoot(parent)) && isInstanceDir(d) {
			found, ok = FoundInstance{Instance: d, WorkspaceRoot: parent}, true
		}
		d = parent
	}
	return found, ok, nil
}

// isWorkspaceRoot reports whether dir holds a workspace config, with a stat
// call only.
func isWorkspaceRoot(dir string) bool {
	info, err := findInstanceStat(filepath.Join(dir, StateDir, WorkspaceConfigFile))
	return err == nil && info.Mode().IsRegular()
}

// isInstanceDir reports, with stat calls only, whether dir is one of the
// instances EnumerateInstances would list for its parent, a workspace root.
func isInstanceDir(dir string) bool {
	if !ValidName(filepath.Base(dir)) {
		return false
	}
	if info, err := findInstanceStat(dir); err != nil || !info.IsDir() {
		return false
	}
	if _, err := findInstanceStat(statePath(dir)); err != nil {
		return false
	}
	_, err := findInstanceStat(filepath.Join(dir, StateDir, WorkspaceConfigFile))
	return err != nil
}

// worktreesDirName is the directory under an instance's .niwa that holds
// session worktrees: <instanceRoot>/.niwa/worktrees/<repo>-<sid>/. It mirrors
// the layout CreateSession writes (internal/worktree/worktree.go).
const worktreesDirName = "worktrees"

// discoverWorktree reports whether abs is at or below a session worktree and,
// if so, returns the worktree root and its enclosing instance directory.
//
// A worktree root is the first directory whose immediate parent is
// "<instanceRoot>/.niwa/worktrees". This function walks up from abs looking
// for a path of the shape ".../<instance>/.niwa/worktrees/<name>" where
// <name> is at or above abs, then confirms <instance> is a real instance
// (carries .niwa/instance.json). The instance.json confirmation guards
// against a stray "worktrees" directory that is not an actual niwa worktree
// host. Inside an instance directly under a workspace root, only that
// instance's own .niwa/worktrees counts: one a repository checkout within it
// carries is not a worktree host.
func discoverWorktree(abs string) (worktreeDir, instanceDir string, ok bool) {
	enclosing := config.EnclosingInstance(abs)
	dir := abs
	for {
		parent := filepath.Dir(dir)
		// Is `dir` a worktree root, i.e. parent == ".../.niwa/worktrees"?
		if filepath.Base(parent) == worktreesDirName {
			niwaDir := filepath.Dir(parent)
			if filepath.Base(niwaDir) == StateDir {
				instance := filepath.Dir(niwaDir)
				if _, err := os.Stat(statePath(instance)); err == nil && (enclosing == "" || instance == enclosing) {
					return dir, instance, true
				}
			}
		}
		if parent == dir {
			return "", "", false
		}
		dir = parent
	}
}
