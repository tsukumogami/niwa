package niwa_test

import (
	"maps"
	"os"
	"slices"
	"testing"

	"github.com/tsukumogami/niwa"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/config"
)

// A program's calls count as the person's unless a sign of an agent's session
// is there, by the rule niwa dispatch has: all three go through for a caller
// niwa can't read everything about, and all three refuse, with nothing written,
// where an agent is found. TestCallers has the same rule beside niwa dispatch's.
func TestACallersSessionDecidesAllThreeCalls(t *testing.T) {
	w, opts := prepareHere(t)
	holder := niwa.Holder{Program: "a.program", CopyID: "copy-1"}
	first, err := niwa.PrepareInstance(t.Context(), opts)
	must(t, err)

	const agentsOwn = "inside-agent-session"
	const (
		none   = callerplace.AncestryNone
		agent  = callerplace.AncestryAgent
		unread = callerplace.AncestryUnknown
	)
	for _, c := range []struct {
		name  string
		env   map[string]string
		above callerplace.Verdict
		// beyond is what a look past a process it couldn't read finds, where
		// that is more than above says.
		beyond callerplace.Verdict
		agent  bool
	}{
		{name: "nothing above", above: none},
		{name: "a process above unread", above: unread},
		{name: "an agent variable set but empty", env: map[string]string{"CLAUDECODE": ""}, above: none},
		{name: "a caller key set but empty", env: map[string]string{config.CallerKeyEnv: ""}, above: unread},
		{name: "an agent above", above: agent, agent: true},
		{name: "an agent above a process unread", above: unread, beyond: agent, agent: true},
		{name: "an agent variable", env: map[string]string{"CLAUDECODE": "1"}, above: none, agent: true},
		{name: "an agent variable, a process above unread", env: map[string]string{"CLAUDECODE": "1"}, above: unread, agent: true},
		{name: "Codex's variable", env: map[string]string{callerplace.CodexThreadEnv: "t"}, above: none, agent: true},
		{name: "a caller key no session has", env: map[string]string{config.CallerKeyEnv: "planted-key"}, above: none, agent: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			for name, value := range c.env {
				must(t, os.Setenv(name, value))
				defer os.Unsetenv(name)
			}
			if c.beyond == none {
				c.beyond = c.above
			}
			walk := func(v callerplace.Verdict) func() callerplace.AncestryVerdict {
				return func() callerplace.AncestryVerdict {
					return callerplace.AncestryVerdict{Verdict: v, Detail: "process 7 of the test"}
				}
			}
			defer callerplace.StubWalks(walk(c.above), walk(c.beyond))()
			o := opts
			o.Env = os.Environ()
			ending := niwa.EndHoldOptions{InstancePath: first.Path, SessionID: registeredSession, Holder: holder}
			before := w.files(t)
			inst, err := niwa.PrepareInstance(t.Context(), o)
			if c.agent {
				reasonIs(t, err, agentsOwn)
				leavesOut(t, err, "planted")
				_, err = niwa.RegisterSession(t.Context(), first, niwa.RegisterOptions{SessionID: registeredSession, Holder: holder})
				reasonIs(t, err, agentsOwn)
				reasonIs(t, niwa.EndHold(t.Context(), ending), agentsOwn)
				if after := w.files(t); !maps.EqualFunc(before, after, sameFile) {
					t.Errorf("a refusal wrote something: %v before, %v after", slices.Sorted(maps.Keys(before)), slices.Sorted(maps.Keys(after)))
				}
				return
			}
			must(t, err)
			_, err = niwa.RegisterSession(t.Context(), inst, niwa.RegisterOptions{SessionID: registeredSession, Holder: holder})
			must(t, err)
			ending.InstancePath = inst.Path
			must(t, niwa.EndHold(t.Context(), ending))
		})
	}
}
