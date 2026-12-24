package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// claude rm deletes the session's job directory, so a removal that will run
// it for a session judges that directory too, by the rule's own checks.
//
// The rule's unit holds one job directory. An instance can have several
// sessions to remove, so the instance is judged once, with the first one's
// directory, and judgeJobDir judges each other directory alone. A link
// between the instance and a directory judged alone can't be resolved and
// keeps, whatever it points at.

// jobPathPrefix starts the path of anything in a job directory in a check's
// paths, as internal/removal writes it.
const jobPathPrefix = "job:"

// doomedJobDir is the job directory claude rm will delete with a session.
type doomedJobDir struct {
	session claudeSessionRow
	dir     string
}

// label names the session and its directory at the start of a check's
// evidence, which is what the refusal, its document and the removal record
// all carry.
func (j doomedJobDir) label() string {
	return fmt.Sprintf("session %s's job directory %s: ", j.session.ID, j.dir)
}

// listJobsRoot lists the jobs root for vettedJobDirs. A variable so a test
// can fail this listing after the vet's own has passed.
var listJobsRoot = os.ReadDir

// jobsRootUnlistedError is a jobs root vettedJobDirs couldn't list: a check
// that couldn't run, not something found (vetAnswer).
type jobsRootUnlistedError struct {
	root string
	err  error
}

func (e *jobsRootUnlistedError) Error() string {
	return fmt.Sprintf("the jobs root can't be listed at %s: %s", e.root, errText(e.err))
}

func (e *jobsRootUnlistedError) Unwrap() error { return e.err }

// vettedJobDirs gives the job directory of each of sessions, the ones a
// removal will pass to claude rm, leaving out a session that has none. Call
// it only for sessions whose job-directory vet passed, and treat its error
// as a vet that failed: the removal removes nothing.
//
// It lists the jobs root itself, by the vet's own match, rather than ask
// removal.JobDirFor, whose empty answer means either no directory or a root
// it couldn't list. Reading the second as the first would leave a directory
// claude rm deletes unjudged.
func vettedJobDirs(cc *claudeCalls, sessions []claudeSessionRow) ([]doomedJobDir, error) {
	if len(sessions) == 0 {
		return nil, nil
	}
	entries, err := listJobsRoot(cc.jobsRoot)
	if err != nil {
		return nil, &jobsRootUnlistedError{root: cc.jobsRoot, err: err}
	}
	var out []doomedJobDir
	for _, s := range sessions {
		found := sessionJobDirs(entries, s.SessionID)
		switch len(found) {
		case 0:
		case 1:
			out = append(out, doomedJobDir{session: s, dir: filepath.Join(cc.jobsRoot, found[0])})
		default:
			return nil, fmt.Errorf("more than one job directory in %s matches session %s (%s)", cc.jobsRoot, s.SessionID, strings.Join(found, ", "))
		}
	}
	return out, nil
}

// judgeJobDir judges one session's job directory without its instance: the
// policy applies, and an empty directory stands in for the instance, which the
// rule needs to be there. A release lets go of work in the instance only, so
// none is passed. u.InstancePath is still the real instance, read only for
// whether it has a keep record: the rule counts job scratch as unique next to
// one. Every check comes back labelled.
func judgeJobDir(ctx context.Context, u removal.Unit, p removal.Policy, j doomedJobDir) removal.Verdict {
	empty, err := os.MkdirTemp("", "niwa-jobdir-")
	if err != nil {
		return labelJobChecks(removal.Verdict{Checks: []removal.Check{{
			Name: removal.CheckOutside, Class: removal.KeepCouldNotCheck,
			Evidence: "it couldn't be judged: " + errText(err),
		}}}, j, true)
	}
	defer os.Remove(empty)
	if _, err := os.Lstat(filepath.Join(u.InstancePath, filepath.FromSlash(removal.KeepRecordPath))); !errors.Is(err, fs.ErrNotExist) {
		p.JobScratchUnique = true
	}
	p.JudgedWorktrees = nil
	return labelJobChecks(removal.EvaluateHand(ctx, removal.Unit{
		Name:         u.Name,
		InstancePath: empty,
		JobDir:       j.dir,
	}, p), j, true)
}

// labelJobChecks puts j's label on the checks of v that are about the job
// directory: those that name a path in it, or every one when all is set. A
// labelled check with no path names the directory itself.
func labelJobChecks(v removal.Verdict, j doomedJobDir, all bool) removal.Verdict {
	for i := range v.Checks {
		c := &v.Checks[i]
		if !all && !jobPaths(c.Paths) {
			continue
		}
		c.Evidence = j.label() + c.Evidence
		if !jobPaths(c.Paths) {
			c.Paths = append([]string{jobPathPrefix}, c.Paths...)
		}
	}
	return v
}

// jobPaths reports whether any of paths is in a job directory.
func jobPaths(paths []string) bool {
	for _, p := range paths {
		if strings.HasPrefix(p, jobPathPrefix) {
			return true
		}
	}
	return false
}

// judgeWithJobDirs is the hand verdict of the unit and of every directory in
// jobs: the unit once, with the first directory, then each other one alone.
func judgeWithJobDirs(ctx context.Context, u removal.Unit, p removal.Policy, jobs []doomedJobDir) removal.Verdict {
	if len(jobs) == 0 {
		return removal.EvaluateHand(ctx, u, p)
	}
	u.JobDir, u.SessionID = jobs[0].dir, jobs[0].session.SessionID
	v := removal.EvaluateHand(ctx, u, p)
	// The record's job: paths were resolved against the first directory
	// alone. keepRecordJobFiles looks in every one and replaces what that
	// said.
	files := keepRecordJobFiles(v.Keep, jobs)
	if len(files) > 0 {
		var checks []removal.Check
		for _, c := range v.Checks {
			if c.Name != removal.CheckRecords || !jobPaths(c.Paths) {
				checks = append(checks, c)
			}
		}
		v.Checks = checks
	}
	v = addJobVerdict(labelJobChecks(v, jobs[0], false), removal.Verdict{Checks: files})
	for _, j := range jobs[1:] {
		v = addJobVerdict(v, judgeJobDir(ctx, u, p, j))
	}
	return v
}

// judgeJobDirsAlone is the verdict of jobs when the instance at instanceDir
// is already gone.
func judgeJobDirsAlone(ctx context.Context, env *removal.Env, workspaceRoot, instanceDir string, jobs []doomedJobDir) removal.Verdict {
	policy := handPolicy(workspaceRoot, env)
	ctx, cancel := context.WithTimeout(ctx, passDeadline)
	defer cancel()
	v := removal.Verdict{Kind: removal.Reap}
	for _, j := range jobs {
		v = addJobVerdict(v, judgeJobDir(ctx, removal.Unit{Name: filepath.Base(instanceDir), InstancePath: instanceDir}, policy, j))
	}
	return v
}

// addJobVerdict adds a job directory's verdict to v, with the leftover
// commits it lets go, for the removal record. A v that already keeps
// its unit stays as it is, so a unit whose build trees the pass trims still
// has them trimmed.
func addJobVerdict(v, job removal.Verdict) removal.Verdict {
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

// maxJobFilesNamed bounds how many files of a keep record one check names.
const maxJobFilesNamed = 3

// keepRecordJobFiles is the keep for each file the instance's keep record
// names in a job directory. Only a reap moves named files to the kept set; a
// hand removal deletes them with the directory. The record names no session,
// so each file is looked for in every directory of jobs, and one found in none
// or in more than one is kept without naming a session.
func keepRecordJobFiles(k removal.KeepRead, jobs []doomedJobDir) []removal.Check {
	if k.Err != nil {
		return nil
	}
	found := make([][]string, len(jobs))
	var unclear []string
	for _, f := range k.Files {
		if !strings.HasPrefix(f.Path, jobPathPrefix) {
			continue
		}
		in := -1
		for i, j := range jobs {
			if _, err := removal.ResolveRecorded(removal.Base{JobDir: j.dir}, f.Path); err != nil {
				continue
			}
			if in >= 0 {
				in = -1
				break
			}
			in = i
		}
		if in < 0 {
			unclear = append(unclear, f.Path)
		} else {
			found[in] = append(found[in], f.Path)
		}
	}
	var out []removal.Check
	for i, files := range found {
		if len(files) > 0 {
			out = append(out, removal.Check{Name: removal.CheckNamedFiles, Class: removal.KeepHeld, Paths: files,
				Evidence: jobs[i].label() + "it holds files the keep record names: " + nameJobFiles(files)})
		}
	}
	if len(unclear) > 0 {
		dirs := make([]string, 0, len(jobs))
		for _, j := range jobs {
			dirs = append(dirs, j.dir)
		}
		out = append(out, removal.Check{Name: removal.CheckNamedFiles, Class: removal.KeepHeld, Paths: unclear,
			Evidence: "the keep record names files in a job directory and niwa can't tell which session's it means: " +
				nameJobFiles(unclear) + "; it looked in " + strings.Join(dirs, ", ")})
	}
	return out
}

// nameJobFiles lists paths, counting those past maxJobFilesNamed.
func nameJobFiles(paths []string) string {
	if len(paths) <= maxJobFilesNamed {
		return strings.Join(paths, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(paths[:maxJobFilesNamed], ", "), len(paths)-maxJobFilesNamed)
}

// waivedLosses is waived items as the losses a removal's document lists: one
// of kind held each, with the check, its evidence and its paths.
func waivedLosses(items []release.Waived) []clidoc.Loss {
	var out []clidoc.Loss
	for _, w := range items {
		l := clidoc.Loss{Kind: string(workspace.LossHeld), Check: w.Check, Paths: w.Paths}
		if v, ok := clidoc.Clean(w.Evidence); ok {
			l.Evidence = v
		}
		out = append(out, l)
	}
	return out
}

// jobWaived is the waived items that are in a job directory.
func jobWaived(items []release.Waived) []release.Waived {
	var out []release.Waived
	for _, w := range items {
		if jobPaths(w.Paths) {
			out = append(out, w)
		}
	}
	return out
}
