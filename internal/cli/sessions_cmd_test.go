package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// runSessionsCommand runs niwa sessions with args and returns what it printed
// on standard output and standard error, and the error it returned.
func runSessionsCommand(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	cmd := newSessionsCmd()
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), errOut.String(), err
}

// sessionsHome points the agents' record stores at a fresh home directory and
// returns Claude Code's jobs directory under it, created and empty.
func sessionsHome(t *testing.T) string {
	t.Helper()
	home := canonicalTempDir(t)
	t.Setenv("HOME", home)
	for _, ag := range agent.All() {
		if spec, ok := enginebase.DispatchLaunchSpec(ag); ok && spec.Records.HomeEnv != "" {
			t.Setenv(spec.Records.HomeEnv, "")
		}
	}
	prev := enginebase.HomeDir
	t.Cleanup(func() { enginebase.HomeDir = prev })
	enginebase.HomeDir = func() string { return home }

	spec, ok := enginebase.DispatchLaunchSpec(agent.AgentClaude)
	if !ok {
		t.Fatal("no launch spec for the Claude agent")
	}
	jobs := removal.RecordStoreRoot(spec.Records, home, os.Getenv)
	if jobs == "" {
		t.Fatal("no job store under the temporary home")
	}
	if err := os.MkdirAll(jobs, 0o700); err != nil {
		t.Fatal(err)
	}
	return jobs
}

// sessionsJob writes body as the job state of the session with id sessionID.
func sessionsJob(t *testing.T, jobs, sessionID, body string) {
	t.Helper()
	dir := filepath.Join(jobs, sessionID[:8])
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// sessionsMapping writes m as a session record under root.
func sessionsMapping(t *testing.T, root string, m workspace.SessionMapping) {
	t.Helper()
	if err := workspace.WriteSessionMapping(root, m); err != nil {
		t.Fatal(err)
	}
}

// sessionsList runs niwa sessions --json, fails the test unless it exits 0
// with one document on one line that starts with its schema, and returns the
// document, its rows as generic maps and what went to standard error.
func sessionsList(t *testing.T) (sessionlist.Document, []map[string]any, string) {
	t.Helper()
	out, errOut, err := runSessionsCommand(t, "--json")
	if err != nil {
		t.Fatalf("sessions: %v", err)
	}
	if !strings.HasPrefix(out, `{"schema":"`+clidoc.KindSessionList+`"`) {
		t.Fatalf("the document doesn't start with its schema: %s", out)
	}
	if strings.Count(out, "\n") != 1 || !strings.HasSuffix(out, "\n") {
		t.Fatalf("want one line ending in a newline, got %q", out)
	}
	var doc sessionlist.Document
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("decode: %v", err)
	}
	var raw struct {
		Sessions []map[string]any `json:"sessions"`
	}
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return doc, raw.Sessions, errOut
}

// sessionsRow returns the row whose session id is id, failing the test unless
// exactly one row carries it.
func sessionsRow(t *testing.T, doc sessionlist.Document, id string) sessionlist.Row {
	t.Helper()
	var found []sessionlist.Row
	for _, r := range doc.Sessions {
		if r.Session.SessionID == id {
			found = append(found, r)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%d rows carry session %s, want 1: %+v", len(found), id, doc.Sessions)
	}
	return found[0]
}

func TestSessionsCmd_WiredIntoRoot(t *testing.T) {
	for _, c := range rootCmd.Commands() {
		if c.Name() != "sessions" {
			continue
		}
		if subs := c.Commands(); len(subs) != 0 {
			t.Fatalf("sessions has subcommands %v, want none", subs)
		}
		return
	}
	t.Fatal("expected 'sessions' command to be wired into rootCmd")
}

// A root registered under two names and reached through a symlink is one
// workspaces entry bound to all three names, and each of its sessions is one
// row. A launch record with no session record is no row.
func TestSessionsListsEachSessionOnce(t *testing.T) {
	sessionsHome(t)
	root := probeWorkspace(t)
	other := probeWorkspace(t)
	link := filepath.Join(canonicalTempDir(t), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	probeRegistry(t, probeEntry("alpha", root)+probeEntry("beta", root)+probeEntry("gamma", link)+probeEntry("other", other))
	tgtSeed(t, root, tgtAlpha, tgtBeta, tgtGamma)
	tgtSeed(t, other, tgtDelta)

	doc, raw, _ := sessionsList(t)
	if len(doc.Workspaces) != 2 {
		t.Fatalf("workspaces = %+v, want one per root", doc.Workspaces)
	}
	if !sort.SliceIsSorted(doc.Workspaces, func(i, j int) bool { return doc.Workspaces[i].Root < doc.Workspaces[j].Root }) {
		t.Errorf("workspaces aren't ordered by root: %+v", doc.Workspaces)
	}
	byRoot := map[string]sessionlist.Workspace{}
	for _, w := range doc.Workspaces {
		byRoot[w.Root] = w
	}
	if w := byRoot[root]; !reflect.DeepEqual(w.Names, []string{"alpha", "beta", "gamma"}) || w.State != clidoc.RowOK {
		t.Errorf("entry for %s = %+v, want alpha, beta and gamma, ok", root, w)
	}
	if w := byRoot[other]; !reflect.DeepEqual(w.Names, []string{"other"}) || w.State != clidoc.RowOK {
		t.Errorf("entry for %s = %+v, want other, ok", other, w)
	}

	if len(doc.Sessions) != 3 {
		t.Fatalf("sessions = %+v, want alpha, beta and delta once each", doc.Sessions)
	}
	for _, s := range []tgtSession{tgtAlpha, tgtBeta} {
		if r := sessionsRow(t, doc, s.sessionID); r.Session.WorkspaceRoot != root {
			t.Errorf("session %s workspace_root = %q, want %q", s.sessionID, r.Session.WorkspaceRoot, root)
		}
	}
	if r := sessionsRow(t, doc, tgtDelta.sessionID); r.Session.WorkspaceRoot != other {
		t.Errorf("session %s workspace_root = %q, want %q", tgtDelta.sessionID, r.Session.WorkspaceRoot, other)
	}
	for i := 1; i < len(doc.Sessions); i++ {
		a, b := doc.Sessions[i-1].Session, doc.Sessions[i].Session
		if a.WorkspaceRoot > b.WorkspaceRoot || (a.WorkspaceRoot == b.WorkspaceRoot && a.SessionID >= b.SessionID) {
			t.Errorf("rows %d and %d are out of order: %+v then %+v", i-1, i, a, b)
		}
	}

	want := clidoc.Session{
		DispatchID:    tgtAlpha.dispatchID,
		SessionID:     tgtAlpha.sessionID,
		ShortID:       tgtAlpha.handle,
		SessionName:   tgtAlpha.sessionName,
		InstanceName:  tgtAlpha.instanceName,
		InstancePath:  filepath.Join(root, tgtAlpha.instanceName),
		WorkspaceRoot: root,
		Agent:         string(agent.AgentClaude),
	}
	r := sessionsRow(t, doc, tgtAlpha.sessionID)
	if r.Session != want {
		t.Errorf("alpha's session = %+v, want %+v", r.Session, want)
	}
	if _, err := time.Parse(time.RFC3339, r.Created); err != nil {
		t.Errorf("created = %q isn't RFC 3339: %v", r.Created, err)
	}

	// Every key a row carries is a documented one.
	rowKeys := map[string]bool{"session": true, "exists": true, "has_instance": true, "created": true, "dispatch_role": true, "session_role": true}
	sessionKeys := map[string]bool{
		"dispatch_id": true, "session_id": true, "short_id": true, "session_name": true,
		"instance_name": true, "instance_path": true, "workspace_root": true, "agent": true,
	}
	for _, row := range raw {
		for k := range row {
			if !rowKeys[k] {
				t.Errorf("a row carries the undocumented key %q", k)
			}
		}
		s, ok := row["session"].(map[string]any)
		if !ok {
			t.Errorf("a row carries no session object: %v", row)
			continue
		}
		for k := range s {
			if !sessionKeys[k] {
				t.Errorf("a session object carries the undocumented key %q", k)
			}
		}
	}
}

// A field holding a control character or a bidirectional override, or failing
// its format check, is left out; the row and its other fields stay. A launch
// record's field is held to the same checks.
func TestSessionsDropsAFieldItCantCarry(t *testing.T) {
	sessionsHome(t)
	root := probeWorkspace(t)
	probeRegistry(t, probeEntry("ws", root))
	sessionsMapping(t, root, workspace.SessionMapping{
		SessionID:    tgtAlpha.sessionID,
		InstanceName: tgtAlpha.instanceName,
		Agent:        string(agent.AgentClaude),
		Handle:       tgtAlpha.handle,
		SessionName:  "alpha\x07name",
		DispatchID:   tgtAlpha.dispatchID,
	})
	sessionsMapping(t, root, workspace.SessionMapping{
		SessionID:    tgtBeta.sessionID,
		InstanceName: "st+beta‮",
		Agent:        string(agent.AgentClaude),
		Handle:       "not a short id",
		SessionName:  strings.Repeat("b", clidoc.MaxSessionNameLen+1),
		DispatchID:   "not-a-dispatch-id",
	})
	// delta's session record has no dispatch id or session name; its launch
	// record has both, and its name holds an escape.
	const deltaDispatch = "0d000000-0000-4000-8000-00000000000d"
	sessionsMapping(t, root, workspace.SessionMapping{
		SessionID:    tgtDelta.sessionID,
		InstanceName: tgtDelta.instanceName,
		Agent:        string(agent.AgentClaude),
		Handle:       tgtDelta.handle,
	})
	if err := workspace.WriteLaunchRecord(root, workspace.LaunchRecord{
		DispatchID:   deltaDispatch,
		SessionID:    tgtDelta.sessionID,
		Agent:        string(agent.AgentClaude),
		InstanceName: tgtDelta.instanceName,
		SessionName:  "delta\x1bname",
	}); err != nil {
		t.Fatal(err)
	}

	doc, _, _ := sessionsList(t)
	if len(doc.Sessions) != 3 {
		t.Fatalf("sessions = %+v, want all three rows", doc.Sessions)
	}

	alpha := sessionsRow(t, doc, tgtAlpha.sessionID).Session
	if alpha.SessionName != "" {
		t.Errorf("alpha's session name %q carries a control character", alpha.SessionName)
	}
	if alpha.DispatchID != tgtAlpha.dispatchID || alpha.ShortID != tgtAlpha.handle || alpha.InstanceName != tgtAlpha.instanceName {
		t.Errorf("alpha lost a field it can carry: %+v", alpha)
	}

	beta := sessionsRow(t, doc, tgtBeta.sessionID).Session
	want := clidoc.Session{SessionID: tgtBeta.sessionID, WorkspaceRoot: root, Agent: string(agent.AgentClaude)}
	if beta != want {
		t.Errorf("beta's session = %+v, want only %+v", beta, want)
	}

	delta := sessionsRow(t, doc, tgtDelta.sessionID).Session
	if delta.DispatchID != deltaDispatch {
		t.Errorf("delta's dispatch id = %q, want the launch record's %q", delta.DispatchID, deltaDispatch)
	}
	if delta.SessionName != "" {
		t.Errorf("delta's session name %q carries an escape", delta.SessionName)
	}
}

// A launch record fills in what the session record lacks only when its store
// passes the owner and mode check and the record passes the strict read.
func TestSessionsTakesLaunchRecordFieldsOnlyFromACheckedStore(t *testing.T) {
	for _, tc := range []struct {
		name   string
		spoil  func(t *testing.T, root string)
		filled bool
	}{
		{"checked store", func(*testing.T, string) {}, true},
		{"store mode 0755", func(t *testing.T, root string) {
			if err := os.Chmod(workspace.LaunchDir(root), 0o755); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"record mode 0644", func(t *testing.T, root string) {
			if err := os.Chmod(filepath.Join(workspace.LaunchDir(root), tgtAlpha.dispatchID+".json"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sessionsHome(t)
			root := probeWorkspace(t)
			probeRegistry(t, probeEntry("ws", root))
			sessionsMapping(t, root, workspace.SessionMapping{
				SessionID:    tgtAlpha.sessionID,
				InstanceName: tgtAlpha.instanceName,
				Agent:        string(agent.AgentClaude),
				Handle:       tgtAlpha.handle,
			})
			if err := workspace.WriteLaunchRecord(root, workspace.LaunchRecord{
				DispatchID:   tgtAlpha.dispatchID,
				SessionID:    tgtAlpha.sessionID,
				Agent:        string(agent.AgentClaude),
				InstanceName: tgtAlpha.instanceName,
				SessionName:  tgtAlpha.sessionName,
			}); err != nil {
				t.Fatal(err)
			}
			tc.spoil(t, root)

			doc, _, _ := sessionsList(t)
			s := sessionsRow(t, doc, tgtAlpha.sessionID).Session
			if s.ShortID != tgtAlpha.handle || s.InstanceName != tgtAlpha.instanceName {
				t.Errorf("the session record's fields are missing: %+v", s)
			}
			filled := s.DispatchID != "" || s.SessionName != ""
			if filled != tc.filled {
				t.Errorf("launch record fields taken = %v, want %v: %+v", filled, tc.filled, s)
			}
		})
	}
}

// instance_path is the canonical root joined with the instance name whatever
// path the record stores, and has_instance looks at that derived path.
func TestSessionsChecksTheDerivedInstancePath(t *testing.T) {
	sessionsHome(t)
	root := probeWorkspace(t)
	probeRegistry(t, probeEntry("ws", root))
	tgtSeed(t, root, tgtAlpha)
	if err := os.MkdirAll(filepath.Join(root, tgtAlpha.instanceName), 0o755); err != nil {
		t.Fatal(err)
	}
	// beta's record stores a path that exists, but outside the root.
	elsewhere := filepath.Join(canonicalTempDir(t), tgtBeta.instanceName)
	if err := os.MkdirAll(elsewhere, 0o755); err != nil {
		t.Fatal(err)
	}
	sessionsMapping(t, root, workspace.SessionMapping{
		SessionID:    tgtBeta.sessionID,
		InstanceName: tgtBeta.instanceName,
		InstancePath: elsewhere,
		Agent:        string(agent.AgentClaude),
		Handle:       tgtBeta.handle,
	})

	doc, _, _ := sessionsList(t)
	alpha := sessionsRow(t, doc, tgtAlpha.sessionID)
	if !alpha.HasInstance || alpha.Session.InstancePath != filepath.Join(root, tgtAlpha.instanceName) {
		t.Errorf("alpha = %+v, want its instance under the root and on disk", alpha)
	}
	beta := sessionsRow(t, doc, tgtBeta.sessionID)
	if beta.HasInstance || beta.Session.InstancePath != filepath.Join(root, tgtBeta.instanceName) {
		t.Errorf("beta = %+v, want its derived path, not on disk", beta)
	}
}

// exists is yes, no or unknown from sessionlist.State. A Claude session is no only
// when its jobs directory positively lists no entry for it; a jobs directory
// that is missing or can't be read, or an entry that can't be read, is
// unknown.
func TestSessionsReadsWhetherEachSessionExists(t *testing.T) {
	jobs := sessionsHome(t)
	root := probeWorkspace(t)
	probeRegistry(t, probeEntry("ws", root))
	tgtSeed(t, root, tgtAlpha, tgtBeta, tgtDelta)
	const codexID = "eeeeeeee-0000-4000-8000-000000000005"
	sessionsMapping(t, root, workspace.SessionMapping{
		SessionID:    codexID,
		InstanceName: "st+codex",
		InstancePath: filepath.Join(root, "st+codex"),
		Agent:        string(agent.AgentCodex),
	})
	writeJobs := func() {
		sessionsJob(t, jobs, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, stopJobIdle))
		sessionsJob(t, jobs, tgtDelta.sessionID, "{not json")
	}
	check := func(when string, want map[string]string) {
		t.Helper()
		doc, _, _ := sessionsList(t)
		for id, w := range want {
			if got := sessionsRow(t, doc, id).Exists; got != w {
				t.Errorf("%s: session %s exists = %q, want %q", when, id, got, w)
			}
		}
	}

	writeJobs()
	check("jobs readable", map[string]string{
		tgtAlpha.sessionID: sessionlist.SessionExistsYes,
		tgtBeta.sessionID:  sessionlist.SessionExistsNo,
		tgtDelta.sessionID: sessionlist.SessionExistsUnknown,
		codexID:            sessionlist.SessionExistsUnknown,
	})

	if err := os.RemoveAll(jobs); err != nil {
		t.Fatal(err)
	}
	check("jobs missing", map[string]string{
		tgtAlpha.sessionID: sessionlist.SessionExistsUnknown,
		tgtBeta.sessionID:  sessionlist.SessionExistsUnknown,
		tgtDelta.sessionID: sessionlist.SessionExistsUnknown,
	})

	if os.Geteuid() == 0 {
		return
	}
	writeJobs()
	if err := os.Chmod(jobs, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(jobs, 0o700) })
	check("jobs unreadable", map[string]string{
		tgtAlpha.sessionID: sessionlist.SessionExistsUnknown,
		tgtBeta.sessionID:  sessionlist.SessionExistsUnknown,
		tgtDelta.sessionID: sessionlist.SessionExistsUnknown,
	})
}

// A workspace whose session store can't be read is marked
// sessions-unreadable with a warning, the other workspaces are still listed,
// and a root that is gone is listed with the probe's word and no sessions.
func TestSessionsListsTheOtherWorkspacesWhenOnesStoreCantBeRead(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission bits don't bind root")
	}
	sessionsHome(t)
	bad := probeWorkspace(t)
	good := probeWorkspace(t)
	gone := filepath.Join(canonicalTempDir(t), "gone")
	probeRegistry(t, probeEntry("bad", bad)+probeEntry("good", good)+probeEntry("gone", gone))
	tgtSeed(t, bad, tgtAlpha)
	tgtSeed(t, good, tgtBeta)
	store := filepath.Join(bad, workspace.StateDir, "sessions")
	if err := os.Chmod(store, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(store, 0o700) })

	doc, _, errOut := sessionsList(t)
	states := map[string]string{}
	for _, w := range doc.Workspaces {
		states[w.Root] = w.State
	}
	want := map[string]string{bad: clidoc.RowSessionsUnreadable, good: clidoc.RowOK, gone: clidoc.RowRootMissing}
	if !maps.Equal(states, want) {
		t.Errorf("states = %v, want %v", states, want)
	}
	if len(doc.Sessions) != 1 || doc.Sessions[0].Session.SessionID != tgtBeta.sessionID {
		t.Errorf("sessions = %+v, want beta's alone", doc.Sessions)
	}
	if !strings.Contains(errOut, "warning") || !strings.Contains(errOut, bad) {
		t.Errorf("standard error = %q, want a warning naming %s", errOut, bad)
	}
}

// Neither the document, the table nor a warning carries a value from a
// launch record's environment or settings document.
func TestSessionsNeverPrintsLaunchRecordValues(t *testing.T) {
	const envMark, settingsMark = "sentinel-env-3f9a", "sentinel-settings-7c2e"
	sessionsHome(t)
	root := probeWorkspace(t)
	other := probeWorkspace(t)
	probeRegistry(t, probeEntry("ws", root)+probeEntry("other", other))
	sessionsMapping(t, root, workspace.SessionMapping{
		SessionID:    tgtAlpha.sessionID,
		InstanceName: tgtAlpha.instanceName,
		Agent:        string(agent.AgentClaude),
		Handle:       tgtAlpha.handle,
	})
	if err := workspace.WriteLaunchRecord(root, workspace.LaunchRecord{
		DispatchID:   tgtAlpha.dispatchID,
		SessionID:    tgtAlpha.sessionID,
		Agent:        string(agent.AgentClaude),
		InstanceName: tgtAlpha.instanceName,
		SessionName:  tgtAlpha.sessionName,
		Settings:     `{"env":{"SESSIONS_TEST_SETTING":"` + settingsMark + `"}}`,
		Env:          map[string]string{"SESSIONS_TEST_MARK": envMark},
	}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(workspace.LaunchDir(root), tgtAlpha.dispatchID+".json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, mark := range []string{envMark, settingsMark} {
		if !strings.Contains(string(data), mark) {
			t.Fatalf("the launch record doesn't hold %q, so the test checks nothing", mark)
		}
	}
	// A second workspace whose store can't be read, so a warning is printed.
	if os.Geteuid() != 0 {
		tgtSeed(t, other, tgtBeta)
		store := filepath.Join(other, workspace.StateDir, "sessions")
		if err := os.Chmod(store, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(store, 0o700) })
	}

	var seen []string
	for _, args := range [][]string{{"--json"}, {}} {
		out, errOut, err := runSessionsCommand(t, args...)
		if err != nil {
			t.Fatalf("sessions %v: %v", args, err)
		}
		seen = append(seen, out, errOut)
	}
	if !strings.Contains(seen[0], tgtAlpha.dispatchID) {
		t.Fatalf("the launch record filled in nothing: %s", seen[0])
	}
	for _, s := range seen {
		for _, mark := range []string{envMark, settingsMark} {
			if strings.Contains(s, mark) {
				t.Errorf("output carries the launch record's value %q: %s", mark, s)
			}
		}
	}
}

func TestSessionsWithNoGlobalConfigListsNothing(t *testing.T) {
	sessionsHome(t)
	probeRegistry(t, "")
	out, _, err := runSessionsCommand(t, "--json")
	if err != nil {
		t.Fatalf("sessions: %v", err)
	}
	if want := `{"schema":"niwa.session.list/v1","workspaces":[],"sessions":[]}` + "\n"; out != want {
		t.Fatalf("output = %q, want %q", out, want)
	}
	out, _, err = runSessionsCommand(t)
	if err != nil {
		t.Fatalf("sessions: %v", err)
	}
	if out != "No workspaces are registered.\n" {
		t.Fatalf("human output = %q", out)
	}
}

func TestSessionsRefusesAGlobalConfigItCantUse(t *testing.T) {
	for _, tc := range []struct {
		name   string
		setup  func(t *testing.T)
		reason string
	}{
		{"unreadable", func(t *testing.T) {
			probeRegistry(t, "")
			// A directory where the file should be can't be read.
			if err := os.MkdirAll(filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "niwa", "config.toml"), 0o755); err != nil {
				t.Fatal(err)
			}
		}, clidoc.ReasonGlobalConfigUnreadable},
		{"invalid", func(t *testing.T) {
			probeRegistry(t, "[registry.alpha\nroot = ")
		}, clidoc.ReasonGlobalConfigInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sessionsHome(t)
			tc.setup(t)
			out, _, err := runSessionsCommand(t, "--json")
			if wsExitCode(err) != 1 {
				t.Fatalf("exit = %d (%v), want 1", wsExitCode(err), err)
			}
			doc := decodeRefusal(t, []byte(out))
			if doc.Reason != tc.reason || doc.Command != verbSessions {
				t.Fatalf("reason %q command %q, want %q from %q", doc.Reason, doc.Command, tc.reason, verbSessions)
			}
		})
	}
}

// A run over a workspace tree, one root of it left mid-refresh, changes
// nothing: no file is written, no lock file appears and .niwa.prev stays.
func TestSessionsOnlyLooks(t *testing.T) {
	sessionsHome(t)
	root := probeWorkspace(t)
	tgtSeed(t, root, tgtAlpha, tgtGamma)
	if err := os.MkdirAll(filepath.Join(root, tgtAlpha.instanceName), 0o755); err != nil {
		t.Fatal(err)
	}
	mid := probeMidRefresh(t)
	probeRegistry(t, probeEntry("ws", root)+probeEntry("mid", mid))
	before, beforeMid := probeTree(t, root), probeTree(t, mid)

	doc, _, _ := sessionsList(t)
	for _, w := range doc.Workspaces {
		if w.Root == mid && w.State != clidoc.RowMidRefresh {
			t.Errorf("mid-refresh root state = %q", w.State)
		}
	}
	if _, _, err := runSessionsCommand(t); err != nil {
		t.Fatalf("sessions: %v", err)
	}
	if after := probeTree(t, root); !maps.Equal(before, after) {
		t.Errorf("the tree changed:\nbefore %v\nafter  %v", before, after)
	}
	if after := probeTree(t, mid); !maps.Equal(beforeMid, after) {
		t.Errorf("the mid-refresh tree changed:\nbefore %v\nafter  %v", beforeMid, after)
	}
	if _, err := os.Stat(filepath.Join(mid, config.ConfigDir+config.PrevSuffix, config.ConfigFile)); err != nil {
		t.Fatalf(".niwa.prev is gone: %v", err)
	}
}

// The command prints what the listing's one entry point returns, with the
// listing's own encoder. The listing uses the registry read, grouping and
// probe the workspace commands use, which each keep one definition, and calls
// nothing that writes, locks or restores a refresh.
func TestSessionsReusesTheWorkspaceListingsParts(t *testing.T) {
	const engine, base = "../sessionlist", "../enginebase"
	command := callsIn(t, "sessions_cmd.go")
	for _, name := range []string{"sessionlist.List", "sessionlist.Encode"} {
		if len(command[name]) == 0 {
			t.Errorf("sessions_cmd.go doesn't call %s", name)
		}
	}
	listing := callsIn(t, sourceFiles(t, engine)...)
	for _, name := range []string{"enginebase.LoadRegistry", "enginebase.GroupRegistryRoots", "ProbeWorkspaceRoot", "State", "Identity", "workspace.CheckLaunchStore"} {
		if len(listing[name]) == 0 {
			t.Errorf("the listing doesn't call %s", name)
		}
	}
	// The one read of a workspace's configuration, for its mode command.
	if got := listing["config.Load"]; !slices.Equal(got, []string{engine + "/workspace.go"}) {
		t.Errorf("the listing calls config.Load in %v, want workspace.go alone", got)
	}
	if got := command["config.Load"]; len(got) != 0 {
		t.Errorf("%v calls config.Load, which is the listing's to call", got)
	}
	for _, calls := range []map[string][]string{command, listing} {
		for _, name := range []string{
			"config.Discover",
			"workspace.ClassifyCwd",
			"workspace.DiscoverInstance",
			"workspace.LockSessionStore",
			"workspace.WriteSessionMapping",
			"os.WriteFile",
			"os.Rename",
			"os.Remove",
			"os.RemoveAll",
			"os.MkdirAll",
		} {
			for _, file := range calls[name] {
				t.Errorf("%s calls %s", file, name)
			}
		}
	}

	defs := map[string]int{"func LoadRegistry(": 0, "func GroupRegistryRoots(": 0, "func ProbeWorkspaceRoot(": 0}
	for _, dir := range []string{".", engine, base} {
		for _, file := range sourceFiles(t, dir) {
			src, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			for fn := range defs {
				defs[fn] += strings.Count(strings.ToLower(string(src)), strings.ToLower(fn))
			}
		}
	}
	for fn, n := range defs {
		if n != 1 {
			t.Errorf("%s has %d definitions, want 1", fn, n)
		}
	}
}

// sourceFiles is dir's Go files but its tests.
func sourceFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".go") && !strings.HasSuffix(e.Name(), "_test.go") {
			files = append(files, filepath.Join(dir, e.Name()))
		}
	}
	return files
}

// callsIn is each function the files call, as the source names it, with the
// files that call it.
func callsIn(t *testing.T, files ...string) map[string][]string {
	t.Helper()
	called := map[string][]string{}
	for _, name := range files {
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			fn := ""
			switch f := call.Fun.(type) {
			case *ast.SelectorExpr:
				if pkg, ok := f.X.(*ast.Ident); ok {
					fn = pkg.Name + "." + f.Sel.Name
				}
			case *ast.Ident:
				fn = f.Name
			}
			if fn != "" && !slices.Contains(called[fn], name) {
				called[fn] = append(called[fn], name)
			}
			return true
		})
	}
	return called
}

// What the listing's entry point returns is what the command prints.
func TestSessionsPrintsWhatTheEntryPointReturns(t *testing.T) {
	const marker = "/marker/of-the-entry-point"
	keep := sessionlist.List
	t.Cleanup(func() { sessionlist.List = keep })
	sessionlist.List = func(_ context.Context, opts sessionlist.Options) (sessionlist.Document, error) {
		if opts.Workspace != "" {
			t.Errorf("the command asks for the workspace %q alone", opts.Workspace)
		}
		return sessionlist.Document{Workspaces: []sessionlist.Workspace{{Root: marker, State: clidoc.RowOK}}}, nil
	}
	for _, args := range [][]string{{"--json"}, nil} {
		out, _, err := runSessionsCommand(t, args...)
		if err != nil || !strings.Contains(out, marker) {
			t.Errorf("niwa sessions %v returned %v and printed\n%s\nwant the marker %s in it", args, err, out, marker)
		}
	}
}

// A wrong command line exits 2 with a usage refusal under --json.
func TestSessionsUsage(t *testing.T) {
	sessionsHome(t)
	probeRegistry(t, "")
	for _, args := range [][]string{
		{"--json", "one", "two"},
		{"--json", "--workspace", "ws"},
		{"--json", "--bogus"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			out, _, err := runSessionsCommand(t, args...)
			if wsExitCode(err) != 2 {
				t.Fatalf("exit = %d (%v), want 2", wsExitCode(err), err)
			}
			var ur *usageRefusal
			if !errors.As(err, &ur) {
				t.Errorf("error = %T, want a usageRefusal", err)
			}
			if doc := decodeRefusal(t, []byte(out)); doc.Reason != clidoc.ReasonUsage {
				t.Errorf("reason = %q, want usage", doc.Reason)
			}
		})
	}

	// Without --json nothing reaches standard output.
	out, _, err := runSessionsCommand(t, "one", "two")
	if wsExitCode(err) != 2 || out != "" {
		t.Fatalf("exit %d, output %q", wsExitCode(err), out)
	}
	if !strings.HasPrefix(err.Error(), "niwa: error: ") {
		t.Errorf("human line = %q", err.Error())
	}
}

func TestSessionsPrintsATable(t *testing.T) {
	jobs := sessionsHome(t)
	root := probeWorkspace(t)
	probeRegistry(t, probeEntry("alpha", root))
	tgtSeed(t, root, tgtAlpha)
	if err := os.MkdirAll(filepath.Join(root, tgtAlpha.instanceName), 0o755); err != nil {
		t.Fatal(err)
	}
	sessionsJob(t, jobs, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, stopJobIdle))

	out, _, err := runSessionsCommand(t)
	if err != nil {
		t.Fatalf("sessions: %v", err)
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 5 || !strings.HasPrefix(lines[0], "WORKSPACE") || lines[2] != "" || !strings.HasPrefix(lines[3], "SESSION") {
		t.Fatalf("output = %q, want a workspace table and a session table", out)
	}
	if f := strings.Fields(lines[1]); len(f) != 3 || f[0] != root || f[1] != clidoc.RowOK || f[2] != "alpha" {
		t.Errorf("workspace row = %q", lines[1])
	}
	f := strings.Fields(lines[4])
	if len(f) != 7 || f[0] != tgtAlpha.handle || f[1] != "-" || f[2] != tgtAlpha.instanceName || f[3] != sessionlist.SessionExistsYes || f[4] != "yes" || f[6] != tgtAlpha.sessionName {
		t.Errorf("session row = %q", lines[4])
	}
}
