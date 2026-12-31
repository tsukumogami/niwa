// Package workspace, file destroy_workspace.go: workspace-wipe helper used
// by `niwa destroy --force` from the workspace root and by
// `niwa destroy` from an empty workspace root.
//
// This is a SIBLING helper to DestroyInstance — it does NOT route through
// ValidateInstanceDir (which is designed to refuse exactly the workspace
// root we want to delete here). The two helpers are intentionally
// distinct: DestroyInstance is the safe, scoped, reset-shared path;
// DestroyWorkspace is the irreversible whole-workspace path that callers
// must gate behind their own safety checks (typed confirmation, --force,
// or an empty-workspace check).
package workspace

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/mirror"
	"github.com/tsukumogami/niwa/internal/pluginstore"
	"github.com/tsukumogami/niwa/internal/protect"
)

// DestroyWorkspaceOpts configures the workspace-wipe operation.
type DestroyWorkspaceOpts struct {
	// Reporter is optional; when set, per-instance progress is logged
	// via Reporter.Log. nil falls back to silent operation.
	Reporter *Reporter

	// ProgressOut, if set, receives a final "Destroyed workspace: <path>"
	// line on success. Defaults to nil (silent).
	ProgressOut io.Writer

	// PluginRecordBaseDir overrides the home directory used to locate Claude
	// Code's plugin registry when pruning instance-owned records. Empty means
	// the real ~/.claude. It exists for tests.
	PluginRecordBaseDir string

	// Instances, when non-nil, is the exact set of instances to remove: the
	// list the caller took locks on and checked. DestroyWorkspace then never
	// removes an instance outside it. An instance on disk that isn't in it
	// (one restored or provisioned after the caller enumerated) refuses the
	// whole operation before anything is removed, and keeps the workspace
	// root if it appears while the listed instances are being removed. A
	// non-nil empty slice means the caller saw no instances. nil keeps the
	// old behavior of removing whatever is enumerated at call time.
	Instances []string

	// BeforeInstanceRemoval, if set, runs right before each listed instance is
	// removed. An error keeps that instance, the ones after it and the root,
	// and is returned.
	BeforeInstanceRemoval func(instanceDir string) error

	// BeforeRootRemoval, if set, runs once every listed instance is gone and
	// immediately before the workspace root is removed. An error keeps the
	// root and is returned.
	BeforeRootRemoval func() error

	// Home is the developer's home, where the workspace's host plugin store
	// lives. When set, the store is removed with the workspace unless a kept
	// instance still links into it. Empty leaves everything under ~/.niwa
	// alone.
	Home string

	// StoreOut, if set, receives the line saying the plugin store was kept
	// for the kept instances, with its path, and a line for each mirror kept
	// and each store directory left, with its path and why.
	StoreOut io.Writer
}

// UnlistedInstance returns the name of an instance under workspaceRoot whose
// base name isn't in listed, or "" when every instance on disk is listed.
func UnlistedInstance(workspaceRoot string, listed []string) (string, error) {
	present, err := EnumerateInstances(workspaceRoot)
	if err != nil {
		return "", err
	}
	known := make(map[string]bool, len(listed))
	for _, p := range listed {
		known[filepath.Base(p)] = true
	}
	sort.Strings(present)
	for _, p := range present {
		if !known[filepath.Base(p)] {
			return filepath.Base(p), nil
		}
	}
	return "", nil
}

// DestroyWorkspace wipes the entire workspace at workspaceRoot. The
// caller is responsible for any pre-flight safety checks
// (non-pushed-work scan, typed confirmation, etc.). DestroyWorkspace
// does NOT call ValidateInstanceDir on workspaceRoot — that validator
// is specifically designed to refuse this operation, and calling it
// here would be a contract violation.
//
// Something mounted anywhere under the root, a separate disk included, refuses
// all of it before anything goes. It is looked for again before each instance
// and before the root. So is a protected instance (CheckWorkspaceProtected).
//
// Sequence:
//  1. Take opts.Instances, refusing if any other instance is on disk, or
//     enumerate instances under workspaceRoot when it is nil.
//  2. Sort by instance name (alphabetical, deterministic).
//  3. For each instance: ValidateInstanceDir → prune plugin records →
//     withdraw the recorded Claude trust grant → RemoveAll(instanceDir).
//  4. After all instances are removed, refuse if an unlisted instance is
//     now on disk, run opts.BeforeRootRemoval, then RemoveAll(workspaceRoot).
//  5. With opts.Home set, remove each of the workspace's mirrors unless a
//     kept instance borrows from it, its lock is held or kept/ can't be read
//     (each kept mirror is reported on opts.StoreOut with its path and why),
//     then the plugin store unless a kept instance remains, then the key
//     directory if that leaves it empty.
//
// Per-instance synchronous ordering preserves resumability on partial
// failure: if step 3 panics or returns an error mid-loop, the
// completed instances stay destroyed and the remaining ones are
// untouched. Re-running the command picks up where it stopped.
//
// Returns the first error encountered. The workspace dir itself is
// removed only if every instance was successfully destroyed.
func DestroyWorkspace(workspaceRoot string, opts DestroyWorkspaceOpts) error {
	// Resolve and validate workspaceRoot exists before doing anything.
	abs, err := filepath.Abs(workspaceRoot)
	if err != nil {
		return fmt.Errorf("resolving workspace root: %w", err)
	}
	if _, err := os.Stat(abs); err != nil {
		return fmt.Errorf("workspace root: %w", err)
	}
	if err := refuseMounted(abs); err != nil {
		return err
	}
	if err := CheckWorkspaceProtected(abs); err != nil {
		return err
	}
	// The store's key comes from the root's canonical path, which can't be
	// worked out once the root is gone.
	var keyDir, storeDir string
	var mirrors mirror.Teardown
	if opts.Home != "" {
		keyDir = hostdir.WorkspaceDir(opts.Home, abs)
		storeDir = pluginstore.Dir(opts.Home, abs)
		mirrors = mirror.NewTeardown(opts.Home, abs)
	}

	var instances []string
	if opts.Instances != nil {
		// Only the caller's list is removed, each resolved under this root.
		// Anything else on disk refuses before a single instance goes.
		for _, p := range opts.Instances {
			instances = append(instances, filepath.Join(abs, filepath.Base(p)))
		}
		extra, err := UnlistedInstance(abs, instances)
		if err != nil {
			return fmt.Errorf("enumerating instances: %w", err)
		}
		if extra != "" {
			return fmt.Errorf("instance %s is not one this destroy checked, so nothing was removed", extra)
		}
	} else {
		instances, err = EnumerateInstances(abs)
		if err != nil {
			return fmt.Errorf("enumerating instances: %w", err)
		}
	}

	// Deterministic alphabetical order by directory name (which equals
	// instance name when the instance was created via `niwa create`).
	sort.Strings(instances)

	for _, instanceDir := range instances {
		if opts.Reporter != nil {
			opts.Reporter.Log("destroying instance: %s", filepath.Base(instanceDir))
		}

		if err := ValidateInstanceDir(instanceDir); err != nil {
			// An entry returned by EnumerateInstances that doesn't pass
			// ValidateInstanceDir is anomalous (e.g., the workspace
			// root snuck in somehow) — abort rather than removing it.
			return fmt.Errorf("validating instance %s: %w",
				filepath.Base(instanceDir), err)
		}

		if opts.BeforeInstanceRemoval != nil {
			if err := opts.BeforeInstanceRemoval(instanceDir); err != nil {
				return err
			}
		}

		// Looked for again: the instances before this one took time.
		if err := refuseMounted(instanceDir); err != nil {
			return err
		}
		if err := CheckProtected(abs, instanceDir); err != nil {
			return err
		}

		// Prune the records this instance owns and withdraw its recorded
		// Claude trust grant before removing it, so both match against a
		// path that still exists. Fail-safe: registry or config-file trouble
		// never blocks the wipe. An instance prepared under
		// leave_user_config gets neither.
		trust := resolveClaudeTrust(instanceDir)
		trust.pruneRecords(instanceDir, opts.Reporter, opts.PluginRecordBaseDir)
		trust.apply(opts.Reporter)

		if err := os.RemoveAll(instanceDir); err != nil {
			return fmt.Errorf("removing instance %s: %w",
				filepath.Base(instanceDir), err)
		}
		// Now, since a refusal below can keep the root.
		if err := hostdir.RemoveWatchSettings(opts.Home, abs, filepath.Base(instanceDir)); err != nil && opts.Reporter != nil {
			opts.Reporter.Warn("%v", err)
		}
	}

	// An instance that appeared while the listed ones were being removed
	// keeps the root: removing it would remove that instance with it.
	if opts.Instances != nil {
		extra, err := UnlistedInstance(abs, instances)
		if err != nil {
			return fmt.Errorf("enumerating instances: %w", err)
		}
		if extra != "" {
			return fmt.Errorf("kept the workspace root: instance %s appeared in it while it was being destroyed", extra)
		}
	}
	if opts.BeforeRootRemoval != nil {
		if err := opts.BeforeRootRemoval(); err != nil {
			return err
		}
	}

	// All instances destroyed; remove the workspace dir itself.
	if err := refuseMounted(abs); err != nil {
		return err
	}
	if err := CheckWorkspaceProtected(abs); err != nil {
		return err
	}
	if err := os.RemoveAll(abs); err != nil {
		return fmt.Errorf("removing workspace root: %w", err)
	}

	if keyDir != "" {
		// The settings files of watched sessions can hold the model
		// credential. One that can't be removed is told, with its path, and
		// the rest of the removal goes on.
		if err := os.RemoveAll(filepath.Join(keyDir, hostdir.WatchSettingsDirName)); err != nil {
			out := opts.StoreOut
			if out == nil {
				out = os.Stderr
			}
			fmt.Fprintf(out, "warning: could not remove the settings files of watched sessions: %v; they can hold the model credential, so delete them by hand\n", err)
		}
		// The ledger vouches only for records inside the workspace's
		// instances, which are gone now.
		if err := os.RemoveAll(filepath.Join(keyDir, hostdir.LedgerDirName)); err != nil {
			return fmt.Errorf("removing the ledger directory: %w", err)
		}
		// The held on-reap failure counts belong to session records that
		// lived under the root, which are gone with it.
		if err := os.RemoveAll(filepath.Join(keyDir, hostdir.OnReapFailuresDirName)); err != nil {
			return fmt.Errorf("removing the held on-reap failure counts: %w", err)
		}
		// So does the list of protected instances, which protected none of them.
		if err := protect.RemoveFile(opts.Home, filepath.Base(keyDir)); err != nil {
			return fmt.Errorf("removing the list of protected instances: %w", err)
		}
		// The mirrors go before the plugin store, whose removal ends by
		// removing the key directory when it's empty: the kept instances
		// are the only borrowers left, so the strict walk of kept/ decides.
		mirrors.Remove(func() ([]string, error) { return hostdir.StrictKeptClones(keyDir) }, opts.StoreOut)
		if err := removeWorkspacePluginStore(keyDir, storeDir, opts.StoreOut); err != nil {
			return err
		}
		// The kept set outlives the workspace: it holds files reaped units'
		// keep records named, which a person may still want back. It is
		// left in place and its path printed, so the person can find it.
		keptDir := filepath.Join(keyDir, hostdir.KeptFilesDirName)
		if fi, err := os.Lstat(keptDir); err == nil && fi.IsDir() && opts.StoreOut != nil {
			fmt.Fprintf(opts.StoreOut, "kept the kept set at %s: it holds files reaped units named; remove it by hand once nothing in it is wanted\n", keptDir)
		}
	}

	if opts.ProgressOut != nil {
		fmt.Fprintf(opts.ProgressOut, "Destroyed workspace: %s\n", abs)
	}

	return nil
}

// removeWorkspacePluginStore removes the workspace's plugin store once its
// root is gone, when ~/.niwa/w-<key>/kept/ is absent or empty: no instance
// on disk can link into it then. With kept instances, or a kept/ that can't
// be read, the store stays and out is told where. The key directory is then
// removed only if nothing else is left in it, so the mirrors beside the
// store stay.
func removeWorkspacePluginStore(keyDir, storeDir string, out io.Writer) error {
	if _, err := os.Lstat(storeDir); err == nil {
		kept, err := os.ReadDir(filepath.Join(keyDir, hostdir.KeptDirName))
		if (err == nil && len(kept) == 0) || os.IsNotExist(err) {
			// A held release is read-only; its directories get their write
			// bits back first.
			_ = filepath.WalkDir(storeDir, func(p string, d fs.DirEntry, err error) error {
				if err == nil && d.IsDir() {
					_ = os.Chmod(p, 0o700)
				}
				return nil
			})
			if err := os.RemoveAll(storeDir); err != nil {
				return fmt.Errorf("removing the plugin store %s: %w", storeDir, err)
			}
		} else if out != nil {
			fmt.Fprintf(out, "kept the plugin store at %s: kept instances still link into it\n", storeDir)
		}
	}
	// This fails, harmlessly, unless the directory is empty.
	_ = os.Remove(keyDir)
	return nil
}
