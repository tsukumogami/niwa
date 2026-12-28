package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
)

// retryStep is a content step a test adds to a retry: for the repository
// named in repo it runs do with the instance's root and returns what do
// returns.
type retryStep struct {
	repo string
	do   func(instanceRoot string) error
}

func (s *retryStep) Name() string { return "retry-step" }

func (s *retryStep) Materialize(ctx *MaterializeContext) ([]string, error) {
	if ctx.RepoName != s.repo {
		return nil, nil
	}
	return nil, s.do(filepath.Dir(filepath.Dir(ctx.RepoDir)))
}

var errRetryStep = errors.New("the content step failed on purpose")

// While a retry runs, something else adds one file at the instance's root and
// edits another. A later step then fails. Both files are as they were left.
func TestRetryRepo_AFailedRetryLeavesOutsideChangesAlone(t *testing.T) {
	h := newSetupVerdictHarness(t, []string{"alpha", "beta"}, nil)
	instanceRoot := keptRetryInstance(t, h, "beta")
	edited := filepath.Join(instanceRoot, "notes.md")
	added := filepath.Join(instanceRoot, "added.md")
	if err := os.WriteFile(edited, []byte("before\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var cloned []string
	cloneRetriedInto(h, &cloned)
	h.applier.Materializers = append(h.applier.Materializers,
		&retryStep{repo: "beta", do: func(string) error {
			if err := os.WriteFile(edited, []byte("before\nedited by a person\n"), 0o644); err != nil {
				return err
			}
			return os.WriteFile(added, []byte("added by a person\n"), 0o644)
		}},
		&retryStep{repo: "beta", do: func(string) error { return errRetryStep }},
	)

	_, err := h.applier.RetryRepo(context.Background(), h.cfg, h.niwaDir, instanceRoot, "beta", CreateOptions{})
	if !errors.Is(err, errRetryStep) {
		t.Fatalf("RetryRepo = %v, want the content step's failure\n%s", err, h.out.String())
	}

	if got, err := os.ReadFile(added); err != nil {
		t.Errorf("a file added to the instance's root folder during the retry is deleted: %v", err)
	} else if string(got) != "added by a person\n" {
		t.Errorf("the added file holds %q", got)
	}
	if got, err := os.ReadFile(edited); err != nil {
		t.Errorf("the edited file can't be read: %v", err)
	} else if !strings.Contains(string(got), "edited by a person") {
		t.Errorf("an edit made there is lost: notes.md holds %q", got)
	}
	want := errRetryStep.Error() + `; left as they are, because something other than niwa may have changed them during the retry: "added.md" (added), "notes.md" (changed)`
	if !strings.HasSuffix(err.Error(), want) {
		t.Errorf("RetryRepo = %q, want it to end with %q", err, want)
	}
	if strings.Contains(err.Error(), "by a person") {
		t.Errorf("the error quotes a file's content: %v", err)
	}
}

// retryPluginClient lists the workspace's repositories and serves one
// marketplace's tarball.
type retryPluginClient struct {
	*mockGitHubClient
	*sourceFetcher
}

// growRetryConfig gives h's configuration something for every step that
// writes at the instance level, none of which the instance has yet. It turns
// the shared git history off, so the retry builds no mirror from the network.
func growRetryConfig(t *testing.T, h *setupVerdictHarness, instanceRoot string) {
	t.Helper()
	noStableRelease(t)
	putBody := func(rel, body string) {
		t.Helper()
		path := filepath.Join(h.niwaDir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	putBody("workspace.md", "# the new root document\n")
	putBody("group.md", "# the group\n")
	putBody("check.sh", "#!/bin/sh\n")
	putBody("shared.json", "{}\n")
	path := filepath.Join(h.niwaDir, "grown.toml")
	putBody("grown.toml", `
[workspace]
name = "myws"
share_git_history = false

[[sources]]
org = "testorg"

[groups.all]
visibility = "public"

[content.workspace]
source = "workspace.md"

[content.groups.all]
source = "group.md"

[claude]
leave_user_config = true
marketplaces = ["acme/tools"]
plugins = ["kit@tools"]

[[claude.hooks.pre_tool_use]]
scripts = ["check.sh"]

[instance.files]
"shared.json" = "made/by-niwa/shared.json"

[mcp.servers.docs]
url = "https://docs.example.com"
`)
	loaded, err := config.Load(path)
	if err != nil {
		t.Fatalf("loading the grown configuration: %v", err)
	}
	h.cfg = loaded.Config

	globalDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(globalDir, "CLAUDE.global.md"), []byte("# global\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.applier.GlobalConfigDir = globalDir

	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	state, err := LoadState(instanceRoot)
	if err != nil {
		t.Fatal(err)
	}
	state.OverlayURL = "acme/overlay"
	if err := SaveState(instanceRoot, state); err != nil {
		t.Fatal(err)
	}
	h.applier.headSHA = func(context.Context, string) (string, error) { return strings.Repeat("2", 40), nil }
	h.applier.cloneOrSync = func(_ context.Context, _, dir string) (bool, int, error) {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return true, 0, err
		}
		if err := os.WriteFile(filepath.Join(dir, "workspace-overlay.toml"), nil, 0o644); err != nil {
			return true, 0, err
		}
		return true, 1, os.WriteFile(filepath.Join(dir, "CLAUDE.overlay.md"), []byte("# overlay\n"), 0o644)
	}

	h.applier.DeveloperHome = t.TempDir()
	h.applier.SkipPluginInstall = true
	h.applier.GitHubClient = &retryPluginClient{
		mockGitHubClient: h.applier.GitHubClient.(*mockGitHubClient),
		sourceFetcher: &sourceFetcher{
			commits: map[string]string{"acme/tools": strings.Repeat("1", 40)},
			tarballs: map[string][]byte{"acme/tools": makeFakeTarball(t, map[string]string{
				"top/":                                "",
				"top/.claude-plugin/marketplace.json": `{"name":"tools","plugins":[{"name":"kit","source":"./kit"}]}`,
				"top/kit/.claude-plugin/plugin.json":  `{"name":"kit","version":"1.0.0"}`,
				"top/kit/skills/hello/SKILL.md":       "---\nname: hello\ndescription: says hello\n---\n",
			})},
		},
	}
}

// Every step that writes at the instance level runs, changing or adding its
// files, and then the run fails at its end. All of it is undone, and with
// nothing changed from outside, the error names no path. A step that stops
// logging what it writes fails this test or one of the four after it, which
// cover what the instance here already has, what another step has done first,
// the removal of what an earlier run delivered, and the workspace context
// import line an older niwa wrote. The older overlay and global import lines
// have no test of their own.
func TestRetryRepo_UndoesEveryInstanceLevelStep(t *testing.T) {
	h := newSetupVerdictHarness(t, []string{"alpha", "beta"}, nil)
	instanceRoot := keptRetryInstance(t, h, "beta")
	for _, name := range []string{"CLAUDE.md", "workspace-context.md"} {
		if err := os.WriteFile(filepath.Join(instanceRoot, name), []byte("# an old document\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	growRetryConfig(t, h, instanceRoot)
	repoDirs := []string{filepath.Join("all", "alpha"), filepath.Join("all", "beta")}
	before := retryTreeOutside(t, instanceRoot, repoDirs...)

	var cloned []string
	cloneRetriedInto(h, &cloned)
	var during map[string]string
	h.applier.afterPipeline = func() error {
		during = retryTreeOutside(t, instanceRoot, repoDirs...)
		return errRetryStep
	}

	_, err := h.applier.RetryRepo(context.Background(), h.cfg, h.niwaDir, instanceRoot, "beta", CreateOptions{})
	if !errors.Is(err, errRetryStep) {
		t.Fatalf("RetryRepo = %v, want the late failure\n%s", err, h.out.String())
	}
	for _, rel := range []string{
		"CLAUDE.md", "CLAUDE.global.md", "all/CLAUDE.md", ".claude/hooks/pre_tool_use/check.sh",
		".claude/settings.json", "made/by-niwa/shared.json", ".niwa/marketplaces/tools",
		"CLAUDE.overlay.md", ".claude/rules/workspace-imports.md",
		"workspace-context.md", ".mcp.json",
		".codex/skills/niwa", ".niwa/launch-plugins.json",
	} {
		if got, ok := during[filepath.FromSlash(rel)]; !ok || got == before[filepath.FromSlash(rel)] {
			t.Errorf("no step wrote %s before the failure, so nothing here shows it is undone", rel)
		}
	}
	retryTreesDiffer(t, before, retryTreeOutside(t, instanceRoot, repoDirs...))
	if strings.Contains(err.Error(), "left as they are") {
		t.Errorf("nothing changed from outside, but the error names kept paths: %v", err)
	}
}

// failRetryLate retries beta, fails the run at its end and checks that nothing
// niwa did is left and that the error names no path. do runs just before the
// failure.
func failRetryLate(t *testing.T, h *setupVerdictHarness, instanceRoot string, do func()) {
	t.Helper()
	repoDirs := []string{filepath.Join("all", "alpha"), filepath.Join("all", "beta")}
	before := retryTreeOutside(t, instanceRoot, repoDirs...)
	h.applier.afterPipeline = func() error {
		do()
		return errRetryStep
	}
	_, err := h.applier.RetryRepo(context.Background(), h.cfg, h.niwaDir, instanceRoot, "beta", CreateOptions{})
	if !errors.Is(err, errRetryStep) {
		t.Fatalf("RetryRepo = %v, want the late failure\n%s", err, h.out.String())
	}
	retryTreesDiffer(t, before, retryTreeOutside(t, instanceRoot, repoDirs...))
	if err.Error() != errRetryStep.Error() {
		t.Errorf("RetryRepo = %q, want the failure alone", err)
	}
}

// A group folder the retry made goes with the rest.
func TestRetryRepo_RemovesTheGroupFolderItMade(t *testing.T) {
	h := newSetupVerdictHarness(t, []string{"beta"}, nil)
	instanceRoot := keptRetryInstance(t, h, "beta")
	growRetryConfig(t, h, instanceRoot)
	group := filepath.Join(instanceRoot, "all")
	if err := os.RemoveAll(group); err != nil {
		t.Fatal(err)
	}
	var cloned []string
	cloneRetriedInto(h, &cloned)
	failRetryLate(t, h, instanceRoot, func() {
		if _, err := os.Stat(group); err != nil {
			t.Errorf("the retry made no group folder: %v", err)
		}
	})
}

// Without a developer home, the launch plugin list's step is the one that
// places niwa's plugin tree.
func TestRetryRepo_UndoesThePluginTreeTheLaunchListPlaced(t *testing.T) {
	h := newSetupVerdictHarness(t, []string{"alpha", "beta"}, nil)
	instanceRoot := keptRetryInstance(t, h, "beta")
	growRetryConfig(t, h, instanceRoot)
	h.applier.DeveloperHome = ""
	var cloned []string
	cloneRetriedInto(h, &cloned)
	failRetryLate(t, h, instanceRoot, func() {
		if _, err := os.Stat(NiwaPluginTreeRoot(instanceRoot)); err != nil {
			t.Errorf("the retry placed no plugin tree: %v", err)
		}
	})
}

// What an earlier run delivered and the configuration no longer asks for is
// removed by niwa's steps, and a failed retry puts it back.
func TestRetryRepo_PutsBackWhatNiwaRemoved(t *testing.T) {
	h := newSetupVerdictHarness(t, []string{"alpha", "beta"}, nil)
	instanceRoot := keptRetryInstance(t, h, "beta")
	growRetryConfig(t, h, instanceRoot)
	var cloned []string
	cloneRetriedInto(h, &cloned)
	if _, err := h.applier.RetryRepo(context.Background(), h.cfg, h.niwaDir, instanceRoot, "beta", CreateOptions{}); err != nil {
		t.Fatalf("the first retry: %v\n%s", err, h.out.String())
	}

	// Beta is missing again, and the plugins are gone from the configuration.
	state, err := LoadState(instanceRoot)
	if err != nil {
		t.Fatal(err)
	}
	beta := state.Repos["beta"]
	beta.Cloned = false
	state.Repos["beta"] = beta
	if err := SaveState(instanceRoot, state); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(instanceRoot, "all", "beta")); err != nil {
		t.Fatal(err)
	}
	h.cfg.Claude.Plugins = nil
	h.cfg.Claude.Marketplaces = nil
	h.cfg.Claude.LeaveUserConfig = nil

	skills := filepath.Join(instanceRoot, ".codex", "skills")
	delivered, err := os.ReadDir(skills)
	if err != nil {
		t.Fatal(err)
	}
	failRetryLate(t, h, instanceRoot, func() {
		if _, err := os.Lstat(LaunchPluginsPath(instanceRoot)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the retry left the launch plugin list: %v", err)
		}
		if left, err := os.ReadDir(skills); err != nil || len(left) >= len(delivered) {
			t.Errorf("the retry removed no delivered skill: %v, %v", left, err)
		}
	})
}

// A step that takes an older niwa's import line out of CLAUDE.md is undone.
func TestRetryRepo_PutsBackTheImportLineNiwaTookOut(t *testing.T) {
	h := newSetupVerdictHarness(t, []string{"alpha", "beta"}, nil)
	instanceRoot := keptRetryInstance(t, h, "beta")
	path := filepath.Join(instanceRoot, "CLAUDE.md")
	if err := os.WriteFile(path, []byte("# mine\n\n@workspace-context.md\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var cloned []string
	cloneRetriedInto(h, &cloned)
	failRetryLate(t, h, instanceRoot, func() {
		if got, err := os.ReadFile(path); err != nil || strings.Contains(string(got), "@workspace-context.md") {
			t.Errorf("the retry left the import line: %q, %v", got, err)
		}
	})
}

// An edit to a file in a group folder that was there before isn't niwa's, at
// whatever moment it lands, so the folder is never looked into. One niwa makes
// is logged.
func TestRetryWrites_BeginDirLooksIntoNoFolderThatIsThere(t *testing.T) {
	root := t.TempDir()
	there, made := filepath.Join(root, "there"), filepath.Join(root, "made")
	if err := os.Mkdir(there, 0o755); err != nil {
		t.Fatal(err)
	}
	notes := filepath.Join(there, "notes.md")
	if err := os.WriteFile(notes, []byte("before"), 0o600); err != nil {
		t.Fatal(err)
	}
	writes := &retryWrites{root: root}
	doneThere, doneMade := writes.beginDir(there), writes.beginDir(made)
	if err := os.WriteFile(notes, []byte("a person"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(made, 0o755); err != nil {
		t.Fatal(err)
	}
	doneMade()
	doneThere()
	if err := writes.undo(); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(notes); err != nil || string(got) != "a person" {
		t.Errorf("notes.md holds %q, %v; want the edit", got, err)
	}
	if _, err := os.Lstat(made); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the folder niwa made is still there: %v", err)
	}
}

// Somebody's edit or deletion stays even when it leaves a path just as one of
// niwa's earlier steps did.
func TestRetryWrites_UndoKeepsAnEditThatMatchesAnEarlierStep(t *testing.T) {
	root := t.TempDir()
	edited, deleted := filepath.Join(root, "edited"), filepath.Join(root, "deleted")
	put := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	remove := func(path string) {
		t.Helper()
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	put(edited, "before")
	put(deleted, "before")
	writes := &retryWrites{root: root}
	done := writes.begin(edited, deleted)
	put(edited, "step 1")
	remove(deleted)
	done()
	done = writes.begin(edited, deleted)
	put(edited, "step 2")
	put(deleted, "step 2")
	done()
	put(edited, "step 1")
	remove(deleted)

	if err := writes.undo(); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(edited); err != nil || string(got) != "step 1" {
		t.Errorf("edited holds %q, %v; want it left as it was edited", got, err)
	}
	if _, err := os.Lstat(deleted); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the deleted file was written back: %v", err)
	}
}

// Between two of niwa's own writes to one file, and after the last one,
// something else can edit it. Undoing takes back only niwa's write on top:
// the edit niwa wrote over is back, not what the file held before the run,
// and an edit niwa never wrote over stays.
func TestRetryWrites_UndoKeepsAnOutsideEdit(t *testing.T) {
	root := t.TempDir()
	put := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put("over", "before")
	put("after", "before")
	put("deleted", "before")
	put("untouched", "before")
	snap, err := takeRetrySnapshot(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	writes := &retryWrites{root: snap.root}
	niwaPuts := func(name, body string) {
		t.Helper()
		done := writes.begin(filepath.Join(root, name))
		put(name, body)
		done()
	}
	niwaPuts("over", "niwa 1")
	put("over", "a person")
	niwaPuts("over", "niwa 2")
	niwaPuts("after", "niwa")
	put("after", "niwa, then a person")
	niwaPuts("deleted", "niwa")
	if err := os.Remove(filepath.Join(root, "deleted")); err != nil {
		t.Fatal(err)
	}
	niwaPuts("untouched", "niwa")

	if err := writes.undo(); err != nil {
		t.Fatalf("undo: %v", err)
	}
	for name, want := range map[string]string{"over": "a person", "after": "niwa, then a person", "untouched": "before"} {
		if got, err := os.ReadFile(filepath.Join(root, name)); err != nil || string(got) != want {
			t.Errorf("%s holds %q, %v; want %q", name, got, err, want)
		}
	}
	if _, err := os.Lstat(filepath.Join(root, "deleted")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a file something else deleted was written back: %v", err)
	}
	want := []string{`"after" (changed)`, `"over" (changed)`, `"deleted" (removed)`}
	if got := snap.changed(); !slices.Equal(got, want) {
		t.Errorf("changed = %v, want %v", got, want)
	}
}

// A folder niwa made goes only when nothing but niwa's own files was in it:
// one somebody added a file to stays, with that file alone, and is named.
func TestRetryWrites_UndoKeepsAFolderSomebodyAddedTo(t *testing.T) {
	root := t.TempDir()
	snap, err := takeRetrySnapshot(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	writes := &retryWrites{root: snap.root}
	for _, name := range []string{"shared", "own"} {
		file := filepath.Join(root, name, "deep", "niwa.txt")
		done := writes.begin(file)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("niwa"), 0o644); err != nil {
			t.Fatal(err)
		}
		done()
	}
	theirs := filepath.Join(root, "shared", "theirs.txt")
	if err := os.WriteFile(theirs, []byte("a person"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := writes.undo(); err != nil {
		t.Fatalf("undo: %v", err)
	}
	if got, err := os.ReadFile(theirs); err != nil || string(got) != "a person" {
		t.Errorf("the added file holds %q, %v", got, err)
	}
	for _, gone := range []string{filepath.Join("shared", "deep"), "own"} {
		if _, err := os.Lstat(filepath.Join(root, gone)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s, which only niwa wrote in, is still there: %v", gone, err)
		}
	}
	if got, want := snap.changed(), []string{`"shared" (added)`}; !slices.Equal(got, want) {
		t.Errorf("changed = %v, want %v", got, want)
	}
}

// Nothing is written or removed through a link put where a directory niwa
// wrote in was.
func TestRetryWrites_UndoFollowsNoLink(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	snap, err := takeRetrySnapshot(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	writes := &retryWrites{root: snap.root}
	done := writes.begin(filepath.Join(root, "dir", "file"))
	if err := os.WriteFile(filepath.Join(root, "dir", "file"), []byte("niwa"), 0o644); err != nil {
		t.Fatal(err)
	}
	done()
	if err := os.Rename(filepath.Join(root, "dir"), filepath.Join(outside, "dir")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "dir"), filepath.Join(root, "dir")); err != nil {
		t.Fatal(err)
	}
	if err := writes.undo(); err != nil {
		t.Fatalf("undo: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(outside, "dir", "file")); err != nil || string(got) != "niwa" {
		t.Errorf("the undo went through a link: %q, %v", got, err)
	}
	if got, want := snap.changed(), []string{`"dir" (changed)`}; !slices.Equal(got, want) {
		t.Errorf("changed = %v, want %v", got, want)
	}
}

// A path that can't be read is kept and named, never undone, whether it
// became so while niwa's step ran or after it.
func TestRetryWrites_KeepsWhatItCannotRead(t *testing.T) {
	skipAsRoot(t)
	for _, tc := range []struct {
		name  string
		after bool
	}{{"during the step", false}, {"after the step", true}} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			edited, added := filepath.Join(root, "edited"), filepath.Join(root, "added")
			if err := os.WriteFile(edited, []byte("before"), 0o600); err != nil {
				t.Fatal(err)
			}
			snap, err := takeRetrySnapshot(root, nil)
			if err != nil {
				t.Fatal(err)
			}
			writes := &retryWrites{root: snap.root}
			done := writes.begin(edited, added)
			for _, path := range []string{edited, added} {
				if err := os.WriteFile(path, []byte("now"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.after {
				done()
			}
			for _, path := range []string{edited, added} {
				if err := os.Chmod(path, 0); err != nil {
					t.Fatal(err)
				}
			}
			if !tc.after {
				done()
			}
			if err := writes.undo(); err != nil {
				t.Errorf("undo: %v", err)
			}
			want := []string{`"added" (added)`, `"edited" (can't be read)`}
			if got := snap.changed(); !slices.Equal(got, want) {
				t.Errorf("changed = %v, want %v", got, want)
			}
			for _, path := range []string{edited, added} {
				if err := os.Chmod(path, 0o600); err != nil {
					t.Fatal(err)
				}
				if got, err := os.ReadFile(path); err != nil || string(got) != "now" {
					t.Errorf("%s holds %q, %v", path, got, err)
				}
			}
		})
	}
}

// The error names the first paths and counts the rest.
func TestListKeptPaths(t *testing.T) {
	kept := make([]string, keptPathsNamed+3)
	for i := range kept {
		kept[i] = fmt.Sprintf("p%d", i)
	}
	if got, want := listKeptPaths(kept[:2]), "p0, p1"; got != want {
		t.Errorf("listKeptPaths = %q, want %q", got, want)
	}
	got := listKeptPaths(kept)
	if !strings.HasSuffix(got, fmt.Sprintf("p%d, and 3 more", keptPathsNamed-1)) {
		t.Errorf("listKeptPaths = %q", got)
	}
}

// A setup script's file outside the repository directories can't be told from
// anyone else's: a failure after the script leaves it there and names it.
func TestRetryRepo_KeepsAndNamesASetupScriptsFile(t *testing.T) {
	h := newSetupVerdictHarness(t, []string{"alpha", "beta"}, nil)
	instanceRoot := keptRetryInstance(t, h, "beta")
	h.applier.cloneRepo = func(_ context.Context, _, dir, _ string, _ *Reporter) (bool, error) {
		writeSetupScript(t, dir, "01-setup.sh", "#!/bin/sh\necho made > ../../from-script.txt\n")
		return true, os.MkdirAll(filepath.Join(dir, ".git"), 0o755)
	}
	h.applier.afterPipeline = func() error { return errRetryStep }

	_, err := h.applier.RetryRepo(context.Background(), h.cfg, h.niwaDir, instanceRoot, "beta", CreateOptions{})
	if !errors.Is(err, errRetryStep) {
		t.Fatalf("RetryRepo = %v, want the late failure\n%s", err, h.out.String())
	}
	if got, err := os.ReadFile(filepath.Join(instanceRoot, "from-script.txt")); err != nil || string(got) != "made\n" {
		t.Errorf("the script's file holds %q, %v", got, err)
	}
	if !strings.HasSuffix(err.Error(), `: "from-script.txt" (added)`) {
		t.Errorf("RetryRepo = %q, want it to name the script's file alone", err)
	}
}

// A folder niwa put where a file was, and somebody then added to, stays, and
// keeping it isn't an error.
func TestRetryWrites_UndoKeepsAFolderThatReplacedAFile(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "swapped")
	if err := os.WriteFile(path, []byte("before"), 0o644); err != nil {
		t.Fatal(err)
	}
	snap, err := takeRetrySnapshot(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	writes := &retryWrites{root: snap.root}
	done := writes.begin(path)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	done()
	theirs := filepath.Join(path, "theirs.txt")
	if err := os.WriteFile(theirs, []byte("a person"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writes.undo(); err != nil {
		t.Errorf("undo: %v", err)
	}
	if got, err := os.ReadFile(theirs); err != nil || string(got) != "a person" {
		t.Errorf("the added file holds %q, %v", got, err)
	}
	if got, want := snap.changed(), []string{`"swapped" (changed)`}; !slices.Equal(got, want) {
		t.Errorf("changed = %v, want %v", got, want)
	}
}

// A folder that can't be listed any more is named once.
func TestRetrySnapshot_NamesAnUnreadableFolderOnce(t *testing.T) {
	skipAsRoot(t)
	root := t.TempDir()
	dir := filepath.Join(root, "dir")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	snap, err := takeRetrySnapshot(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	if got, want := snap.changed(), []string{`"dir" (changed)`}; !slices.Equal(got, want) {
		t.Errorf("changed = %v, want %v", got, want)
	}
}

// The log holds no content a step left, since a step can leave a whole
// marketplace. The undo still tells what niwa left from an edit of the same
// length.
func TestRetryWrites_HoldsNoContentAStepLeft(t *testing.T) {
	root := t.TempDir()
	added, edited, theirs := filepath.Join(root, "added"), filepath.Join(root, "edited"), filepath.Join(root, "theirs")
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(edited, "before")
	writes := &retryWrites{root: root}
	done := writes.begin(added, edited, theirs)
	for _, path := range []string{added, edited, theirs} {
		write(path, "niwa's")
	}
	done()

	if len(writes.steps) != 1 || len(writes.steps[0]) != 3 {
		t.Fatalf("the log holds %+v, want one step of three paths", writes.steps)
	}
	for _, c := range writes.steps[0] {
		if c.after.data != nil {
			t.Errorf("the log holds the content the step left at %s", c.path)
		}
	}

	write(theirs, "theirs")
	if err := writes.undo(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(added); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the file the step added is still there: %v", err)
	}
	for path, want := range map[string]string{edited: "before", theirs: "theirs"} {
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Errorf("%s holds %q (%v), want %q", filepath.Base(path), got, err, want)
		}
	}
}
