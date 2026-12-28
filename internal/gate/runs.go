package gate

import (
	"cmp"
	"slices"
	"strings"

	"github.com/tsukumogami/niwa/internal/shellops"
)

// The reasons for a lookup that didn't say which workflow it is, beside
// ReasonRunLookup (gh is missing or failed).
const (
	// ReasonRunTimeLimit: the lookup's time limit passed before GitHub had
	// answered every read.
	ReasonRunTimeLimit = "run-time-limit"
	// ReasonRunAnswer: GitHub answered, and the answers don't settle which
	// workflow it is or what it's called.
	ReasonRunAnswer = "run-answer"
	// ReasonRunNotFound: GitHub answered that the run, the job or the
	// workflow doesn't exist, or that the branch doesn't hold the file.
	ReasonRunNotFound = "run-not-found"
	// ReasonRunLimit: the command needed more reads than one gate call
	// makes.
	ReasonRunLimit = "run-read-limit"
)

// RunInfo is what a lookup learned about the workflow a target names: its
// file (.github/workflows/x.yml) and its own display name, never a run's
// title. Neither is empty in an answer: GitHub gives a workflow whose file
// has no name its path as one.
type RunInfo struct {
	Path string
	Name string
	// Also holds the other names the workflow goes by where it runs, such
	// as the one its file has on the branch a dispatch names. One the
	// release list holds makes it a release workflow; none clears it.
	Also []string
	// Reason says why there is no answer, when there's none. Empty reads
	// as ReasonRunLookup.
	Reason string
	// NoFile, with ReasonRunNotFound, says the workflow is there and the
	// branch or tag the dispatch names doesn't hold its file.
	NoFile bool
}

// RunLookup reads the workflow a target names. ok is false when it can't
// say, and info.Reason then tells why.
type RunLookup func(t shellops.RunTarget) (info RunInfo, ok bool)

// DecideRuns decides in, reading the workflows its re-runs and dispatches
// name only when that could change the verdict. The line is decided three
// times first: as it stands (every target unresolved, as when every lookup
// fails), with every target dropped as a CI workflow, and with every target
// read as release-workflow. When the line as it stands fails, or all three
// verdicts agree, in is returned as it stands with its verdict. Otherwise
// newLookup is called once and its lookup resolves the targets (see
// ResolveRuns). The returned Input holds the operations the verdict was
// decided on.
//
// The skip rests on one assumption: a lookup that reads some targets as CI
// and others as releases gives a verdict no different from all three when
// they agree. Decide takes the most restrictive item, so each target's own
// outcome is one of the three and the line's verdict is the strictest of
// them.
func DecideRuns(in Input, p Policy, bind func() (Binding, error), mode Mode, newLookup func() RunLookup) (Input, Verdict) {
	v := Decide(in, p, bind, mode)
	if v.Failure != "" || !hasRuns(in.Operations) {
		return in, v
	}
	// Every target read as CI, then every target read as a release: with
	// the line as it stands (every lookup failed), these are the outcomes
	// a lookup can give.
	resolved := func(release bool) Verdict {
		out := in
		out.Operations = ResolveRuns(in.Operations, func(shellops.RunTarget) (RunInfo, bool) { return RunInfo{Path: "x", Name: "x"}, true },
			func(string) bool { return release })
		return Decide(out, p, bind, mode)
	}
	ci := resolved(false)
	if ci.Failure == "" && ci.Verdict == v.Verdict {
		if rel := resolved(true); rel.Failure == "" && rel.Verdict == v.Verdict {
			return in, v
		}
	}
	in.Operations = ResolveRuns(in.Operations, newLookup(), p.ShellopsOptions().IsReleaseWorkflow)
	return in, Decide(in, p, bind, mode)
}

func hasRuns(ops []shellops.Operation) bool {
	for _, op := range ops {
		if op.Run != nil && op.Kind == shellops.Unresolved {
			return true
		}
	}
	return false
}

// ResolveRuns decides each re-run or dispatch that names its run or
// workflow file from the workflow. One that isn't a release workflow is a
// plain CI workflow, which is no gated operation, so it's dropped. A release
// workflow is release-workflow, decided by cut-release. One the lookup
// couldn't read stays unresolved with the reason the lookup gave, and one
// whose path or any name came back empty with run-answer.
// An operation that names no target, and every other operation, is kept as
// it is.
func ResolveRuns(ops []shellops.Operation, lookup RunLookup, isRelease func(string) bool) []shellops.Operation {
	out := make([]shellops.Operation, 0, len(ops))
	for _, op := range ops {
		if op.Run == nil || op.Kind != shellops.Unresolved {
			out = append(out, op)
			continue
		}
		info, ok := lookup(*op.Run)
		names := append([]string{info.Path, info.Name}, info.Also...)
		if ok && slices.Contains(names, "") {
			info.Reason, ok = ReasonRunAnswer, false
		}
		switch {
		case !ok:
			op.Reason = cmp.Or(info.Reason, ReasonRunLookup)
			if info.NoFile {
				op.NoFile = op.Run
			}
			op.Run = nil
			out = append(out, op)
		case slices.ContainsFunc(names, isRelease):
			op.Kind, op.CouldBe, op.Reason, op.Run = shellops.ReleaseWorkflow, nil, "", nil
			out = append(out, op)
		}
	}
	return out
}

// hintRerunAnswer is ReasonRunAnswer's hint for a re-run. The lookup reads no
// file for one, so the dispatch's hint would ask for something that doesn't
// help.
const hintRerunAnswer = "GitHub's answers about the run, its job and its workflow are incomplete or don't agree, or the run has no jobs, so the gate can't tell its workflow; a new push or dispatch can start a fresh run, or a session holding cut-release can run it"

// hintTimeLimit is ReasonRunTimeLimit's hint. A job's re-run can take a round
// trip more than its run's, so its hint goes on with hintJobByRun.
const (
	hintTimeLimit = "the gate's time limit for reading a workflow (1 s at most) passed before GitHub had answered; run the command again"
	hintJobByRun  = ", or if it stays refused, re-run its run's failed jobs: gh run rerun <run id> --failed, with the same repository"
)

// namesJob reports whether a re-run's words name a job. It only words the
// refusal.
func namesJob(argv []string) bool {
	return slices.ContainsFunc(argv, func(w string) bool {
		return strings.HasPrefix(w, "--job") || strings.HasPrefix(w, "-j") || strings.Contains(w, "/actions/jobs/")
	})
}

// hintRerunNotFound is ReasonRunNotFound's hint for a re-run.
const hintRerunNotFound = "GitHub has no such run, job or workflow, or gh's login can't see the repository; check the id and the repository, since the same command stays refused"

// noFileHint is ReasonRunNotFound's hint for a dispatch whose workflow is
// there and whose branch or tag doesn't hold the file. It names both.
func noFileHint(t shellops.RunTarget) string {
	where := "the default branch"
	if t.Ref != "" {
		where = "a branch or tag named " + ShownPath(t.Ref, PathEnv{})
	}
	return "GitHub has no " + ShownPath(t.Workflow, PathEnv{}) + " on " + where + "; name a branch with it; the same command stays refused"
}

// Hints for the re-runs and dispatches no lookup is made for. Each says what
// to write so that one is, except for a repository dispatch, which starts
// whatever workflows listen for it.
const (
	hintRerunForm    = "run it as one plain gh command with nothing around it: one run or one --job by its id in digits, any repository once as OWNER/REPO, only flags the command has, no variable or wrapper, no https:// address"
	hintDispatchForm = "run one plain gh command, nothing around it: the workflow by its file (x.yml), any repository once as OWNER/REPO, any branch once by its plain ASCII name, any field written out with -f, only flags the command has, no https:// address"
	hintRepoDispatch = "a repository dispatch can start any workflow; dispatch the one you mean by its file, with gh workflow run x.yml"
)

// unlistedHint is the hint for an unresolved re-run or dispatch that wasn't
// looked up, picked by the words of its command. It only words the refusal.
func unlistedHint(argv []string) string {
	for _, w := range argv {
		w, _, _ = strings.Cut(strings.ToLower(w), "?")
		w = strings.TrimRight(w, "/")
		switch {
		case strings.Contains(w, "="):
			// A field's or an option's value.
		case w == "workflow":
			// gh workflow run: what comes after it can be any word.
			return hintDispatchForm
		case w == "rerun" || strings.HasSuffix(w, "/rerun") || strings.HasSuffix(w, "/rerun-failed-jobs"):
			return hintRerunForm
		case strings.HasSuffix(w, "/dispatches") && !strings.Contains(w, "/workflows/"):
			return hintRepoDispatch
		}
	}
	return hintDispatchForm
}
