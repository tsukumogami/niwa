package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	markedSession = "11111111-1111-4111-8111-111111111111"
	innerSession  = "22222222-2222-4222-8222-222222222222"
	markedStart   = "0123456789abcdef0123456789abcdef"
)

// heldInstance is an instance with one repository whose session, markedSession,
// a program holds, and the root of its workspace.
func heldInstance(t *testing.T) (root, inst string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	root = workspace.CanonicalPath(t.TempDir())
	inst = filepath.Join(root, "ws+a-11111111")
	for _, dir := range []string{filepath.Join(root, ".niwa"), filepath.Join(inst, "public", "app", ".git")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, ".niwa", workspace.WorkspaceConfigFile), []byte("[workspace]\nname = \"ws\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := workspace.SaveState(inst, &workspace.InstanceState{SchemaVersion: workspace.SchemaVersion, Created: time.Now()}); err != nil {
		t.Fatal(err)
	}
	const dispatch = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	if err := launchreg.WritePrepared(inst, dispatch, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := launchreg.Register(launchreg.Held{
		Root: root, Instance: inst, SessionID: markedSession, DispatchID: dispatch, CallerKey: strings.Repeat("ab", 32),
		Program: "a.program", CopyID: "copy-1", PreparedAt: time.Now(),
		Launch: workspace.LaunchRecord{Agent: "claude", Settings: "{}", DispatchMode: "auto"}, ClaudeDir: filepath.Join(os.Getenv("HOME"), ".claude"),
	}); err != nil {
		t.Fatal(err)
	}
	return root, inst
}

// startHook runs one of the start hooks as Claude Code would, in a session that
// started in dir, and returns what it printed.
func startHook(t *testing.T, name, dir, session, source string) string {
	t.Helper()
	out, _ := runStartHook(t, name, dir, session, source)
	return out
}

// runStartHook is startHook with what went wrong, "" for nothing.
func runStartHook(t *testing.T, name, dir, session, source string) (printed, failure string) {
	t.Helper()
	t.Setenv("CLAUDE_PROJECT_DIR", dir)
	payload, err := json.Marshal(map[string]string{"session_id": session, "cwd": dir, "hook_event_name": "SessionStart", "source": source})
	if err != nil {
		t.Fatal(err)
	}
	var out, errs bytes.Buffer
	cmd := instanceContextCmd
	if name == "resumed-hook" {
		cmd = instanceResumedHookCmd
	}
	cmd.SetIn(bytes.NewReader(payload))
	cmd.SetOut(&out)
	cmd.SetErr(&errs)
	t.Cleanup(func() { cmd.SetIn(nil); cmd.SetOut(nil); cmd.SetErr(nil) })
	if cmd.RunE != nil {
		if err := cmd.RunE(cmd, nil); err != nil {
			errs.WriteString(err.Error())
		}
	} else {
		cmd.Run(cmd, nil)
	}
	return out.String(), errs.String()
}

// startMarks is the places that left a mark in the start markedStart, and how
// many files the marks directory has in all.
func startMarks(t *testing.T, root string) (left []launchreg.Place, files int) {
	t.Helper()
	missing, err := launchreg.MissingMarks(root, markedSession, markedStart)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []launchreg.Place{launchreg.PlaceFolder, launchreg.PlaceLaunch} {
		if !slices.Contains(missing, p) {
			left = append(left, p)
		}
	}
	entries, _ := os.ReadDir(filepath.Join(workspace.LaunchDir(root), launchreg.StartsDirName))
	return left, len(entries)
}

// Each start hook leaves the mark of the place it's in on every kind of start,
// and prints what it prints without a start to confirm.
func TestStartHooksMarkAHeldStart(t *testing.T) {
	for name, place := range map[string]launchreg.Place{"context": launchreg.PlaceFolder, "resumed-hook": launchreg.PlaceLaunch} {
		for _, source := range []string{"startup", "resume", "clear", "compact"} {
			t.Run(name+" "+source, func(t *testing.T) {
				root, inst := heldInstance(t)
				plain := startHook(t, name, inst, markedSession, source)
				if left, n := startMarks(t, root); left != nil || n != 0 {
					t.Errorf("a session with no start's id left the marks %q", left)
				}
				t.Setenv(launchreg.StartIDEnv, markedStart)
				if got := startHook(t, name, inst, markedSession, source); got != plain {
					t.Errorf("the hook prints %q, and %q without a start's id", got, plain)
				}
				if left, n := startMarks(t, root); !slices.Equal(left, []launchreg.Place{place}) || n != 1 {
					t.Errorf("the hook left the marks %q in %d files, want %q alone", left, n, place)
				}
			})
		}
	}
}

// A session started inside the held one inherits its start's id, and a planted
// id names no file.
func TestStartHooksMarkNothingElse(t *testing.T) {
	root, inst := heldInstance(t)
	for _, name := range []string{"context", "resumed-hook"} {
		t.Setenv(launchreg.StartIDEnv, markedStart)
		startHook(t, name, inst, innerSession, "startup")
		for _, id := range []string{"../../" + markedStart, "../" + markedStart[3:], markedStart + "/x", ""} {
			t.Setenv(launchreg.StartIDEnv, id)
			startHook(t, name, inst, markedSession, "startup")
		}
	}
	if left, n := startMarks(t, root); left != nil || n != 0 {
		t.Errorf("the marks are %q, in %d files", left, n)
	}
}

// The mark comes first, so a hook that fails afterwards has left it.
func TestStartHooksMarkBeforeTheyFail(t *testing.T) {
	root, inst := heldInstance(t)
	t.Setenv(launchreg.StartIDEnv, markedStart)

	// An instance whose repositories can't be listed.
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.Chmod(inst, 0o300))
	out, failure := runStartHook(t, "context", inst, markedSession, "startup")
	must(os.Chmod(inst, 0o700))
	if failure == "" || out != "" {
		t.Fatalf("the hook doesn't fail; it prints %q", out)
	}
	if left, _ := startMarks(t, root); !slices.Equal(left, []launchreg.Place{launchreg.PlaceFolder}) {
		t.Errorf("the marks are %q, want the folder's", left)
	}

	// A session whose state can't be written.
	must(os.WriteFile(workspace.SessionStateDir(root), nil, 0o600))
	if _, failure := runStartHook(t, "resumed-hook", inst, markedSession, "resume"); failure == "" {
		t.Fatal("the hook records the resume")
	}
	if left, _ := startMarks(t, root); len(left) != 2 {
		t.Errorf("the marks are %q, want both", left)
	}
}

// The hook of a held session runs on every start, and records a resume on none
// but a resume.
func TestStartHooksRecordAResumeOnlyOnAResume(t *testing.T) {
	root, inst := heldInstance(t)
	state := workspace.SessionStateDir(root)
	recorded := func() int {
		entries, _ := os.ReadDir(state)
		return len(entries)
	}
	for _, source := range []string{"startup", "clear", "compact"} {
		startHook(t, "resumed-hook", inst, markedSession, source)
		if recorded() != 0 {
			t.Fatalf("a %s is recorded as a resume", source)
		}
	}
	if _, failure := runStartHook(t, "resumed-hook", inst, markedSession, "resume"); failure != "" {
		t.Fatal(failure)
	}
	if recorded() == 0 {
		t.Error("a resume isn't recorded")
	}
}

// niwa resume accepts a record whose start hook runs on every start only for a
// session a program registered, and only with its own instance's link.
func TestResumeChecksAHeldSessionsHook(t *testing.T) {
	root, inst := heldInstance(t)
	name := filepath.Base(inst)
	link := workspace.HookNiwaLink(root, name)
	h, err := launchreg.ReadHolder(root, markedSession)
	if err != nil {
		t.Fatal(err)
	}
	check := func(hook []any) error {
		t.Helper()
		doc, err := json.Marshal(map[string]any{"hooks": map[string]any{launchplan.ResumedHookEvent: hook}})
		if err != nil {
			t.Fatal(err)
		}
		rec, err := workspace.ReadLaunchRecordStrict(root, h.DispatchID)
		if err != nil {
			t.Fatal(err)
		}
		rec.Settings, rec.DispatchMode = string(doc), ""
		if err := workspace.WriteLaunchRecord(root, rec); err != nil {
			t.Fatal(err)
		}
		if _, err = resolveWorkerAt(root, &config.WorkspaceConfig{}, "resume", markedSession); err != nil && !strings.Contains(err.Error(), "hooks") {
			t.Fatalf("refused for another reason: %v", err)
		}
		return err
	}
	if err := check(launchplan.HeldHook(link)); err != nil {
		t.Errorf("the hook of every start is refused: %v", err)
	}
	through := filepath.Join(t.TempDir(), "through")
	if err := os.Symlink(root, through); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveWorkerAt(through, &config.WorkspaceConfig{}, "resume", markedSession); err != nil {
		t.Errorf("the hook of every start is refused in a root reached through a link: %v", err)
	}
	if err := check(launchplan.ResumedHook(link)); err != nil {
		t.Errorf("the hook a dispatch emits is refused: %v", err)
	}
	other := launchplan.HeldHook(link)
	other[0].(map[string]any)["matcher"] = "startup"
	for what, hook := range map[string][]any{
		"another niwa":            launchplan.HeldHook("/usr/local/bin/niwa"),
		"another instance's link": launchplan.HeldHook(workspace.HookNiwaLink(root, name+"1")),
		"another matcher":         other,
		"two entries":             append(launchplan.HeldHook(link), launchplan.HeldHook(link)...),
	} {
		if check(hook) == nil {
			t.Errorf("%s: the record is accepted", what)
		}
	}

	// A holder record of a registration that never finished counts for nothing,
	// as none does.
	path := launchreg.HolderPath(root, markedSession)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	unfinished := strings.Replace(string(data), `"registered_at"`, `"unfinished_at"`, 1)
	if unfinished == string(data) {
		t.Fatalf("the holder record has no time of registration: %s", data)
	}
	if err := os.WriteFile(path, []byte(unfinished), 0o600); err != nil {
		t.Fatal(err)
	}
	if check(launchplan.HeldHook(link)) == nil {
		t.Error("an unfinished registration's record is accepted")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if check(launchplan.HeldHook(link)) == nil {
		t.Error("the record of a session nobody holds is accepted")
	}
	if err := check(launchplan.ResumedHook(link)); err != nil {
		t.Errorf("a dispatched session's record is refused: %v", err)
	}
}
