package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// newHookNiwaHarness is newCreateHarness with a home of its own, a Claude Code
// that has the worktree hooks, and a workspace root whose name has a space and a
// quote.
func newHookNiwaHarness(t *testing.T) *setupVerdictHarness {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	h, _ := newCreateHarness(t)
	root := filepath.Join(CanonicalPath(h.workspaceRoot), "it's a root")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(h.niwaDir, filepath.Join(root, StateDir)); err != nil {
		t.Fatal(err)
	}
	h.workspaceRoot, h.niwaDir = root, filepath.Join(root, StateDir)
	h.applier.Harness = &HarnessSupport{WorktreeHooks: true}
	h.applier.prunePluginRecords = nil
	h.applier.reconcileMarketplaces = nil
	h.applier.headSHA = func(context.Context, string) (string, error) { return "abc123", nil }
	return h
}

// createWithout creates the harness's instance with the clone of failing, if
// any, failing, and leaves later clones working. It returns the instance root.
func (h *setupVerdictHarness) createWithout(t *testing.T, failing string, opts CreateOptions) string {
	t.Helper()
	clone := h.applier.cloneRepo
	h.applier.cloneRepo = func(ctx context.Context, url, dir, branch string, r *Reporter) (bool, error) {
		if filepath.Base(dir) == failing {
			return false, errors.New("repository not found")
		}
		return clone(ctx, url, dir, branch, r)
	}
	defer func() { h.applier.cloneRepo = clone }()
	opts.KeepGoing = true
	outcome, err := h.applier.CreateWith(context.Background(), h.cfg, h.niwaDir, h.workspaceRoot, h.instanceName, opts)
	if err != nil {
		t.Fatalf("CreateWith: %v\n%s", err, h.out.String())
	}
	if failing != "" && len(outcome.Failed) != 1 {
		t.Fatalf("Failed = %+v, want %s", outcome.Failed, failing)
	}
	return outcome.InstanceRoot
}

// writers are the three ways the hooks of an instance that's there are written
// again. The worktree one makes a new worktree folder each time.
func (h *setupVerdictHarness) writers(t *testing.T, instanceRoot string) []struct {
	name string
	run  func() error
} {
	t.Helper()
	return []struct {
		name string
		run  func() error
	}{
		{"retry", func() error {
			_, err := h.applier.RetryRepo(context.Background(), h.cfg, h.niwaDir, instanceRoot, "beta", CreateOptions{})
			return err
		}},
		{"apply", func() error {
			return h.applier.Apply(context.Background(), h.cfg, h.niwaDir, instanceRoot)
		}},
		{"worktree", func() error {
			worktree := hookNiwaWorktree(instanceRoot)
			if err := os.MkdirAll(worktree, 0o755); err != nil {
				return err
			}
			delegation, err := WorktreeDelegationFor(HarnessSupport{WorktreeHooks: true})
			if err != nil {
				return err
			}
			_, err = ApplyToWorktree(h.cfg, h.niwaDir, instanceRoot, worktree, "all", "alpha", "purpose", "branch-xyz",
				WorktreeApplyOptions{WorktreeDelegation: delegation, Stderr: h.out})
			return err
		}},
	}
}

func hookNiwaWorktree(instanceRoot string) string {
	return filepath.Join(instanceRoot, StateDir, "worktrees", "alpha-abc123")
}

// The settings documents the writers write, by what they are for.
func hookNiwaDocs(instanceRoot string) map[string]string {
	return map[string]string{
		"root":     filepath.Join(instanceRoot, ".claude", "settings.json"),
		"alpha":    filepath.Join(instanceRoot, "all", "alpha", ".claude", "settings.local.json"),
		"beta":     filepath.Join(instanceRoot, "all", "beta", ".claude", "settings.local.json"),
		"worktree": filepath.Join(hookNiwaWorktree(instanceRoot), ".claude", "settings.local.json"),
	}
}

// niwaHookCommands is each command of the settings document at path that runs
// niwa, by its event, and the document's NIWA_BIN.
func niwaHookCommands(t *testing.T, path string) map[string]string {
	t.Helper()
	var doc struct {
		Env   map[string]string `json:"env"`
		Hooks map[string][]struct {
			Hooks []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(mustRead(t, path), &doc); err != nil {
		t.Fatal(err)
	}
	found := map[string]string{"NIWA_BIN": doc.Env["NIWA_BIN"]}
	for event, entries := range doc.Hooks {
		for _, e := range entries {
			for _, hook := range e.Hooks {
				if strings.Contains(hook.Command, "niwa ") {
					found[event] = hook.Command
				}
			}
		}
	}
	return found
}

// The exact text of the hooks of an instance nobody named a niwa for, and of one
// a program prepared.
func ordinaryHookCommands(self string) map[string]string {
	return map[string]string{
		"NIWA_BIN":       self,
		"WorktreeCreate": "command -v niwa >/dev/null 2>&1 && exec niwa worktree from-hook; exec '" + self + "' worktree from-hook",
		"WorktreeRemove": "command -v niwa >/dev/null 2>&1 && exec niwa worktree from-hook; exec '" + self + "' worktree from-hook",
		"SubagentStop":   "command -v niwa >/dev/null 2>&1 && exec niwa worktree from-hook; exec '" + self + "' worktree from-hook",
		"PreToolUse":     "command -v niwa >/dev/null 2>&1 && exec niwa worktree guard; exec '" + self + "' worktree guard",
		"SessionStart": "out=$(if command -v niwa >/dev/null 2>&1; then niwa instance context; else '" + self +
			`' instance context; fi 2>/dev/null); case "$out" in "{"*) printf '%s\n' "$out";; esac`,
	}
}

func preparedHookCommands(link string) map[string]string {
	quoted := "'" + strings.ReplaceAll(link, "'", `'\''`) + "'"
	return map[string]string{
		"NIWA_BIN":       link,
		"WorktreeCreate": "[ -x " + quoted + " ] && exec " + quoted + " worktree from-hook; command -v niwa >/dev/null 2>&1 && exec niwa worktree from-hook; exec " + quoted + " worktree from-hook",
		"WorktreeRemove": "[ -x " + quoted + " ] && exec " + quoted + " worktree from-hook; command -v niwa >/dev/null 2>&1 && exec niwa worktree from-hook; exec " + quoted + " worktree from-hook",
		"SubagentStop":   "[ -x " + quoted + " ] && exec " + quoted + " worktree from-hook; command -v niwa >/dev/null 2>&1 && exec niwa worktree from-hook; exec " + quoted + " worktree from-hook",
		"PreToolUse":     "[ -x " + quoted + " ] && exec " + quoted + " worktree guard; command -v niwa >/dev/null 2>&1 && exec niwa worktree guard; exec " + quoted + " worktree guard",
		"SessionStart": "out=$(if [ -x " + quoted + " ]; then " + quoted + " instance context; else niwa instance context; fi 2>/dev/null); " +
			`case "$out" in "{"*) printf '%s\n' "$out";; esac`,
	}
}

// checkHookCommands checks that the document at path has all of want, or, away
// from the instance root, the worktree hooks and NIWA_BIN alone.
func checkHookCommands(t *testing.T, doc, path string, want map[string]string) {
	t.Helper()
	want = maps.Clone(want)
	if doc != "root" {
		delete(want, "PreToolUse")
		delete(want, "SessionStart")
	}
	if got := niwaHookCommands(t, path); !maps.Equal(got, want) {
		t.Errorf("the %s settings have\n%q\nwant\n%q", doc, got, want)
	}
}

// stubNiwa puts a script at path that says who it is, how it was called and what
// it was given, and ends with status.
func stubNiwa(t *testing.T, path, who string, status int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf("#!/bin/sh\nread -r in\necho '{'%s \"$*\" \"$in\"\nexit %d\n", who, status)
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

// runHook runs command as Claude Code does, with onPath as the PATH.
func runHook(t *testing.T, command, onPath string) (stdout string, exit int, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	cmd := exec.Command("/bin/sh", "-c", command)
	cmd.Env = []string{"PATH=" + onPath}
	cmd.Stdin = strings.NewReader("payload\n")
	cmd.Stdout, cmd.Stderr = &out, &errOut
	var ended *exec.ExitError
	if err := cmd.Run(); err != nil && !errors.As(err, &ended) {
		t.Fatal(err)
	}
	return out.String(), cmd.ProcessState.ExitCode(), errOut.String()
}

// Each hook of a prepared instance runs the niwa the program named, then the one
// on the PATH once that's gone, and with neither it fails as an ordinary
// instance's does.
func TestHookNiwa_Order(t *testing.T) {
	h := newHookNiwaHarness(t)
	named := filepath.Join(t.TempDir(), "the program's own", "niwa")
	stubNiwa(t, named, "named", 3)
	prepared := h.createWithout(t, "", CreateOptions{NiwaPath: named})
	h.instanceName = "plain"
	plain := h.createWithout(t, "", CreateOptions{})

	onPath, empty := t.TempDir(), t.TempDir()
	stubNiwa(t, filepath.Join(onPath, "niwa"), "path", 4)
	commands := niwaHookCommands(t, hookNiwaDocs(prepared)["root"])
	ordinary := niwaHookCommands(t, hookNiwaDocs(plain)["root"])
	// An ordinary hook falls back to this test's own executable, which mustn't
	// run: the text gets a stand-in, and later nothing, in its place.
	self := shellSingleQuote(rootContextNiwaPath())
	writer := filepath.Join(t.TempDir(), "niwa")
	stubNiwa(t, writer, "writer", 5)

	args := map[string]string{
		"WorktreeCreate": "worktree from-hook",
		"WorktreeRemove": "worktree from-hook",
		"SubagentStop":   "worktree from-hook",
		"PreToolUse":     "worktree guard",
		"SessionStart":   "instance context",
	}
	check := func(state, event, command, path, who string, status int) {
		t.Helper()
		if event == "SessionStart" {
			status = 0
		}
		want := "{" + who + " " + args[event] + " payload\n"
		if out, exit, errOut := runHook(t, command, path); out != want || exit != status || errOut != "" {
			t.Errorf("%s, %s: printed %q and %q and ended with %d; want %q and %d", event, state, out, errOut, exit, want, status)
		}
	}
	for event := range args {
		check("both there", event, commands[event], onPath, "named", 3)
		check("no niwa on the PATH", event, commands[event], empty, "named", 3)
		withWriter := strings.ReplaceAll(ordinary[event], self, shellSingleQuote(writer))
		check("ordinary", event, withWriter, onPath, "path", 4)
		check("ordinary, no niwa on the PATH", event, withWriter, empty, "writer", 5)
	}
	if err := os.Remove(named); err != nil {
		t.Fatal(err)
	}
	for event := range args {
		check("the named one gone", event, commands[event], onPath, "path", 4)

		link := shellSingleQuote(commands["NIWA_BIN"])
		wantOut, wantExit, wantErr := runHook(t, strings.ReplaceAll(ordinary[event], self, link), empty)
		out, exit, errOut := runHook(t, commands[event], empty)
		if out != wantOut || exit != wantExit || errOut != wantErr {
			t.Errorf("%s with no niwa printed %q and %q and ended with %d; an ordinary one %q and %q and %d", event, out, errOut, exit, wantOut, wantErr, wantExit)
		}
		// Some shells end with 126 for this and some with 127.
		notFound := exit == 126 || exit == 127
		if failed := event != "SessionStart"; notFound != failed || !failed && exit != 0 || strings.Contains(errOut, "niwa") != failed {
			t.Errorf("%s with no niwa said %q and ended with %d", event, errOut, exit)
		}
	}
}

// The state says from the first marker on, before the link is there, that the
// instance has one, and keeps saying it at each later write of the create.
func TestCreateWith_RecordsTheHookNiwa(t *testing.T) {
	h := newHookNiwaHarness(t)
	root := filepath.Join(h.workspaceRoot, h.instanceName)
	link := HookNiwaLink(h.workspaceRoot, h.instanceName)
	recorded := func(when string) {
		t.Helper()
		if st, err := LoadState(root); err != nil || !st.HookNiwa {
			t.Errorf("%s the state is %+v, %v; want it to name the link", when, st, err)
		}
	}
	orig := createStepHook
	t.Cleanup(func() { createStepHook = orig })
	createStepHook = func(step string) error {
		recorded("at " + step)
		return nil
	}
	calls := 0
	h.createWithout(t, "", CreateOptions{NiwaPath: "/opt/niwa", RecordAsWritten: true, PendingMarker: func(string) error {
		if calls++; calls == 1 {
			recorded("at the pending marker")
			assertNoFile(t, link)
		}
		return nil
	}})
	recorded("at the end")
	if target, err := os.Readlink(link); err != nil || target != "/opt/niwa" {
		t.Errorf("the link leads to %q, %v", target, err)
	}
}

// A prepared instance's hooks and link stay byte for byte what the create made
// through a retry, an apply and a worktree made later.
func TestHookNiwa_KeptByEveryWriter(t *testing.T) {
	h := newHookNiwaHarness(t)
	root := h.createWithout(t, "beta", CreateOptions{NiwaPath: "/opt/the program's niwa"})
	docs := hookNiwaDocs(root)
	link := HookNiwaLink(h.workspaceRoot, h.instanceName)
	want := preparedHookCommands(link)
	written := []string{"root", "alpha"}
	before := map[string]string{}
	for _, doc := range written {
		before[doc] = readFileString(t, docs[doc])
		checkHookCommands(t, doc, docs[doc], want)
	}
	folder := retrySnapshotTree(t, filepath.Dir(link))

	for _, w := range h.writers(t, root) {
		if err := w.run(); err != nil {
			t.Fatalf("%s: %v", w.name, err)
		}
		if w.name == "retry" {
			written = append(written, "beta")
			checkHookCommands(t, "beta", docs["beta"], want)
		}
		for _, doc := range written {
			after := readFileString(t, docs[doc])
			if before[doc] == "" {
				before[doc] = after
			}
			if after != before[doc] {
				t.Errorf("after %s the %s settings went from\n%s\nto\n%s", w.name, doc, before[doc], after)
			}
		}
		if after := retrySnapshotTree(t, filepath.Dir(link)); !maps.Equal(after, folder) {
			t.Errorf("after %s the link's folder went from %v to %v", w.name, folder, after)
		}
		if st, err := LoadState(root); err != nil || !st.HookNiwa {
			t.Errorf("after %s the state is %+v, %v; want it to name the link", w.name, st, err)
		}
	}
	checkHookCommands(t, "worktree", docs["worktree"], want)
}

// comparable is what is at dir, and text, without what differs between two runs
// of the same thing: the workspace root's own path, times and file numbers.
func (h *setupVerdictHarness) comparable(t *testing.T, dir string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	for rel, entry := range retrySnapshotTree(t, dir) {
		tree[rel] = h.comparableText(entry)
	}
	return tree
}

var (
	hookNiwaTimes  = regexp.MustCompile(`\d{4}-\d\d-\d\dT[0-9:.]+(Z|[+-]\d\d:\d\d)`)
	hookNiwaStats  = regexp.MustCompile(`(?s)"stat": \{.*?\}`)
	hookNiwaHashes = regexp.MustCompile(`[0-9a-f]{64}`)
)

func (h *setupVerdictHarness) comparableText(text string) string {
	quoted := strings.ReplaceAll(h.workspaceRoot, "'", `'\''`)
	text = strings.ReplaceAll(strings.ReplaceAll(text, h.workspaceRoot, "ROOT"), quoted, "ROOT")
	text = hookNiwaStats.ReplaceAllString(hookNiwaTimes.ReplaceAllString(text, "TIME"), "STAT")
	return hookNiwaHashes.ReplaceAllString(text, "HASH")
}

// What the launch store holds makes no difference to an instance no program
// prepared: a leftover folder with its name and creation time, a damaged one, a
// store with another mode and one that can't be read all give the bytes, the
// messages and the result of a workspace with no store.
func TestHookNiwa_AnOrdinaryInstanceNeverLooks(t *testing.T) {
	type result struct {
		errs, out string
		tree      map[string]string
	}
	run := func(t *testing.T, seed func(root, name string, created time.Time) error) result {
		h := newHookNiwaHarness(t)
		root := h.createWithout(t, "beta", CreateOptions{})
		st, err := LoadState(root)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(LaunchDir(h.workspaceRoot), 0o700) })
		if err := seed(h.workspaceRoot, h.instanceName, st.Created); err != nil {
			t.Fatal(err)
		}
		var errs strings.Builder
		for _, w := range h.writers(t, root) {
			fmt.Fprintf(&errs, "%s: %v\n", w.name, w.run())
		}
		for doc, path := range hookNiwaDocs(root) {
			checkHookCommands(t, doc, path, ordinaryHookCommands(rootContextNiwaPath()))
		}
		if state := string(retryStateOf(t, root)); strings.Contains(state, "hook_niwa") {
			t.Errorf("the state file has the new key:\n%s", state)
		}
		return result{h.comparableText(errs.String()), h.comparableText(h.out.String()), h.comparable(t, root)}
	}

	bare := run(t, func(string, string, time.Time) error { return nil })
	if bare.errs != "retry: <nil>\napply: <nil>\nworktree: <nil>\n" {
		t.Fatalf("with no store: %s", bare.errs)
	}
	leftover := func(root, name string, created time.Time) error {
		_, err := writeHookNiwa(root, name, "/opt/niwa", created)
		return err
	}
	for _, c := range []struct {
		name string
		seed func(root, name string, created time.Time) error
	}{
		{"a leftover folder", leftover},
		{"a leftover folder with no record", func(root, name string, _ time.Time) error {
			return os.MkdirAll(hookNiwaDir(root, name), 0o700)
		}},
		{"a leftover folder with a damaged record", func(root, name string, created time.Time) error {
			if err := leftover(root, name, created); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(hookNiwaDir(root, name), hookNiwaPreparedName), []byte("{"), 0o600)
		}},
		{"a link in the folder's place", func(root, name string, _ time.Time) error {
			return errors.Join(os.MkdirAll(filepath.Dir(hookNiwaDir(root, name)), 0o700), os.Symlink(root, hookNiwaDir(root, name)))
		}},
		{"a store with another mode", func(root, name string, created time.Time) error {
			return errors.Join(leftover(root, name, created), os.Chmod(LaunchDir(root), 0o755))
		}},
		{"a store that can't be read", func(root, name string, created time.Time) error {
			return errors.Join(leftover(root, name, created), os.Chmod(LaunchDir(root), 0))
		}},
		{"a store that's a file", func(root, _ string, _ time.Time) error {
			return os.WriteFile(LaunchDir(root), nil, 0o600)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := run(t, c.seed)
			if got.errs != bare.errs || got.out != bare.out {
				t.Errorf("it ended with\n%sand said\n%s\nwant\n%sand\n%s", got.errs, got.out, bare.errs, bare.out)
			}
			for rel := range bare.tree {
				if got.tree[rel] != bare.tree[rel] {
					t.Errorf("%s is\n%s\nwant\n%s", rel, got.tree[rel], bare.tree[rel])
				}
			}
			for rel := range got.tree {
				if _, ok := bare.tree[rel]; !ok {
					t.Errorf("%s is there, and isn't with no store", rel)
				}
			}
		})
	}
}

// hookNiwaDamage is each way the folder of a prepared instance can be of no use,
// with text the error has to hold.
var hookNiwaDamage = []struct {
	name, want string
	do         func(root, dir string) error
}{
	{"no folder", " isn't there", func(_, dir string) error { return os.RemoveAll(dir) }},
	{"no record", " has no prepared.json", func(_, dir string) error { return os.Remove(filepath.Join(dir, hookNiwaPreparedName)) }},
	{"a damaged record", "reading which instance ", func(_, dir string) error {
		return os.WriteFile(filepath.Join(dir, hookNiwaPreparedName), []byte("{"), 0o600)
	}},
	{"a record others can read", hookNiwaPreparedName, func(_, dir string) error {
		return os.Chmod(filepath.Join(dir, hookNiwaPreparedName), 0o644)
	}},
	{"another instance's folder", " was made for another instance of the same name", func(root, dir string) error {
		_, err := writeHookNiwa(root, filepath.Base(dir), "/opt/niwa", time.Now().Add(-time.Hour))
		return err
	}},
	{"a link in its place", " is a symbolic link", func(root, dir string) error {
		return errors.Join(os.Rename(dir, dir+".aside"), os.Symlink(dir+".aside", dir))
	}},
	{"a store that can't be read", "permission denied", func(root, _ string) error { return os.Chmod(LaunchDir(root), 0) }},
}

// A prepared instance whose folder is of no use stops each writer before it
// writes or clones anything. The way on the message gives works.
func TestHookNiwa_ADamagedFolderStopsEveryWriter(t *testing.T) {
	for _, damage := range hookNiwaDamage {
		t.Run(damage.name, func(t *testing.T) {
			if damage.want == "permission denied" && os.Geteuid() == 0 {
				t.Skip("root can read any folder")
			}
			h := newHookNiwaHarness(t)
			root := h.createWithout(t, "beta", CreateOptions{NiwaPath: "/opt/niwa"})
			if err := os.MkdirAll(hookNiwaWorktree(root), 0o755); err != nil {
				t.Fatal(err)
			}
			dir := hookNiwaDir(h.workspaceRoot, h.instanceName)
			t.Cleanup(func() { _ = os.Chmod(LaunchDir(h.workspaceRoot), 0o700) })
			if err := damage.do(h.workspaceRoot, dir); err != nil {
				t.Fatal(err)
			}
			// Repositories are cloned side by side.
			var cloned atomic.Int32
			clone := h.applier.cloneRepo
			h.applier.cloneRepo = func(ctx context.Context, url, d, branch string, r *Reporter) (bool, error) {
				cloned.Add(1)
				return clone(ctx, url, d, branch, r)
			}
			before, said := retrySnapshotTree(t, root), h.out.String()
			for _, w := range h.writers(t, root) {
				err := w.run()
				if err == nil {
					t.Fatalf("%s went on", w.name)
				}
				wants := []string{
					"a program prepared the instance " + root + " with a niwa of its own", damage.want,
					"No hook was written. Put that right, or set \"hook_niwa\" to false in " + statePath(root), "Then run the command again",
				}
				if w.name == "worktree" {
					wants[3] = "Then run niwa apply in " + root + " if the worktree " + hookNiwaWorktree(root) + " is still there"
				}
				for _, want := range wants {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("%s stopped with\n%v\nwhich lacks %q", w.name, err, want)
					}
				}
			}
			if after := retrySnapshotTree(t, root); !maps.Equal(after, before) || cloned.Load() != 0 || h.out.String() != said {
				t.Errorf("a stopped writer changed the instance, cloned %d times or said something", cloned.Load())
			}

			text := strings.Replace(string(retryStateOf(t, root)), `"hook_niwa": true`, `"hook_niwa": false`, 1)
			if err := os.WriteFile(statePath(root), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
			for _, w := range h.writers(t, root) {
				if err := w.run(); err != nil {
					t.Errorf("%s after the way on: %v", w.name, err)
				}
			}
			for doc, path := range hookNiwaDocs(root) {
				checkHookCommands(t, doc, path, ordinaryHookCommands(rootContextNiwaPath()))
			}
		})
	}
}

// A state that can't be read is named by the command's own error, not by one
// about the link.
func TestHookNiwa_AnUnreadableStateIsTheCommandsOwnError(t *testing.T) {
	h := newHookNiwaHarness(t)
	root := h.createWithout(t, "beta", CreateOptions{NiwaPath: "/opt/niwa"})
	if err := errors.Join(os.RemoveAll(hookNiwaDir(h.workspaceRoot, h.instanceName)), os.WriteFile(statePath(root), []byte("{"), 0o644)); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"retry": "loading the instance's state: ", "apply": "loading existing state: ", "worktree": ""}
	for _, w := range h.writers(t, root) {
		if err := w.run(); (err == nil) != (want[w.name] == "") || err != nil && !strings.HasPrefix(err.Error(), want[w.name]) {
			t.Errorf("%s gave %v, want %q", w.name, err, want[w.name])
		}
	}
}

// Removing an instance takes its link away, when all it has is the first marker
// too, and leaves alone, without a word, a folder an ordinary instance only
// shares its name with.
func TestDestroyInstance_HookNiwa(t *testing.T) {
	marked := func(prepared bool) func(t *testing.T, h *setupVerdictHarness) string {
		return func(t *testing.T, h *setupVerdictHarness) string {
			root, now := filepath.Join(h.workspaceRoot, h.instanceName), time.Now()
			if err := MarkProvisioning(root, now, prepared); err != nil {
				t.Fatal(err)
			}
			if _, err := writeHookNiwa(h.workspaceRoot, h.instanceName, "/opt/niwa", now); err != nil {
				t.Fatal(err)
			}
			return root
		}
	}
	replace := func(with func(dir string) error) func(t *testing.T, h *setupVerdictHarness) string {
		return func(t *testing.T, h *setupVerdictHarness) string {
			root := h.createWithout(t, "", CreateOptions{})
			dir := hookNiwaDir(h.workspaceRoot, h.instanceName)
			if err := errors.Join(os.MkdirAll(filepath.Dir(dir), 0o700), with(dir)); err != nil {
				t.Fatal(err)
			}
			return root
		}
	}
	for _, c := range []struct {
		name  string
		make  func(t *testing.T, h *setupVerdictHarness) string
		stays bool
		warns string
	}{
		{"prepared", func(t *testing.T, h *setupVerdictHarness) string {
			return h.createWithout(t, "", CreateOptions{NiwaPath: "/opt/niwa"})
		}, false, ""},
		{"prepared, the first marker alone", marked(true), false, ""},
		{"prepared, the link can't go", func(t *testing.T, h *setupVerdictHarness) string {
			if os.Geteuid() == 0 {
				t.Skip("root can empty any folder")
			}
			root := marked(true)(t, h)
			dir := hookNiwaDir(h.workspaceRoot, h.instanceName)
			if err := os.Chmod(dir, 0o500); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
			return root
		}, true, "could not remove the link to the niwa the hooks of myws ran"},
		{"ordinary, the first marker alone", marked(false), true, ""},
		{"ordinary, an empty folder", replace(func(dir string) error { return os.Mkdir(dir, 0o700) }), true, ""},
		{"ordinary, a link", replace(func(dir string) error { return os.Symlink("nowhere", dir) }), true, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHookNiwaHarness(t)
			root := c.make(t, h)
			var out syncBuffer
			if err := DestroyInstance(h.workspaceRoot, root, WithDestroyReporter(NewReporterWithTTY(&out, false)), WithPluginRecordBaseDir(t.TempDir())); err != nil {
				t.Fatal(err)
			}
			assertNoFile(t, root)
			if _, err := os.Lstat(hookNiwaDir(h.workspaceRoot, h.instanceName)); os.IsNotExist(err) == c.stays {
				t.Errorf("looking for the link's folder gave %v, want it to stay: %v", err, c.stays)
			}
			if said := out.String(); (c.warns == "") != !strings.Contains(said, "link") || !strings.Contains(said, c.warns) {
				t.Errorf("the removal said %q, want %q", said, c.warns)
			}
		})
	}
}

// A create given a niwa that fails with RemoveOnFailure leaves neither the
// folder nor the link, wherever it fails.
func TestCreateWith_FailedCreateLeavesNoHookNiwa(t *testing.T) {
	failures := createFailures()
	for _, step := range []string{createStepLooked, createStepRecorded} {
		failures = append(failures, createFailure{name: "after " + step, want: "boom",
			arm: func(t *testing.T, _ *setupVerdictHarness) { failAtStep(t, step) }})
	}
	failures = append(failures, createFailure{name: "making the link", want: "is not a directory", arm: func(t *testing.T, h *setupVerdictHarness) {
		if err := errors.Join(os.MkdirAll(LaunchDir(h.workspaceRoot), 0o700),
			os.WriteFile(filepath.Join(LaunchDir(h.workspaceRoot), hookNiwaDirName), nil, 0o600)); err != nil {
			t.Fatal(err)
		}
	}})
	pending := func(at int) createFailure {
		return createFailure{name: fmt.Sprintf("pending marker %d", at), want: "marking the instance as not yet registered"}
	}
	failures = append(failures, pending(1), pending(2))
	for _, failure := range failures {
		t.Run(failure.name, func(t *testing.T) {
			h := newHookNiwaHarness(t)
			opts := CreateOptions{NiwaPath: "/opt/niwa", RemoveOnFailure: true, RecordAsWritten: true}
			if failure.arm != nil {
				failure.arm(t, h)
			} else {
				calls := 0
				opts.PendingMarker = func(string) error {
					if calls++; failure.name == fmt.Sprintf("pending marker %d", calls) {
						return errCreateBoom
					}
					return nil
				}
			}
			_, err := h.applier.CreateWith(context.Background(), h.cfg, h.niwaDir, h.workspaceRoot, h.instanceName, opts)
			var left *LeftoverError
			if err == nil || !strings.Contains(err.Error(), failure.want) || errors.As(err, &left) {
				t.Errorf("the create gave %v, want %q and nothing left", err, failure.want)
			}
			assertNoFile(t, filepath.Join(h.workspaceRoot, h.instanceName))
			if !noHookNiwaDir(hookNiwaDir(h.workspaceRoot, h.instanceName)) {
				t.Error("the link's folder is still there")
			}
		})
	}
}

// What a failed create couldn't remove is named, the folder, the link or both,
// and the failure and each removal's error can be read from the error.
func TestLeftoverError_FolderLinkAndBoth(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can empty any folder")
	}
	for _, left := range [][]string{{"folder"}, {"link"}, {"folder", "link"}} {
		t.Run(strings.Join(left, " and "), func(t *testing.T) {
			h := newHookNiwaHarness(t)
			root := filepath.Join(h.workspaceRoot, h.instanceName)
			link := HookNiwaLink(h.workspaceRoot, h.instanceName)
			places := map[string]string{"folder": root, "link": link}
			calls := 0
			_, err := h.applier.CreateWith(context.Background(), h.cfg, h.niwaDir, h.workspaceRoot, h.instanceName,
				CreateOptions{NiwaPath: "/opt/niwa", RemoveOnFailure: true, PendingMarker: func(string) error {
					if calls++; calls == 1 {
						return nil
					}
					// The last thing of the create, so both are there.
					for _, what := range left {
						closed := map[string]string{"folder": filepath.Join(root, "closed"), "link": filepath.Dir(link)}[what]
						if err := errors.Join(os.MkdirAll(filepath.Join(closed, "inside"), 0o700), os.Chmod(closed, 0o500)); err != nil {
							return err
						}
						t.Cleanup(func() { _ = os.Chmod(closed, 0o700) })
					}
					return context.Canceled
				}})
			// The link is looked at last, so its error is the outer one.
			rest, text := err, ""
			for _, what := range slices.Backward(left) {
				over, ok := rest.(*LeftoverError)
				if !ok {
					t.Fatalf("the create gave %v, want the %s named", err, what)
				}
				if over.What != what || over.Path != places[what] || over.Remove == nil {
					t.Errorf("it names %+v, want the %s %s", over, what, places[what])
				}
				if got := over.Unwrap(); !slices.Equal(got, []error{over.Err, over.Remove}) || !errors.Is(err, over.Remove) {
					t.Errorf("Unwrap gives %v", got)
				}
				text = fmt.Sprintf("; niwa couldn't remove the %s %s it had made: %v", what, places[what], over.Remove) + text
				rest = over.Err
			}
			if want := "marking the instance as not yet registered: context canceled" + text; err.Error() != want || !errors.Is(err, context.Canceled) {
				t.Errorf("the error is\n%v\nwant\n%s", err, want)
			}
			for what, path := range places {
				if _, statErr := os.Lstat(path); os.IsNotExist(statErr) && what == "folder" && slices.Contains(left, what) {
					t.Errorf("the %s went, though the error names it", what)
				} else if statErr == nil && !slices.Contains(left, what) {
					t.Errorf("the %s is still there", what)
				}
			}
		})
	}
}

// Why a failed create's folder has to stay is asked only once a setup script
// may have run. A folder that stays keeps its link, and both are named.
func TestCreateWith_KeepOnFailure(t *testing.T) {
	for at, scripts := range map[int]bool{1: false, 2: true} {
		t.Run(fmt.Sprintf("pending marker %d", at), func(t *testing.T) {
			h := newHookNiwaHarness(t)
			root := filepath.Join(h.workspaceRoot, h.instanceName)
			clone := h.applier.cloneRepo
			h.applier.cloneRepo = func(ctx context.Context, url, dir, branch string, r *Reporter) (bool, error) {
				cloned, err := clone(ctx, url, dir, branch, r)
				writeSetupScript(t, dir, "01-setup.sh", "#!/bin/sh\n")
				return cloned, err
			}
			var asked []string
			calls := 0
			_, err := h.applier.CreateWith(context.Background(), h.cfg, h.niwaDir, h.workspaceRoot, h.instanceName, CreateOptions{
				NiwaPath: "/opt/niwa", RemoveOnFailure: true,
				KeepOnFailure: func(instanceRoot string) string {
					asked = append(asked, instanceRoot)
					return "it holds work"
				},
				PendingMarker: func(string) error {
					if calls++; calls == at {
						return errCreateBoom
					}
					return nil
				},
			})
			if !errors.Is(err, errCreateBoom) {
				t.Fatalf("the create gave %v", err)
			}
			_, statErr := os.Stat(root)
			linked := !noHookNiwaDir(hookNiwaDir(h.workspaceRoot, h.instanceName))
			if (len(asked) == 1 && asked[0] == root) != scripts || (statErr == nil) != scripts || linked != scripts {
				t.Errorf("asked about %q, the folder's error is %v and the link is there: %v, want all %v", asked, statErr, linked, scripts)
			}
			for _, named := range []string{"kept the folder " + root + " it had made: it holds work", "kept the link " + HookNiwaLink(h.workspaceRoot, h.instanceName)} {
				if strings.Contains(err.Error(), named) != scripts {
					t.Errorf("the error says %q: %v, want %v: %v", named, !scripts, scripts, err)
				}
			}
		})
	}
}

// Something niwa kept on purpose has the reason in place of a removal's error.
func TestLeftoverError_Kept(t *testing.T) {
	boom := errors.New("boom")
	err := &LeftoverError{What: "folder", Path: "/ws/a", Err: boom, Kept: "it's in use"}
	if want := "boom; niwa kept the folder /ws/a it had made: it's in use"; err.Error() != want {
		t.Errorf("the error is %q, want %q", err, want)
	}
	if got := err.Unwrap(); !slices.Equal(got, []error{boom}) {
		t.Errorf("Unwrap gives %v, want the failure alone", got)
	}
}

// A folder of the store that's a link is refused and nothing is written through
// it, and so is a name that leads out of the folder.
func TestWriteHookNiwa_Refuses(t *testing.T) {
	root, elsewhere := t.TempDir(), t.TempDir()
	if err := errors.Join(os.MkdirAll(LaunchDir(root), 0o700), os.Symlink(elsewhere, filepath.Join(LaunchDir(root), hookNiwaDirName))); err != nil {
		t.Fatal(err)
	}
	if _, err := writeHookNiwa(root, "ws+a", "/opt/niwa", time.Now()); !errors.Is(err, ErrLaunchStoreRefused) {
		t.Errorf("writeHookNiwa through a link = %v, want a refusal", err)
	}
	if entries, _ := os.ReadDir(elsewhere); len(entries) != 0 {
		t.Errorf("something was written through the link: %v", entries)
	}
	for _, name := range []string{"", ".", "..", "../elsewhere", "a/b"} {
		if _, err := writeHookNiwa(t.TempDir(), name, "/opt/niwa", time.Now()); err == nil {
			t.Errorf("writeHookNiwa took the name %q", name)
		}
	}
}
