package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// niwa worktree destroy without --force asks the removal rule about the one
// worktree it removes. Every repository, instance, session record, worktree
// and configuration here is under t.TempDir(), with HOME and the XDG
// directories pointed there too; nothing runs against a real path.

const verdictMappingID = "6f1f8a0e-1f1a-4a3b-9c2d-5e6f70818283"

// verdictFixture is a workspace whose instance holds one repository and
// whose worktrees are made through the WorktreeCreate hook, which records
// their baseline. In the multi-instance layout the workspace root holds the
// configuration and a session mapping naming the instance; in the
// single-instance layout the root is the instance (newCreateFlowFixture).
type verdictFixture struct {
	*createFlowFixture
	ws    string // the workspace root; the instance itself when single
	multi bool
	// bare is the local bare repository that is the clone's origin, and
	// the configuration names it by file URL (liveOrigin).
	bare string
}

// verdictConfig is the workspace configuration naming the repository at
// url, with removal appended.
func verdictConfig(url, removal string) string {
	return "[workspace]\nname = \"testws\"\ndefault_branch = \"main\"\n\n[groups.public]\n\n[repos.myrepo]\nurl = \"" + url +
		"\"\ngroup = \"public\"\n\n[repos.myrepo.claude]\nenabled = false\n\n" + removal
}

const removalUnique = "[session.removal]\nignored_files = \"unique\"\n"

// isolateHome points HOME, the XDG directories and niwa's home lookup at a
// temporary directory.
func isolateHome(t *testing.T) string {
	t.Helper()
	home := canonicalTempDir(t)
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	prev := enginebase.HomeDir
	enginebase.HomeDir = func() string { return home }
	t.Cleanup(func() { enginebase.HomeDir = prev })
	return home
}

// newVerdictFixture builds the multi-instance layout: <ws>/.niwa holds the
// configuration (removal appended) and the session mapping, and <ws>/inst is
// the instance, its instance.json naming it as apply writes it.
func newVerdictFixture(t *testing.T, removal string) *verdictFixture {
	t.Helper()
	return newVerdictFixtureAt(t, t.TempDir(), removal)
}

// newVerdictFixtureAt is newVerdictFixture with its workspace root at ws, for a
// test that reads a printed command: a path with a part as long as a test's own
// folder name reads as a token, and niwa then prints the command to run from the
// instance's root, or none.
func newVerdictFixtureAt(t *testing.T, ws, removal string) *verdictFixture {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	resetSessionCreateFlags(t)
	t.Cleanup(func() { resetSessionCreateFlags(t) })
	isolateHome(t)
	inst := filepath.Join(ws, "inst")
	repoPath := filepath.Join(inst, "public", "myrepo")
	if err := os.MkdirAll(repoPath, 0o755); err != nil {
		t.Fatal(err)
	}
	passGit(t, repoPath, "init", "-q", "-b", "main")
	passGit(t, repoPath, "commit", "-q", "--allow-empty", "-m", "init")
	bare := liveOrigin(t, repoPath)
	for _, d := range []string{filepath.Join(ws, ".niwa", "sessions"), filepath.Join(inst, ".niwa", "sessions")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	putFile(t, filepath.Join(inst, ".niwa", "instance.json"), `{"instance_name":"inst"}`)
	putFile(t, sessionlist.WorkspaceConfigPath(ws), verdictConfig("file://"+bare, removal))
	mapping, _ := json.Marshal(map[string]string{"session_id": verdictMappingID, "instance_path": inst})
	putFile(t, filepath.Join(ws, ".niwa", "sessions", verdictMappingID+".json"), string(mapping))
	t.Setenv("NIWA_INSTANCE_ROOT", inst)
	return &verdictFixture{
		createFlowFixture: &createFlowFixture{
			root: inst, group: "public", repo: "myrepo", repoPath: repoPath,
			sessionsDir: filepath.Join(inst, ".niwa", "sessions"),
		},
		ws:    ws,
		multi: true,
		bare:  bare,
	}
}

// newSingleVerdictFixture is the single-instance layout, its configuration
// with removal appended.
func newSingleVerdictFixture(t *testing.T, removal string) *verdictFixture {
	t.Helper()
	f := newCreateFlowFixture(t)
	resetSessionCreateFlags(t)
	t.Cleanup(func() { resetSessionCreateFlags(t) })
	isolateHome(t)
	bare := liveOrigin(t, f.repoPath)
	putFile(t, sessionlist.WorkspaceConfigPath(f.root), verdictConfig("file://"+bare, removal))
	return &verdictFixture{createFlowFixture: f, ws: f.root, bare: bare}
}

// liveOrigin makes a local bare repository the clone's origin, holding the
// clone's main, and has the removal environment admit file remotes, so the
// branch proof reads the default branch from it: `niwa worktree destroy`
// deletes a branch whose tip is in that live main, as an untouched session
// branch's is. The clone has what the push leaves, refs/remotes/origin/main
// and no origin/HEAD. It returns the bare repository's path.
func liveOrigin(t *testing.T, repoPath string) string {
	t.Helper()
	bare := filepath.Join(canonicalTempDir(t), "myrepo.git")
	passGit(t, repoPath, "init", "-q", "--bare", "-b", "main", bare)
	passGit(t, repoPath, "remote", "add", "origin", "file://"+bare)
	passGit(t, repoPath, "push", "-q", "origin", "main")
	prev := removalpass.NewRemovalEnv
	removalpass.NewRemovalEnv = func(r, home, pathEnv string, opts ...removal.EnvOption) *removal.Env {
		return removal.NewEnv(r, home, pathEnv, append(opts, removal.WithFileRemotes())...)
	}
	t.Cleanup(func() { removalpass.NewRemovalEnv = prev })
	return bare
}

// liveCreateFlowOrigin gives a newCreateFlowFixture's repository a live
// origin holding its main as it stands (liveOrigin), and rewrites the
// fixture's configuration to name it, so a teardown's branch proof deletes a
// session branch made at that main. Call it after the last commit to main
// the test makes before its worktree.
func liveCreateFlowOrigin(t *testing.T, f *createFlowFixture) {
	t.Helper()
	bare := liveOrigin(t, f.repoPath)
	putFile(t, sessionlist.WorkspaceConfigPath(f.root), "[workspace]\nname = \"testws\"\n\n[groups."+f.group+"]\n\n[repos."+f.repo+
		"]\nurl = \"file://"+bare+"\"\ngroup = \""+f.group+"\"\n\n[repos."+f.repo+".claude]\nenabled = false\n")
}

func putFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// exclude adds a pattern to the repository's .git/info/exclude, which every
// worktree of it reads.
func (f *verdictFixture) exclude(t *testing.T, pattern string) {
	t.Helper()
	p := filepath.Join(f.repoPath, ".git", "info", "exclude")
	b, _ := os.ReadFile(p)
	putFile(t, p, string(b)+"\n"+pattern+"\n")
}

// worktree makes a worktree through the hook, which records its baseline.
func (f *verdictFixture) worktree(t *testing.T, name string) worktree.SessionLifecycleState {
	t.Helper()
	return createViaHook(t, f.createFlowFixture, name)
}

// rerecordBaseline records the worktree's baseline again, as the hook does
// at create.
func (f *verdictFixture) rerecordBaseline(t *testing.T, st worktree.SessionLifecycleState) {
	t.Helper()
	var stderr bytes.Buffer
	recordIgnoredBaseline(&stderr, f.root, st.SessionID, st.WorktreePath)
	if stderr.Len() > 0 {
		t.Fatalf("recording the baseline: %s", stderr.String())
	}
}

// destroy runs niwa <verb> destroy args... from the instance and returns
// its output.
func (f *verdictFixture) destroy(t *testing.T, verb string, args ...string) (string, string, error) {
	t.Helper()
	t.Chdir(f.root)
	reset := func() { sessionDestroyForce, sessionDestroyByPath, sessionDestroyJSON = false, "", false }
	reset()
	defer reset()
	var out, errOut bytes.Buffer
	rootCmd.SetArgs(append([]string{verb, "destroy"}, args...))
	// Other tests set the destroy command's own writers, which win over
	// the root's; set them here too and put them back after.
	for _, c := range []interface {
		SetOut(io.Writer)
		SetErr(io.Writer)
	}{rootCmd, sessionDestroyCmd} {
		c.SetOut(&out)
		c.SetErr(&errOut)
	}
	err := rootCmd.Execute()
	rootCmd.SetArgs(nil)
	for _, c := range []interface {
		SetOut(io.Writer)
		SetErr(io.Writer)
	}{rootCmd, sessionDestroyCmd} {
		c.SetOut(nil)
		c.SetErr(nil)
	}
	return out.String(), errOut.String(), err
}

func (f *verdictFixture) record(t *testing.T, st worktree.SessionLifecycleState) worktree.SessionLifecycleState {
	t.Helper()
	got, err := worktree.ReadSessionLifecycleState(f.sessionsDir, st.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func keptName(st worktree.SessionLifecycleState) string {
	return ".niwa/worktrees/" + filepath.Base(st.WorktreePath)
}

func destroyExitCode(err error) int {
	var ece *sessionattach.ExitCodeError
	if errors.As(err, &ece) {
		return ece.Code
	}
	if err != nil {
		return 1
	}
	return 0
}

// assertKeptByRule checks the worktree stayed with its record active, the
// command failed, and stderr holds the rule's kept line naming want.
func (f *verdictFixture) assertKeptByRule(t *testing.T, st worktree.SessionLifecycleState, stderr string, err error, want ...string) {
	t.Helper()
	if err == nil {
		t.Errorf("destroy succeeded; want a non-zero exit for a kept worktree\nstderr:\n%s", stderr)
	}
	if _, serr := os.Stat(st.WorktreePath); serr != nil {
		t.Errorf("the kept worktree is gone: %v", serr)
	}
	if got := f.record(t, st).Status; got != worktree.SessionStatusActive {
		t.Errorf("record status %q; want active", got)
	}
	prefix := "niwa: kept " + keptName(st) + ": repository check: "
	var line string
	for _, l := range strings.Split(stderr, "\n") {
		if strings.HasPrefix(l, prefix) {
			line = l
		}
	}
	if line == "" {
		t.Fatalf("stderr has no line starting %q:\n%s", prefix, stderr)
	}
	for _, w := range want {
		if !strings.Contains(line, w) {
			t.Errorf("kept line %q does not name %q", line, w)
		}
	}
}

// assertRemovedClean checks the worktree, its branch and its kept lines are
// gone, the record ended and the command succeeded.
func (f *verdictFixture) assertRemovedClean(t *testing.T, st worktree.SessionLifecycleState, stderr string, err error) {
	t.Helper()
	if err != nil {
		t.Errorf("destroy = %v; want exit 0\nstderr:\n%s", err, stderr)
	}
	if strings.Contains(stderr, "niwa: kept") {
		t.Errorf("stderr has a kept line:\n%s", stderr)
	}
	if _, serr := os.Stat(st.WorktreePath); !os.IsNotExist(serr) {
		t.Errorf("worktree still on disk (stat err %v)", serr)
	}
	if got := f.record(t, st).Status; got != worktree.SessionStatusEnded {
		t.Errorf("record status %q; want ended", got)
	}
	if out := passGitOut(t, f.repoPath, "branch", "--list", st.EffectiveBranchName()); strings.TrimSpace(out) != "" {
		t.Errorf("session branch %s still exists", st.EffectiveBranchName())
	}
}

// targets are the forms a destroy names one worktree by.
func targets(f *verdictFixture, st worktree.SessionLifecycleState) []struct {
	name, verb string
	args       []string
} {
	out := []struct {
		name, verb string
		args       []string
	}{
		{"worktree id", "worktree", []string{st.SessionID}},
		{"worktree path", "worktree", []string{"--by-path", st.WorktreePath}},
		{"niwa session destroy", "session", []string{st.SessionID}},
	}
	if f.multi {
		out = append([]struct {
			name, verb string
			args       []string
		}{{"session", "worktree", []string{verdictMappingID}}}, out...)
	}
	return out
}

func TestWorktreeDestroyVerdict_KeepsAUniqueIgnoredFileForEveryTarget(t *testing.T) {
	for _, tgt := range targets(&verdictFixture{multi: true}, worktree.SessionLifecycleState{}) {
		t.Run(tgt.name, func(t *testing.T) {
			f := newVerdictFixture(t, removalUnique)
			st := f.worktree(t, "unique")
			f.exclude(t, "notes.secret")
			putFile(t, filepath.Join(st.WorktreePath, "notes.secret"), "mine\n")
			args := targets(f, st)
			var a []string
			for _, x := range args {
				if x.name == tgt.name {
					a = x.args
				}
			}
			_, stderr, err := f.destroy(t, tgt.verb, a...)
			f.assertKeptByRule(t, st, stderr, err, "notes.secret")
			if _, serr := os.Stat(filepath.Join(st.WorktreePath, "notes.secret")); serr != nil {
				t.Errorf("the file is gone: %v", serr)
			}
		})
	}
}

func TestWorktreeDestroyVerdict_KeptLineNamesTheWorktreeWholeUnderALongPath(t *testing.T) {
	f := newVerdictFixture(t, removalUnique)
	st := f.worktree(t, "a-rather-long-worktree-name-for-the-kept-line")
	if len(st.WorktreePath) <= 80 {
		t.Skipf("the worktree path %q is not over 80 characters here", st.WorktreePath)
	}
	f.exclude(t, "notes.secret")
	putFile(t, filepath.Join(st.WorktreePath, "notes.secret"), "mine\n")
	_, stderr, err := f.destroy(t, "worktree", verdictMappingID)
	f.assertKeptByRule(t, st, stderr, err, "notes.secret")
	if !strings.Contains(stderr, "niwa: kept "+keptName(st)+": ") {
		t.Errorf("kept line does not name %s whole:\n%s", keptName(st), stderr)
	}
}

func TestWorktreeDestroyVerdict_RemovesAWorktreeHoldingOnlyNiwasFiles(t *testing.T) {
	f := newVerdictFixture(t, removalUnique)
	st := f.worktree(t, "empty")
	// A sibling worktree checked out at a commit no remote holds, and a
	// branch of the shared clone with unpushed commits: neither is this
	// worktree's.
	sib := f.worktree(t, "sibling")
	passGit(t, sib.WorktreePath, "commit", "-q", "--allow-empty", "-m", "sibling work")
	passGit(t, sib.WorktreePath, "checkout", "-q", "--detach")
	passGit(t, f.repoPath, "branch", "feature", "main")
	passGit(t, f.repoPath, "checkout", "-q", "feature")
	passGit(t, f.repoPath, "commit", "-q", "--allow-empty", "-m", "unpushed")
	passGit(t, f.repoPath, "checkout", "-q", "main")

	_, stderr, err := f.destroy(t, "worktree", st.SessionID)
	f.assertRemovedClean(t, st, stderr, err)
	if _, serr := os.Stat(sib.WorktreePath); serr != nil {
		t.Errorf("the sibling worktree is gone: %v", serr)
	}
}

func TestWorktreeDestroyVerdict_AnIgnoredDirectoryIsExpandedAgainstTheBaseline(t *testing.T) {
	f := newVerdictFixture(t, removalUnique)
	st := f.worktree(t, "dir")
	putFile(t, filepath.Join(st.WorktreePath, ".niwa", "notes", "setup.txt"), "from setup\n")
	f.rerecordBaseline(t, st)

	t.Run("unchanged", func(t *testing.T) {
		_, stderr, err := f.destroy(t, "worktree", "--by-path", st.WorktreePath)
		f.assertRemovedClean(t, st, stderr, err)
	})

	g := newVerdictFixture(t, removalUnique)
	st2 := g.worktree(t, "dir2")
	putFile(t, filepath.Join(st2.WorktreePath, ".niwa", "notes", "setup.txt"), "from setup\n")
	g.rerecordBaseline(t, st2)
	putFile(t, filepath.Join(st2.WorktreePath, ".niwa", "notes", "mine.txt"), "mine\n")
	t.Run("a file added", func(t *testing.T) {
		_, stderr, err := g.destroy(t, "worktree", st2.SessionID)
		g.assertKeptByRule(t, st2, stderr, err, ".niwa/")
	})
}

// attachState writes an attach sentinel for pid, as attach does.
func attachState(t *testing.T, wt string, pid int, start int64) {
	t.Helper()
	b, _ := json.Marshal(worktree.AttachState{V: 1, OwnerPID: pid, OwnerStartTime: start, StartedAt: "2026-01-01T00:00:00Z", LockPath: ".niwa/attach.lock"})
	putFile(t, worktree.AttachStatePath(wt), string(b))
}

func TestWorktreeDestroyVerdict_AttachRuntimeFiles(t *testing.T) {
	t.Run("attach then detach", func(t *testing.T) {
		f := newVerdictFixture(t, removalUnique)
		st := f.worktree(t, "attached")
		// Attach runs claude --resume on the recorded conversation; the test
		// gives the record one, seeds its transcript under the temporary
		// HOME and stands in for claude.
		rec := f.record(t, st)
		rec.ClaudeConversationID = "11111111-2222-3333-4444-555555555555"
		if err := worktree.WriteSessionLifecycleState(f.sessionsDir, rec); err != nil {
			t.Fatal(err)
		}
		home := enginebase.HomeDir()
		putFile(t, sessionattach.TranscriptPath(home, filepath.Join(rec.WorktreePath, rec.Repo), rec.ClaudeConversationID), `{"sessionId":"x"}`+"\n")
		var errb bytes.Buffer
		if err := sessionattach.AttachRun(context.Background(), sessionattach.Options{
			InstanceRoot: f.root, SessionID: st.SessionID, HomeDir: home, Stderr: &errb,
			SuperviseFn: func(context.Context, sessionattach.SuperviseOptions) (int, error) { return 0, nil },
		}); err != nil {
			t.Fatalf("attach: %v\n%s", err, errb.String())
		}
		if err := sessionattach.DetachRun(context.Background(), sessionattach.DetachOptions{
			InstanceRoot: f.root, SessionID: st.SessionID, Stdout: &errb, Stderr: &errb,
		}); err != nil {
			t.Fatalf("detach: %v\n%s", err, errb.String())
		}
		if _, serr := os.Stat(worktree.AttachLockPath(st.WorktreePath)); serr != nil {
			t.Fatalf("attach.lock is not on disk after detach: %v", serr)
		}
		_, stderr, derr := f.destroy(t, "worktree", st.SessionID)
		f.assertRemovedClean(t, st, stderr, derr)
	})
	t.Run("a dead holder's state", func(t *testing.T) {
		f := newVerdictFixture(t, removalUnique)
		st := f.worktree(t, "dead")
		putFile(t, worktree.AttachLockPath(st.WorktreePath), "")
		attachState(t, st.WorktreePath, verdictDeadPID(t), 1)
		_, stderr, err := f.destroy(t, "worktree", st.SessionID)
		f.assertRemovedClean(t, st, stderr, err)
	})
	t.Run("a live holder's state", func(t *testing.T) {
		f := newVerdictFixture(t, removalUnique)
		st := f.worktree(t, "live")
		putFile(t, worktree.AttachLockPath(st.WorktreePath), "")
		start, err := worktree.PIDStartTime(os.Getpid())
		if err != nil {
			t.Skipf("the test process's start time can't be read: %v", err)
		}
		attachState(t, st.WorktreePath, os.Getpid(), start)
		_, stderr, derr := f.destroy(t, "worktree", st.SessionID)
		f.assertKeptByRule(t, st, stderr, derr, ".niwa/")
	})
}

// verdictDeadPID is a process id that was running a moment ago and isn't now.
func verdictDeadPID(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	return cmd.Process.Pid
}

func TestWorktreeDestroyVerdict_ASessionWithTwoWorktreesKeepsOnlyTheOneWithWork(t *testing.T) {
	f := newVerdictFixture(t, removalUnique)
	kept := f.worktree(t, "work")
	gone := f.worktree(t, "nothing")
	f.exclude(t, "notes.secret")
	putFile(t, filepath.Join(kept.WorktreePath, "notes.secret"), "mine\n")

	_, stderr, err := f.destroy(t, "worktree", verdictMappingID)
	f.assertKeptByRule(t, kept, stderr, err, "notes.secret")
	if n := strings.Count(stderr, "niwa: kept "); n != 1 {
		t.Errorf("%d kept lines; want exactly one\n%s", n, stderr)
	}
	if _, serr := os.Stat(gone.WorktreePath); !os.IsNotExist(serr) {
		t.Errorf("the worktree holding nothing is still on disk (stat err %v)", serr)
	}
	if got := f.record(t, gone).Status; got != worktree.SessionStatusEnded {
		t.Errorf("the removed worktree's record is %q; want ended", got)
	}
}

func TestWorktreeDestroyVerdict_TheDefaultLetsAnIgnoredFileGo(t *testing.T) {
	f := newVerdictFixture(t, "")
	st := f.worktree(t, "default")
	f.exclude(t, "notes.secret")
	putFile(t, filepath.Join(st.WorktreePath, "notes.secret"), "mine\n")
	_, stderr, err := f.destroy(t, "worktree", st.SessionID)
	f.assertRemovedClean(t, st, stderr, err)
}

func TestWorktreeDestroyVerdict_GlobalExcludesAreNotRead(t *testing.T) {
	setup := func(t *testing.T, name string) (*verdictFixture, worktree.SessionLifecycleState) {
		f := newVerdictFixture(t, "")
		putFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "git", "ignore"), name+"\n")
		st := f.worktree(t, "global")
		putFile(t, filepath.Join(st.WorktreePath, name), "x\n")
		return f, st
	}
	t.Run(".envrc keeps through the rule", func(t *testing.T) {
		f, st := setup(t, ".envrc")
		_, stderr, err := f.destroy(t, "worktree", st.SessionID)
		f.assertKeptByRule(t, st, stderr, err, ".envrc")
	})
	t.Run(".DS_Store keeps through the status guard", func(t *testing.T) {
		f, st := setup(t, ".DS_Store")
		_, stderr, err := f.destroy(t, "worktree", st.SessionID)
		if err == nil || !strings.Contains(err.Error()+stderr, "has uncommitted changes") {
			t.Errorf("destroy = %v; want the status guard's uncommitted-changes error\nstderr:\n%s", err, stderr)
		}
		if strings.Contains(stderr, "niwa: kept") {
			t.Errorf("stderr has a kept line:\n%s", stderr)
		}
		if got := f.record(t, st).Status; got != worktree.SessionStatusActive {
			t.Errorf("record status %q; want active", got)
		}
	})
	t.Run("the repository's own exclude lets it go", func(t *testing.T) {
		f, st := setup(t, ".envrc")
		f.exclude(t, ".envrc")
		_, stderr, err := f.destroy(t, "worktree", st.SessionID)
		f.assertRemovedClean(t, st, stderr, err)
	})
}

// gitLog puts a git on PATH that logs each call and runs the real git.
func gitLog(t *testing.T) string {
	t.Helper()
	dir := canonicalTempDir(t)
	log := filepath.Join(canonicalTempDir(t), "git-calls.log")
	script := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$*\" >> '%s'\nexec '%s' \"$@\"\n", log, realGit(t))
	putFile(t, filepath.Join(dir, "git"), script)
	if err := os.Chmod(filepath.Join(dir, "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

func TestWorktreeDestroyVerdict_ATerminalRecordRunsNoVerdict(t *testing.T) {
	for _, status := range []string{worktree.SessionStatusEnded, worktree.SessionStatusAbandoned} {
		t.Run(status, func(t *testing.T) {
			f := newVerdictFixture(t, removalUnique)
			st := f.worktree(t, "terminal")
			rec := f.record(t, st)
			rec.Status = status
			if err := worktree.WriteSessionLifecycleState(f.sessionsDir, rec); err != nil {
				t.Fatal(err)
			}
			log := gitLog(t)
			_, stderr, err := f.destroy(t, "worktree", st.SessionID)
			if err != nil {
				t.Errorf("destroy = %v; want exit 0\n%s", err, stderr)
			}
			if strings.Contains(stderr, "niwa: kept") {
				t.Errorf("stderr has a kept line:\n%s", stderr)
			}
			if b, _ := os.ReadFile(log); len(bytes.TrimSpace(b)) > 0 {
				t.Errorf("git ran for a terminal record:\n%s", b)
			}
		})
	}
}

func TestWorktreeDestroyVerdict_SingleInstanceLayout(t *testing.T) {
	t.Run("removes a worktree holding only niwa's files", func(t *testing.T) {
		f := newSingleVerdictFixture(t, removalUnique)
		st := f.worktree(t, "single-empty")
		_, stderr, err := f.destroy(t, "worktree", st.SessionID)
		f.assertRemovedClean(t, st, stderr, err)
	})
	t.Run("keeps a unique ignored file", func(t *testing.T) {
		f := newSingleVerdictFixture(t, removalUnique)
		st := f.worktree(t, "single-unique")
		f.exclude(t, "notes.secret")
		putFile(t, filepath.Join(st.WorktreePath, "notes.secret"), "mine\n")
		_, stderr, err := f.destroy(t, "worktree", st.SessionID)
		f.assertKeptByRule(t, st, stderr, err, "notes.secret")
	})
}

func TestWorktreeDestroyVerdict_MultiInstanceLayoutReadsTheRootsConfiguration(t *testing.T) {
	t.Run("a configuration planted in the instance is not read", func(t *testing.T) {
		f := newVerdictFixture(t, removalUnique)
		st := f.worktree(t, "planted")
		putFile(t, sessionlist.WorkspaceConfigPath(f.root), verdictConfig("file://"+f.bare, ""))
		f.exclude(t, "notes.secret")
		putFile(t, filepath.Join(st.WorktreePath, "notes.secret"), "mine\n")
		_, stderr, err := f.destroy(t, "worktree", st.SessionID)
		f.assertKeptByRule(t, st, stderr, err, "notes.secret")
	})
	t.Run("no root keeps every worktree", func(t *testing.T) {
		f := newVerdictFixture(t, removalUnique)
		st := f.worktree(t, "rootless")
		if err := os.Rename(sessionlist.WorkspaceConfigPath(f.ws), sessionlist.WorkspaceConfigPath(f.ws)+".moved"); err != nil {
			t.Fatal(err)
		}
		_, stderr, err := f.destroy(t, "worktree", st.SessionID)
		if err == nil {
			t.Errorf("destroy succeeded; want a non-zero exit\n%s", stderr)
		}
		want := "niwa: kept " + keptName(st) + ": the instance's workspace root can't be found"
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, stderr)
		}
		if got := f.record(t, st).Status; got != worktree.SessionStatusActive {
			t.Errorf("record status %q; want active", got)
		}
	})
}

func TestWorktreeDestroyVerdict_TheDefaultKeepsUntrackedAndModifiedFiles(t *testing.T) {
	t.Run("untracked", func(t *testing.T) {
		f := newVerdictFixture(t, "")
		st := f.worktree(t, "untracked")
		putFile(t, filepath.Join(st.WorktreePath, "scratch.txt"), "x\n")
		_, stderr, err := f.destroy(t, "worktree", st.SessionID)
		f.assertKeptByRule(t, st, stderr, err, "untracked files", "scratch.txt")
	})
	t.Run("modified", func(t *testing.T) {
		f := newVerdictFixture(t, "")
		putFile(t, filepath.Join(f.repoPath, "tracked.txt"), "a\n")
		passGit(t, f.repoPath, "add", "tracked.txt")
		passGit(t, f.repoPath, "commit", "-q", "-m", "tracked")
		st := f.worktree(t, "modified")
		putFile(t, filepath.Join(st.WorktreePath, "tracked.txt"), "b\n")
		_, stderr, err := f.destroy(t, "worktree", st.SessionID)
		f.assertKeptByRule(t, st, stderr, err, "modified tracked files", "tracked.txt")
	})
}

func TestWorktreeDestroyVerdict_OnlyItsOwnStashEntriesKeep(t *testing.T) {
	stash := func(t *testing.T, dir string) {
		t.Helper()
		putFile(t, filepath.Join(dir, "stashme.txt"), "x\n")
		passGit(t, dir, "stash", "push", "-q", "-u", "-m", "kept for later")
	}
	t.Run("a sibling's and the clone's stash don't keep", func(t *testing.T) {
		f := newVerdictFixture(t, "")
		st := f.worktree(t, "own")
		sib := f.worktree(t, "sib")
		stash(t, sib.WorktreePath)
		stash(t, f.repoPath)
		_, stderr, err := f.destroy(t, "worktree", st.SessionID)
		f.assertRemovedClean(t, st, stderr, err)
	})
	t.Run("its own stash keeps", func(t *testing.T) {
		f := newVerdictFixture(t, "")
		st := f.worktree(t, "own")
		stash(t, st.WorktreePath)
		_, stderr, err := f.destroy(t, "worktree", st.SessionID)
		f.assertKeptByRule(t, st, stderr, err, "stashes: stash@{0}")
	})
}

func TestWorktreeDestroyVerdict_ForceSkipsTheVerdict(t *testing.T) {
	for _, form := range []string{"id", "by-path"} {
		t.Run(form, func(t *testing.T) {
			f := newVerdictFixture(t, removalUnique)
			st := f.worktree(t, "forced")
			f.exclude(t, "notes.secret")
			putFile(t, filepath.Join(st.WorktreePath, "notes.secret"), "mine\n")
			args := []string{"--force", st.SessionID}
			if form == "by-path" {
				args = []string{"--force", "--by-path", st.WorktreePath}
			}
			_, stderr, err := f.destroy(t, "worktree", args...)
			if err != nil {
				t.Errorf("destroy --force = %v\n%s", err, stderr)
			}
			if strings.Contains(stderr, "niwa: kept") {
				t.Errorf("stderr has a kept line:\n%s", stderr)
			}
			if _, serr := os.Stat(st.WorktreePath); !os.IsNotExist(serr) {
				t.Errorf("worktree still on disk (stat err %v)", serr)
			}
			if got := f.record(t, st).Status; got != worktree.SessionStatusEnded {
				t.Errorf("record status %q; want ended", got)
			}
		})
	}
	t.Run("a session target is refused", func(t *testing.T) {
		f := newVerdictFixture(t, removalUnique)
		f.worktree(t, "forced-session")
		_, _, err := f.destroy(t, "worktree", "--force", verdictMappingID)
		if destroyExitCode(err) != 2 {
			t.Errorf("destroy <session> --force = %v; want exit 2", err)
		}
	})
}
