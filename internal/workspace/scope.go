package workspace

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/tsukumogami/niwa/internal/config"
)

// ApplyMode describes which subtree a workspace apply should converge.
type ApplyMode int

const (
	// ApplySingle targets the single instance the user is currently inside,
	// plus that instance's worktrees. The worktrees refresh together with the
	// instance under the inherit model; --cascade and --no-cascade have no
	// effect at this scope.
	ApplySingle ApplyMode = iota
	// ApplyAll targets the workspace-root managed config. Instances lists
	// every instance under the root, but the apply caller converges them (and
	// each instance's worktrees) only when --cascade asks; by default it
	// refreshes the root-managed config alone. In the single-instance layout,
	// where WorkspaceRoot is empty and Instances holds the root itself, the
	// caller converges that instance unless --no-cascade is given.
	ApplyAll
	// ApplyNamed targets a specific instance selected by name, plus its
	// worktrees (which refresh together with the instance under the inherit
	// model; --cascade and --no-cascade have no effect at this scope).
	ApplyNamed
	// ApplyWorktree targets a single session worktree the user is currently
	// inside, never the parent instance or sibling worktrees.
	ApplyWorktree
)

// ApplyScope holds the resolved target for a workspace apply operation.
//
// The subtree model (PRD R8, R13, R14): apply converges the subtree rooted at
// the current scope and never climbs above it.
//   - ApplyAll (workspace root): root-managed config + vault; with --cascade,
//     then every instance and its worktrees.
//   - ApplySingle / ApplyNamed (instance): that instance and its worktrees.
//   - ApplyWorktree: that worktree alone.
//
// WorkspaceRoot is populated for ApplyAll so the caller can materialize the
// workspace-root managed config. Worktree is populated for ApplyWorktree.
type ApplyScope struct {
	Mode      ApplyMode
	Instances []string // absolute paths to instance roots
	Config    string   // path to workspace.toml

	// WorkspaceRoot is the workspace-root directory (parent of .niwa).
	// Populated for ApplyAll; used by apply to materialize root-managed
	// config, before cascading into instances when --cascade asks.
	WorkspaceRoot string

	// Worktree carries the single worktree target for ApplyWorktree. Empty
	// for every other mode.
	Worktree WorktreeTarget
}

// WorktreeTarget identifies a single session worktree for ApplyWorktree.
type WorktreeTarget struct {
	WorktreePath string // absolute path to the worktree root
	InstanceRoot string // the enclosing instance directory
}

// ResolveApplyScope determines which subtree to converge based on the current
// working directory and an optional instance name flag. It implements the
// subtree model (PRD R8, R13, R14): the scope is the subtree rooted at cwd and
// apply never climbs above it.
//
// Resolution order:
//  1. If instanceFlag is non-empty, find the workspace root via config.Discover,
//     enumerate instances, and match by InstanceName. Returns ApplyNamed.
//  2. If cwd is inside a worktree, return ApplyWorktree targeting that worktree
//     alone (never the parent instance or siblings).
//  3. If cwd is inside an instance, return ApplySingle targeting that instance
//     (its worktrees are cascaded by the apply caller).
//  4. If cwd is the workspace root itself, enumerate all instances and return
//     ApplyAll (the caller materializes root config, and cascades into the
//     instances only with --cascade).
//  5. Error if none of the above applies, including a cwd inside the root that
//     is not an instance or a worktree (checked before step 1, so --instance
//     does not bypass it).
//
// Note: this is an intentional pre-1.0 change. Previously apply from anywhere
// inside an instance (including a worktree) converged the whole instance; now a
// worktree cwd converges only that worktree. The root-only default for ApplyAll
// is a second intentional pre-1.0 change: a root apply used to converge every
// instance without being asked.
func ResolveApplyScope(cwd, instanceFlag string) (*ApplyScope, error) {
	classification, err := ClassifyCwd(cwd)
	if err != nil {
		return nil, fmt.Errorf("classifying working directory: %w", err)
	}
	// A directory under the root that is neither an instance nor a worktree
	// gets no scope at all, with or without --instance, rather than the
	// root's. See RefuseBelowRoot.
	if err := classification.RefuseBelowRoot(cwd, "niwa apply"); err != nil {
		return nil, err
	}

	if instanceFlag != "" {
		return resolveNamed(cwd, instanceFlag)
	}

	// config.Discover resolves the workspace.toml path for any in-workspace
	// cwd. It is only absent for an orphan instance (an instance directory
	// with no enclosing workspace config), which we tolerate below.
	configPath, configDir, configErr := config.Discover(cwd)

	switch classification.Class {
	case CwdInsideWorktree:
		cfg := ""
		if configErr == nil {
			cfg = configPath
		}
		return &ApplyScope{
			Mode:   ApplyWorktree,
			Config: cfg,
			Worktree: WorktreeTarget{
				WorktreePath: classification.WorktreeDir,
				InstanceRoot: classification.InstanceDir,
			},
		}, nil

	case CwdInsideInstance:
		// A root with its config set aside is not an orphan instance.
		if errors.Is(configErr, config.ErrConfigAside) {
			return nil, configErr
		}
		cfg := ""
		if configErr == nil {
			cfg = configPath
		}
		return &ApplyScope{
			Mode:      ApplySingle,
			Instances: []string{classification.InstanceDir},
			Config:    cfg,
		}, nil

	case CwdAtWorkspaceRoot:
		// configErr is guaranteed nil here: CwdAtWorkspaceRoot is exactly the
		// case where config.Discover succeeds.
		workspaceRoot := filepath.Dir(configDir)
		instances, err := EnumerateInstances(workspaceRoot)
		if err != nil {
			return nil, fmt.Errorf("enumerating instances: %w", err)
		}
		return &ApplyScope{
			Mode:          ApplyAll,
			Instances:     instances,
			Config:        configPath,
			WorkspaceRoot: workspaceRoot,
		}, nil

	default:
		return nil, fmt.Errorf("not inside a workspace instance, worktree, or workspace root: %s", cwd)
	}
}

// resolveNamed finds a specific instance by name within the workspace.
func resolveNamed(cwd, instanceFlag string) (*ApplyScope, error) {
	configPath, configDir, err := config.Discover(cwd)
	if err != nil {
		return nil, fmt.Errorf("finding workspace root: %w", err)
	}

	workspaceRoot := filepath.Dir(configDir)
	instances, err := EnumerateInstances(workspaceRoot)
	if err != nil {
		return nil, fmt.Errorf("enumerating instances: %w", err)
	}

	for _, dir := range instances {
		state, loadErr := LoadState(dir)
		if loadErr != nil {
			continue
		}
		if state.InstanceName == instanceFlag {
			return &ApplyScope{
				Mode:      ApplyNamed,
				Instances: []string{dir},
				Config:    configPath,
			}, nil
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
		return nil, fmt.Errorf("instance %q not found: no instances exist in workspace", instanceFlag)
	}
	return nil, fmt.Errorf("instance %q not found, available instances: %s", instanceFlag, strings.Join(available, ", "))
}
