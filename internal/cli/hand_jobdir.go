package cli

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// vettedJobDirs gives the job directory of each of sessions, the ones a
// removal will pass to claude rm, leaving out a session that has none. Call
// it only for sessions whose job-directory vet passed, and treat its error
// as a vet that failed: the removal removes nothing.
//
// It lists the jobs root itself, by the vet's own match, rather than ask
// removal.JobDirFor, whose empty answer means either no directory or a root
// it couldn't list. Reading the second as the first would leave a directory
// claude rm deletes unjudged.
func vettedJobDirs(cc *removalpass.ClaudeCalls, sessions []removalpass.ClaudeSessionRow) ([]removalpass.DoomedJobDir, error) {
	if len(sessions) == 0 {
		return nil, nil
	}
	entries, err := removalpass.ListJobsRoot(cc.JobsRoot)
	if err != nil {
		return nil, &removalpass.JobsRootUnlistedError{Root: cc.JobsRoot, Err: err}
	}
	var out []removalpass.DoomedJobDir
	for _, s := range sessions {
		found := removalpass.SessionJobDirs(entries, s.SessionID)
		switch len(found) {
		case 0:
		case 1:
			out = append(out, removalpass.DoomedJobDir{Session: s, Dir: filepath.Join(cc.JobsRoot, found[0])})
		default:
			return nil, fmt.Errorf("more than one job directory in %s matches session %s (%s)", cc.JobsRoot, s.SessionID, strings.Join(found, ", "))
		}
	}
	return out, nil
}

// withJobDir is u with the first directory of jobs as its job directory, the
// unit a hand removal's verdict and its second look are both given.
func withJobDir(u removal.Unit, jobs []removalpass.DoomedJobDir) removal.Unit {
	if len(jobs) > 0 {
		u.JobDir, u.SessionID = jobs[0].Dir, jobs[0].Session.SessionID
	}
	return u
}

// judgeWithJobDirs is the hand verdict of the unit and of every directory in
// jobs: the unit once, with the first directory, then each other one alone.
// u is the unit withJobDir returns for jobs.
func judgeWithJobDirs(ctx context.Context, u removal.Unit, p removal.Policy, jobs []removalpass.DoomedJobDir) removal.Verdict {
	if len(jobs) == 0 {
		return removal.EvaluateHand(ctx, u, p)
	}
	v := removal.EvaluateHand(ctx, u, p)
	// The record's job: paths were resolved against the first directory
	// alone. keepRecordJobFiles looks in every one and replaces what that
	// said.
	files := keepRecordJobFiles(v.Keep, jobs)
	if len(files) > 0 {
		var checks []removal.Check
		for _, c := range v.Checks {
			if c.Name != removal.CheckRecords || !removalpass.JobPaths(c.Paths) {
				checks = append(checks, c)
			}
		}
		v.Checks = checks
	}
	v = removalpass.AddJobVerdict(removalpass.LabelJobChecks(v, jobs[0], false), removal.Verdict{Checks: files})
	for _, j := range jobs[1:] {
		v = removalpass.AddJobVerdict(v, removalpass.JudgeJobDir(ctx, u, p, j))
	}
	return v
}

// judgeJobDirsAlone is the verdict of jobs when the instance at instanceDir
// is already gone.
func judgeJobDirsAlone(ctx context.Context, env *removal.Env, workspaceRoot, instanceDir string, jobs []removalpass.DoomedJobDir) removal.Verdict {
	policy := handPolicy(workspaceRoot, env)
	ctx, cancel := context.WithTimeout(ctx, removalpass.PassDeadline)
	defer cancel()
	v := removal.Verdict{Kind: removal.Reap}
	for _, j := range jobs {
		v = removalpass.AddJobVerdict(v, removalpass.JudgeJobDir(ctx, removal.Unit{Name: filepath.Base(instanceDir), InstancePath: instanceDir}, policy, j))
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
func keepRecordJobFiles(k removal.KeepRead, jobs []removalpass.DoomedJobDir) []removal.Check {
	if k.Err != nil {
		return nil
	}
	found := make([][]string, len(jobs))
	var unclear []string
	for _, f := range k.Files {
		if !strings.HasPrefix(f.Path, removalpass.JobPathPrefix) {
			continue
		}
		in := -1
		for i, j := range jobs {
			if _, err := removal.ResolveRecorded(removal.Base{JobDir: j.Dir}, f.Path); err != nil {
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
			what := jobs[i].Label() + "it holds files the keep record names"
			out = append(out, removal.Check{Name: removal.CheckNamedFiles, Class: removal.KeepHeld, Paths: files,
				What: what, Evidence: what + ": " + nameJobFiles(files)})
		}
	}
	if len(unclear) > 0 {
		dirs := make([]string, 0, len(jobs))
		for _, j := range jobs {
			dirs = append(dirs, j.Dir)
		}
		what := "the keep record names files in a job directory and niwa can't tell which session's it means"
		out = append(out, removal.Check{Name: removal.CheckNamedFiles, Class: removal.KeepHeld, Paths: unclear,
			What: what, Evidence: what + ": " +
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
		if removalpass.JobPaths(w.Paths) {
			out = append(out, w)
		}
	}
	return out
}
