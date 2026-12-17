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
