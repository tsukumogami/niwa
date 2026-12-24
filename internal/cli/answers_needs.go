package cli

import (
	"time"

	"github.com/tsukumogami/niwa/internal/observe"
)

// needs is Config.Needs: the pass's gate asks the needs read on the pass's
// budget, once for each session the pass decides about on a dialog whose mode
// reads auto.
func (a *observerAnswers) needs(m observe.Marker, _ time.Time) observe.Needs {
	if a.gate == nil {
		a.gate = a.newGate()
	}
	return a.gate.Needs(m)
}

// needsConnected is Config.NeedsConnected. It runs nothing and spends no
// budget.
func (a *observerAnswers) needsConnected(m observe.Marker) bool {
	if a.gate == nil {
		a.gate = a.newGate()
	}
	return a.gate.NeedsConnected(m.WorkspaceRoot)
}
