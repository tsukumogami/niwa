package gate

import (
	"github.com/tsukumogami/niwa/internal/shellops"
)

// RunInfo is what a lookup learned about the workflow a target names: its
// file (.github/workflows/x.yml) and its own display name, never a run's
// title.
type RunInfo struct {
	Path string
	Name string
}

// RunLookup reads the workflow a target names. ok is false when it can't
// say: no gh, a failed or slow call, a reply that doesn't parse.
type RunLookup func(t shellops.RunTarget) (info RunInfo, ok bool)

// DecideRuns decides in, reading the workflows its re-runs and dispatches
// name only when that could change the verdict. The line is decided twice
// first: as it stands, every target still unresolved, and with every target
// dropped, as if each were a CI workflow. When the two agree, or the line as
// it stands fails or passes, no lookup can move the verdict, and in is
// returned as it stands with its verdict. Otherwise newLookup is called once
// and its lookup resolves the targets (see ResolveRuns). The returned Input
// holds the operations the verdict was decided on.
//
// The skip rests on Decide being monotone in each target: dropping a target
// (CI) never gives a more restrictive verdict than keeping it as
// release-workflow or unresolved, so the two decisions bound every outcome
// a lookup could give. A rule that made a dropped operation stricter than a
// kept one would break that.
func DecideRuns(in Input, p Policy, bind func() (Binding, error), mode Mode, newLookup func() RunLookup) (Input, Verdict) {
	v := Decide(in, p, bind, mode)
	if v.Failure != "" || v.Verdict == VerdictNone || !hasRuns(in.Operations) {
		return in, v
	}
	ci := in
	ci.Operations = ResolveRuns(in.Operations, func(shellops.RunTarget) (RunInfo, bool) { return RunInfo{}, true },
		func(string) bool { return false })
	if b := Decide(ci, p, bind, mode); b.Failure != "" || b.Verdict == v.Verdict {
		return in, v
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
// couldn't read stays unresolved, with the reason saying the lookup failed.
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
		switch {
		case !ok:
			op.Reason = ReasonRunLookup
			op.Run = nil
			out = append(out, op)
		case isRelease(info.Path) || info.Name != "" && isRelease(info.Name):
			op.Kind, op.CouldBe, op.Reason, op.Run = shellops.ReleaseWorkflow, nil, "", nil
			out = append(out, op)
		}
	}
	return out
}
