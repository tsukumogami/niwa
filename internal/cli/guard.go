package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The guard a command that removes an instance on request runs first: niwa
// retire, and later niwa discard. Such a command must come from a person or
// a program outside the workspace's instances, never from a session inside
// one, since that session would be removing the ground it stands on. niwa
// release add and withdraw run it too, in its fail-closed form: a session
// must not release, or drop a release of, its own work.

// The seams the guard reads, so a test can put the command anywhere.
var (
	guardGetwd     = os.Getwd
	guardLookupEnv = os.LookupEnv
	guardParentPID = os.Getppid
	guardEnumerate = workspace.EnumerateInstances
)

// maxGuardAncestors bounds the walk up the process tree, so a listing with a
// parent loop can't keep the guard going.
const maxGuardAncestors = 64

// insideInstance reports whether the command runs from inside an instance of
// the workspace at workspaceRoot, and why when it does. It does when:
//
//   - the working directory is at or below an instance's directory;
//   - NIWA_DISPATCH_ID or NIWA_REAP_KEY is set to a non-empty value, which
//     marks a dispatched session and a reap's on-reap command;
//   - a process the command descends from has its working directory at or
//     below an instance's directory.
//
// Each path is compared as given and with symlinks resolved. A process
// listing that can't be read decides nothing: the first two checks still
// stand, and the command goes on.
func insideInstance(ctx context.Context, workspaceRoot string) (bool, string) {
	return insideInstanceCheck(ctx, workspaceRoot, false)
}

// insideInstanceStrict is insideInstance for a command that must fail
// closed, such as niwa release add and withdraw: an instance list that can't
// be enumerated, a working directory that can't be read and a process
// listing that can't be read each count as inside, with the reason saying
// what couldn't be read, and so does a process the walk up the tree reaches
// that the listing doesn't hold. The fail-open form stops its walk there.
func insideInstanceStrict(ctx context.Context, workspaceRoot string) (bool, string) {
	return insideInstanceCheck(ctx, workspaceRoot, true)
}

func insideInstanceCheck(ctx context.Context, workspaceRoot string, strict bool) (bool, string) {
	for _, name := range []string{"NIWA_DISPATCH_ID", "NIWA_REAP_KEY"} {
		if v, ok := guardLookupEnv(name); ok && v != "" {
			return true, name + " is set, so this runs inside a dispatched session or a reap's command"
		}
	}
	instances, err := guardEnumerate(workspaceRoot)
	if err != nil {
		if strict {
			return true, "the workspace's instances couldn't be listed, so niwa can't tell this runs outside them: " + err.Error()
		}
		return false, ""
	}
	if len(instances) == 0 {
		return false, ""
	}
	cwd, err := guardGetwd()
	switch {
	case err == nil:
		if inst, ok := pathInInstance(cwd, instances); ok {
			return true, "the working directory is inside instance " + filepath.Base(inst)
		}
	case strict:
		return true, "the working directory couldn't be read, so niwa can't tell this runs outside the instances: " + err.Error()
	}
	env := newRemovalEnv(workspaceRoot, userHomeDir(), os.Getenv("PATH"))
	listing := listProcessesFunc(ctx, env)
	if listing == nil || listing.Err != nil {
		if strict {
			why := "no listing"
			if listing != nil {
				why = listing.Err.Error()
			}
			return true, "the process listing couldn't be read, so niwa can't tell no process this runs under is inside an instance: " + why
		}
		return false, ""
	}
	byPID := make(map[int]removal.Process, len(listing.Procs))
	for _, p := range listing.Procs {
		byPID[p.PID] = p
	}
	seen := map[int]bool{}
	pid := guardParentPID()
	for i := 0; i < maxGuardAncestors && pid > 1 && !seen[pid]; i++ {
		seen[pid] = true
		p, ok := byPID[pid]
		if !ok {
			// A process this command runs under that the listing doesn't
			// hold could be inside an instance: the strict guard can't place
			// the run, so it counts as inside.
			if strict {
				return true, fmt.Sprintf("process %d this command runs under isn't in the process listing, so niwa can't tell it runs outside the instances", pid)
			}
			break
		}
		if p.Cwd != "" {
			if inst, ok := pathInInstance(p.Cwd, instances); ok {
				return true, "a process this command runs under is inside instance " + filepath.Base(inst)
			}
		}
		pid = p.PPID
	}
	return false, ""
}

// pathInInstance returns the instance in instances that p is at or below,
// comparing each as given and with symlinks resolved.
func pathInInstance(p string, instances []string) (string, bool) {
	forms := func(s string) []string {
		s = filepath.Clean(s)
		out := []string{s}
		if r, err := filepath.EvalSymlinks(s); err == nil && r != s {
			out = append(out, r)
		}
		return out
	}
	pf := forms(p)
	for _, inst := range instances {
		for _, i := range forms(inst) {
			for _, q := range pf {
				if removal.PathWithin(q, i) {
					return inst, true
				}
			}
		}
	}
	return "", false
}
