package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A manager niwa dispatched must be linked to every worker it dispatches,
// in the worker's lineage entry or in its launch record, or no session may
// stop the worker afterwards. These tests dispatch for real from such a
// manager at the workspace root, with no --parent-from, read both records
// back, and then run niwa stop as the same caller.

// parentlessClearedSession is the session id a manager runs under after
// /clear: no session mapping names it.
const parentlessClearedSession = "e4e4e4e4-e4e4-4e4e-8e4e-e4e4e4e4e4e4"

func TestDispatchFromAManagerRecordsALinkItCanStopBy(t *testing.T) {
	for _, tc := range []struct {
		name string
		// key is the caller key the manager was dispatched with, "" for a
		// manager dispatched before caller keys.
		key string
		// runs is the session id the manager's claude process runs now.
		runs string
		// configElsewhere keeps Claude Code's configuration outside the
		// account's .claude, with CLAUDE_CONFIG_DIR naming it.
		configElsewhere bool
		// parentFrom passes --parent-from naming a path in the manager's
		// instance, whose authority record names the manager's dispatch.
		parentFrom bool
		// personStarted makes the caller a Claude Code session a person
		// started by hand: niwa never dispatched it, so no mapping, launch
		// record or lineage entry names it. The case only reports what the
		// worker's records hold and whether the stop went through.
		personStarted bool
	}{
		{name: "control: keyless manager, session record names it", runs: lineageManagerA},
		{name: "control: keyed manager after clear", key: lineageManagerBKey, runs: parentlessClearedSession},
		{name: "keyless manager after clear", runs: parentlessClearedSession},
		{name: "keyless manager, configuration outside .claude", runs: lineageManagerA, configElsewhere: true},
		{name: "keyless manager after clear, with --parent-from", runs: parentlessClearedSession, parentFrom: true},
		{name: "keyless manager, configuration outside .claude, with --parent-from", runs: lineageManagerA, configElsewhere: true, parentFrom: true},
		{name: "report: a session a person started", runs: lineageManagerA, personStarted: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetParentFrom(t)
			f := newStopFixture(t)
			home := userHomeDir()
			root, df := authorityWorkspace(t, "", "")
			f.root = root
			withoutAgentVariables(t)

			configDir := filepath.Join(home, ".claude")
			t.Setenv("HOME", home)
			t.Setenv("CLAUDE_CONFIG_DIR", "")
			if tc.configElsewhere {
				configDir = canonicalTempDir(t)
				t.Setenv("CLAUDE_CONFIG_DIR", configDir)
			}
			spec, _ := dispatchLaunchSpec(agent.AgentClaude)
			f.jobs = recordStoreRoot(spec.Records, home, os.Getenv)

			// The manager: dispatched, mapped and still running, so the
			// reap dispatch runs first keeps its mapping.
			if !tc.personStarted {
				seedLineageManager(t, root, lineageManagerA, lineageManagerADispatch, callerplace.KeyHash(tc.key))
			}
			if tc.parentFrom {
				inst := filepath.Join(root, "mgr-"+lineageManagerA[:8])
				writeShowRecord(t, inst, showRecord(lineageManagerADispatch, authority.Autonomous, authority.LayerWorkspace))
				dispatchParentFrom, dispatchParentFromSet = inst, true
			}
			f.job(t, lineageManagerA, stopJob(lineageManagerA, stopJobBusy))
			managerRow := claudeSessionRow{ID: lineageManagerA[:8], SessionID: lineageManagerA, PID: lineageClaudePID}
			workerRow := claudeSessionRow{ID: dispatchTestShortID, SessionID: dispatchTestSessionID, PID: 42}
			f.before = []claudeSessionRow{managerRow, workerRow}
			f.after = []claudeSessionRow{managerRow, {ID: dispatchTestShortID, SessionID: dispatchTestSessionID}}

			// The caller: a command in the manager's Claude Code session,
			// whose session record Claude Code keeps in configDir.
			sessions := filepath.Join(configDir, "sessions")
			if err := os.MkdirAll(sessions, 0o700); err != nil {
				t.Fatal(err)
			}
			body := fmt.Sprintf(`{"pid":%d,"sessionId":%q,"procStart":%q}`, lineageClaudePID, tc.runs, callerplace.StubRecordProcStart())
			if err := os.WriteFile(filepath.Join(sessions, fmt.Sprintf("%d.json", lineageClaudePID)), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			// The directory niwa reads is the one its own rule gives for
			// this environment, with the account's home the test's.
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
			stopPlace = func(root string) attribution.Attribution { return callerplace.PlaceWithSessionRecord(root) }

			stdout, stderr, err := runDispatchCmd(t, "do a thing")
			if err != nil {
				t.Fatalf("dispatch: %v\n%s", err, stderr)
			}
			t.Logf("dispatch stdout:\n%s", stdout)
			t.Logf("dispatch stderr:\n%s", stderr)

			if _, err := workspace.ReadSessionMapping(root, lineageManagerA); err != nil && !tc.personStarted {
				t.Fatalf("the manager's mapping is gone, so this shows nothing: %v", err)
			}
			e := dispatchedEntry(t, root, df).Parsed.Entry
			rec, err := workspace.ReadLaunchRecordChecked(root, e.DispatchID)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("lineage entry: parent_session=%+v parent_dispatch=%+v", e.ParentSession, e.ParentDispatch)
			t.Logf("launch record: attribution=%+v record_parent_dispatch=%q", rec.Attribution, rec.RecordParentDispatch)
			if m, err := workspace.ReadSessionMapping(root, dispatchTestSessionID); err == nil {
				t.Logf("worker mapping: dispatch=%s caller_key_hash_set=%t", m.DispatchID, m.CallerKeySHA256 != "")
			} else {
				t.Logf("worker mapping: %v", err)
			}
			if tc.personStarted {
				f.job(t, dispatchTestSessionID, stopJob(dispatchTestSessionID, stopJobBusy))
				out, err := runStopCommand(t, "--json", dispatchTestSessionID)
				t.Logf("stop by the person's session: err=%v stops=%d\n%s", err, len(f.stops), out)
				return
			}
			if e.ParentDispatch.ID != lineageManagerADispatch && rec.RecordParentDispatch != lineageManagerADispatch {
				t.Errorf("neither record links the worker to the manager's dispatch %s", lineageManagerADispatch)
			}

			f.job(t, dispatchTestSessionID, stopJob(dispatchTestSessionID, stopJobBusy))
			out, err := runStopCommand(t, "--json", dispatchTestSessionID)
			t.Logf("stop by the same caller: err=%v\n%s", err, out)
			if err != nil || len(f.stops) != 1 {
				t.Errorf("the manager couldn't stop the worker it dispatched")
			}

			// The check stop makes for the manager once niwa can place it.
			links, err := callerplace.ReadLinks(root)
			if err != nil {
				t.Fatal(err)
			}
			if !links.Subtree(lineageManagerA)[dispatchTestSessionID] {
				t.Errorf("the worker isn't in the manager's subtree, so a stop is refused even when niwa places the manager")
			}
		})
	}
}
