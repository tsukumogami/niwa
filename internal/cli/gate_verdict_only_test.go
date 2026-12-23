package cli

import (
	"testing"

	"github.com/tsukumogami/niwa/internal/gate"
)

// niwa gate explain lets niwa reap --verdict-only through, exactly as
// written, for a dispatched session and one niwa didn't dispatch, under the
// floor's niwa reap deny and under a workspace deny list naming niwa reap;
// every near miss is still denied.
func TestGateExplainReapVerdictOnly(t *testing.T) {
	gateTestEnv(t)
	for _, tc := range []struct {
		name, policy string
	}{
		{"floor", ""},
		{"workspace deny list", "[gate.commands]\ndeny = [\"curl\", \"niwa reap\"]\nask = [\"niwa config\"]\n"},
	} {
		_, inst := roleWorkspace(t, tc.policy)
		for _, session := range []string{showSessionA, showSessionB} {
			got := explainResults(t, inst, session, "niwa reap --verdict-only")[0]
			if got.Verdict != gate.VerdictNone || got.Rule != gate.RuleReapVerdictOnly {
				t.Errorf("%s, session %s: niwa reap --verdict-only = %+v, want allowed by %s", tc.name, session, got, gate.RuleReapVerdictOnly)
			}
			denied := []string{
				"niwa reap",
				"niwa reap --verdict-only --json",
				"niwa reap --verdict-only ws-1",
				"niwa reap --verdict-only=false",
				"niwa reap --verdict-only --verdict-only",
				"niwa reap --verdict-only; niwa reap",
				"niwa reap --verdict-only > out",
				"env niwa reap --verdict-only",
				"bash -c 'niwa reap --verdict-only'",
				"niwa reap $FLAG",
			}
			for i, r := range explainResults(t, inst, session, denied...) {
				if r.Verdict != gate.VerdictDeny || r.Rule == gate.RuleReapVerdictOnly {
					t.Errorf("%s, session %s: %s = %+v, want denied", tc.name, session, denied[i], r)
				}
			}
		}
	}
}
