// Package fixturews builds the workspaces niwa's outside-program tests read:
// a home directory of its own, a registry, and dispatched sessions on disk in
// the state dispatch and Claude Code would have left them. Nothing in it is a
// live session, and nothing it writes needs an agent, a network or a key.
//
// It writes through the packages that own each record and never through the
// command package, so the same fixture serves the command, the library and
// a program outside the module.
package fixturews

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/testutil/gitquiet"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The names the fixture workspace and the one beside it are registered
// under.
const (
	Name       = "fixture"
	SecondName = "fixture-alias"
	OtherName  = "other"
)

// Created is when every fixture session was dispatched. It is fixed, and long
// past, so no output that holds it needs a placeholder and no window counted
// from now reaches it.
var Created = time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

// workspaceConfig is the fixture workspace's own configuration. Its over
// command answers over, so a verdict read finds the stopped session's
// instance one niwa would remove.
const workspaceConfig = `[workspace]
name = "fixture"

[authority]
ceiling = ["merge-pr", "close-issue", "cut-release"]

[session.over]
command = "echo 'the work landed'; exit 0"
`

const otherConfig = `[workspace]
name = "other"
`

// Session is one dispatched session of the fixture.
type Session struct {
	ID         string
	DispatchID string
	Instance   string // the instance's name
	Dir        string // the instance's directory
	Root       string // the workspace's root
	CallerKey  string // the caller key its launch record holds
}

// Workspace is the fixture: a home directory whose registry holds Root under
// two names and Other under one.
type Workspace struct {
	Home string
	// Root holds a running and a stopped session, each in an instance of its
	// own.
	Root    string
	Running Session
	Stopped Session
	// Other is a second registered workspace, with one session.
	Other        string
	OtherSession Session
}

// TempOfLength has the temporary folders made after it lie in one whose path has n
// characters, on every machine, until t ends. n is at least 30. Some of niwa's words
// depend on how long a path is.
func TempOfLength(t *testing.T, n int) {
	t.Helper()
	base, err := os.MkdirTemp("/tmp", "n")
	must(t, err)
	t.Cleanup(func() { must(t, os.RemoveAll(base)) })
	base, err = filepath.EvalSymlinks(base)
	must(t, err)
	dir := filepath.Join(base, strings.Repeat("p", n-len(base)-1))
	must(t, os.Mkdir(dir, 0o700))
	t.Setenv("TMPDIR", dir)
	t.Setenv("GOTMPDIR", "") // t.TempDir() reads it before TMPDIR
	// Both ways to make one have to end up there, or the test sees another length.
	for way, got := range map[string]string{"os.TempDir()": os.TempDir(), "t.TempDir()": filepath.Dir(filepath.Dir(t.TempDir()))} {
		if got != dir || len(got) != n {
			t.Fatalf("%s makes folders in %s (%d characters), want %s (%d)", way, got, len(got), dir, n)
		}
	}
}

// New builds the fixture under a temporary directory that is removed when t
// ends, once the session watcher of its home has been ended. The directory
// isn't t.TempDir, whose long name holds the test's: the scrubbing of printed
// text takes a long run of mixed case for a credential.
func New(t testing.TB) *Workspace {
	t.Helper()
	base, err := os.MkdirTemp("", "fixture-")
	must(t, err)
	base, err = filepath.EvalSymlinks(base)
	must(t, err)
	w := &Workspace{
		Home:  filepath.Join(base, "home"),
		Root:  filepath.Join(base, "fixture"),
		Other: filepath.Join(base, "other"),
	}
	t.Cleanup(func() {
		w.endWatcher(t)
		must(t, os.RemoveAll(base))
	})
	write(t, filepath.Join(w.Root, config.ConfigDir, config.ConfigFile), workspaceConfig, 0o644)
	write(t, filepath.Join(w.Other, config.ConfigDir, config.ConfigFile), otherConfig, 0o644)
	w.Register(t, map[string]string{Name: w.Root, SecondName: w.Root, OtherName: w.Other})

	w.writePrograms(t)
	// Claude Code makes its directory 0700. That closes it to other accounts,
	// so the modes a umask gives the job directories below don't matter to niwa.
	must(t, os.Mkdir(w.claudeDir(), 0o700))

	w.Running = w.dispatch(t, w.Root, "fixture-running", 1)
	w.SetJob(t, w.Running, "working")
	w.Stopped = w.dispatch(t, w.Root, "fixture-stopped", 2)
	w.SetJob(t, w.Stopped, "stopped")
	w.OtherSession = w.dispatch(t, w.Other, "other-stopped", 3)
	w.SetJob(t, w.OtherSession, "stopped")
	w.writeListing(t)
	return w
}

// endWatcher ends the session watcher of the fixture's home, if a niwa command
// started one, and returns once it is gone. A real niwa resume starts one, and
// it would outlive the test and write into the home while that is removed.
//
// The process is the one named by that home's own lifetime lock while the lock
// is held, so no other watcher is ever ended, and the lock is free only once
// that process has ended. A command leaves the spawned file when it starts a
// watcher, and the watcher removes it once it holds the lock: while the file is
// there, a watcher is still coming up and is waited for. Of two watchers started
// at the same moment only the one that got the lock is sure to be ended; no test
// starts two.
func (w *Workspace) endWatcher(t testing.TB) {
	t.Helper()
	var starting, held bool
	for range 600 {
		_, err := os.Lstat(hostdir.ObserverSpawnedPath(w.Home))
		starting = err == nil
		var holder string
		held, holder, err = filelock.ProbeFileLock(hostdir.ObserverLockPath(w.Home))
		must(t, err)
		if !starting && !held {
			return
		}
		if pid := observe.HolderPID(holder); !starting && pid != 0 {
			if err := syscall.Kill(pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
				t.Fatalf("ending the fixture's session watcher (pid %d): %v", pid, err)
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	log, err := os.ReadFile(filepath.Join(hostdir.ObserverDir(w.Home), "watcher.log"))
	t.Errorf("the session watcher of the fixture's home didn't come up (still starting: %t) or didn't end (lock held: %t); the command that started it says why a start failed, and its log (%v) holds:\n%s", starting, held, err, log)
}

// noPID is a process id no system assigns.
const noPID = 1 << 30

// claudeScript answers the one question niwa asks Claude Code on the read
// path, which sessions it lists, and refuses everything else.
const claudeScript = `#!/bin/sh
[ "$*" = "agents --json --all" ] || exit 1
cat "$(dirname "$0")/agents.json"
`

// lsofScript lists one process, itself, working in /, so a process listing on
// macOS sees nothing of the host's.
const lsofScript = `#!/bin/sh
printf 'p%d\000R%d\000\nfcwd\000n/\000\n' $$ $PPID
`

// launchScript is claudeScript that also takes a resume's launch and stays
// running, for at most a minute, until a file named released is beside it. It
// makes the session's job entry as Claude Code does.
const launchScript = `#!/bin/sh
here=$(dirname "$0")
case "$*" in
"agents --json --all") exec cat "$here/agents.json" ;;
*--resume*) ;;
*) exit 1 ;;
esac
mkdir -p "$(dirname '%[1]s')" && cp "$here/job.json" '%[1]s' && : > "$here/launched"
n=0
while [ ! -e "$here/released" ] && [ $n -lt 600 ]; do
	sleep 0.1
	n=$((n + 1))
done
`

// StayOnLaunch makes the fixture's claude take the launch that resumes s and
// stay running. launched waits for that launch, and release ends it.
func (w *Workspace) StayOnLaunch(t testing.TB, s Session) (launched, release func()) {
	t.Helper()
	job := w.JobPath(s)
	w.SetJob(t, s, "working")
	must(t, os.Rename(job, filepath.Join(w.bin(), "job.json")))
	must(t, os.Remove(filepath.Dir(job)))
	write(t, filepath.Join(w.bin(), "claude"), fmt.Sprintf(launchScript, job), 0o755)
	release = func() { write(t, filepath.Join(w.bin(), "released"), "", 0o600) }
	t.Cleanup(release)
	return func() {
		t.Helper()
		for range 600 {
			if _, err := os.Stat(filepath.Join(w.bin(), "launched")); err == nil {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatal("niwa resume launched no agent")
	}, release
}

// writePrograms puts the fixture's claude and lsof in its bin directory.
func (w *Workspace) writePrograms(t testing.TB) {
	t.Helper()
	write(t, filepath.Join(w.bin(), "claude"), claudeScript, 0o755)
	write(t, filepath.Join(w.bin(), "lsof"), lsofScript, 0o755)
}

func (w *Workspace) bin() string { return filepath.Join(filepath.Dir(w.Home), "bin") }

// writeListing writes what the fixture's claude lists: every session, with a
// process for the running one only.
func (w *Workspace) writeListing(t testing.TB) {
	t.Helper()
	rows := []map[string]any{}
	for _, s := range []Session{w.Running, w.Stopped, w.OtherSession} {
		row := map[string]any{"id": s.ID[:8], "sessionId": s.ID, "cwd": s.Dir}
		if s.ID == w.Running.ID {
			row["pid"], row["status"] = noPID, "busy"
		}
		rows = append(rows, row)
	}
	w.writeJSON(t, filepath.Join(w.bin(), "agents.json"), rows)
}

// Register writes the registry with the given names, each bound to its root,
// and nothing else.
func (w *Workspace) Register(t testing.TB, roots map[string]string) {
	t.Helper()
	cfg := &config.GlobalConfig{}
	for name, root := range roots {
		cfg.SetRegistryEntry(name, config.RegistryEntry{Root: root})
	}
	if err := os.MkdirAll(filepath.Dir(w.RegistryPath()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := config.SaveGlobalConfigTo(w.RegistryPath(), cfg); err != nil {
		t.Fatal(err)
	}
}

// RegistryPath is the registry file under the fixture's home.
func (w *Workspace) RegistryPath() string {
	return filepath.Join(w.Home, ".config", "niwa", "config.toml")
}

// Env is the whole environment a program run on the fixture gets: its home,
// and a PATH holding the fixture's own claude and lsof (writePrograms), with
// no agent and no koto on it. Nothing of the calling session's environment is
// in it. A command that looks for the session it runs in also reads its
// ancestor processes, which this doesn't stop: only a test file may name the
// variable that does.
func (w *Workspace) Env() []string {
	return append(gitquiet.Env(),
		"HOME="+w.Home,
		"PATH="+w.bin()+":/usr/bin:/bin",
		"TMPDIR="+os.TempDir(),
		"LANG=C",
	)
}

// Use makes Env the whole environment of the test's own process until t ends,
// for a test that calls niwa's code itself: no sign-in, token or agent of
// whoever runs the test is in reach. CI stays as it is, since checkrun reads
// it: without it, a check that didn't run would skip where it has to fail.
func (w *Workspace) Use(t testing.TB) {
	t.Helper()
	env := w.Env()
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if name == "CI" {
			continue
		}
		// Setenv puts the variable back when the test ends.
		t.Setenv(name, "")
		must(t, os.Unsetenv(name))
	}
	for _, kv := range env {
		name, value, _ := strings.Cut(kv, "=")
		t.Setenv(name, value)
	}
}

// RecordsHome is the home a package's tests look for the agents' session
// records under: HOME, as it is when it's asked for. TestMain puts it in
// removalpass.CallerRecordsHome, which reads the account's home otherwise. A
// test with no HOME of its own fails here.
func RecordsHome() string {
	home := os.Getenv("HOME")
	account, _ := callerplace.AccountHome()
	if home == "" || filepath.Clean(home) == filepath.Clean(account) {
		panic("a test reads session records without a home of its own: set HOME to a temporary folder")
	}
	return home
}

// dispatch writes what niwa dispatch leaves for one session: the instance,
// the session mapping, the launch record, the authority record, the lineage
// entry and the session-state file, with the transcript Claude Code keeps. n
// numbers its ids. The launch record's settings carry a caller key, as
// dispatch's do.
func (w *Workspace) dispatch(t testing.TB, root, instance string, n int) Session {
	t.Helper()
	s := Session{
		ID:         fmt.Sprintf("%d%[1]d%[1]d%[1]d%[1]d%[1]d%[1]d%[1]d-0000-4000-8000-00000000000%[1]d", n),
		DispatchID: fmt.Sprintf("d0000000-0000-4000-8000-%012d", n),
		Instance:   instance,
		Dir:        filepath.Join(root, instance),
		Root:       root,
		CallerKey:  strings.Repeat(fmt.Sprint(n), 2*callerplace.KeyBytes),
	}
	settings, err := json.Marshal(map[string]any{"env": map[string]string{config.CallerKeyEnv: s.CallerKey}})
	must(t, err)
	must(t, workspace.SaveState(s.Dir, &workspace.InstanceState{
		SchemaVersion: workspace.SchemaVersion,
		InstanceName:  instance,
		Root:          s.Dir,
		Created:       Created,
		Repos:         map[string]workspace.RepoState{},
	}))
	must(t, workspace.WriteSessionMapping(root, workspace.SessionMapping{
		SessionID:    s.ID,
		InstanceName: instance,
		InstancePath: s.Dir,
		Created:      Created,
		Ephemeral:    true,
		Agent:        "claude",
		Handle:       s.ID[:8],
		Origin:       workspace.MappingOriginDispatch,
		SessionName:  strings.ReplaceAll(instance, "+", "-") + "-name",
		DispatchID:   s.DispatchID,
		DispatchMode: "auto",
	}))
	must(t, workspace.WriteLaunchRecord(root, workspace.LaunchRecord{
		DispatchID:     s.DispatchID,
		SessionID:      s.ID,
		Agent:          "claude",
		InstanceName:   instance,
		PermissionMode: "default",
		SessionName:    strings.ReplaceAll(instance, "+", "-") + "-name",
		DispatchMode:   "auto",
		Settings:       string(settings),
		WrittenAt:      Created,
	}))
	rec := authorityRecord(s.DispatchID)
	must(t, workspace.WriteAuthorityRecord(s.Dir, rec))
	must(t, workspace.WriteAuthorityCopy(root, rec))
	must(t, workspace.CreateLineageEntry(root, lineage.Entry{
		DispatchID:     s.DispatchID,
		Instance:       instance,
		Agent:          "claude",
		Origin:         lineage.OriginDispatch,
		WrittenAt:      Created.Format(time.RFC3339),
		ParentSession:  lineage.Link{Source: lineage.SourceNone},
		ParentDispatch: lineage.Link{Source: lineage.SourceNone},
		Principal:      lineage.Principal{Source: lineage.SourceNone, Trust: lineage.TrustObserved},
	}))
	must(t, workspace.CompleteLineageEntry(root, s.DispatchID, s.ID))
	must(t, workspace.AppendSessionLedger(t.Context(), root, s.ID, "fixture", workspace.LedgerKindRetask, Created.Add(time.Hour)))
	turn := func(at time.Time, text string) string {
		return fmt.Sprintf(`{"type":"user","isSidechain":false,"timestamp":%q,"turnOrigin":"human","promptSource":"typed","origin":{"kind":"human","body":%q},"message":{"role":"user","content":%q}}`+"\n",
			at.Format(time.RFC3339Nano), text, text)
	}
	write(t, w.TranscriptPath(s), turn(Created, "do the work")+turn(Created.Add(3*time.Hour), "carry on"), 0o600)
	return s
}

// AddWorker adds a session niwa resume takes to Root's workspace: its instance
// has a name niwa dispatch gives, and Claude Code no longer lists its job.
func (w *Workspace) AddWorker(t testing.TB) Session {
	t.Helper()
	s := w.dispatch(t, w.Root, Name+"+worker-0a1b2c3d", 4)
	env := map[string]string{config.ReapKeyEnv: s.DispatchID, config.DispatchModeEnv: "auto"}
	withKey := maps.Clone(env)
	withKey[config.CallerKeyEnv] = s.CallerKey
	settings, err := json.Marshal(map[string]any{"env": withKey})
	must(t, err)
	must(t, workspace.WriteLaunchRecord(s.Root, workspace.LaunchRecord{
		DispatchID:     s.DispatchID,
		SessionID:      s.ID,
		Agent:          "claude",
		InstanceName:   s.Instance,
		PermissionMode: "default",
		SessionName:    "worker",
		DispatchMode:   "auto",
		Settings:       string(settings),
		Env:            env,
		WrittenAt:      Created,
	}))
	return s
}

// RecordCallerKey puts the hash of s's caller key in its session mapping, as
// dispatch does. The mapping New writes has none, as one from before caller
// keys, so no key names its session.
func (w *Workspace) RecordCallerKey(t testing.TB, s Session) {
	t.Helper()
	m, err := workspace.ReadSessionMapping(s.Root, s.ID)
	must(t, err)
	m.CallerKeySHA256 = callerplace.KeyHash(s.CallerKey)
	must(t, workspace.WriteSessionMapping(s.Root, m))
}

// AddInstance makes an instance under root that no session record names, and
// returns its directory.
func (w *Workspace) AddInstance(t testing.TB, root, instance string) string {
	t.Helper()
	dir := filepath.Join(root, instance)
	must(t, workspace.SaveState(dir, &workspace.InstanceState{
		SchemaVersion: workspace.SchemaVersion,
		InstanceName:  instance,
		Root:          dir,
		Created:       Created,
		Repos:         map[string]workspace.RepoState{},
	}))
	return dir
}

// DamageRecord writes a session record under root that doesn't parse, and
// returns its path.
func (w *Workspace) DamageRecord(t testing.TB, root string) string {
	t.Helper()
	path := filepath.Join(workspace.SessionsDir(root), "99999999-0000-4000-8000-000000000009.json")
	write(t, path, "{", 0o600)
	return path
}

func authorityRecord(dispatchID string) authority.Record {
	return authority.Record{
		Schema:               authority.SchemaV1,
		Present:              true,
		DispatchID:           dispatchID,
		ParentDispatchSource: authority.ParentSourceNone,
		Level:                authority.Autonomous,
		LevelSource:          authority.LayerWorkspace,
		LevelCeiling:         authority.Autonomous,
		LevelCeilingSource:   authority.LayerWorkspace,
		GrantCeiling:         []authority.Authority{authority.MergePR, authority.CloseIssue, authority.CutRelease},
		GrantCeilingSource:   authority.LayerWorkspace,
		Roles:                []string{},
		Grant:                []authority.GrantEntry{{Authority: authority.MergePR, Sources: []authority.Source{authority.SourceDispatch}}},
		UnknownGrant:         []authority.RawGrantEntry{},
		MayDispatch:          true,
		DispatchSource:       authority.LayerRootShare,
		MCPServers:           []string{},
		MCPServersSource:     authority.LayerRootShare,
	}
}

// SetOver makes command, a line of sh, Root's over command.
func (w *Workspace) SetOver(t testing.TB, command string) {
	t.Helper()
	body := workspaceConfig[:strings.Index(workspaceConfig, "command = ")] + fmt.Sprintf("command = %q\n", command)
	write(t, filepath.Join(w.Root, config.ConfigDir, config.ConfigFile), body, 0o644)
}

// Configure adds toml to the end of Root's configuration.
func (w *Workspace) Configure(t testing.TB, toml string) {
	t.Helper()
	path := filepath.Join(w.Root, config.ConfigDir, config.ConfigFile)
	body, err := os.ReadFile(path)
	must(t, err)
	write(t, path, string(body)+"\n"+toml, 0o644)
}

// AddRepository makes a git repository with one commit and no remote in s's
// instance, and returns its directory.
func (w *Workspace) AddRepository(t testing.TB, s Session) string {
	t.Helper()
	dir := filepath.Join(s.Dir, "group", "repo")
	must(t, os.MkdirAll(dir, 0o755))
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"-c", "user.name=fixture", "-c", "user.email=fixture@example.com", "commit", "-q", "--allow-empty", "-m", "first"},
	} {
		cmd := exec.Command("git", args...)
		// Fixed dates give the commit the same hash in every fixture.
		cmd.Dir, cmd.Env = dir, append(w.Env(), "GIT_AUTHOR_DATE=2026-03-04T05:06:07Z", "GIT_COMMITTER_DATE=2026-03-04T05:06:07Z")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	return dir
}

// claudeDir is Claude Code's directory under the fixture's home.
func (w *Workspace) claudeDir() string { return filepath.Join(w.Home, ".claude") }

// JobPath is the job entry Claude Code keeps for s.
func (w *Workspace) JobPath(s Session) string {
	return filepath.Join(w.claudeDir(), "jobs", s.ID[:8], "state.json")
}

// TranscriptPath is where Claude Code keeps s's transcript.
func (w *Workspace) TranscriptPath(s Session) string {
	return filepath.Join(claudeconfig.ProjectDir(w.claudeDir(), s.Dir), s.ID+".jsonl")
}

// SetJob writes s's job entry with the given state, working or stopped.
func (w *Workspace) SetJob(t testing.TB, s Session, state string) {
	t.Helper()
	doc := map[string]any{
		"sessionId": s.ID,
		"template":  "bg",
		"state":     state,
		"cwd":       s.Dir,
		"name":      s.Instance + "-now",
		"createdAt": Created.Format(time.RFC3339),
		"inFlight":  map[string]any{"tasks": 0, "queued": 0, "kinds": []string{}},
	}
	if state != "working" {
		doc["firstTerminalAt"] = Created.Add(4 * time.Hour).Format(time.RFC3339)
	}
	w.writeJSON(t, w.JobPath(s), doc)
	// Claude Code keeps its process records in a sessions folder beside its jobs.
	must(t, os.MkdirAll(filepath.Join(w.claudeDir(), "sessions"), 0o755))
}

// ResumeOutside makes s a session another program holds: the process niwa
// launched has exited, its job entry says stopped, and Claude Code's
// per-process record names pid as an interactive process running the same
// session id.
func (w *Workspace) ResumeOutside(t testing.TB, s Session, pid int) {
	t.Helper()
	w.SetJob(t, s, "stopped")
	w.writeJSON(t, filepath.Join(w.claudeDir(), "sessions", fmt.Sprintf("%d.json", pid)), map[string]any{
		"pid":       pid,
		"sessionId": s.ID,
		"cwd":       s.Dir,
		"kind":      "interactive",
		"status":    "busy",
	})
}

// MappingPath is s's session mapping.
func MappingPath(s Session) string {
	return filepath.Join(workspace.SessionsDir(s.Root), s.ID+".json")
}

// SessionStatePath is s's session-state file.
func SessionStatePath(s Session) string {
	return filepath.Join(workspace.SessionStateDir(s.Root), s.ID+".json")
}

// LaunchPath is s's launch record.
func LaunchPath(s Session) string {
	return filepath.Join(workspace.LaunchDir(s.Root), s.DispatchID+".json")
}

// LineagePath is s's lineage entry.
func LineagePath(s Session) string {
	return filepath.Join(workspace.LineageDir(s.Root), s.DispatchID+".json")
}

func (w *Workspace) writeJSON(t testing.TB, path string, doc any) {
	t.Helper()
	data, err := json.Marshal(doc)
	must(t, err)
	write(t, path, string(data), 0o600)
}

func write(t testing.TB, path, body string, mode os.FileMode) {
	t.Helper()
	must(t, os.MkdirAll(filepath.Dir(path), 0o755))
	must(t, os.WriteFile(path, []byte(body), mode))
}

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
