package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A dispatch whose records give niwa stop, cleanup and retire no link from
// the worker to the calling session leaves that session unable to remove its
// own worker. These tests dispatch for real from each kind of caller and
// read what dispatch said on stderr.

// unlinkedClearedSession is the session id a manager runs under after
// /clear: no session mapping names it.
const unlinkedClearedSession = "e5e5e5e5-e5e5-4e5e-8e5e-e5e5e5e5e5e5"

// unlinkedWarningMarker is a phrase only the unlinked-worker warning holds.
const unlinkedWarningMarker = "can't stop or clean up this worker"

func TestDispatchWarnsWhenItRecordsNoLinkItsCallerCanStopBy(t *testing.T) {
	for _, tc := range []struct {
		name string
		// key is the caller key the manager was dispatched with, "" for a
		// manager dispatched before caller keys.
		key string
		// runs is the session id the caller's claude process runs now.
		runs string
		// configElsewhere keeps Claude Code's configuration outside the
		// account's .claude, with CLAUDE_CONFIG_DIR naming it.
		configElsewhere bool
		// personStarted makes the caller a Claude Code session a person
		// started: niwa never dispatched it, so nothing names it.
		personStarted bool
		// terminal makes the caller a person at a terminal outside any
		// agent session.
		terminal bool
		// parentFrom passes --parent-from naming a path in the manager's
		// instance, whose authority record names the manager's dispatch.
		// It records a handed parent dispatch beside a stripped parent
		// session, which stop doesn't follow, so it still warns.
		parentFrom bool
		// recordFails makes the launch record's write fail, and with it the
		// only link a keyless manager's worker has.
		recordFails bool
		// inside is the session whose instance the dispatch runs in, "" for
		// the workspace root. The worker is linked to that instance's
		// dispatch, whoever the caller is.
		inside string
		// noTerminal makes the caller a process with no agent mark and no
		// terminal.
		noTerminal bool
		warns      bool
		// placed says niwa can place the caller, so the warning gives the
		// advice for such a session.
		placed bool
	}{
		{name: "keyless manager after clear, launch record unwritten", runs: unlinkedClearedSession, recordFails: true, warns: true},
		{name: "keyless manager its session record names, launch record unwritten", runs: lineageManagerA, recordFails: true, warns: true, placed: true},
		{name: "control: keyed manager, launch record unwritten", key: lineageManagerBKey, runs: lineageManagerA, recordFails: true},
		{name: "keyless manager after clear, inside its own instance", runs: unlinkedClearedSession, inside: lineageManagerA, warns: true},
		{name: "a session a person started, inside a manager's instance", runs: unlinkedClearedSession, inside: lineageManagerB, personStarted: true, warns: true},
		{name: "keyed manager inside another manager's instance", key: lineageManagerBKey, runs: lineageManagerA, inside: lineageManagerB, warns: true, placed: true},
		{name: "keyed manager inside its own instance, with --parent-from", key: lineageManagerBKey, runs: lineageManagerA, inside: lineageManagerA, parentFrom: true, warns: true, placed: true},
		{name: "control: keyed manager inside its own instance", key: lineageManagerBKey, runs: lineageManagerA, inside: lineageManagerA},
		{name: "control: keyless manager its session record names, inside its own instance", runs: lineageManagerA, inside: lineageManagerA},
		{name: "control: no agent mark and no terminal", noTerminal: true},
		{name: "keyless manager after clear", runs: unlinkedClearedSession, warns: true},
		{name: "keyless manager after clear, with --parent-from", runs: unlinkedClearedSession, parentFrom: true, warns: true},
		{name: "keyless manager, configuration outside .claude", runs: lineageManagerA, configElsewhere: true, warns: true},
		{name: "a session a person started", runs: lineageManagerA, personStarted: true, warns: true},
		{name: "control: keyless manager its session record names", runs: lineageManagerA},
		{name: "control: keyed manager after clear", key: lineageManagerBKey, runs: unlinkedClearedSession},
		{name: "control: a person at a terminal", terminal: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetParentFrom(t)
			f := newStopFixture(t)
			home := enginebase.HomeDir()
			root, _ := authorityWorkspace(t, "", "")
			f.root = root
			withoutAgentVariables(t)

			configDir := filepath.Join(home, ".claude")
			t.Setenv("HOME", home)
			t.Setenv("CLAUDE_CONFIG_DIR", "")
			if tc.configElsewhere {
				configDir = canonicalTempDir(t)
				t.Setenv("CLAUDE_CONFIG_DIR", configDir)
			}
			spec, _ := enginebase.DispatchLaunchSpec(agent.AgentClaude)
			f.jobs = removal.RecordStoreRoot(spec.Records, home, os.Getenv)

			if !tc.personStarted && !tc.terminal && !tc.noTerminal {
				seedLineageManager(t, root, lineageManagerA, lineageManagerADispatch, callerplace.KeyHash(tc.key))
			}
			if tc.inside != "" {
				dispatch := lineageManagerADispatch
				if tc.inside == lineageManagerB {
					dispatch = lineageManagerBDispatch
					seedLineageManager(t, root, lineageManagerB, lineageManagerBDispatch, "")
				}
				inst := filepath.Join(root, "mgr-"+tc.inside[:8])
				writeShowRecord(t, inst, showRecord(dispatch, authority.Autonomous, authority.LayerWorkspace))
				chdir(t, inst)
			}
			if tc.parentFrom {
				inst := filepath.Join(root, "mgr-"+lineageManagerA[:8])
				writeShowRecord(t, inst, showRecord(lineageManagerADispatch, authority.Autonomous, authority.LayerWorkspace))
				dispatchParentFrom, dispatchParentFromSet = inst, true
			}
			f.job(t, lineageManagerA, stopJob(lineageManagerA, stopJobBusy))
			managerRow := removalpass.ClaudeSessionRow{ID: lineageManagerA[:8], SessionID: lineageManagerA, PID: lineageClaudePID}
			workerRow := removalpass.ClaudeSessionRow{ID: dispatchTestShortID, SessionID: dispatchTestSessionID, PID: 42}
			f.before = []removalpass.ClaudeSessionRow{managerRow, workerRow}
			f.after = []removalpass.ClaudeSessionRow{managerRow, {ID: dispatchTestShortID, SessionID: dispatchTestSessionID}}

			if tc.terminal || tc.noTerminal {
				prev := callerHasTerminal
				callerHasTerminal = func() bool { return tc.terminal }
				t.Cleanup(func() { callerHasTerminal = prev })
				t.Cleanup(callerplace.StubAncestry(func() callerplace.AncestryVerdict {
					return callerplace.AncestryVerdict{Verdict: callerplace.AncestryNone}
				}))
			} else {
				// The caller: a command in a Claude Code session, whose
				// session record Claude Code keeps in configDir.
				sessions := filepath.Join(configDir, "sessions")
				if err := os.MkdirAll(sessions, 0o700); err != nil {
					t.Fatal(err)
				}
				body := fmt.Sprintf(`{"pid":%d,"sessionId":%q,"procStart":%q}`, lineageClaudePID, tc.runs, callerplace.StubRecordProcStart())
				if err := os.WriteFile(filepath.Join(sessions, fmt.Sprintf("%d.json", lineageClaudePID)), []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
				readFrom := ""
				if dir, err := callerplace.AccountClaudeDir(func() (string, error) { return home, nil }, os.Getenv); err == nil {
					readFrom = filepath.Join(dir, "sessions")
				}
				t.Cleanup(callerplace.StubSessionRecord(lineageClaudePID, readFrom))
				t.Cleanup(callerplace.StubAncestry(func() callerplace.AncestryVerdict {
					return callerplace.AncestryVerdict{Verdict: callerplace.AncestryAgent, Detail: fmt.Sprintf("process %d is claude", lineageClaudePID)}
				}))
				t.Setenv("CLAUDECODE", "1")
				t.Setenv("CLAUDE_CODE_SESSION_ID", tc.runs)
				if tc.key != "" {
					t.Setenv(config.CallerKeyEnv, tc.key)
				}
			}

			if tc.recordFails {
				prev := launchreg.WriteLaunchRecord
				launchreg.WriteLaunchRecord = func(string, workspace.LaunchRecord) error { return errors.New("disk full") }
				t.Cleanup(func() { launchreg.WriteLaunchRecord = prev })
			}

			_, stderr, err := runDispatchCmd(t, "do a thing")
			if err != nil {
				t.Fatalf("dispatch: %v\n%s", err, stderr)
			}
			line := unlinkedWarningLine(stderr)
			// The warning, or its absence, is true: stop's own check refuses
			// an agent caller the worker exactly when dispatch warned. The
			// callers with no agent mark aren't compared: stop's placement of
			// them looks for a real terminal, which depends on where the test
			// runs.
			place := callerplace.PlaceWithSessionRecord(root)
			refusal := lineageCallerRefusal("stop", "stops", "nothing was stopped",
				sessionlist.Candidate{WorkspaceRoot: root, SessionID: dispatchTestSessionID}, dispatchTestShortID, place)
			if refused := refusal != nil; !tc.terminal && !tc.noTerminal && refused != tc.warns {
				t.Errorf("stop's check of the caller, placed as %+v, gives %v, want refused %v", place, refusal, !refused)
			}
			if !tc.warns {
				if line != "" {
					t.Errorf("dispatch gave this caller the unlinked-worker warning:\n%s", line)
				}
				return
			}
			if place.Identified() != tc.placed {
				t.Errorf("niwa places the caller as %+v, want placed %v", place, tc.placed)
			}
			if tc.placed {
				// The advice for a session niwa can place: another dispatch
				// of it would change nothing.
				if !strings.Contains(line, "from the workspace root or from its own instance, without --parent-from") ||
					strings.Contains(line, "dispatching the calling session again") {
					t.Errorf("the warning gives a session niwa can place the wrong advice:\n%s", line)
				}
				return
			}
			if line == "" {
				t.Fatalf("dispatch didn't say the calling session can't stop the worker; stderr:\n%s", stderr)
			}
			for _, want := range []string{
				"the calling session " + unlinkedWarningMarker,
				"a person can",
				"dispatching the calling session again",
				"caller key",
				"a person or the session that dispatched it can",
				"the worker in ",
			} {
				if !strings.Contains(line, want) {
					t.Errorf("the warning doesn't say %q:\n%s", want, line)
				}
			}
			// It names no flag that doesn't help and no variable to set.
			for _, never := range []string{"--parent-from", "NIWA_", "CLAUDE_", "export ", "set "} {
				if strings.Contains(line, never) {
					t.Errorf("the warning holds %q:\n%s", never, line)
				}
			}
		})
	}
}

// unlinkedGuideInstance is the instance name the authority guide's example
// of the warning uses.
const unlinkedGuideInstance = "tidy-logs-3f2a9c1e"

// unlinkedWarnings is both forms of the warning: for a caller niwa can't
// place, and for one it can.
var unlinkedWarnings = []func(io.Writer, string){printUnlinkedWorkerWarning, printPlacedUnlinkedWorkerWarning}

// The authority guide quotes both forms of the warning; it has to quote what
// dispatch prints.
func TestUnlinkedWorkerWarningMatchesTheGuide(t *testing.T) {
	guide, err := os.ReadFile(filepath.Join("..", "..", "docs", "guides", "authority-grants.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, warning := range unlinkedWarnings {
		var printed strings.Builder
		warning(&printed, unlinkedGuideInstance)
		want := printed.String()
		if !strings.Contains(string(guide), "\n"+want) {
			t.Errorf("docs/guides/authority-grants.md doesn't quote the warning dispatch prints:\n%s", want)
		}
	}
}

// The warning reaches a terminal, so the instance name in it is scrubbed.
func TestUnlinkedWorkerWarningScrubsTheInstanceName(t *testing.T) {
	for _, warning := range unlinkedWarnings {
		var printed strings.Builder
		warning(&printed, "tidy\x1b[2K\nlogs")
		if got := printed.String(); strings.Contains(got, "\x1b") || strings.Count(got, "\n") != 1 {
			t.Errorf("the warning passes the instance name's control characters on:\n%q", got)
		}
	}
}

// unlinkedWarningLine is the stderr line holding the unlinked-worker
// warning, "" when there is none.
func unlinkedWarningLine(stderr string) string {
	for _, l := range strings.Split(stderr, "\n") {
		if strings.Contains(l, unlinkedWarningMarker) {
			return l
		}
	}
	return ""
}
