package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/config"
)

// stubBindRootTerminals makes standard input and standard output read as a
// terminal or not.
func stubBindRootTerminals(t *testing.T, stdin, stdout bool) {
	t.Helper()
	prev := bindRootIsTerminal
	bindRootIsTerminal = func(stream any) bool {
		if _, ok := stream.(*bindRootOut); ok {
			return stdout
		}
		return stdin
	}
	t.Cleanup(func() { bindRootIsTerminal = prev })
}

// bindRootOut is the test's standard output, told apart from its input by
// type.
type bindRootOut struct{ bytes.Buffer }

// runBindRoot runs niwa authority bind-root with typed as what the person
// types.
func runBindRoot(t *testing.T, typed string, args ...string) (string, error) {
	t.Helper()
	cmd := newAuthorityBindRootCmd()
	out := &bindRootOut{}
	cmd.SetIn(strings.NewReader(typed))
	cmd.SetOut(out)
	cmd.SetErr(out)
	cmd.SetArgs(args)
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	err := cmd.Execute()
	return out.String(), err
}

// bindRootInstance is an instance root with this host's identity stubbed,
// the working directory set to it, and the caller placed as a person, so a
// test run from inside an agent session isn't refused for its own
// ancestors.
func bindRootInstance(t *testing.T) (*showWorkspace, string) {
	t.Helper()
	w := newShowWorkspace(t, "")
	inst := w.instance(t, "ws-1")
	stubMachineIdentity(t, machineTestHost, nil)
	stubBindRootPlace(t, func(string) attribution.Attribution {
		return attribution.Attribution{Kind: attribution.Person, Evidence: callerplace.EvidenceTerminalNoAgent}
	})
	chdir(t, inst)
	return w, inst
}

func stubBindRootPlace(t *testing.T, f func(string) attribution.Attribution) {
	t.Helper()
	prev := bindRootPlace
	bindRootPlace = f
	t.Cleanup(func() { bindRootPlace = prev })
}

// TestBindRootRefusesAnAgentWithATerminal: a terminal doesn't make the
// caller a person. With callerplace.Place seeing an agent (a caller key, an
// agent's session variable, or a claude ancestor with every variable gone),
// bind-root refuses before it prints or reads anything, even with a
// terminal on standard input and output, such as script gives a command it
// runs. The gate isn't needed for this refusal.
func TestBindRootRefusesAnAgentWithATerminal(t *testing.T) {
	spec, ok := agentplan.For(agent.AgentClaude).LaunchSpec()
	if !ok || len(spec.Lineage.SessionMarkerEnv) == 0 {
		t.Fatal("claude has no session variable to set")
	}
	marker := spec.Lineage.SessionMarkerEnv[0]
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T)
	}{
		{"a caller key", func(t *testing.T) { t.Setenv(config.CallerKeyEnv, "k") }},
		{"an agent's session variable", func(t *testing.T) { t.Setenv(marker, "1") }},
		{"a claude ancestor", func(t *testing.T) {
			t.Cleanup(callerplace.StubAncestry(func() callerplace.AncestryVerdict {
				return callerplace.AncestryVerdict{Verdict: callerplace.AncestryAgent, Detail: "ancestor 4211 is claude"}
			}))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, inst := bindRootInstance(t)
			stubBindRootPlace(t, func(root string) attribution.Attribution { return callerplace.Place(root) })
			withoutAgentVariables(t)
			tc.setup(t)
			stubBindRootTerminals(t, true, true)
			for _, args := range [][]string{{"--session", machineTestSession}, {"--clear"}} {
				out, err := runBindRoot(t, machineTestSession+"\n", args...)
				if err == nil || !strings.Contains(err.Error(), "agent") {
					t.Errorf("%v: err = %v, want the agent refusal\n%s", args, err, out)
				}
				if strings.Contains(out, "Type the session id") {
					t.Errorf("%v: prompted an agent caller:\n%s", args, out)
				}
			}
			wantNoBinding(t, inst)
		})
	}
}

// TestBindRootRefusesACallerItCantPlace: a caller niwa can't place as a
// person, because an ancestor couldn't be read, say, is refused before the
// terminal check, even with a terminal on both streams, and nothing is
// bound or cleared.
func TestBindRootRefusesACallerItCantPlace(t *testing.T) {
	for _, evidence := range []string{
		"process 4211 couldn't be read (permission denied)",
		"process 4211's environment couldn't be read",
		callerplace.EvidenceNoTerminal,
	} {
		t.Run(evidence, func(t *testing.T) {
			_, inst := bindRootInstance(t)
			stubBindRootPlace(t, func(string) attribution.Attribution {
				return attribution.Attribution{Kind: attribution.Unknown, Evidence: evidence}
			})
			stubBindRootTerminals(t, true, true)
			for _, args := range [][]string{{"--session", machineTestSession}, {"--clear"}} {
				out, err := runBindRoot(t, machineTestSession+"\n", args...)
				if err == nil || !strings.Contains(err.Error(), "can't place") || !strings.Contains(err.Error(), evidence) {
					t.Errorf("%v: err = %v, want the can't-place refusal naming %q\n%s", args, err, evidence, out)
				}
				if strings.Contains(out, "Type the session id") {
					t.Errorf("%v: prompted a caller niwa can't place:\n%s", args, out)
				}
				// Checked after each form, so a --clear run can't hide a
				// binding the --session run wrote.
				wantNoBinding(t, inst)
			}
		})
	}
}

func wantNoBinding(t *testing.T, dirs ...string) {
	t.Helper()
	for _, d := range dirs {
		if _, err := os.Lstat(authority.RootSessionPath(d)); !os.IsNotExist(err) {
			t.Errorf("%s holds a root binding (%v)", d, err)
		}
	}
}

// TestBindRootWritesTheBinding: with a terminal on standard input and
// output, bind-root prints the id and, once the person types the same id
// back, writes niwa.root-session/v1 with the id, bound_at and this host's
// identity.
func TestBindRootWritesTheBinding(t *testing.T) {
	_, inst := bindRootInstance(t)
	stubBindRootTerminals(t, true, true)
	out, err := runBindRoot(t, machineTestSession+"\n", "--session", machineTestSession)
	if err != nil {
		t.Fatalf("bind-root: %v\n%s", err, out)
	}
	if !strings.Contains(out, machineTestSession) {
		t.Errorf("output %q doesn't print the session id", out)
	}
	data, err := os.ReadFile(authority.RootSessionPath(inst))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if doc["schema"] != authority.RootSessionSchema || doc["session_id"] != machineTestSession || doc["host"] != machineTestHost || doc["bound_at"] == nil {
		t.Errorf("binding = %s", data)
	}
	rs, err := authority.ReadRootSession(inst)
	if err != nil || rs.SessionID != machineTestSession {
		t.Errorf("ReadRootSession = %+v, %v", rs, err)
	}

	// --clear removes it.
	out, err = runBindRoot(t, "", "--clear")
	if err != nil {
		t.Fatalf("bind-root --clear: %v\n%s", err, out)
	}
	wantNoBinding(t, inst)
}

// TestBindRootRefuses: a different typed id, a standard input or output
// that isn't a terminal, no --session, an id that isn't a session id and an
// unreadable host identity each refuse and write nothing.
func TestBindRootRefuses(t *testing.T) {
	for _, tc := range []struct {
		name          string
		stdin, stdout bool
		typed         string
		args          []string
		setup         func(t *testing.T)
		want          string
	}{
		{name: "a different typed id", stdin: true, stdout: true, typed: showSessionB + "\n", args: []string{"--session", machineTestSession}, want: "doesn't match"},
		{name: "nothing typed", stdin: true, stdout: true, typed: "", args: []string{"--session", machineTestSession}, want: "doesn't match"},
		{name: "the id with a character changed", stdin: true, stdout: true, typed: strings.Replace(machineTestSession, "a", "b", 1) + "\n", args: []string{"--session", machineTestSession}, want: "doesn't match"},
		{name: "standard input not a terminal", stdin: false, stdout: true, typed: machineTestSession + "\n", args: []string{"--session", machineTestSession}, want: "terminal"},
		{name: "standard output not a terminal", stdin: true, stdout: false, typed: machineTestSession + "\n", args: []string{"--session", machineTestSession}, want: "terminal"},
		{name: "no --session", stdin: true, stdout: true, typed: machineTestSession + "\n", want: "--session"},
		{name: "an empty --session", stdin: true, stdout: true, typed: "\n", args: []string{"--session", ""}, want: "session"},
		{name: "not a session id", stdin: true, stdout: true, typed: "../x\n", args: []string{"--session", "../x"}, want: "session id"},
		{name: "--clear with --session", stdin: true, stdout: true, args: []string{"--clear", "--session", machineTestSession}, want: "--clear"},
		{name: "an unreadable host identity", stdin: true, stdout: true, typed: machineTestSession + "\n", args: []string{"--session", machineTestSession}, setup: func(t *testing.T) {
			stubMachineIdentity(t, "", errors.New("no identity"))
		}, want: "identity"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, inst := bindRootInstance(t)
			stubBindRootTerminals(t, tc.stdin, tc.stdout)
			if tc.setup != nil {
				tc.setup(t)
			}
			out, err := runBindRoot(t, tc.typed, tc.args...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want a refusal naming %q\n%s", err, tc.want, out)
			}
			wantNoBinding(t, inst)
		})
	}
}

// TestBindRootNoTerminalByDefault: run without a terminal at all, as an
// agent's shell runs it, bind-root refuses before reading anything.
func TestBindRootNoTerminalByDefault(t *testing.T) {
	_, inst := bindRootInstance(t)
	out, err := runBindRoot(t, machineTestSession+"\n", "--session", machineTestSession)
	if err == nil || !strings.Contains(err.Error(), "terminal") {
		t.Errorf("err = %v, want the terminal refusal\n%s", err, out)
	}
	wantNoBinding(t, inst)
}

// TestBindRootOutsideAnInstanceRoot: run anywhere but an instance root (the
// workspace root, a directory inside the instance, a directory in no
// workspace), bind-root refuses and writes nothing.
func TestBindRootOutsideAnInstanceRoot(t *testing.T) {
	for _, tc := range []struct {
		name string
		dir  func(w *showWorkspace, inst string) string
	}{
		{"the workspace root", func(w *showWorkspace, _ string) string { return w.root }},
		{"a directory inside the instance", func(_ *showWorkspace, inst string) string { return filepath.Join(inst, "tools", "app") }},
		{"a directory in no workspace", func(*showWorkspace, string) string { return "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, inst := bindRootInstance(t)
			dir := tc.dir(w, inst)
			if dir == "" {
				d, err := filepath.EvalSymlinks(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				dir = d
			}
			chdir(t, dir)
			stubBindRootTerminals(t, true, true)
			out, err := runBindRoot(t, machineTestSession+"\n", "--session", machineTestSession)
			if err == nil || !strings.Contains(err.Error(), "instance root") {
				t.Errorf("err = %v, want the instance-root refusal\n%s", err, out)
			}
			wantNoBinding(t, inst, w.root, dir)
		})
	}
}
