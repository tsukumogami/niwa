package cli

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/watch"
)

// stagedCallerPart is the part of the staged-caller check that refused.
type stagedCallerPart int

const (
	// stagedCallerMarked: this process carries the staged-session variable.
	stagedCallerMarked stagedCallerPart = iota
	// stagedCallerAncestor: a process above this one does; detail names it.
	stagedCallerAncestor
	// stagedCallerInInstance: the working directory is in or under a staged
	// instance; detail is the instance's path.
	stagedCallerInInstance
	// stagedCallerUnknown: something the check needs can't be read, so a
	// staged caller can't be ruled out; detail says what.
	stagedCallerUnknown
)

// stagedCallerFinding is why a caller counts as staged, or can't be shown not
// to be.
type stagedCallerFinding struct {
	part   stagedCallerPart
	detail string
}

// stagedCaller reports why the caller, with working directory cwd, may be a
// session staged in the workspace at root, or nil when it isn't one. It reads
// the staged-session variable, then this process's ancestors, then the
// working directory against every staged record, and fails closed: ancestors,
// a working directory or a record it can't read is a finding. Each command
// words its own refusal from the finding.
func stagedCaller(root, cwd string) *stagedCallerFinding {
	if f := stagedCallerProcess(); f != nil {
		return f
	}
	return stagedCallerPlace(root, cwd)
}

// stagedCallerProcess is stagedCaller's two parts that need no workspace.
func stagedCallerProcess() *stagedCallerFinding {
	if os.Getenv(config.StagedSessionEnv) != "" {
		return &stagedCallerFinding{part: stagedCallerMarked}
	}
	switch anc := decideStagedAncestry(); anc.Verdict {
	case callerplace.AncestryNone:
		return nil
	case callerplace.AncestryAgent:
		return &stagedCallerFinding{part: stagedCallerAncestor, detail: anc.Detail}
	default:
		return stagedUnknown("niwa can't read this process's ancestors to rule out a staged session (%s)", anc.Detail)
	}
}

// stagedCallerPlace is stagedCaller's working-directory part.
func stagedCallerPlace(root, cwd string) *stagedCallerFinding {
	real, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return stagedUnknown("the working directory can't be resolved (%v)", err)
	}
	handles, err := watch.ListStagedHandles(root)
	if err != nil {
		return stagedUnknown("the staged records can't be listed to rule out a staged instance (%v)", err)
	}
	for _, h := range handles {
		rec, err := watch.LoadStagedRecord(root, h)
		if err != nil {
			return stagedUnknown("the staged record %s can't be read to rule out its instance (%v)", h, err)
		}
		if rec.InstancePath == "" {
			continue
		}
		inst := rec.InstancePath
		if r, err := filepath.EvalSymlinks(inst); err == nil {
			inst = r
		}
		if removal.PathWithin(real, inst) || removal.PathWithin(cwd, rec.InstancePath) {
			return &stagedCallerFinding{part: stagedCallerInInstance, detail: rec.InstancePath}
		}
	}
	return nil
}

func stagedUnknown(format string, args ...any) *stagedCallerFinding {
	return &stagedCallerFinding{part: stagedCallerUnknown, detail: fmt.Sprintf(format, args...)}
}

// refuseStagedReviewCaller refuses niwa watch review to a caller that is a
// staged session or may be one, in any workspace of roots: a review session
// of one workspace could name a review of another. Besides stagedCaller's
// parts it refuses a caller niwa knows, by its session mapping, as a niwa
// watch review's own session, wherever it runs from, since a review session
// carries no staged-session variable. Every other answer of that last check,
// an error included, is left alone: this guard is about staged sessions, not
// about who else may read a draft.
func refuseStagedReviewCaller(roots []string, cwd string) error {
	if f := stagedCallerProcess(); f != nil {
		return refuseReview(clidoc.ReasonCallerInStagedInstance, "%s", reviewStagedCallerDetail(f))
	}
	for _, root := range roots {
		if f := stagedCallerPlace(root, cwd); f != nil {
			return refuseReview(clidoc.ReasonCallerInStagedInstance, "%s", reviewStagedCallerDetail(f))
		}
		ans, err := decideCallerAuthority(root, cwd)
		if err == nil && ans.State == authority.StateNotDispatched && ans.Reason == authority.ReasonWatchMapping {
			return refuseReview(clidoc.ReasonCallerInStagedInstance, "this runs in a niwa watch review's own session; run it from a terminal")
		}
	}
	return nil
}

func reviewStagedCallerDetail(f *stagedCallerFinding) string {
	switch f.part {
	case stagedCallerMarked:
		return fmt.Sprintf("this runs in a staged session (%s is set); run it from a terminal", config.StagedSessionEnv)
	case stagedCallerAncestor:
		return fmt.Sprintf("an ancestor of this process is a staged session (%s); run it from a terminal", f.detail)
	case stagedCallerInInstance:
		return fmt.Sprintf("the working directory is inside the staged instance %s; run it from a terminal outside it", f.detail)
	}
	return f.detail
}
