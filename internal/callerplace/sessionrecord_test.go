package callerplace

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	recordPID      = 4211
	recordSID      = "11111111-2222-4333-8444-555555555555"
	recordDispatch = "66666666-7777-4888-8999-aaaaaaaaaaaa"
	recordOther    = "bbbbbbbb-cccc-4ddd-8eee-ffffffffffff"
)

// writeRecord writes body as the session record of recordPID under a new
// sessions directory and returns the directory.
func writeRecord(t *testing.T, body string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "sessions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.json", recordPID)), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// recordStart is when the tests' claude process started, the start
// StubSessionRecord gives it.
const recordStart = stubProcStart

func recordBody(pid int, session string) string {
	return recordBodyStarted(pid, session, formatProcStart(recordStart))
}

// recordBodyStarted is a session record whose procStart is procStart.
func recordBodyStarted(pid int, session, procStart string) string {
	return fmt.Sprintf(`{"pid":%d,"sessionId":%q,"cwd":"/w","kind":"bg","procStart":%q}`, pid, session, procStart)
}

// recordRoot is a workspace root holding session's mapping, written by
// dispatch with keyHash, and the launch record of its dispatch naming
// launched.
func recordRoot(t *testing.T, session, keyHash, launched string) string {
	t.Helper()
	root := t.TempDir()
	if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{
		SessionID:       session,
		InstanceName:    "mgr",
		InstancePath:    filepath.Join(root, "mgr"),
		Origin:          workspace.MappingOriginDispatch,
		DispatchID:      recordDispatch,
		CallerKeySHA256: keyHash,
	}); err != nil {
		t.Fatal(err)
	}
	if launched != "" {
		if err := workspace.WriteLaunchRecord(root, workspace.LaunchRecord{
			DispatchID:   recordDispatch,
			SessionID:    launched,
			Agent:        "claude",
			InstanceName: "mgr",
			WrittenAt:    time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC),
		}); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestReadSessionRecord(t *testing.T) {
	for _, tc := range []struct {
		name, body, want string
	}{
		{"pid and session", recordBody(recordPID, recordSID), recordSID},
		{"no pid field", fmt.Sprintf(`{"sessionId":%q,"procStart":%q}`, recordSID, formatProcStart(recordStart)), recordSID},
		{"another process's pid", recordBody(recordPID+1, recordSID), ""},
		// The pid was reused: the record is an earlier process's, which
		// started at another time.
		{"another process's start", recordBodyStarted(recordPID, recordSID, formatProcStart(recordStart+60*procStartUnitsPerSecond)), ""},
		{"a start two seconds earlier", recordBodyStarted(recordPID, recordSID, formatProcStart(recordStart-2*procStartUnitsPerSecond)), ""},
		{"no procStart", fmt.Sprintf(`{"pid":%d,"sessionId":%q}`, recordPID, recordSID), ""},
		{"procStart not a string", fmt.Sprintf(`{"pid":%d,"sessionId":%q,"procStart":7}`, recordPID, recordSID), ""},
		{"procStart not a time", recordBodyStarted(recordPID, recordSID, "yesterday"), ""},
		{"no session", fmt.Sprintf(`{"pid":%d}`, recordPID), ""},
		{"session not a string", fmt.Sprintf(`{"pid":%d,"sessionId":7}`, recordPID), ""},
		{"not JSON", "sessionId", ""},
		{"too large", fmt.Sprintf(`{"sessionId":%q,"pad":%q}`, recordSID, strings.Repeat("x", MaxSessionRecordBytes)), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := readSessionRecord(writeRecord(t, tc.body), recordPID, recordStart)
			if got != tc.want || (tc.want == "") != (err != nil) {
				t.Fatalf("readSessionRecord = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestReadSessionRecordFollowsNoSymlink(t *testing.T) {
	src := writeRecord(t, recordBody(recordPID, recordSID))
	dir := filepath.Join(t.TempDir(), "sessions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("%d.json", recordPID)
	if err := os.Symlink(filepath.Join(src, name), filepath.Join(dir, name)); err != nil {
		t.Fatal(err)
	}
	if got, err := readSessionRecord(dir, recordPID, recordStart); got != "" || err == nil {
		t.Fatalf("readSessionRecord through a symlink = %q, %v; want a refusal", got, err)
	}
}

func TestRecordSession(t *testing.T) {
	key := strings.Repeat("ab", 32)
	for _, tc := range []struct {
		name string
		root func(t *testing.T) string
		want string
	}{
		{"keyless dispatch mapping and its launch record", func(t *testing.T) string {
			return recordRoot(t, recordSID, "", recordSID)
		}, recordSID},
		{"keyed mapping", func(t *testing.T) string {
			return recordRoot(t, recordSID, KeyHash(key), recordSID)
		}, ""},
		{"launch record names another session", func(t *testing.T) string {
			return recordRoot(t, recordSID, "", recordOther)
		}, ""},
		{"no launch record", func(t *testing.T) string {
			return recordRoot(t, recordSID, "", "")
		}, ""},
		{"no mapping for the session", func(t *testing.T) string {
			return recordRoot(t, recordOther, "", recordOther)
		}, ""},
		{"mapping not written by dispatch", func(t *testing.T) string {
			root := t.TempDir()
			if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{SessionID: recordSID, InstanceName: "mgr", InstancePath: filepath.Join(root, "mgr"), DispatchID: recordDispatch}); err != nil {
				t.Fatal(err)
			}
			return root
		}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := writeRecord(t, recordBody(recordPID, recordSID))
			if got := recordSession(tc.root(t), dir, recordPID, recordStart); got != tc.want {
				t.Fatalf("recordSession = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPlaceWithSessionRecord(t *testing.T) {
	root := recordRoot(t, recordSID, "", recordSID)
	dir := writeRecord(t, recordBody(recordPID, recordSID))
	agentAncestor := verdict(AncestryAgent, "process 4211 is claude")
	identified := attribution.Attribution{Kind: attribution.Agent, Session: recordSID, Evidence: fmt.Sprintf("%s%d", EvidenceSessionRecordPrefix, recordPID)}
	for _, tc := range []struct {
		name string
		env  map[string]string
		anc  func() AncestryVerdict
		tty  bool
		pid  int
		want attribution.Attribution
	}{
		{"own variable", map[string]string{"CLAUDECODE": "1"}, verdict(AncestryNone, ""), false, recordPID, identified},
		{"agent ancestor", nil, agentAncestor, false, recordPID, identified},
		{"no claude process found", map[string]string{"CLAUDECODE": "1"}, agentAncestor, false, 0, attribution.Attribution{Kind: attribution.Agent, Evidence: "CLAUDECODE is set"}},
		{"unmatched caller key", map[string]string{config.CallerKeyEnv: strings.Repeat("ef", 32)}, agentAncestor, false, recordPID, attribution.Attribution{Kind: attribution.Agent, Evidence: EvidenceUnmatchedKey}},
		{"person", nil, verdict(AncestryNone, ""), true, recordPID, attribution.Attribution{Kind: attribution.Person, Evidence: EvidenceTerminalNoAgent}},
		{"unknown", nil, verdict(AncestryUnknown, "process 9 couldn't be read"), true, recordPID, attribution.Attribution{Kind: attribution.Unknown, Evidence: "process 9 couldn't be read"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			placeEnv(t, tc.env, tc.anc, tc.tty)
			t.Cleanup(StubSessionRecord(tc.pid, dir))
			if got := PlaceWithSessionRecord(root); got != tc.want {
				t.Fatalf("PlaceWithSessionRecord = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// Place itself never reads a session record.
func TestPlaceReadsNoSessionRecord(t *testing.T) {
	root := recordRoot(t, recordSID, "", recordSID)
	placeEnv(t, map[string]string{"CLAUDECODE": "1"}, verdict(AncestryNone, ""), false)
	t.Cleanup(StubSessionRecord(recordPID, writeRecord(t, recordBody(recordPID, recordSID))))
	if got := Place(root); got.Identified() {
		t.Fatalf("Place = %+v; want an agent it can't identify", got)
	}
}

func TestNearestAgentProcess(t *testing.T) {
	claudeExe := "/Users/x/.local/share/claude/versions/2.1.346"
	key := []string{"PATH", config.CallerKeyEnv}
	for _, tc := range []struct {
		name   string
		tree   fakeTree
		ppid   int
		pid    int
		wantOK bool
	}{
		{"claude above a shell", fakeTree{10: {PPid: 5, Argv0: "zsh", Start: 900}, 5: {PPid: 1, Argv0: "claude", Exe: claudeExe, Start: 800}}, 0, 5, true},
		{"native install by executable", fakeTree{10: {PPid: 5, Argv0: "zsh", Start: 900}, 5: {PPid: 1, Argv0: "node", Exe: claudeExe, Start: 800}}, 0, 5, true},
		{"no claude", fakeTree{10: {PPid: 5, Argv0: "zsh", Start: 900}, 5: {PPid: 1, Argv0: "sshd", Start: 800}}, 0, 0, false},
		{"reused pid", fakeTree{10: {PPid: 5, Argv0: "zsh", Start: 900}, 5: {PPid: 1, Argv0: "claude", Start: 2000}}, 0, 0, false},
		{"unreadable ancestor", fakeTree{10: {PPid: 5, Argv0: "zsh", Start: 900}}, 0, 0, false},
		{"claude started with the caller key", fakeTree{10: {PPid: 5, Argv0: "zsh", Start: 900}, 5: {PPid: 1, Argv0: "claude", Start: 800, EnvNames: key}}, 0, 0, false},
		{"shell under claude carries the caller key", fakeTree{10: {PPid: 5, Argv0: "zsh", Start: 900, EnvNames: key}, 5: {PPid: 1, Argv0: "claude", Start: 800}}, 0, 0, false},
		{"environment unreadable on the way", fakeTree{10: {PPid: 5, Argv0: "zsh", Start: 900, EnvUnreadable: true}, 5: {PPid: 1, Argv0: "claude", Start: 800}}, 0, 0, false},
		{"withheld process on the way", fakeTree{10: {PPid: 5, Argv0: "sudo", Start: 900, Withheld: true}, 5: {PPid: 1, Argv0: "claude", Start: 800}}, 0, 0, false},
		{"parent changed during the walk", fakeTree{10: {PPid: 5, Argv0: "zsh", Start: 900}, 5: {PPid: 1, Argv0: "claude", Start: 800}}, 77, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree := tc.tree.with()
			ppid := tree.ppidOf
			if tc.ppid != 0 {
				ppid = func() int { return tc.ppid }
			}
			pid, ok := nearestAgentProcess(fakeSelf, tree.read, ppid, "claude", config.CallerKeyEnv)
			if pid != tc.pid || ok != tc.wantOK {
				t.Fatalf("nearestAgentProcess = %d, %v; want %d, %v", pid, ok, tc.pid, tc.wantOK)
			}
		})
	}
}

func TestAccountSessionsDir(t *testing.T) {
	const acct = "/home/acct"
	want := filepath.Join(acct, ".claude", "sessions")
	home := func() (string, error) { return acct, nil }
	for _, tc := range []struct {
		name string
		home func() (string, error)
		env  map[string]string
		want string
	}{
		{"account home, no variables", home, nil, want},
		{"HOME agrees", home, map[string]string{"HOME": acct + "/"}, want},
		{"CLAUDE_CONFIG_DIR names the default", home, map[string]string{"CLAUDE_CONFIG_DIR": acct + "/.claude"}, want},
		{"HOME points elsewhere", home, map[string]string{"HOME": "/work/tree"}, ""},
		{"CLAUDE_CONFIG_DIR points elsewhere", home, map[string]string{"CLAUDE_CONFIG_DIR": "/work/tree/x"}, ""},
		{"CLAUDE_CONFIG_DIR relative", home, map[string]string{"CLAUDE_CONFIG_DIR": "x"}, ""},
		{"no account home", func() (string, error) { return "", fmt.Errorf("unknown user") }, nil, ""},
		{"relative account home", func() (string, error) { return "acct", nil }, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			getenv := func(k string) string { return tc.env[k] }
			if got := accountSessionsDir(tc.home, getenv); got != tc.want {
				t.Fatalf("accountSessionsDir = %q, want %q", got, tc.want)
			}
		})
	}
}

// A caller can't point niwa at a record it wrote by setting HOME or
// CLAUDE_CONFIG_DIR: the sessions directory comes from the account, and a
// variable naming anywhere else turns the record off.
func TestClaudeSessionsDirIgnoresTheCallersEnvironment(t *testing.T) {
	acct, err := accountHome()
	if err != nil || acct == "" {
		t.Skipf("the user database has no home for this account: %v", err)
	}
	forged := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", forged)
	if got := claudeSessionsDir(); got != "" {
		t.Errorf("with CLAUDE_CONFIG_DIR=%s, sessions dir = %q; want none", forged, got)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("HOME", forged)
	if got := claudeSessionsDir(); got != "" {
		t.Errorf("with HOME=%s, sessions dir = %q; want none", forged, got)
	}
	t.Setenv("HOME", acct)
	if got, want := claudeSessionsDir(), filepath.Join(filepath.Clean(acct), ".claude", "sessions"); got != want {
		t.Errorf("sessions dir = %q, want %q", got, want)
	}
}

// A sessions or .claude directory that is a symlink is refused, so neither
// can lead to a record the caller wrote elsewhere.
func TestReadSessionRecordRefusesASymlinkedDirectory(t *testing.T) {
	real := writeRecord(t, recordBody(recordPID, recordSID))
	t.Run("sessions", func(t *testing.T) {
		claude := t.TempDir()
		if err := os.Symlink(real, filepath.Join(claude, "sessions")); err != nil {
			t.Fatal(err)
		}
		if got, err := readSessionRecord(filepath.Join(claude, "sessions"), recordPID, recordStart); got != "" || err == nil {
			t.Fatalf("readSessionRecord through a symlinked sessions dir = %q, %v; want a refusal", got, err)
		}
	})
	t.Run(".claude", func(t *testing.T) {
		top := t.TempDir()
		if err := os.Symlink(filepath.Dir(real), filepath.Join(top, ".claude")); err != nil {
			t.Fatal(err)
		}
		if got, err := readSessionRecord(filepath.Join(top, ".claude", "sessions"), recordPID, recordStart); got != "" || err == nil {
			t.Fatalf("readSessionRecord through a symlinked .claude dir = %q, %v; want a refusal", got, err)
		}
	})
}
