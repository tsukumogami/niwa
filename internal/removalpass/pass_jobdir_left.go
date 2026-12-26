package removalpass

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A pass removes the job directories Claude Code left of a unit's sessions
// right before the instance, and those of a stored session record whose
// instance is already gone right before the record: each is the last thing
// that leads to the directory.

// jobDirFinisher is what removes the job directories left of the unit's
// sessions. letGo is what the unit's removal record lists.
func (a *PassActor) jobDirFinisher(unit removal.Unit, dirs UnitJobDirs, letGo []release.LetGo) *JobDirFinisher {
	return &JobDirFinisher{Calls: a.claude, WorkspaceRoot: a.Root, Policy: a.Policy, Unit: unit, LetGo: letGo, Known: dirs.ownBefore}
}

// leftJobDirs is the unit's mapped sessions that the pass's listing doesn't
// hold and whose job directory is still there, each directory shown to be the
// session's and vetted, or the reason the unit keeps. The rule judged the one
// of the session the unit was taken for, and a marked unit's were all judged;
// the others are judged here.
func (a *PassActor) leftJobDirs(t PassUnit, unit removal.Unit, f *JobDirFinisher) ([]ClaudeSessionRow, KeepWhy) {
	owners, why := a.unitOwners(t, "the session store can't be read, so whether a job directory was left behind is unknown")
	if len(owners) == 0 || why.Reason != "" {
		return nil, why
	}
	rows, err := a.claudeListing()
	if err != nil {
		return nil, FailedWhy("Claude Code's sessions could not be listed: " + err.Error())
	}
	left, err := f.LeftSessions(owners, rows)
	if err != nil {
		return nil, FailedWhy(err.Error())
	}
	for _, s := range left {
		dir, err := f.Check(a.Ctx, s)
		if err == nil && dir != "" && !unit.Marked && s.SessionID != t.SessionID {
			if kept := f.judge(a.Ctx, s, dir); kept != nil {
				err = kept
			}
		}
		if err != nil {
			return nil, jobDirWhy(err)
		}
	}
	return left, KeepWhy{}
}

// jobDirWhy is the keep for a job directory that wasn't removed.
func jobDirWhy(err error) KeepWhy {
	return KeepWhy{Reason: err.Error() + strings.TrimSuffix(VetRemedy(err), "."), Answer: VetAnswer(err)}
}

// removeLeftJobDirs removes the job directories of left, in order. The first
// that can't be removed stops it. began reports whether anything is gone.
func (a *PassActor) removeLeftJobDirs(f *JobDirFinisher, left []ClaudeSessionRow) (began bool, why KeepWhy) {
	for _, s := range left {
		if err := f.Remove(a.Ctx, s); err != nil {
			var kept *JobDirKeptError
			return began || errors.As(err, &kept) && kept.Began, jobDirWhy(err)
		}
		began = true
	}
	return began, KeepWhy{}
}

// storedJobDirs removes the job directory left of a stored session record whose
// instance is gone. One is made for each record, and its environment, policy
// and listings only once that record's directory is found, so a record without
// one makes no scratch directory and lists nothing. The pass makes one more to
// order the records, which only looks.
type storedJobDirs struct {
	root, jobsDir string
	f             *JobDirFinisher
	env           *removal.Env
}

func (d *storedJobDirs) finisher() *JobDirFinisher {
	if d.f == nil {
		d.env = NewRemovalEnv(d.root, enginebase.HomeDir(), os.Getenv("PATH"))
		cfg, cfgErr := sessionlist.LoadWorkspaceConfig(d.root)
		policy := RemovalPolicy(cfg, d.env)
		policy.ConfigError = cfgErr
		policy.Now = time.Now()
		// No LetGo: no removal record is written for a stored session record,
		// so a directory where the rule lets go of a leftover commit stays.
		d.f = &JobDirFinisher{Calls: passClaudeCalls(d.env, d.root, d.jobsDir), WorkspaceRoot: d.root, Policy: policy}
	}
	return d.f
}

func (d *storedJobDirs) close() {
	if d.env != nil {
		d.env.Close()
	}
}

// left reports whether m's job directory is still there, or can't be shown to
// be gone.
func (d *storedJobDirs) left(m workspace.SessionMapping) bool {
	if !ObservedAgentMapping(m.Agent) {
		return false
	}
	_, gone := removal.FindJobDir(d.jobsDir, m.SessionID)
	return !gone
}

// remove removes m's job directory when it is still there. When it can't, it
// prints the kept line and reports false, and m's record stays: it is the
// last thing that leads to the directory.
func (d *storedJobDirs) remove(m workspace.SessionMapping, deadline time.Time, out io.Writer) bool {
	if !d.left(m) {
		return true
	}
	ctx := context.Background()
	if !deadline.IsZero() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline)
		defer cancel()
	}
	f := *d.finisher()
	name := m.SessionID
	if m.InstancePath != "" {
		name = filepath.Base(m.InstancePath)
		f.Unit = removal.Unit{Name: name, InstancePath: m.InstancePath}
	}
	err := f.Remove(ctx, MappedSessionRow(m.SessionID))
	if err == nil {
		return true
	}
	why := jobDirWhy(err)
	fmt.Fprintf(out, "niwa: kept %s: %s: %s; the session's record stays, and the next reap asks again\n",
		removal.ScrubEvidence(name, 80), KeptWord(why.Answer), removal.ScrubEvidence(why.Reason, GateReasonMax))
	return false
}

// orderLeftLast moves the mappings with a job directory left behind to the
// end, keeping the order otherwise: judging and removing one can take the
// whole share, pass after pass, and must not keep the others waiting.
func (d *storedJobDirs) orderLeftLast(stored []workspace.SessionMapping) {
	left := make(map[string]bool, len(stored))
	for _, m := range stored {
		left[m.SessionID] = d.left(m)
	}
	slices.SortStableFunc(stored, func(x, y workspace.SessionMapping) int {
		switch {
		case left[x.SessionID] == left[y.SessionID]:
			return 0
		case left[y.SessionID]:
			return -1
		}
		return 1
	})
}
