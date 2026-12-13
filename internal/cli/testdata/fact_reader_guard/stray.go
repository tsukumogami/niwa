// Package stray is a fixture for the guard over the session fact readers'
// callers. It is parsed, never built: each function below calls a reader
// from a place the allowlist doesn't name, and the guard must report each.
package stray

type destroyer struct{}

func destroyLike(root string, c any) {
	_ = sessionModeFact(root, c)
	_ = sessionHold(root, "id")
}

func (destroyer) resetLike(c any) {
	_ = sessionActivity(c, nil)
	_ = buildSessionFacts(c)
}

func closureLike() {
	f := func() { _, _ = unitSessionFacts(nil, "", "", "", nil) }
	f()
}

var strayValue = keptByRule
