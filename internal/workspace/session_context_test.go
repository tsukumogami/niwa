package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/github"
)

// imperativeStart matches a line that starts with one of the imperative verbs
// the PRD rules out of the injected context.
var imperativeStart = regexp.MustCompile(`(?m)^(?:- )?(Run|Use|Always|Never|Do|Don't|Make|Create|Navigate|Go)\b`)

func TestBuildRootContext(t *testing.T) {
	f := newHookFixture(t)
	text, err := BuildRootContext(f.alpha)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{rootContextIntro, "public/niwa", "public/koto", rootContextWorktree} {
		if !strings.Contains(text, want) {
			t.Errorf("context lacks %q:\n%s", want, text)
		}
	}
	if imperativeStart.MatchString(text) {
		t.Errorf("context has a line starting with an imperative verb:\n%s", text)
	}

	single, err := BuildRootContext(f.beta)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(single, "private/solo") {
		t.Errorf("one-repo context should list its repo:\n%s", single)
	}

	empty := t.TempDir()
	if err := SaveState(empty, &InstanceState{SchemaVersion: SchemaVersion}); err != nil {
		t.Fatal(err)
	}
	none, err := BuildRootContext(empty)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(none, rootContextIntro) || !strings.Contains(none, rootContextNoRepos) {
		t.Errorf("zero-repo context should say the instance has no repos:\n%s", none)
	}

	state, _ := LoadState(f.alpha)
	state.NoWorktreeDelegation = true
	if err := SaveState(f.alpha, state); err != nil {
		t.Fatal(err)
	}
	optedOut, err := BuildRootContext(f.alpha)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(optedOut, "EnterWorktree") {
		t.Errorf("an opted-out instance's context must leave out the worktree sentence:\n%s", optedOut)
	}
}

// A session that starts in a clone or a worktree is told so, and gets the same
// facts otherwise.
func TestBuildFolderContext(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "public", "app", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	atRoot, err := BuildRootContext(root)
	if err != nil {
		t.Fatal(err)
	}
	inFolder, err := BuildFolderContext(root)
	if err != nil {
		t.Fatal(err)
	}
	first, rest, _ := strings.Cut(inFolder, "\n")
	_, rootRest, _ := strings.Cut(atRoot, "\n")
	if first != "This directory is part of a niwa instance and isn't the instance's root." || rest != rootRest || !strings.Contains(rest, "- public/app\n") {
		t.Errorf("a folder's context is\n%s\nand the root's is\n%s", inFolder, atRoot)
	}
}

// TestBuildRootContext_SizeBound checks 20 repos with 30-character
// <group>/<repo> names stay within 2,000 characters.
func TestBuildRootContext_SizeBound(t *testing.T) {
	root := t.TempDir()
	group := "groupname-0123"
	for i := 0; i < 20; i++ {
		repo := fmt.Sprintf("repository-name-%02d", i) // group/repo is 33 chars
		if err := os.MkdirAll(filepath.Join(root, group, repo, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := SaveState(root, &InstanceState{SchemaVersion: SchemaVersion}); err != nil {
		t.Fatal(err)
	}
	text, err := BuildRootContext(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(text) > 2000 {
		t.Errorf("context is %d characters, want at most 2000", len(text))
	}
}

func TestBuildSettingsDoc_RootContextHook(t *testing.T) {
	doc, err := buildSettingsDoc(BuildSettingsConfig{RootContextNiwaPath: "/abs/niwa"})
	if err != nil {
		t.Fatal(err)
	}
	hooks := doc["hooks"].(map[string]any)
	entries := hooks["SessionStart"].([]map[string]any)
	if len(entries) != 1 || entries[0]["matcher"] != EveryStartMatcher {
		t.Fatalf("want one SessionStart entry with matcher %q, got %v", EveryStartMatcher, entries)
	}
	for _, source := range []string{"startup", "resume", "clear", "compact"} {
		if !regexp.MustCompile(`(^|\|)` + source + `($|\|)`).MatchString(EveryStartMatcher) {
			t.Errorf("matcher %q lacks source %q", EveryStartMatcher, source)
		}
	}

	doc, err = buildSettingsDoc(BuildSettingsConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if hooks, ok := doc["hooks"].(map[string]any); ok && hooks["SessionStart"] != nil {
		t.Errorf("no context hook should be written without a niwa path")
	}
}

// TestBuildSettingsDoc_RootContextHookEntryPinned pins the instance root's
// SessionStart entry: one entry, its matcher, one command hook and its
// timeout. The hook hands a dispatched session its authority block back
// through this same entry, so the entry is registered once and the block is
// delivered once per session start.
func TestBuildSettingsDoc_RootContextHookEntryPinned(t *testing.T) {
	doc, err := buildSettingsDoc(BuildSettingsConfig{RootContextNiwaPath: "/abs/niwa"})
	if err != nil {
		t.Fatal(err)
	}
	hooks := doc["hooks"].(map[string]any)
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(hooks["SessionStart"]); err != nil {
		t.Fatal(err)
	}
	const want = `[{"hooks":[{"command":"out=$(if command -v niwa >/dev/null 2>&1; then niwa instance context; else '/abs/niwa' instance context; fi 2>/dev/null); case \"$out\" in \"{\"*) printf '%s\\n' \"$out\";; esac","timeout":10,"type":"command"}],"matcher":"startup|resume|clear|compact"}]` + "\n"
	if got := b.String(); got != want {
		t.Errorf("SessionStart entry\n%s\nwant\n%s", got, want)
	}
}

// TestRootContextOnlyAtInstanceRoot checks the hook reaches the instance root,
// opted out or not, and never a repo.
func TestRootContextOnlyAtInstanceRoot(t *testing.T) {
	rootText, repoText := createWithHarness(t, &HarnessSupport{WorktreeHooks: true}, false)
	if !strings.Contains(rootText, "instance context") {
		t.Errorf("instance root settings should carry the context hook:\n%s", rootText)
	}
	if strings.Contains(repoText, "instance context") {
		t.Errorf("repo settings must not carry the context hook:\n%s", repoText)
	}
	rootText, _ = createWithHarness(t, &HarnessSupport{WorktreeHooks: true}, true)
	if !strings.Contains(rootText, "instance context") {
		t.Errorf("an opted-out instance root still gets the layout context:\n%s", rootText)
	}

	cfg := &config.WorkspaceConfig{Workspace: config.WorkspaceMeta{Name: "ws"}}
	doc, _ := materializeRoot(t, cfg, RootMaterializeOptions{})
	if hooks, ok := doc["hooks"].(map[string]any); ok {
		for _, e := range toEntries(hooks["SessionStart"]) {
			if e["matcher"] == EveryStartMatcher {
				t.Errorf("workspace root settings must not carry the instance context hook")
			}
		}
	}
}

func toEntries(v any) []map[string]any {
	list, _ := v.([]any)
	var out []map[string]any
	for _, item := range list {
		if m, ok := item.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

// TestGuardedNiwaContextCommand runs the command form against stub binaries:
// help text from an old niwa is dropped, the JSON a current niwa prints passes.
func TestGuardedNiwaContextCommand(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not available")
	}
	for _, tc := range []struct {
		name, script, want string
	}{
		{"old niwa prints help", "#!/bin/sh\necho 'Usage: niwa instance [command]'\n", ""},
		{"current niwa prints JSON", "#!/bin/sh\necho '{\"hookSpecificOutput\":{}}'\n", "{\"hookSpecificOutput\":{}}\n"},
		{"failing niwa", "#!/bin/sh\necho oops >&2\nexit 1\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			stub := filepath.Join(dir, "niwa")
			if err := os.WriteFile(stub, []byte(tc.script), 0o755); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("sh", "-c", guardedNiwaContextCommand(stub))
			cmd.Env = []string{"PATH=" + dir}
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("command failed: %v", err)
			}
			if string(out) != tc.want {
				t.Errorf("stdout = %q, want %q", out, tc.want)
			}

			// The same with no niwa on PATH: the quoted absolute path runs.
			cmd = exec.Command("/bin/sh", "-c", guardedNiwaContextCommand(stub))
			cmd.Env = []string{"PATH=" + t.TempDir()}
			out, err = cmd.Output()
			if err != nil {
				t.Fatalf("command failed with no niwa on PATH: %v", err)
			}
			if string(out) != tc.want {
				t.Errorf("no niwa on PATH: stdout = %q, want %q", out, tc.want)
			}
		})
	}
}

// TestGeneratedContextFilesGiveNoWorktreeInstructions scans every context
// file niwa generates at the instance root and the workspace root, plus the
// session-start context, and fails on any line that mentions worktrees and
// begins with an imperative verb. Worktree guidance is the guard's and the
// session context's job, stated as fact, not instructions in a generated file.
func TestGeneratedContextFilesGiveNoWorktreeInstructions(t *testing.T) {
	worktreeLine := regexp.MustCompile(`(?i)worktree`)
	check := func(name, text string) {
		t.Helper()
		for _, line := range strings.Split(text, "\n") {
			trimmed := strings.TrimLeft(line, " \t#>*-")
			trimmed = strings.TrimSpace(trimmed)
			if worktreeLine.MatchString(line) && imperativeStart.MatchString(trimmed) {
				t.Errorf("%s gives a worktree instruction: %q", name, line)
			}
		}
	}

	instanceFiles := generatedInstanceContextFiles(t)
	for name, text := range instanceFiles {
		check(name, text)
	}

	cfg := &config.WorkspaceConfig{Workspace: config.WorkspaceMeta{Name: "ws"}}
	_, wsRoot := materializeRoot(t, cfg, RootMaterializeOptions{
		WorktreeDelegation: &WorktreeDelegation{Supported: true, NiwaPath: "/abs/niwa"},
	})
	for _, name := range []string{"CLAUDE.md", "AGENTS.md"} {
		data, err := os.ReadFile(filepath.Join(wsRoot, name))
		if err != nil {
			continue
		}
		check("workspace root "+name, string(data))
	}

	f := newHookFixture(t)
	ctx, err := BuildRootContext(f.alpha)
	if err != nil {
		t.Fatal(err)
	}
	check("session-start context", ctx)
}

// generatedInstanceContextFiles runs Create for a one-repo workspace and
// returns the context files niwa wrote at the instance root.
func generatedInstanceContextFiles(t *testing.T) map[string]string {
	t.Helper()
	tmpDir := t.TempDir()
	niwaDir := filepath.Join(tmpDir, ".niwa")
	if err := os.MkdirAll(niwaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(niwaDir, "workspace.toml"), []byte("[workspace]\nname = \"test-ws\"\n\n[[sources]]\norg = \"testorg\"\n\n[groups.public]\nvisibility = \"public\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	result, err := config.Load(filepath.Join(niwaDir, "workspace.toml"))
	if err != nil {
		t.Fatal(err)
	}
	applier := NewApplier(&mockGitHubClient{repos: map[string][]github.Repo{
		"testorg": {{Name: "app", Visibility: "public", SSHURL: "git@github.com:testorg/app.git"}},
	}})
	applier.Cloner = &Cloner{}
	applier.Harness = &HarnessSupport{WorktreeHooks: true}
	instanceRoot := filepath.Join(tmpDir, "test-ws")
	if err := os.MkdirAll(filepath.Join(instanceRoot, "public", "app", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := applier.Create(context.Background(), result.Config, niwaDir, tmpDir, "test-ws"); err != nil {
		t.Fatalf("create: %v", err)
	}
	files := map[string]string{}
	for _, name := range []string{"CLAUDE.md", "AGENTS.md", "workspace-context.md"} {
		if data, err := os.ReadFile(filepath.Join(instanceRoot, name)); err == nil {
			files["instance "+name] = string(data)
		}
	}
	if len(files) == 0 {
		t.Fatal("Create wrote no context files to read")
	}
	return files
}

// TestWorkspaceContextHasNoMoveIntoRepoBullets pins the removal of the two
// generated bullets.
func TestWorkspaceContextHasNoMoveIntoRepoBullets(t *testing.T) {
	text := generateWorkspaceContext(&config.WorkspaceConfig{Workspace: config.WorkspaceMeta{Name: "ws"}}, nil)
	for _, gone := range []string{"before running git commands", "navigate into the specific repo"} {
		if strings.Contains(text, gone) {
			t.Errorf("workspace-context.md still carries %q:\n%s", gone, text)
		}
	}
}
