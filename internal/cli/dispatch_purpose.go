package cli

// The dispatch purpose: what a dispatch is for, delivery or evaluation, so a
// team can tell runs that ship work from runs that exercise a skill or
// workflow in its own telemetry.
//
// --purpose is checked before the workspace is resolved, and resolved at
// step (2e) beside the principal, from the flag and the parent dispatch's
// lineage entry (lineage.ResolvePurpose). The resolved purpose is written in
// four places: the lineage entry's purpose member, the niwa.dispatch.purpose
// resource attribute, NIWA_DISPATCH_PURPOSE in the worker's settings env and
// process environment (and so the launch record), and the session mapping's
// purpose field, which `niwa list --json` shows.

const dispatchPurposeFlagUsage = "what the dispatch is for: delivery (work that ships) or evaluation (a run that exercises a skill or workflow). It is recorded in the lineage entry, the worker's telemetry as niwa.dispatch.purpose, its environment as NIWA_DISPATCH_PURPOSE, and the session mapping. Without it, the dispatch inherits its parent dispatch's purpose, if any. Under an evaluation parent, delivery is recorded as evaluation, with a warning"
