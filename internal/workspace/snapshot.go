package workspace

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/testfault"
)

// SwapSnapshotAtomic promotes the staging directory to the canonical
// target path using a two-rename swap that satisfies PRD R12: at no
// point during the swap is the canonical path absent for more than a
// sub-microsecond rename window, and the previous snapshot is removed
// only after the new one is observable at the canonical path.
//
// Sequence:
//
//  1. Preflight: if a previous swap stopped between its two renames,
//     <target> is missing and <target>.prev is the only copy of the
//     snapshot, so it is renamed back (config.RestoreInterruptedSwap).
//     Otherwise any leftover <target>.prev/ is removed.
//  2. testfault.Maybe("snapshot-swap") — fault injection seam.
//  3. If the canonical target exists, rename it to <target>.prev.
//  4. Rename staging → target. testfault.Maybe("snapshot-swap-mid")
//     sits between steps 3 and 4 and stops there without rolling back,
//     standing in for a crash.
//  5. fsync the parent directory to push the rename past metadata cache.
//  6. RemoveAll <target>.prev.
//
// If step 4 fails, the function attempts to roll <target>.prev back
// to the canonical path before returning the error, so an interrupted
// swap leaves the previous snapshot intact.
//
// The primitive is content-agnostic: it knows nothing about provenance
// markers, file contents, or the source tuple. Callers pre-populate
// staging before calling SwapSnapshotAtomic and clean up the staging
// directory on extraction errors. A snapshot the preflight puts back is said
// through reporter, or on stderr when it is nil.
func SwapSnapshotAtomic(target, staging string, reporter *Reporter) error {
	if target == "" {
		return errors.New("swap: target path is empty")
	}
	if staging == "" {
		return errors.New("swap: staging path is empty")
	}
	if target == staging {
		return errors.New("swap: target and staging paths are identical")
	}

	prev := target + config.PrevSuffix

	// Step 1: preflight. A missing target with a .prev beside it is a
	// swap that died between its renames; .prev is the only copy, so put
	// it back rather than delete it. Callers that carry local state into
	// staging restore before building it (see materializeAndSwap); this
	// is the last line for any that don't.
	restored, err := config.RestoreInterruptedSwap(target)
	if err != nil {
		return fmt.Errorf("swap: %w", err)
	}
	if restored {
		// A plain "niwa: " line, not the warning restoreInterruptedSwap
		// gives: it's what this swap has always printed. It goes to the
		// reporter's writer so a program using the library gets it, and
		// not on its own stderr.
		var out io.Writer = os.Stderr
		if reporter != nil {
			out = reporter.Writer()
		}
		config.ReportRestoredSwap(out, target)
	}
	// Any .prev still here sits beside a live target and is a leftover.
	// Use os.Lstat-aware removal so a planted symlink can't trick the
	// cleanup into traversing outside the workspace.
	if err := safeRemoveAll(prev); err != nil {
		return fmt.Errorf("swap: preflight cleanup of %s: %w", prev, err)
	}

	// Step 2: fault injection.
	if err := testfault.Maybe("snapshot-swap"); err != nil {
		return fmt.Errorf("swap: %w", err)
	}

	// Step 3: rename canonical out of the way (only if it exists).
	targetExists := false
	if info, err := os.Lstat(target); err == nil {
		if !info.IsDir() {
			return fmt.Errorf("swap: target %s exists but is not a directory", target)
		}
		targetExists = true
		if renameErr := os.Rename(target, prev); renameErr != nil {
			return fmt.Errorf("swap: rename %s to %s: %w", target, prev, renameErr)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("swap: stat %s: %w", target, err)
	}

	// Crash stand-in: return with target renamed away and staging not yet
	// in place, exactly what a process killed here leaves behind.
	if err := testfault.Maybe("snapshot-swap-mid"); err != nil {
		return fmt.Errorf("swap: %w", err)
	}

	// Step 4: rename staging into place. On failure, roll prev back.
	if err := os.Rename(staging, target); err != nil {
		if targetExists {
			if rollbackErr := os.Rename(prev, target); rollbackErr != nil {
				return fmt.Errorf("swap: rename staging %s to %s: %w (rollback also failed: %v)",
					staging, target, err, rollbackErr)
			}
		}
		return fmt.Errorf("swap: rename %s to %s: %w", staging, target, err)
	}

	// Step 5: fsync the parent directory so the rename is durable.
	parent := filepath.Dir(target)
	if dir, err := os.Open(parent); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}

	// Step 6: remove the previous snapshot. Best-effort: a failure
	// here leaves an orphan that the next swap's preflight cleanup
	// will sweep up.
	if targetExists {
		_ = safeRemoveAll(prev)
	}

	return nil
}

// safeRemoveAll removes path, refusing to follow symlinks at the top
// level. If path is a symlink itself, only the link is removed (not
// the target). For a directory, RemoveAll handles the recursion;
// because RemoveAll itself doesn't follow symlinks during traversal,
// any symlinks inside the dir are removed without their targets.
//
// When RemoveAll fails with a permission error, it makes every directory
// under path owner-writable and retries once. That covers the read-only
// directories local paths can bring into a snapshot. It is best-effort:
// chmod errors are swallowed, so a directory it can't make writable still
// leaves path behind and the retry's error is returned. Callers point it
// only at niwa-owned trees (staging, .prev), never at user data.
func safeRemoveAll(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return os.Remove(path)
	}
	if err := os.RemoveAll(path); err == nil || !errors.Is(err, fs.ErrPermission) {
		return err
	}
	// A read-only directory refuses the removal of its entries. The config
	// dir can hold one now that local paths ride across the swap, and a
	// leftover .prev would fail every later swap's preflight, so make the
	// directories owner-writable and try again. WalkDir does not follow
	// symlinks, so only directories inside path are touched.
	_ = filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			if info, statErr := d.Info(); statErr == nil {
				_ = os.Chmod(p, info.Mode().Perm()|0o700)
			}
		}
		return nil
	})
	return os.RemoveAll(path)
}
