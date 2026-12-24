package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The guard a command that removes an instance on request runs: niwa retire,
// and later niwa discard. Who may remove which instance is the caller
// placement's job. The guard only keeps the caller from removing the ground
// it stands on: its own working directory, or the working directory of a
// process it runs under, inside the instance it removes. niwa release add and
// withdraw run the wider form, insideInstanceStrict, against every instance.

// The seams the guard reads, so a test can put the command anywhere.
var (
	guardGetwd     = os.Getwd
	guardLookupEnv = os.LookupEnv
	guardParentPID = os.Getppid
	guardInstances = workspace.EnumerateInstances
	guardReadProc  = callerplace.ReadProc
)

// maxGuardAncestors bounds the walk up the process tree, so a listing with a
// parent loop can't keep the guard going.
const maxGuardAncestors = 64

// reapKeyRefusal reports why the command runs inside a reap's on-reap
// command, or "" when it doesn't: NIWA_REAP_KEY is set to a non-empty value.
// An on-reap command has no reason to remove an instance, so this only
// narrows what a caller may do.
func reapKeyRefusal() string {
	if v, ok := guardLookupEnv("NIWA_REAP_KEY"); ok && v != "" {
		return "NIWA_REAP_KEY is set, so this runs inside a reap's on-reap command"
	}
	return ""
}

// guardVerdict is what the not-under-target check found.
type guardVerdict uint8

const (
	// guardClear: neither the working directory nor any ancestor's is inside
	// the target.
	guardClear guardVerdict = iota
	// guardUnder: the working directory or an ancestor's is inside the
	// target.
	guardUnder
	// guardUnknown: the instances can't be enumerated or the process listing
	// can't be read, so niwa can't tell.
	guardUnknown
)

// underTarget reports whether the command runs from inside target, an
// instance of the workspace at workspaceRoot, and why. It does when the
// working directory, or the working directory of a process the command
// descends from, is at or below target. Each path is compared as given and
// with symlinks resolved.
//
// The check fails closed: when the workspace's instances can't be enumerated,
// the working directory can't be read, the process listing can't be read, an
// ancestor can't be accounted for, or the tree is deeper than
// maxGuardAncestors, it gives guardUnknown and the command refuses.
func underTarget(ctx context.Context, workspaceRoot, target string) (guardVerdict, string) {
	// The instance list is only a health probe: a workspace niwa can't
	// enumerate is one it can't judge. Only target is compared.
	if _, err := guardInstances(workspaceRoot); err != nil {
		return guardUnknown, "the workspace's instances can't be enumerated: " + err.Error()
	}
	return underInstances(ctx, workspaceRoot, []string{target})
}

// insideInstanceStrict reports whether niwa release add or withdraw runs from
// inside any instance of the workspace at workspaceRoot, and why when it
// does. A session must never release, or drop a release of, its own work, so
// this check fails closed: NIWA_DISPATCH_ID or NIWA_REAP_KEY set to a
// non-empty value counts as inside, and so does every case underInstances
// can't decide (instances that can't be enumerated, a working directory or
// process listing that can't be read, an ancestor it can't account for).
func insideInstanceStrict(ctx context.Context, workspaceRoot string) (bool, string) {
	for _, name := range []string{"NIWA_DISPATCH_ID", "NIWA_REAP_KEY"} {
		if v, ok := guardLookupEnv(name); ok && v != "" {
			return true, name + " is set, so this runs inside a dispatched session or a reap's command"
		}
	}
	instances, err := guardInstances(workspaceRoot)
	if err != nil {
		return true, "the workspace's instances couldn't be listed, so niwa can't tell this runs outside them: " + err.Error()
	}
	if len(instances) == 0 {
		return false, ""
	}
	verdict, why := underInstances(ctx, workspaceRoot, instances)
	switch verdict {
	case guardClear:
		return false, ""
	case guardUnder:
		return true, why
	default:
		return true, "niwa can't tell this runs outside the workspace's instances: " + why
	}
}

// underInstances reports whether the working directory, or the working
// directory of a process the command descends from, is at or below one of
// targets. Each path is compared as given and with symlinks resolved. It
// fails closed as underTarget does.
func underInstances(ctx context.Context, workspaceRoot string, targets []string) (guardVerdict, string) {
	cwd, err := guardGetwd()
	if err != nil {
		return guardUnknown, "the working directory can't be read: " + err.Error()
	}
	if inst, ok := pathInInstance(cwd, targets); ok {
		return guardUnder, "the working directory is inside instance " + filepath.Base(inst)
	}
	env := removalpass.NewRemovalEnv(workspaceRoot, enginebase.HomeDir(), os.Getenv("PATH"))
	listing := removalpass.ListProcessesFunc(ctx, env)
	if listing == nil {
		return guardUnknown, "the process listing can't be read"
	}
	if listing.Err != nil {
		return guardUnknown, "the process listing can't be read: " + listing.Err.Error()
	}
	byPID := make(map[int]removal.Process, len(listing.Procs))
	for _, p := range listing.Procs {
		byPID[p.PID] = p
	}
	// The walk ends clear only at the top of the tree (pid 1 or below) or at
	// a pid it has already seen. Every other way it can stop reads as
	// unknown: an ancestor it can't account for, or a tree deeper than the
	// cap.
	seen := map[int]bool{}
	pid := guardParentPID()
	for i := 0; pid > 1 && !seen[pid]; i++ {
		if i == maxGuardAncestors {
			return guardUnknown, fmt.Sprintf("the process tree is deeper than %d levels", maxGuardAncestors)
		}
		seen[pid] = true
		p, ok := byPID[pid]
		if ok && p.Cwd != "" {
			if inst, ok := pathInInstance(p.Cwd, targets); ok {
				return guardUnder, "a process this command runs under is inside instance " + filepath.Base(inst)
			}
			pid = p.PPID
			continue
		}
		// The listing leaves out, or has no working directory for, a process
		// it can't read. That is expected only of a process withheld from
		// this user (another user's, or one the kernel withholds from every
		// process of this user, as with sshd's session process or systemd
		// --user), the processes caller placement also reads past. The walk
		// goes on above such a process; any other gap reads as unknown.
		//
		// This doesn't stop an agent: any process can make itself
		// non-dumpable (prctl PR_SET_DUMPABLE) with no privilege, and the
		// walk then reads past it without seeing its working directory. It
		// is the same residual as placement's withheld-ancestor skip, which
		// the actor-attribution design accepts and only worker sandboxing
		// (#908) closes.
		info, err := guardReadProc(pid)
		if err != nil {
			return guardUnknown, fmt.Sprintf("process %d, which this command runs under, can't be read: %v", pid, err)
		}
		if !info.Withheld {
			return guardUnknown, fmt.Sprintf("the process listing has no working directory for process %d, which this command runs under", pid)
		}
		pid = info.PPid
	}
	return guardClear, ""
}

// pathInInstance returns the instance in instances that p is at or below,
// comparing each as given and in its canonical form.
func pathInInstance(p string, instances []string) (string, bool) {
	forms := func(s string) []string {
		s = filepath.Clean(s)
		out := []string{s}
		if r := workspace.CanonicalPath(s); r != s {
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
