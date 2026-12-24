package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A dispatch from a caller with no controlling terminal is the person's, with
// or without a machine setting that lists dispatch (TestCallers has every
// caller). What an agent session's sign makes of one stays as it was, and so
// does niwa watch decide's answer.

// noTerminal takes the test's caller's controlling terminal away.
func noTerminal(t *testing.T) {
	t.Helper()
	prev := callerHasTerminal
	callerHasTerminal = func() bool { return false }
	t.Cleanup(func() { callerHasTerminal = prev })
}

// dispatchListed is the machine config that names dispatch.
const dispatchListed = "[global]\nunattended_person_commands = [\"dispatch\"]\n"

// unattendedDispatch is an authority workspace whose caller has no terminal
// and whose account's machine config holds machine. It returns the root,
// the fakes and the account home the use log is under.
func unattendedDispatch(t *testing.T, machine string) (string, *dispatchFakes, string) {
	t.Helper()
	resetParentFrom(t)
	root, f := authorityWorkspace(t, r8aExample, "")
	plainTerminalEnv(t)
	t.Setenv(config.CallerKeyEnv, "")
	noTerminal(t)
	return root, f, unattendedMachine(t, machine)
}

// coordinatorParentRecord is a dispatched instance's record that holds every
// authority r8aExample's ceiling allows, and its role.
func coordinatorParentRecord() authority.Record {
	rec := showRecord(parentDispatchID, authority.Autonomous, authority.LayerWorkspace, authority.MergePR, authority.CloseIssue, authority.CutRelease)
	rec.Roles = []string{"coordinator"}
	return rec
}

// wantNamesTheSetting checks text says what the caller lacks and names the
// machine setting that lets such a dispatch through, and what to add to it.
func wantNamesTheSetting(t *testing.T, text, command string) {
	t.Helper()
	for _, want := range []string{"no controlling terminal", config.UnattendedPersonKey, "~/.config/niwa/config.toml", command} {
		if !strings.Contains(text, want) {
			t.Errorf("text doesn't name %q:\n%s", want, text)
		}
	}
}

// TestDispatchUnattended_AnAgentHoldsNone: an agent variable, a key or an
// agent above a caller holds its dispatch to none, whatever the machine
// setting lists, and nothing is logged.
func TestDispatchUnattended_AnAgentHoldsNone(t *testing.T) {
	agentAbove := func(t *testing.T) {
		t.Cleanup(callerplace.StubAncestry(func() callerplace.AncestryVerdict {
			return callerplace.AncestryVerdict{Verdict: callerplace.AncestryAgent, Detail: "process 5 is claude"}
		}))
	}
	for name, setup := range map[string]func(*testing.T){
		"an agent variable":          func(t *testing.T) { t.Setenv("CLAUDECODE", "1") },
		"a key matching nothing":     func(t *testing.T) { t.Setenv(config.CallerKeyEnv, otherTestKey) },
		"an agent ancestor":          agentAbove,
		"a session naming no record": func(t *testing.T) { t.Setenv("CLAUDE_JOB_DIR", t.TempDir()) },
		"only a session id":          func(t *testing.T) { t.Setenv("CLAUDE_CODE_SESSION_ID", callerSessionID) },
	} {
		t.Run(name, func(t *testing.T) {
			_, f, home := unattendedDispatch(t, dispatchListed)
			setup(t)
			if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
				t.Fatalf("dispatch: %v\n%s", err, stderr)
			}
			wantHeldToNone(t, f, name)
			if uses := unattendedUses(t, home); len(uses) != 0 {
				t.Errorf("the use log has %v", uses)
			}
		})
	}
}

// TestDispatchUnattended_AKeyedSessionNeedsNoTerminal: a dispatched worker
// has no terminal, and its caller key still names it, at the root and inside
// its own instance.
func TestDispatchUnattended_AKeyedSessionNeedsNoTerminal(t *testing.T) {
	for _, inside := range []bool{false, true} {
		root, f, _ := unattendedDispatch(t, "")
		inst := installedInstance(t, root, "test-ws-caller", "")
		writeShowRecord(t, inst, coordinatorParentRecord())
		keyedMapping(t, root, callerSessionID, inst, callerTestKey)
		agentSessionEnv(t, callerRecordDir(t, callerSessionID, inst))
		t.Setenv("CLAUDE_CODE_SESSION_ID", callerSessionID)
		t.Setenv(config.CallerKeyEnv, callerTestKey)
		if inside {
			chdir(t, inst)
		}
		dispatchRoles = []string{"coordinator"}
		if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
			t.Fatalf("inside %v: dispatch: %v\n%s", inside, err, stderr)
		}
		if rec := readRecord(t, f); rec.ParentSessionID != callerSessionID || len(rec.Grant) != 3 {
			t.Errorf("inside %v: parent session %q, grant %v; want %s and three authorities", inside, rec.ParentSessionID, rec.Grant, callerSessionID)
		}
	}
}

// TestWatchDecideUnattended: niwa watch decide keeps its own rule, so a caller with no terminal isn't the developer, at the root or
// inside an instance. Its own name in the setting lets it decide; dispatch's
// doesn't.
func TestWatchDecideUnattended(t *testing.T) {
	const decideListed = "[global]\nunattended_person_commands = [\"watch decide\"]\n"
	for _, inside := range []bool{false, true} {
		for _, tc := range []struct {
			name, machine string
			decides       bool
		}{
			{"no setting", "", false},
			{"dispatch listed", dispatchListed, false},
			{"watch decide listed", decideListed, true},
		} {
			name := tc.name + " at the root"
			if inside {
				name = tc.name + " inside an instance"
			}
			t.Run(name, func(t *testing.T) {
				root := setupDispatchWorkspace(t)
				plainTerminalEnv(t)
				t.Setenv(config.CallerKeyEnv, "")
				cwd := root
				if inside {
					cwd = filepath.Join(root, "test-ws-loose")
					if err := writeMinimalInstanceState(cwd); err != nil {
						t.Fatal(err)
					}
					if _, in, err := workspace.FindInstance(cwd); err != nil || !in {
						t.Fatalf("the fixture's instance isn't found: %v", err)
					}
				}
				noTerminal(t)
				home := unattendedMachine(t, tc.machine)
				ans, err := realDecideCallerAuthority(root, cwd)
				uses := unattendedUses(t, home)
				if !tc.decides {
					if err == nil {
						t.Fatalf("answer = %+v, want an error", ans)
					}
					wantNamesTheSetting(t, err.Error(), "watch decide")
					if len(uses) != 0 {
						t.Errorf("the use log has %v", uses)
					}
					return
				}
				if err != nil || ans.State != authority.StateNotDispatched || ans.Reason != authority.ReasonNoMapping {
					t.Fatalf("answer = %+v, %v; want the developer's", ans, err)
				}
				if len(uses) != 1 || uses[0]["command"] != "watch decide" || uses[0]["target"] != root {
					t.Errorf("use log = %v, want one watch decide of %s", uses, root)
				}
			})
		}
	}
}
