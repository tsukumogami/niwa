package removal

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// The trim: a unit that stays keeps its clones and its session, but a build
// tree in it that nothing has used for a while is regenerable and only takes
// space. Evaluate names each such tree in Verdict.Trim; the pass removes them.
//
// A build tree is what the repository check classed as one: a git-ignored
// directory carrying a CACHEDIR.TAG with the standard signature, or one the
// workspace declares in build_trees. Evaluate offers one for the trim only
// when it is idle: no process in the pass's listing has its working
// directory in it or a file in it open, no repository is inside it (a .git
// directory or file in any letter case, or a git directory recognized by its
// structure), and
// nothing in it, the tree itself included, was written within the policy's
// TrimAfter of the pass's clock. A tree that fails any of these stays, with
// the reason in Verdict.TrimKept.

// TrimKept is a build tree the trim leaves in place, and why.
type TrimKept struct {
	// Tree is the build tree's path relative to the instance, ending in "/".
	Tree string
	// Reason says why it stays, naming a path where one decided it.
	Reason string
}

// trimLiveness reports whether a unit's liveness lets its build trees be
// trimmed: its session is gone or stopped. A session still there, or one
// whose liveness wasn't read, could be writing into a tree.
func trimLiveness(l Liveness) bool {
	return l == LivenessGone || l == LivenessStopped
}

// judgeTrim fills v.Trim and v.TrimKept for a unit the rule keeps, and makes
// the verdict KeepAndTrim when any tree is idle. It reads and never writes.
func judgeTrim(ctx context.Context, u Unit, p Policy, v *Verdict) {
	if v.Kind != Keep || !p.Trim || !trimLiveness(u.Liveness) {
		return
	}
	protected := keepProtectsTrees(v.Keep)
	for _, pc := range v.Paths {
		if pc.Class != ClassBuildTree || strings.HasPrefix(pc.Path, jobPrefix) {
			continue
		}
		tree := dirPath(pc.Path)
		if protected != "" {
			v.TrimKept = append(v.TrimKept, TrimKept{Tree: tree, Reason: protected})
			continue
		}
		if why := idleTree(ctx, u.InstancePath, tree, p); why != "" {
			v.TrimKept = append(v.TrimKept, TrimKept{Tree: tree, Reason: why})
			continue
		}
		v.Trim = append(v.Trim, tree)
	}
	sort.Strings(v.Trim)
	if len(v.Trim) > 0 {
		v.Kind = KeepAndTrim
	}
}

// The reasons the trim leaves every build tree of a unit for its keep
// record.
const (
	// TrimKeptProtected is a keep record whose protects lists build_tree.
	TrimKeptProtected = "protected by the keep record (build_tree)"
	// TrimKeptKeepUnreadable is a keep record that doesn't count, which may
	// have protected the trees.
	TrimKeptKeepUnreadable = "the keep record could not be read"
)

// keepProtectsTrees is why the unit's keep record keeps the trim out of all
// its build trees, or "" when it doesn't: the record protects build_tree,
// or it is there and doesn't count, so the trim can't tell that it
// doesn't.
func keepProtectsTrees(k KeepRead) string {
	switch {
	case !k.Present:
		return ""
	case k.Err != nil:
		return TrimKeptKeepUnreadable
	case k.Record.ProtectsBuildTrees():
		return TrimKeptProtected
	}
	return ""
}

// idleTree returns why the build tree at rel, relative to the instance,
// isn't idle, or "" when it is.
func idleTree(ctx context.Context, instance, rel string, p Policy) string {
	clean := strings.TrimSuffix(rel, "/")
	if _, err := cleanRel(clean); err != nil {
		return err.Error()
	}
	abs := filepath.Join(instance, filepath.FromSlash(clean))
	switch {
	case p.Processes == nil:
		return "no process listing was taken"
	case p.Processes.Err != nil:
		return "the process listing failed: " + p.Processes.Err.Error()
	}
	if procs := p.Processes.Within(abs); len(procs) > 0 {
		return fmt.Sprintf("process %d is using it", procs[0].PID)
	}
	if p.Now.IsZero() {
		return "the pass has no clock reading to date its last write"
	}
	newest, why := scanTree(ctx, instance, clean)
	if why != "" {
		return why
	}
	after := p.TrimAfter
	if after <= 0 {
		after = DefaultTrimAfter
	}
	if newest.After(p.Now.Add(-after)) {
		return fmt.Sprintf("written within trim_after (%s): its newest write is at %s",
			after, newest.UTC().Format(time.RFC3339))
	}
	return ""
}

// DefaultTrimAfter is the idle time a build tree needs when the policy gives
// none.
const DefaultTrimAfter = 24 * time.Hour

// scanTree walks the build tree at rel under instance without following a
// link and returns its newest modification time, the tree's own directory
// included. It returns a reason instead when the tree isn't a real directory
// on the instance's device, holds a repository or another filesystem, can't
// be read in full, or the pass's time runs out.
func scanTree(ctx context.Context, instance, rel string) (time.Time, string) {
	abs := filepath.Join(instance, filepath.FromSlash(rel))
	instInfo, err := os.Lstat(instance)
	if err != nil {
		return time.Time{}, "unreadable: the instance: " + errText(err)
	}
	dev, ok := walkDevice(instance, instInfo)
	if !ok {
		return time.Time{}, "unreadable: the instance's device can't be read"
	}
	if err := noLinkBelow(instance, abs); err != nil {
		return time.Time{}, "changed during the pass: " + err.Error()
	}
	var newest time.Time
	var stop string
	err = filepath.WalkDir(abs, func(path string, d fs.DirEntry, err error) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			stop = "the pass's time ran out"
			return ctxErr
		}
		label := relOrSelf(instance, path)
		if err != nil {
			stop = fmt.Sprintf("unreadable: %s: %s", label, errText(err))
			return err
		}
		info, err := d.Info()
		if err != nil {
			stop = fmt.Sprintf("unreadable: %s: %s", label, errText(err))
			return err
		}
		if path == abs && !info.IsDir() {
			stop = label + " is not a directory"
			return fs.SkipAll
		}
		if info.ModTime().After(newest) {
			newest = info.ModTime()
		}
		if isGitEntry(d.Name()) && path != abs {
			stop = "a repository at " + label
			return fs.SkipAll
		}
		if !info.IsDir() {
			return nil
		}
		if got, ok := walkDevice(path, info); !ok || got != dev {
			stop = "another filesystem at " + label
			return fs.SkipAll
		}
		if isGitDir(path) {
			stop = "a repository at " + label
			return fs.SkipAll
		}
		return nil
	})
	if stop != "" {
		return time.Time{}, stop
	}
	if err != nil {
		return time.Time{}, "the walk stopped: " + err.Error()
	}
	return newest, ""
}

// TrimTree removes the build tree at rel, relative to the instance, through
// the no-follow removal walk from a descriptor for the instance: the
// instance opened O_DIRECTORY|O_NOFOLLOW, every directory in the tree opened
// the same way relative to the one before it, and every entry removed
// relative to its parent's descriptor. Nothing is removed by path.
//
// The walk reads the whole tree before it removes anything. It stops at a
// .git entry or a git directory anywhere in the tree ("a repository at
// <path>"), at a directory on another device ("another filesystem at
// <path>"), and at anything that changed under it, keeping the rest of the
// tree. A stop is returned as a *WalkStop, and so is a mount point in the
// tree. A list of mounts that can't be read is a *VetError. Both keep all of it.
func TrimTree(instance, rel string) error {
	rel, err := cleanRel(strings.TrimSuffix(filepath.ToSlash(rel), "/"))
	if err != nil {
		return &WalkStop{Path: rel, Reason: err.Error()}
	}
	fd, err := retryEINTR(func() (int, error) { return unix.Open(instance, dirOpenFlags, 0) })
	if err != nil {
		return changed(".")
	}
	defer unix.Close(fd)
	return RemoveTreeAt(fd, instance, rel)
}
