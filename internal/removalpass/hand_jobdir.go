package removalpass

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/tsukumogami/niwa/internal/removal"
)

// claude rm deletes the session's job directory, so a removal that will run
// it for a session judges that directory too, by the rule's own checks.
//
// The rule's unit holds one job directory. An instance can have several
// sessions to remove, so the instance is judged once, with the first one's
// directory, and JudgeJobDir judges each other directory alone. A link
// between the instance and a directory judged alone can't be resolved and
// keeps, whatever it points at.

// JobPathPrefix starts the path of anything in a job directory in a check's
// paths, as internal/removal writes it.
const JobPathPrefix = "job:"

// DoomedJobDir is the job directory claude rm will delete with a session.
type DoomedJobDir struct {
	Session ClaudeSessionRow
	Dir     string
}

// label names the session and its directory at the start of a check's
// evidence, which is what the refusal, its document and the removal record
// all carry.
func (j DoomedJobDir) Label() string {
	return fmt.Sprintf("session %s's job directory %s: ", j.Session.ID, j.Dir)
}

// ListJobsRoot lists the jobs root for vettedJobDirs. A variable so a test
// can fail this listing after the vet's own has passed.
var ListJobsRoot = os.ReadDir

// JobsRootUnlistedError is a jobs root vettedJobDirs couldn't list: a check
// that couldn't run, not something found (VetAnswer).
type JobsRootUnlistedError struct {
	Root string
	Err  error
}

func (e *JobsRootUnlistedError) Error() string {
	return fmt.Sprintf("the jobs root can't be listed at %s: %s", e.Root, ErrText(e.Err))
}

func (e *JobsRootUnlistedError) Unwrap() error { return e.Err }

// JudgeJobDir judges one session's job directory without its instance: the
// policy applies, and an empty directory stands in for the instance, which the
// rule needs to be there. A release lets go of work in the instance only, so
// none is passed. u.InstancePath is still the real instance, read only for
// whether it has a keep record: the rule counts job scratch as unique next to
// one. Every check comes back labelled.
func JudgeJobDir(ctx context.Context, u removal.Unit, p removal.Policy, j DoomedJobDir) removal.Verdict {
	empty, err := os.MkdirTemp("", "niwa-jobdir-")
	if err != nil {
		return LabelJobChecks(removal.Verdict{Checks: []removal.Check{{
			Name: removal.CheckOutside, Class: removal.KeepCouldNotCheck,
			Evidence: "it couldn't be judged: " + ErrText(err),
		}}}, j, true)
	}
	defer os.Remove(empty)
	if _, err := os.Lstat(filepath.Join(u.InstancePath, filepath.FromSlash(removal.KeepRecordPath))); !errors.Is(err, fs.ErrNotExist) {
		p.JobScratchUnique = true
	}
	p.JudgedWorktrees = nil
	return LabelJobChecks(removal.EvaluateHand(ctx, removal.Unit{
		Name:         u.Name,
		InstancePath: empty,
		JobDir:       j.Dir,
	}, p), j, true)
}

// LabelJobChecks puts j's label on the checks of v that are about the job
// directory: those that name a path in it, or every one when all is set. A
// labelled check with no path names the directory itself.
func LabelJobChecks(v removal.Verdict, j DoomedJobDir, all bool) removal.Verdict {
	for i := range v.Checks {
		c := &v.Checks[i]
		if !all && !JobPaths(c.Paths) {
			continue
		}
		c.Evidence = j.Label() + c.Evidence
		if c.What != "" {
			c.What = j.Label() + c.What
		}
		if !JobPaths(c.Paths) {
			c.Paths = append([]string{JobPathPrefix}, c.Paths...)
		}
	}
	return v
}

// JobPaths reports whether any of paths is in a job directory.
func JobPaths(paths []string) bool {
	for _, p := range paths {
		if strings.HasPrefix(p, JobPathPrefix) {
			return true
		}
	}
	return false
}

// AddJobVerdict adds a job directory's verdict to v, with the leftover
// commits it lets go, for the removal record. A v that already keeps
// its unit stays as it is, so a unit whose build trees the pass trims still
// has them trimmed.
func AddJobVerdict(v, job removal.Verdict) removal.Verdict {
	v.Checks = append(v.Checks, job.Checks...)
	v.LetGo = append(v.LetGo, job.LetGo...)
	if len(job.Repos) > 0 {
		v.Jobs = append(v.Jobs, job)
	}
	if len(v.Checks) > 0 && v.Kind == removal.Reap {
		v.Kind = removal.Keep
	}
	return v
}
