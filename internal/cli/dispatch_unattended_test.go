package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A caller with no agent variable, no caller key, no agent ancestor and no
// controlling terminal is what cron and a desktop app look like, and what a
// detached child of an agent session with a cleaned environment looks like
// too. niwa can't tell them apart, so a dispatch from one holds no authority
// unless the account's machine config says such a dispatch is the person's.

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

// TestDispatchUnattended_HoldsNone: the dispatch still launches, from the
// root and from inside an instance, and holds nothing: the strict level, no
// grant, no role, no tool server and no right to dispatch. Its output says
// why and names the setting.
func TestDispatchUnattended_HoldsNone(t *testing.T) {
	for _, tc := range []struct {
		name string
		dir  func(t *testing.T, root string) string
	}{
		{"at the workspace root", func(_ *testing.T, root string) string { return root }},
		{"inside an instance no dispatch made", func(t *testing.T, root string) string {
			return installedInstance(t, root, "test-ws-loose", "")
		}},
		{"inside a dispatched instance", func(t *testing.T, root string) string {
			inst := installedInstance(t, root, "test-ws-parent", "")
			writeShowRecord(t, inst, coordinatorParentRecord())
			return inst
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, f, home := unattendedDispatch(t, "")
			chdir(t, tc.dir(t, root))
			_, stderr, err := runDispatchCmd(t, "do a thing")
			if err != nil {
				t.Fatalf("a dispatch with no terminal was refused, want it to run without authority: %v\n%s", err, stderr)
			}
			if f.launchCalled != 1 {
				t.Errorf("launched %d times, want once", f.launchCalled)
			}
			wantHeldToNone(t, f, "a caller with no terminal")
			rec := readRecord(t, f)
			if rec.Level != authority.Strict || len(rec.Grant) != 0 || len(rec.Roles) != 0 || len(rec.MCPServers) != 0 || rec.MayDispatch {
				t.Errorf("record = level %s, grant %v, roles %v, servers %v, may dispatch %v; want nothing held", rec.Level, rec.Grant, rec.Roles, rec.MCPServers, rec.MayDispatch)
			}
			wantNamesTheSetting(t, stderr, `"dispatch"`)
			if strings.Contains(stderr, "the calling session isn't verified") {
				t.Errorf("stderr speaks of a calling session, though niwa can't tell whether there is one:\n%s", stderr)
			}
			if uses := unattendedUses(t, home); len(uses) != 0 {
				t.Errorf("the use log has %v, though the setting lists nothing", uses)
			}
		})
	}
}

// TestDispatchUnattended_RefusesWhatItCantHold: a role or an authority the
// command asks for by name is refused before anything exists, and the
// refusal names the setting.
func TestDispatchUnattended_RefusesWhatItCantHold(t *testing.T) {
	for name, ask := range map[string]func(){
		"--role":             func() { dispatchRoles = []string{"coordinator"} },
		"--grant":            func() { dispatchGrants = []string{"merge-pr"} },
		// supervised is r8aExample's level ceiling, so only the missing
		// terminal refuses it.
		"--level supervised": func() { dispatchLevel, dispatchLevelSet = "supervised", true },
	} {
		t.Run(name, func(t *testing.T) {
			_, f, _ := unattendedDispatch(t, "")
			ask()
			_, _, err := runDispatchCmd(t, "do a thing")
			if err == nil {
				t.Fatal("the dispatch got what it asked for, want a refusal")
			}
			wantNamesTheSetting(t, err.Error(), `"dispatch"`)
			if f.provisionCalled != 0 {
				t.Errorf("the refused dispatch provisioned an instance")
			}
		})
	}
}

// TestDispatchUnattended_StrictLevelRuns: asking for the level such a
// dispatch holds anyway is no refusal.
func TestDispatchUnattended_StrictLevelRuns(t *testing.T) {
	_, f, _ := unattendedDispatch(t, "")
	dispatchLevel, dispatchLevelSet = "strict", true
	if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
		t.Fatalf("--level strict was refused: %v\n%s", err, stderr)
	}
	if rec := readRecord(t, f); rec.Level != authority.Strict {
		t.Errorf("level = %s, want strict", rec.Level)
	}
}

// TestDispatchUnattended_RefusesAToolServer: a tool server the workspace
// declares and the developer approved is still refused by name, before
// anything exists, and the refusal names the setting.
func TestDispatchUnattended_RefusesAToolServer(t *testing.T) {
	resetParentFrom(t)
	root, f := authorityWorkspace(t, twoServerWorkspace, "")
	approveBoth(t)
	plainTerminalEnv(t)
	t.Setenv(config.CallerKeyEnv, "")
	noTerminal(t)
	unattendedMachine(t, "")
	chdir(t, root)
	dispatchMCPServers = []string{"s1"}
	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err == nil {
		t.Fatalf("the dispatch launched with --mcp-server s1\n%s", stderr)
	}
	wantNamesTheSetting(t, err.Error(), `"dispatch"`)
	if f.provisionCalled != 0 || f.launchCalled != 0 {
		t.Errorf("the refused dispatch provisioned %d and launched %d times", f.provisionCalled, f.launchCalled)
	}
}

// TestDispatchUnattended_PassOnStaysThePersons: the setting makes such a
// dispatch hold what a person's does, but giving the pass-on right still
// takes a person at a terminal, so --pass-on is refused as from any caller
// niwa can't place.
func TestDispatchUnattended_PassOnStaysThePersons(t *testing.T) {
	_, f, _ := unattendedDispatch(t, dispatchListed)
	dispatchPassOn = []string{"merge-pr"}
	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err == nil {
		t.Fatalf("the dispatch gave the pass-on right\n%s", stderr)
	}
	if !strings.Contains(err.Error(), clidoc.ReasonCallerUnplaced) {
		t.Errorf("refusal %q, want caller-unplaced", err)
	}
	if f.provisionCalled != 0 || f.launchCalled != 0 {
		t.Errorf("the refused dispatch provisioned %d and launched %d times", f.provisionCalled, f.launchCalled)
	}
}

// TestDispatchUnattended_ListedIsThePersons: with dispatch in the setting,
// the same caller dispatches as a person at a terminal would, stderr says
// the setting let it, and the use is logged once.
func TestDispatchUnattended_ListedIsThePersons(t *testing.T) {
	for _, tc := range []struct {
		name   string
		inside bool
	}{
		{"at the workspace root", false},
		{"inside a dispatched instance", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, f, home := unattendedDispatch(t, dispatchListed)
			if tc.inside {
				inst := installedInstance(t, root, "test-ws-parent", "")
				writeShowRecord(t, inst, coordinatorParentRecord())
				chdir(t, inst)
			}
			dispatchRoles = []string{"coordinator"}
			_, stderr, err := runDispatchCmd(t, "do a thing")
			if err != nil {
				t.Fatalf("dispatch: %v\n%s", err, stderr)
			}
			rec := readRecord(t, f)
			if rec.ParentSessionSource != lineage.SourceNone || len(rec.Grant) != 3 {
				t.Errorf("record = parent session %q, grant %v; want none and the role's three authorities", rec.ParentSessionSource, rec.Grant)
			}
			if !strings.Contains(stderr, config.UnattendedPersonKey) || strings.Contains(stderr, "holds no named authority") {
				t.Errorf("stderr should say the setting let it run as the person, and no more:\n%s", stderr)
			}
			uses := unattendedUses(t, home)
			if len(uses) != 1 || uses[0]["command"] != "dispatch" || uses[0]["target"] != root || uses[0]["evidence"] != callerplace.EvidenceNoTerminal {
				t.Errorf("use log = %v, want one dispatch of %s", uses, root)
			}
		})
	}
}

// TestDispatchUnattended_SettingThatDoesntApply: a setting that names other
// commands, one a moved home points at, one niwa can't read as a list and
// one whose use can't be logged each leave the dispatch with nothing.
func TestDispatchUnattended_SettingThatDoesntApply(t *testing.T) {
	for _, tc := range []struct {
		name    string
		machine string
		setup   func(t *testing.T, home string)
	}{
		{"names other commands", "[global]\nunattended_person_commands = [\"destroy\", \"reset\", \"watch decide\"]\n", nil},
		{"isn't a list", "[global]\nunattended_person_commands = \"dispatch\"\n", nil},
		{"HOME points elsewhere", "", func(t *testing.T, _ string) {
			other := t.TempDir()
			writeNiwaConfig(t, filepath.Join(other, ".config"), dispatchListed)
			t.Setenv("HOME", other)
		}},
		{"XDG_CONFIG_HOME points elsewhere", "", func(t *testing.T, _ string) {
			other := t.TempDir()
			writeNiwaConfig(t, other, dispatchListed)
			t.Setenv("XDG_CONFIG_HOME", other)
		}},
		{"the use can't be logged", dispatchListed, func(t *testing.T, home string) {
			if err := os.MkdirAll(filepath.Join(home, ".niwa", unattendedLogName), 0o700); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, f, home := unattendedDispatch(t, tc.machine)
			if tc.setup != nil {
				tc.setup(t, home)
			}
			_, stderr, err := runDispatchCmd(t, "do a thing")
			if err != nil {
				t.Fatalf("dispatch: %v\n%s", err, stderr)
			}
			wantHeldToNone(t, f, "a caller the setting doesn't name")
			wantNamesTheSetting(t, stderr, `"dispatch"`)
		})
	}
}

// TestDispatchUnattended_SettingNeverCoversAnAgent: the setting lets through
// only a caller whose one mark is the missing terminal. An agent variable, a
// key, an agent above it or an ancestor niwa can't read still holds it to
// none, and nothing is logged.
func TestDispatchUnattended_SettingNeverCoversAnAgent(t *testing.T) {
	ancestry := func(v callerplace.Verdict) func(*testing.T) {
		return func(t *testing.T) {
			t.Cleanup(callerplace.StubAncestry(func() callerplace.AncestryVerdict {
				return callerplace.AncestryVerdict{Verdict: v, Detail: "test"}
			}))
		}
	}
	for name, setup := range map[string]func(*testing.T){
		"an agent variable":          func(t *testing.T) { t.Setenv("CLAUDECODE", "1") },
		"a key matching nothing":     func(t *testing.T) { t.Setenv(config.CallerKeyEnv, otherTestKey) },
		"an agent ancestor":          ancestry(callerplace.AncestryAgent),
		"an ancestor it can't read":  ancestry(callerplace.AncestryUnknown),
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

// TestDispatchUnattended_ATerminalReadsNoSetting: a person at a terminal
// dispatches as before, whatever the setting says, and nothing is logged.
func TestDispatchUnattended_ATerminalReadsNoSetting(t *testing.T) {
	_, f, home := unattendedDispatch(t, dispatchListed)
	callerHasTerminal = func() bool { return true }
	dispatchRoles = []string{"coordinator"}
	_, stderr, err := runDispatchCmd(t, "do a thing")
	if err != nil {
		t.Fatalf("dispatch: %v\n%s", err, stderr)
	}
	if rec := readRecord(t, f); len(rec.Grant) != 3 {
		t.Errorf("grant = %v, want the role's three authorities", rec.Grant)
	}
	if strings.Contains(stderr, config.UnattendedPersonKey) || len(unattendedUses(t, home)) != 0 {
		t.Errorf("a dispatch from a terminal read the setting:\n%s", stderr)
	}
}

// TestWatchDecideUnattended: niwa watch decide reads its caller as dispatch
// does, so a caller with no terminal isn't the developer, at the root or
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
