package cli

import (
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa"
	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// What a caller gets from niwa dispatch and niwa authority change.
const (
	getsPerson  = "the person's" // what the same command gets from a terminal
	getsSession = "the session's"
	getsNothing = "nothing" // dispatch: no authority; authority change: refused
)

// callerRow is one caller, and what each command gave it before the rule
// that a launch or a grant change is the person's unless an agent is
// detected (was) and gives it now (is).
type callerRow struct {
	name string
	// env is what the caller's environment holds of an agent's variables
	// and the caller key.
	env      map[string]string
	above    callerplace.AncestryVerdict
	terminal bool
	listed   bool // the machine config lists dispatch
	// agent says a sign of an agent session is there.
	agent                   bool
	dispatchWas, dispatchIs string
	changeWas, changeIs     string
}

var (
	noAgentAbove = callerplace.AncestryVerdict{Verdict: callerplace.AncestryNone}
	agentAbove   = callerplace.AncestryVerdict{Verdict: callerplace.AncestryAgent, Detail: "process 5 is claude"}
	unreadAbove  = callerplace.AncestryVerdict{Verdict: callerplace.AncestryUnknown, Detail: "process 5's environment couldn't be read"}
)

func callerRows() []callerRow {
	marker, empty := map[string]string{"CLAUDECODE": "1"}, map[string]string{"CLAUDECODE": ""}
	id := map[string]string{"CLAUDE_CODE_SESSION_ID": callerSessionID}
	return []callerRow{
		{name: "a terminal, no agent", above: noAgentAbove, terminal: true,
			dispatchWas: getsPerson, dispatchIs: getsPerson, changeWas: getsPerson, changeIs: getsPerson},
		{name: "no terminal, no agent", above: noAgentAbove,
			dispatchWas: getsNothing, dispatchIs: getsPerson, changeWas: getsNothing, changeIs: getsPerson},
		// A desktop app the person opened: the desktop starts it with no
		// terminal, and nothing above it is an agent.
		{name: "a desktop app", above: noAgentAbove,
			dispatchWas: getsNothing, dispatchIs: getsPerson, changeWas: getsNothing, changeIs: getsPerson},
		{name: "no terminal, no agent, dispatch listed", above: noAgentAbove, listed: true,
			dispatchWas: getsPerson, dispatchIs: getsPerson, changeWas: getsNothing, changeIs: getsPerson},
		{name: "a terminal, a process above unread", above: unreadAbove, terminal: true,
			dispatchWas: getsNothing, dispatchIs: getsPerson, changeWas: getsNothing, changeIs: getsPerson},
		{name: "no terminal, a process above unread", above: unreadAbove,
			dispatchWas: getsNothing, dispatchIs: getsPerson, changeWas: getsNothing, changeIs: getsPerson},
		{name: "no terminal, a process above unread, dispatch listed", above: unreadAbove, listed: true,
			dispatchWas: getsNothing, dispatchIs: getsPerson, changeWas: getsNothing, changeIs: getsPerson},
		{name: "a terminal, an agent variable set but empty", env: empty, above: noAgentAbove, terminal: true,
			dispatchWas: getsPerson, dispatchIs: getsPerson, changeWas: getsNothing, changeIs: getsPerson},
		{name: "a terminal, a caller key set but empty", env: map[string]string{config.CallerKeyEnv: ""}, above: noAgentAbove, terminal: true,
			dispatchWas: getsPerson, dispatchIs: getsPerson, changeWas: getsNothing, changeIs: getsPerson},
		{name: "an agent variable set but empty, an agent above", env: empty, above: agentAbove, terminal: true, agent: true,
			dispatchWas: getsNothing, dispatchIs: getsNothing, changeWas: getsNothing, changeIs: getsNothing},
		{name: "a caller key set but empty, an agent above", env: map[string]string{config.CallerKeyEnv: ""}, above: agentAbove, agent: true,
			dispatchWas: getsNothing, dispatchIs: getsNothing, changeWas: getsNothing, changeIs: getsNothing},
		{name: "a session its caller key identifies", env: map[string]string{config.CallerKeyEnv: callerTestKey}, above: agentAbove, agent: true,
			dispatchWas: getsSession, dispatchIs: getsSession, changeWas: getsSession, changeIs: getsSession},
		{name: "a session its caller key identifies, no agent above", env: map[string]string{config.CallerKeyEnv: callerTestKey}, above: noAgentAbove, agent: true,
			dispatchWas: getsSession, dispatchIs: getsSession, changeWas: getsSession, changeIs: getsSession},
		{name: "a caller key that matches no session", env: map[string]string{config.CallerKeyEnv: otherTestKey}, above: noAgentAbove, terminal: true, agent: true,
			dispatchWas: getsNothing, dispatchIs: getsNothing, changeWas: getsNothing, changeIs: getsNothing},
		{name: "an agent variable", env: marker, above: noAgentAbove, terminal: true, agent: true,
			dispatchWas: getsNothing, dispatchIs: getsNothing, changeWas: getsNothing, changeIs: getsNothing},
		{name: "an agent variable, dispatch listed", env: marker, above: noAgentAbove, listed: true, agent: true,
			dispatchWas: getsNothing, dispatchIs: getsNothing, changeWas: getsNothing, changeIs: getsNothing},
		{name: "an agent above, a terminal", above: agentAbove, terminal: true, agent: true,
			dispatchWas: getsNothing, dispatchIs: getsNothing, changeWas: getsNothing, changeIs: getsNothing},
		{name: "an agent above, no terminal, dispatch listed", above: agentAbove, listed: true, agent: true,
			dispatchWas: getsNothing, dispatchIs: getsNothing, changeWas: getsNothing, changeIs: getsNothing},
		// The session variable alone, at a terminal with no agent above:
		// dispatch takes the cap of the session it names, or, when niwa
		// dispatched no such session, the person's. Authority change counts
		// it as an agent's either way.
		{name: "only the session variable, a terminal", env: id, above: noAgentAbove, terminal: true, agent: true,
			dispatchWas: getsSession, dispatchIs: getsSession, changeWas: getsNothing, changeIs: getsNothing},
		{name: "only the session variable, naming no dispatched session, a terminal", env: map[string]string{"CLAUDE_CODE_SESSION_ID": "0e0e0e0e-1111-4111-8111-0e0e0e0e0e0e"}, above: noAgentAbove, terminal: true, agent: true,
			dispatchWas: getsPerson, dispatchIs: getsPerson, changeWas: getsNothing, changeIs: getsNothing},
		{name: "only the session variable, no terminal", env: id, above: noAgentAbove, agent: true,
			dispatchWas: getsNothing, dispatchIs: getsNothing, changeWas: getsNothing, changeIs: getsNothing},
		{name: "only the session variable, a process above unread", env: id, above: unreadAbove, terminal: true, agent: true,
			dispatchWas: getsNothing, dispatchIs: getsNothing, changeWas: getsNothing, changeIs: getsNothing},
	}
}

// become makes this process look like the row's caller.
func (r callerRow) become(t *testing.T) {
	t.Helper()
	withoutAgentVariables(t)
	for name, value := range r.env {
		t.Setenv(name, value)
	}
	t.Cleanup(callerplace.StubAncestry(func() callerplace.AncestryVerdict { return r.above }))
	prev := callerHasTerminal
	callerHasTerminal = func() bool { return r.terminal }
	t.Cleanup(func() { callerHasTerminal = prev })
	prevChange := authorityChangeCaller
	realChangeCaller()
	t.Cleanup(func() { authorityChangeCaller = prevChange })
	prevWatch := watchCaller
	watchCaller = findCaller
	t.Cleanup(func() { watchCaller = prevWatch })
}

// TestCallers has each caller in callerRows run both commands. One with a sign
// of an agent session gets exactly what it did. The answer each command gave
// before is computed too, from the code that still decides it for niwa watch
// decide and niwa mode set.
func TestCallers(t *testing.T) {
	for _, r := range callerRows() {
		t.Run(r.name, func(t *testing.T) {
			if r.agent && (r.dispatchWas != r.dispatchIs || r.changeWas != r.changeIs) {
				t.Errorf("a caller with a sign of an agent changed: dispatch %s to %s, change %s to %s", r.dispatchWas, r.dispatchIs, r.changeWas, r.changeIs)
			}
			if (r.dispatchWas != getsNothing && r.dispatchIs != r.dispatchWas) || (r.changeWas != getsNothing && r.changeIs != r.changeWas) {
				t.Error("a caller that got something before gets something else now")
			}
			t.Run("dispatch", func(t *testing.T) {
				if was := r.dispatch(t, true); was != r.dispatchWas {
					t.Errorf("before: %s, want %s", was, r.dispatchWas)
				}
				if is := r.dispatch(t, false); is != r.dispatchIs {
					t.Errorf("now: %s, want %s", is, r.dispatchIs)
				}
			})
			t.Run("authority change", func(t *testing.T) {
				if was := r.change(t, true); was != r.changeWas {
					t.Errorf("before: %s, want %s", was, r.changeWas)
				}
				if is := r.change(t, false); is != r.changeIs {
					t.Errorf("now: %s, want %s", is, r.changeIs)
				}
			})
			t.Run("library", func(t *testing.T) { r.judgedAlike(t, !r.agent) })
		})
	}
}

// dispatch is what niwa dispatch gives the caller, before or now.
func (r callerRow) dispatch(t *testing.T, before bool) string {
	t.Helper()
	resetParentFrom(t)
	root, f := authorityWorkspace(t, r8aExample, "")
	inst := installedInstance(t, root, "test-ws-caller", "")
	writeShowRecord(t, inst, showRecord(parentDispatchID, authority.Supervised, authority.LayerWorkspace, authority.MergePR))
	keyedMapping(t, root, callerSessionID, inst, callerTestKey)
	machine := ""
	if r.listed {
		machine = dispatchListed
	}
	unattendedMachine(t, machine)
	r.become(t)
	if before {
		spec, _ := enginebase.DispatchLaunchSpec(agent.AgentClaude)
		c := readCallerSession(spec, os.Getenv).atRoot(root).attended(io.Discard, "dispatch", root, "")
		_, err := workspace.ReadSessionMapping(root, c.Var)
		switch {
		case c.KeySession != "" || (!c.RootAgent && c.Var != "" && err == nil):
			return getsSession
		case !c.RootAgent:
			return getsPerson
		}
		return getsNothing
	}
	// cut-release is one the ceiling allows a person and the session lacks.
	dispatchGrants = []string{"cut-release"}
	_, _, refused := runDispatchCmd(t, "do a thing")
	if refused != nil && f.provisionCalled != 0 {
		t.Error("the refused dispatch created an instance")
	}
	if refused == nil {
		if rec := readRecord(t, f); rec.ParentSessionSource == lineage.SourceStripped || len(rec.Grant) != 1 {
			t.Errorf("record = parent session %q, grant %v", rec.ParentSessionSource, rec.Grant)
		}
		return getsPerson
	}
	dispatchGrants = nil
	if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
		t.Fatalf("dispatch: %v\n%s", err, stderr)
	}
	if rec := readRecord(t, f); rec.ParentSessionID == callerSessionID && rec.ParentSessionSource != lineage.SourceStripped {
		return getsSession
	}
	wantHeldToNone(t, f, r.name)
	return getsNothing
}

// change is what niwa authority change gives the caller, before or now.
func (r callerRow) change(t *testing.T, before bool) string {
	t.Helper()
	f := newChangeFixture(t)
	keyedMappingFor(t, f, callerTestKey)
	r.become(t)
	if before {
		// Place reads this process's own terminal, so the row's stands in
		// where only the terminal is left to decide.
		placed := callerplace.Place(f.root)
		switch {
		case placed.Identified():
			return getsSession
		case placed.Kind != attribution.Agent && r.above.Verdict == callerplace.AncestryNone && r.terminal:
			return getsPerson
		}
		return getsNothing
	}
	_, stderr, err := runChangeCommand(t, "--session", modeTestSession, "--add", "close-issue", "-w", f.root)
	var wr *waitRefusal
	switch {
	case err == nil:
		return getsPerson
	case errors.As(err, &wr) && wr.word == clidoc.ReasonSelfChange:
		return getsSession
	case errors.As(err, &wr) && wr.word == clidoc.ReasonCallerUnplaced:
		return getsNothing
	}
	t.Fatalf("authority change: %v\n%s", err, stderr)
	return ""
}

// Codex's thread variable is a sign of an agent session for both commands,
// whatever else is set or found: the caller holds nothing, unless its caller
// key identifies its session.
func TestCallers_CodexVariable(t *testing.T) {
	const undispatched = "0e0e0e0e-1111-4111-8111-0e0e0e0e0e0e"
	codexAbove := callerplace.AncestryVerdict{Verdict: callerplace.AncestryAgent, Detail: "process 5 is codex"}
	for _, beside := range []struct {
		name string
		env  map[string]string
		want string
	}{
		{"alone", nil, getsNothing},
		{"Claude Code's marker", map[string]string{"CLAUDECODE": "1"}, getsNothing},
		{"the session variable", map[string]string{"CLAUDE_CODE_SESSION_ID": callerSessionID}, getsNothing},
		{"the session variable of a session niwa didn't dispatch", map[string]string{"CLAUDE_CODE_SESSION_ID": undispatched}, getsNothing},
		{"the marker and the session variable", map[string]string{"CLAUDECODE": "1", "CLAUDE_CODE_SESSION_ID": callerSessionID}, getsNothing},
		{"a caller key that matches no session", map[string]string{config.CallerKeyEnv: otherTestKey}, getsNothing},
		{"its session's caller key", map[string]string{config.CallerKeyEnv: callerTestKey}, getsSession},
		{"its session's caller key and the session variable", map[string]string{config.CallerKeyEnv: callerTestKey, "CLAUDE_CODE_SESSION_ID": callerSessionID}, getsSession},
	} {
		for above, verdict := range map[string]callerplace.AncestryVerdict{"no agent above": noAgentAbove, "an agent above": codexAbove, "a process above unread": unreadAbove} {
			for from, r := range map[string]callerRow{"a terminal": {terminal: true}, "no terminal": {}, "no terminal, dispatch listed": {listed: true}} {
				r.name, r.above = beside.name+", "+above+", "+from, verdict
				r.env = map[string]string{callerplace.CodexThreadEnv: "t"}
				maps.Copy(r.env, beside.env)
				t.Run(r.name, func(t *testing.T) { r.getsBoth(t, beside.want, beside.want) })
			}
		}
	}
	// Set but empty, it counts as not set.
	empty := callerRow{name: "empty", env: map[string]string{callerplace.CodexThreadEnv: ""}, above: noAgentAbove, terminal: true}
	t.Run("set but empty", func(t *testing.T) { empty.getsBoth(t, getsPerson, getsPerson) })
	empty.env["CLAUDE_CODE_SESSION_ID"] = callerSessionID
	t.Run("set but empty, the session variable", func(t *testing.T) { empty.getsBoth(t, getsSession, getsNothing) })
}

// getsBoth runs both commands as the caller.
func (r callerRow) getsBoth(t *testing.T, dispatch, change string) {
	t.Helper()
	t.Run("dispatch", func(t *testing.T) {
		if got := r.dispatch(t, false); got != dispatch {
			t.Errorf("dispatch gives it %s, want %s", got, dispatch)
		}
	})
	t.Run("authority change", func(t *testing.T) {
		if got := r.change(t, false); got != change {
			t.Errorf("authority change gives it %s, want %s", got, change)
		}
	})
	// Dispatch reads the session variable by itself as the session's too.
	t.Run("library", func(t *testing.T) { r.judgedAlike(t, change == getsPerson) })
}

// judgedAlike checks that niwa's library and niwa dispatch say the same about
// whose act the caller's is: the person's, or an agent's.
func (r callerRow) judgedAlike(t *testing.T, persons bool) {
	t.Helper()
	r.become(t)
	if act := callerplace.WhoseAct(dispatchCaller("")); act.IsPerson() != persons {
		t.Errorf("dispatch takes it as %+v, want a person's: %v", act, persons)
	}
	libraryTakesItAs(t, persons)
}

// libraryTakesItAs checks that niwa's library takes this process's caller as a
// person, or refuses it as an agent's session.
func libraryTakesItAs(t *testing.T, persons bool) {
	t.Helper()
	// Both calls are refused in any case: with these options, a caller that isn't
	// an agent's gets as far as the workspace.
	bin := t.TempDir()
	for _, name := range []string{"niwa", "claude"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	_, prepared := niwa.PrepareInstance(t.Context(), niwa.PrepareOptions{NiwaPath: filepath.Join(bin, "niwa"), Env: os.Environ()})
	for call, err := range map[string]error{
		"PrepareInstance": prepared,
		"EndHold":         niwa.EndHold(t.Context(), niwa.EndHoldOptions{}),
	} {
		var e *niwa.Error
		if !errors.As(err, &e) {
			t.Fatalf("%s gave %v", call, err)
		}
		if refused := e.Reason == clidoc.ReasonInsideAgentSession; refused == persons || e.Reason == clidoc.ReasonCallerUnplaced {
			t.Errorf("%s gives the reason %s (%v); want the caller taken as a person: %v", call, e.Reason, err, persons)
		}
	}
}

// What a dispatch may ask for from a terminal, and what is refused where
// Codex's thread variable is set. A dispatch that asks for nothing launches
// there, and its worker holds nothing and starts in default.
func TestCallers_CodexVariableAsks(t *testing.T) {
	const servers = "\n[mcp.servers.s1]\ncommand = \"s1-mcp\"\n"
	for _, ask := range []struct {
		name    string
		set     func()
		refused bool
	}{
		{"nothing", func() {}, false},
		{"the level strict", func() { dispatchLevel, dispatchLevelSet = "strict", true }, false},
		{"the mode default", func() { dispatchPermissionMode = "default" }, false},
		{"an authority", func() { dispatchGrants = []string{"close-issue"} }, true},
		{"a role", func() { dispatchRoles = []string{"coordinator"} }, true},
		{"a tool server", func() { dispatchMCPServers = []string{"s1"} }, true},
		{"the pass-on right", func() { dispatchPassOn = []string{"close-issue"} }, true},
		{"the level supervised", func() { dispatchLevel, dispatchLevelSet = "supervised", true }, true},
		{"a wider mode", func() { dispatchPermissionMode = "acceptEdits" }, true},
	} {
		for where, env := range map[string]map[string]string{
			"no variable":          nil,
			"Codex's":              {callerplace.CodexThreadEnv: "t"},
			"with the session one": {callerplace.CodexThreadEnv: "t", "CLAUDE_CODE_SESSION_ID": callerSessionID},
		} {
			t.Run(ask.name+", "+where, func(t *testing.T) {
				codex := env != nil
				resetParentFrom(t)
				_, f := authorityWorkspace(t, r8aExample+servers, hostModeTOML("bypassPermissions"))
				callerRow{env: env, above: noAgentAbove, terminal: true}.become(t)
				ask.set()
				var pass []string
				captureLaunchPassthrough(f, &pass)
				_, stderr, err := runDispatchCmd(t, "do a thing")
				if codex && ask.refused {
					if err == nil || f.provisionCalled != 0 || f.launchCalled != 0 {
						t.Fatalf("err %v, %d instances, %d launches; want a refusal before either", err, f.provisionCalled, f.launchCalled)
					}
					return
				}
				if err != nil {
					t.Fatalf("dispatch: %v\n%s", err, stderr)
				}
				if !codex {
					return
				}
				requireAll(t, stderr, "this runs in an agent session (CODEX_THREAD_ID is set) and no caller key is set, so niwa can't verify which session is calling; ")
				rec := readRecord(t, f)
				if rec.Level != authority.Strict || len(rec.Grant) != 0 || len(rec.PassOn) != 0 || len(rec.MCPServers) != 0 {
					t.Errorf("the worker holds level %s, grant %v, pass-on %v, servers %v", rec.Level, rec.Grant, rec.PassOn, rec.MCPServers)
				}
				if mode := argvMode(t, pass); mode != "default" {
					t.Errorf("the worker starts in %q, want default", mode)
				}
			})
		}
	}
}

// The same callers get from niwa destroy, niwa reset, niwa mode set, niwa
// wait and niwa watch decide what they always did: a person is one whose
// every ancestor was read, none an agent, with no agent variable set, empty
// or not, and with a terminal; and a machine setting covers only a missing
// terminal, for the command it lists.
func TestCallers_OtherCommandsAnswerAsBefore(t *testing.T) {
	for _, r := range callerRows() {
		t.Run(r.name, func(t *testing.T) {
			root := authorityRoot(t)
			unattendedMachine(t, "[global]\nunattended_person_commands = [\"dispatch\", \"destroy\"]\n")
			r.become(t)
			want := attribution.Unknown
			switch {
			case len(r.env) > 0 || r.above.Verdict == callerplace.AncestryAgent:
				want = attribution.Agent
			case r.above.Verdict == callerplace.AncestryNone && callerplace.Terminal():
				// Place reads this process's own terminal.
				want = attribution.Person
			}
			placed := callerplace.Place(root)
			if placed.Kind != want {
				t.Errorf("mode set and wait place it as %+v, want %s", placed, want)
			}
			placed = callerplace.PlaceWithSessionRecord(root)
			if got := unattendedPerson(io.Discard, "reset", root, placed); got.Kind != want {
				t.Errorf("reset places it as %+v, want %s", got, want)
			}
			if r.above.Verdict == callerplace.AncestryNone && len(r.env) == 0 {
				want = attribution.Person
			}
			if got := unattendedPerson(io.Discard, "destroy", root, placed); got.Kind != want {
				t.Errorf("destroy, listed, places it as %+v, want %s", got, want)
			}

			ans, err := realDecideCallerAuthority(root, root)
			got := getsPerson
			switch {
			case err != nil:
				got = getsNothing
			case ans.State == authority.StateBound:
				got = getsSession
			}
			// watch decide read its caller as dispatch did, and still does;
			// dispatch in the setting never covered it, and the session
			// variable alone at a terminal is the developer's.
			decides := r.dispatchWas
			if !r.agent && !r.terminal {
				decides = getsNothing
			}
			if r.dispatchWas == getsSession && r.env[config.CallerKeyEnv] == "" {
				decides = getsPerson
			}
			if got != decides {
				t.Errorf("watch decide gives it %s (%v), want %s", got, err, decides)
			}
		})
	}
}

// authorityRoot is a workspace root with one dispatched session, which
// callerTestKey identifies.
func authorityRoot(t *testing.T) string {
	t.Helper()
	root, _ := authorityWorkspace(t, r8aExample, "")
	inst := installedInstance(t, root, "test-ws-caller", "")
	writeShowRecord(t, inst, showRecord(parentDispatchID, authority.Supervised, authority.LayerWorkspace, authority.MergePR))
	keyedMapping(t, root, callerSessionID, inst, callerTestKey)
	return root
}

// A dispatch goes by one read of the processes above it: the agent found there
// decides both the share and the launch record, whatever a second read, one
// that stops at a process it can't read among them, would say.
func TestDispatch_ReadsTheProcessesAboveOnce(t *testing.T) {
	for name, above := range map[string]callerplace.AncestryVerdict{"no agent": noAgentAbove, "an unread process": unreadAbove} {
		t.Run("a second read says "+name, func(t *testing.T) { dispatchBelowAnAgent(t, above) })
	}
}

// dispatchBelowAnAgent dispatches below an agent only the dispatch's own read
// finds, where any later read of the processes above answers second.
func dispatchBelowAnAgent(t *testing.T, second callerplace.AncestryVerdict) {
	t.Helper()
	resetParentFrom(t)
	root, f := authorityWorkspace(t, r8aExample, hostModeTOML("bypassPermissions"))
	callerRow{above: second, terminal: true}.become(t)
	prev := dispatchCaller
	dispatchCaller = func(string) callerplace.Found {
		return callerplace.Found{Terminal: true, Agent: attribution.Attribution{Kind: attribution.Agent, Evidence: agentAbove.Detail}}
	}
	t.Cleanup(func() { dispatchCaller = prev })
	dispatchGrants = []string{"merge-pr"}
	_, _, err := runDispatchCmd(t, "do a thing")
	if err == nil || f.provisionCalled != 0 {
		t.Fatalf("err = %v, provisioned %d; want a refusal", err, f.provisionCalled)
	}
	requireAll(t, err.Error(), "this runs in an agent session (process 5 is claude)")
	if strings.Contains(err.Error(), "can't read this process's ancestors") {
		t.Errorf("the refusal doesn't say what was found: %v", err)
	}

	dispatchGrants = nil
	var pass []string
	captureLaunchPassthrough(f, &pass)
	if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
		t.Fatalf("dispatch: %v\n%s", err, stderr)
	}
	if mode := argvMode(t, pass); mode != "default" {
		t.Errorf("the worker launched in %q, want default: the machine's setting is the person's", mode)
	}
	rec := readRecord(t, f)
	launch, err := workspace.ReadLaunchRecord(root, rec.DispatchID)
	if err != nil {
		t.Fatal(err)
	}
	if a := launch.Attribution; len(rec.Grant) != 0 || a == nil || a.Kind != attribution.Agent {
		t.Errorf("grant %v, attribution %+v; want no authority and an agent's act", rec.Grant, a)
	}
}

// A tool server the workspace declares goes to a worker a program with no
// terminal dispatches, as it does from a terminal.
func TestDispatch_NoTerminalHoldsAToolServer(t *testing.T) {
	resetParentFrom(t)
	root, f := authorityWorkspace(t, twoServerWorkspace, "")
	approveBoth(t)
	callerRow{above: noAgentAbove}.become(t)
	chdir(t, root)
	dispatchMCPServers = []string{"s1"}
	if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
		t.Fatalf("dispatch: %v\n%s", err, stderr)
	}
	if rec := readRecord(t, f); len(rec.MCPServers) != 1 {
		t.Errorf("tool servers = %v, want s1", rec.MCPServers)
	}
}

// A dispatch below a process niwa can't read is the person's, and its launch
// record says what couldn't be read.
func TestDispatch_BelowAnUnreadProcessIsThePersons(t *testing.T) {
	for _, terminal := range []bool{true, false} {
		resetParentFrom(t)
		root, f := authorityWorkspace(t, r8aExample, "")
		callerRow{above: unreadAbove, terminal: terminal}.become(t)
		unattendedMachine(t, hostModeTOML("bypassPermissions"))
		var pass []string
		captureLaunchPassthrough(f, &pass)
		dispatchLevel = "supervised"
		dispatchGrants, dispatchRoles, dispatchPassOn = []string{"merge-pr"}, []string{"coordinator"}, []string{"close-issue"}
		if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
			t.Fatalf("terminal %v: dispatch: %v\n%s", terminal, err, stderr)
		}
		rec := readRecord(t, f)
		if len(rec.Grant) != 3 || len(rec.PassOn) != 1 {
			t.Errorf("terminal %v: grant %v, pass-on %v", terminal, rec.Grant, rec.PassOn)
		}
		if rec.Level != authority.Supervised || argvMode(t, pass) != "bypassPermissions" {
			t.Errorf("terminal %v: level %s, mode %q", terminal, rec.Level, argvMode(t, pass))
		}
		launch, err := workspace.ReadLaunchRecord(root, rec.DispatchID)
		if err != nil {
			t.Fatal(err)
		}
		has := "no controlling terminal"
		if terminal {
			has = "controlling terminal"
		}
		wantPersonsAct(t, launch, has+", no agent detected", "asked by ", unreadAbove.Detail)
	}
}

// The same for a grant change: the history entry names the process.
func TestAuthorityChange_BelowAnUnreadProcessIsThePersons(t *testing.T) {
	for via, terminal := range map[string]bool{"terminal": true, "no-terminal": false} {
		f := newChangeFixture(t)
		callerRow{above: unreadAbove, terminal: terminal}.become(t)
		for _, change := range [][]string{{"--remove", "merge-pr"}, {"--add", "merge-pr"}} {
			args := append([]string{"--session", modeTestSession, "-w", f.root}, change...)
			if _, stderr, err := runChangeCommand(t, args...); err != nil {
				t.Fatalf("%s %v: %v\n%s", via, change, err, stderr)
			}
			rec, _, err := workspace.ReadAuthorityRecord(f.instance)
			if err != nil {
				t.Fatal(err)
			}
			if has := slices.ContainsFunc(rec.Grant, func(g authority.GrantEntry) bool { return g.Authority == authority.MergePR }); has != (change[0] == "--add") {
				t.Errorf("%s: after %v the grant is %v", via, change, rec.Grant)
			}
			by := rec.Change.History[len(rec.Change.History)-1].By
			if by.Kind != authority.ActorPerson || by.Via != via {
				t.Errorf("by = %+v, want a person via %s", by, via)
			}
			requireAll(t, by.Evidence, "asked by ", unreadAbove.Detail)
		}
	}
}

// Inside a dispatched instance a caller with no terminal is capped by that
// instance's record, as a person at a terminal is.
func TestDispatch_NoTerminalInsideAnInstance(t *testing.T) {
	for _, terminal := range []bool{true, false} {
		resetParentFrom(t)
		root, f := authorityWorkspace(t, r8aExample, "")
		inst := installedInstance(t, root, "test-ws-parent", "")
		writeShowRecord(t, inst, showRecord(parentDispatchID, authority.Supervised, authority.LayerWorkspace, authority.MergePR))
		chdir(t, inst)
		callerRow{above: noAgentAbove, terminal: terminal}.become(t)
		dispatchGrants = []string{"close-issue"}
		if _, _, err := runDispatchCmd(t, "do a thing"); err == nil || f.provisionCalled != 0 {
			t.Errorf("terminal %v: err %v, provisioned %d; want past the instance's grant refused", terminal, err, f.provisionCalled)
		}
		dispatchGrants = []string{"merge-pr"}
		if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
			t.Fatalf("terminal %v: %v\n%s", terminal, err, stderr)
		}
		if rec := readRecord(t, f); len(rec.Grant) != 1 || rec.ParentSessionSource != lineage.SourceNone {
			t.Errorf("terminal %v: grant %v, parent session %q", terminal, rec.Grant, rec.ParentSessionSource)
		}
	}
}
