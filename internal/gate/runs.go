package gate

import (
	"github.com/tsukumogami/niwa/internal/shellops"
)

// RunInfo is what a lookup learned about a workflow run: the workflow file
// it ran (.github/workflows/x.yml) and the workflow's display name.
type RunInfo struct {
	Path string
	Name string
}

// RunLookup reads the run a target names. ok is false when it can't say:
// no gh, a failed or slow call, a reply that doesn't parse.
type RunLookup func(t shellops.RunTarget) (info RunInfo, ok bool)

// ResolveRuns decides each re-run that names its run from the run's
// workflow. A run of a workflow that isn't a release workflow is a plain CI
// re-run, which is no gated operation, so it's dropped. A run of a release
// workflow is release-workflow, decided by cut-release like any dispatch of
// one. A run the lookup couldn't read stays unresolved, with the reason
// saying the lookup failed. An operation that names no run, and every other
// operation, is kept as it is.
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
