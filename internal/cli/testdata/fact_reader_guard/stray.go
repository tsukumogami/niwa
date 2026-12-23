// Package stray is a fixture for the guard over the session fact readers'
// callers. It is parsed, never built: each function below calls a reader
// from a place the allowlist doesn't name, and the guard must report each.
package stray

type destroyer struct{}

func destroyLike(root string, c any) {
	_ = sessionlist.ModeFact(root, c)
	_ = sessionlist.Hold(root, "id")
}

func (destroyer) resetLike(c any) {
	_ = sessionlist.Activity(c, nil)
	_ = buildSessionFacts(c)
}

func closureLike() {
	f := func() { _, _ = removalpass.UnitSessionFacts(nil, "", "", "", nil) }
	f()
}

func (destroyer) cleanupLike() {
	_, _ = removalpass.UnitSessionFactsFunc(nil, "", "", "", nil)
	_, _ = runPass(nil, "", 0, nil)
}

func passLike() {
	g := func() {
		_, _ = reapWorkspaceResolved("", nil)
		reapOpportunistically("")
	}
	g()
}

var strayValue = keptByRule

var strayBackstop = reapBackstop
