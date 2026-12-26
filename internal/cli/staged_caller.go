package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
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
	// stagedCallerUnreadable: the processes above this one can't be read, so a
	// staged one can't be ruled out; detail says what. A plain terminal has
	// none to rule out.
	stagedCallerUnreadable
	// stagedCallerUnknown: the working directory or the staged records can't
	// be read, so a staged caller can't be ruled out; detail says what. A
	// plain terminal in the same directory is refused too.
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
		return &stagedCallerFinding{part: stagedCallerUnreadable, detail: fmt.Sprintf("niwa can't read this process's ancestors to rule out a staged session (%s)", anc.Detail)}
	}
}

// stagedCallerPlace is stagedCaller's working-directory part.
func stagedCallerPlace(root, cwd string) *stagedCallerFinding {
	real, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return stagedUnknown("the working directory can't be resolved (%v)", err)
	}
	handles, err := watch.ListStagedHandlesOrNone(root)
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
// parts it refuses a caller a session mapping names as a niwa watch review's
// own session, wherever it runs from and whatever caller key it carries,
// since a review session carries no staged-session variable. It also refuses
// a caller decideCallerAuthority can't settle, with two exceptions. A caller
// key that one workspace doesn't know is settled when another names its
// session. A program marked only by having no terminal is let through, since
// bunki runs open and edit as an ordinary program and neither posts anything;
// a command that posts needs a check of its own. A caller that is settled as
// anyone else is let through: this guard is about staged sessions, not about
// who else may read a draft.
//
// Every root is checked before a caller that can't be settled is refused, so
// a staged caller is told so whichever workspace comes first.
func refuseStagedReviewCaller(roots []string, cwd string) error {
	if f := stagedCallerProcess(); f != nil {
		return refuseReview(clidoc.ReasonCallerInStagedInstance, "%s", reviewStagedCallerDetail(f))
	}
	var unknownKey, unsettled error
	for _, root := range roots {
		if f := stagedCallerPlace(root, cwd); f != nil {
			return refuseReview(clidoc.ReasonCallerInStagedInstance, "%s", reviewStagedCallerDetail(f))
		}
		own, err := reviewSessionIn(root)
		var ans decideCallerAnswer
		if err == nil && !own {
			ans, err = decideCallerAuthority(root, cwd)
		}
		var unknown *unknownCallerKeyError
		var noTerminal *noTerminalCallerError
		switch {
		case own || (err == nil && ans.State == authority.StateNotDispatched && ans.Reason == authority.ReasonWatchMapping):
			return refuseReview(clidoc.ReasonCallerInStagedInstance, "this runs in a niwa watch review's own session; %s", reviewWaysOut)
		case errors.As(err, &unknown):
			unknownKey = err
		case errors.As(err, &noTerminal):
		case err != nil && unsettled == nil:
			unsettled = err
		}
	}
	if unsettled == nil && unknownKey != nil && !callerKeyNamesASession(roots) {
		unsettled = unknownKey
	}
	if unsettled != nil {
		return refuseUnsettledReviewCaller(unsettled)
	}
	return nil
}

// reviewWaysOut is where niwa watch review open and edit work, and what still
// shows the draft from a chat: niwa watch draft checks no caller.
const reviewWaysOut = "niwa watch review open and edit work from a plain terminal outside any agent session, and niwa watch draft <name> still shows a review's draft from a chat"

// refuseUnsettledReviewCaller says why the caller can't be settled. Its
// reason word is its own, so a program can tell it from a staged caller's.
func refuseUnsettledReviewCaller(err error) error {
	return refuseReview(clidoc.ReasonCallerUnplaced, "niwa can't tell whether this runs in a review's own session (%v); %s", err, reviewWaysOut)
}

// reviewSessionIn reports whether root holds a niwa watch review's mapping
// for any session id the caller's variables or record name. A mapping that
// can't be read is an error.
func reviewSessionIn(root string) (bool, error) {
	c := readCallerSession(callerLaunchSpec(claudeLaunchSpec(), os.Getenv), os.Getenv)
	for _, id := range []string{c.Var, c.RecordID, c.RecordResumeID} {
		if !authority.ValidSessionID(id) {
			continue
		}
		m, err := workspace.ReadSessionMappingOrNone(root, id)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return false, err
		case m.Origin == workspace.MappingOriginWatch:
			return true, nil
		}
	}
	return false, nil
}

// callerKeyNamesASession reports whether the caller's key names its session
// in one of roots.
func callerKeyNamesASession(roots []string) bool {
	for _, root := range roots {
		if id, _ := callerplace.KeySession(root, os.Getenv(config.CallerKeyEnv)); id != "" {
			return true
		}
	}
	return false
}

func reviewStagedCallerDetail(f *stagedCallerFinding) string {
	switch f.part {
	case stagedCallerMarked:
		return fmt.Sprintf("this runs in a staged session (%s is set); run it from a terminal", config.StagedSessionEnv)
	case stagedCallerAncestor:
		return fmt.Sprintf("an ancestor of this process is a staged session (%s); run it from a terminal", f.detail)
	case stagedCallerInInstance:
		return fmt.Sprintf("the working directory is inside the staged instance %s; run it from a terminal outside it", f.detail)
	case stagedCallerUnreadable:
		return f.detail + "; " + reviewWaysOut
	}
	return f.detail
}
