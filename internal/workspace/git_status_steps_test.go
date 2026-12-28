//go:build unix

package workspace

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/gitexclude"
	"github.com/tsukumogami/niwa/internal/github"
)

// stepsValue is the made-up value the workspace below hands out.
const stepsValue = "made-up-value-one"

// stepsTOML gives its one repository every kind of file niwa writes into one:
// the generated agent configuration, the settings, an env file with a name of
// the user's own, and a distributed file.
const stepsTOML = `
[workspace]
name = "work"
env_output = "app.env"

[[sources]]
org = "testorg"

[groups.tools]
visibility = "public"

[vault.provider]
kind = "fake"

[vault.provider.values]
API_TOKEN = "` + stepsValue + `"

[env.secrets]
API_TOKEN = "vault://API_TOKEN"

[claude.env]
promote = ["API_TOKEN"]

[mcp.servers.probe]
command = "true"
env = { TOKEN = "vault://API_TOKEN", PLAIN = "` + stepsValue + `" }

[files]
"files/notes" = "sub/notes"
`

// stepsFiles are the files of stepsTOML in the order niwa writes them into a
// clone, and worktreeStepsFiles in the order it writes them into a worktree.
var (
	stepsFiles         = []string{".codex/config.toml", ".claude/settings.local.json", "app.env", "sub/notes.local"}
	worktreeStepsFiles = []string{".codex/config.toml", ".claude/settings.local.json", "sub/notes.local", "app.env"}
)

func stepsFilesOf(how string) []string {
	if how == "worktree" {
		return worktreeStepsFiles
	}
	return stepsFiles
}

type stepsWorkspace struct {
	t                              *testing.T
	root, niwaDir, instance, clone string
	out                            bytes.Buffer
	// watch has every step looked at. A clone git can't write to, or can't be
	// told to ignore files in, is no case for it.
	watch bool
}

func newStepsWorkspace(t *testing.T, root, toml string) *stepsWorkspace {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("CODEX_HOME", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("XDG_CONFIG_HOME", "")
	withFakeVaultBackend(t)
	w := &stepsWorkspace{t: t, root: root, niwaDir: filepath.Join(root, ".niwa"), instance: filepath.Join(root, "work"), watch: true}
	w.clone = filepath.Join(w.instance, "tools", "app")
	w.write(filepath.Join(w.niwaDir, "workspace.toml"), toml)
	w.write(filepath.Join(w.niwaDir, "files", "notes"), stepsValue+"\n")
	return w
}

func (w *stepsWorkspace) write(path, body string) {
	w.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

func (w *stepsWorkspace) config() *config.WorkspaceConfig {
	w.t.Helper()
	loaded, err := config.Load(filepath.Join(w.niwaDir, "workspace.toml"))
	if err != nil {
		w.t.Fatal(err)
	}
	return loaded.Config
}

// stepsWatch looks at the repository after each step that writes into it.
type stepsWatch struct {
	Materializer
	after func(step string)
}

func (s stepsWatch) Materialize(ctx *MaterializeContext) ([]string, error) {
	written, err := s.Materializer.Materialize(ctx)
	s.after(s.Name())
	return written, err
}

func (w *stepsWorkspace) applier() *Applier {
	a := NewApplier(&mockGitHubClient{repos: map[string][]github.Repo{
		"testorg": {{Name: "app", Visibility: "public", SSHURL: "git@github.invalid:testorg/app.git"}},
	}})
	a.Cloner = &Cloner{}
	a.NoPull = true
	w.out.Reset()
	a.Reporter = NewReporterWithTTY(&w.out, false)
	for i, m := range a.Materializers {
		if !w.watch {
			break
		}
		a.Materializers[i] = stepsWatch{m, func(step string) { w.wantNothingToAdd("after the step "+step, w.clone) }}
	}
	return a
}

func (w *stepsWorkspace) create() error {
	_, err := w.applier().Create(context.Background(), w.config(), w.niwaDir, w.root, "work")
	return err
}

func (w *stepsWorkspace) apply() error {
	return w.applier().Apply(context.Background(), w.config(), w.niwaDir, w.instance)
}

// addWorktree makes a worktree of the clone the way niwa does: the git
// worktree, then the call that covers it.
func (w *stepsWorkspace) addWorktree() string {
	w.t.Helper()
	wt := filepath.Join(w.instance, ".niwa", "worktrees", "app-1")
	runGitWT(w.t, w.clone, "worktree", "add", "-q", "-b", "side", wt)
	if err := gitexclude.EnsureRepoExclude(w.t.Context(), wt); err != nil {
		w.t.Fatal(err)
	}
	return wt
}

func (w *stepsWorkspace) fillWorktree(wt string) error {
	_, err := ApplyToWorktree(w.config(), w.niwaDir, w.instance, wt, "tools", "app", "p", "side", WorktreeApplyOptions{Stderr: &w.out})
	return err
}

// gitWouldAdd asks git what `git add -A` would take in dir.
func gitWouldAdd(t *testing.T, dir string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", dir, "add", "-A", "--dry-run").CombinedOutput()
	if err != nil {
		t.Fatalf("git add --dry-run in %s: %v\n%s", dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (w *stepsWorkspace) wantNothingToAdd(when string, dirs ...string) {
	w.t.Helper()
	for _, dir := range dirs {
		if got := gitWouldAdd(w.t, dir); got != "" {
			w.t.Errorf("%s, git add -A in %s would take:\n%s", when, dir, got)
		}
	}
}

// block puts an empty folder, which git doesn't see, where niwa writes file,
// so the write fails. The function it returns takes the folder away.
func (w *stepsWorkspace) block(dir, file string) func() {
	w.t.Helper()
	path := filepath.Join(dir, file)
	if err := os.RemoveAll(path); err != nil {
		w.t.Fatal(err)
	}
	if err := os.MkdirAll(path, 0o755); err != nil {
		w.t.Fatal(err)
	}
	return func() {
		if err := os.RemoveAll(path); err != nil {
			w.t.Fatal(err)
		}
	}
}

// wantValue fails unless file holds the value, so that a test which finds
// nothing to add has looked at something.
func (w *stepsWorkspace) wantValue(dir, file string) {
	w.t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, file))
	if err != nil || !strings.Contains(string(data), stepsValue) {
		w.t.Errorf("%s in %s doesn't hold the value: %v", file, dir, err)
	}
}

// Whichever write a run fails at, git has nothing of niwa's to add: in a
// folder that was there before the create, in a repository an apply meets for
// the first time, in one it already knows, and in a worktree. The same holds
// when the run fails again, and when it then works.
func TestAFailedRunLeavesGitNothingToAdd(t *testing.T) {
	for _, how := range []string{"create", "apply to a new repository", "apply", "worktree"} {
		files := stepsFilesOf(how)
		for i, file := range files[1:] {
			t.Run(how+" fails at "+strings.ReplaceAll(file, "/", "_"), func(t *testing.T) {
				w := newStepsWorkspace(t, t.TempDir(), stepsTOML)
				initGitRepo(t, w.clone)
				run, dir := w.create, w.clone
				if how != "create" {
					if err := w.create(); err != nil {
						t.Fatal(err)
					}
					run = w.apply
				}
				switch how {
				case "apply to a new repository":
					if err := os.RemoveAll(w.clone); err != nil {
						t.Fatal(err)
					}
					initGitRepo(t, w.clone)
				case "worktree":
					dir = w.addWorktree()
					w.wantNothingToAdd("with the worktree made and not filled", w.clone, dir)
					run = func() error { return w.fillWorktree(dir) }
				}
				unblock := w.block(dir, file)
				for _, when := range []string{"after the failure", "after failing again"} {
					if err := run(); err == nil {
						t.Fatal("the run didn't fail")
					}
					w.wantValue(dir, files[i])
					w.wantNothingToAdd(when, w.clone, dir)
				}
				unblock()
				if err := run(); err != nil {
					t.Fatal(err)
				}
				for _, f := range files {
					w.wantValue(dir, f)
				}
				w.wantNothingToAdd("after a run that worked", w.clone, dir)
			})
		}
	}
}

// A retry of a repository whose clone failed covers it like a first create
// does, looked at after each step.
func TestARetriedRepositoryLeavesGitNothingToAdd(t *testing.T) {
	w := newStepsWorkspace(t, t.TempDir(), stepsTOML)
	a := w.applier()
	a.cloneRepo = func(context.Context, string, string, string, *Reporter) (bool, error) {
		return false, errors.New("no network")
	}
	outcome, err := a.CreateWith(context.Background(), w.config(), w.niwaDir, w.root, "work", CreateOptions{KeepGoing: true})
	if err != nil || len(outcome.Failed) != 1 {
		t.Fatalf("create = %+v, %v; want one failed repository", outcome.Failed, err)
	}
	a = w.applier()
	a.cloneRepo = func(_ context.Context, _, dir, _ string, _ *Reporter) (bool, error) {
		initGitRepo(t, dir)
		return true, nil
	}
	if _, err := a.RetryRepo(context.Background(), w.config(), w.niwaDir, w.instance, "app", CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, f := range stepsFiles {
		w.wantValue(w.clone, f)
	}
	w.wantNothingToAdd("after the retry", w.clone)
}

// stepsChild names the workspace a child process of the test below works in.
const stepsChild = "GIT_STATUS_STEPS_CHILD"

// A run that is killed while it writes leaves git nothing to add. The run is a
// process of its own. A named pipe stands where the next file goes, so the run
// waits there, with the file before it written, until it is killed.
func TestAKilledRunLeavesGitNothingToAdd(t *testing.T) {
	if root := os.Getenv(stepsChild); root != "" {
		w := newStepsWorkspace(t, root, stepsTOML)
		// A git of the child's could outlive it and hold the index.
		w.watch = false
		var err error
		if wt := filepath.Join(w.instance, ".niwa", "worktrees", "app-1"); dirExists(wt) {
			err = w.fillWorktree(wt)
		} else {
			err = w.create()
		}
		t.Fatalf("the run ended by itself: %v", err)
	}
	for _, how := range []string{"create", "worktree"} {
		files := stepsFilesOf(how)
		for i, file := range files[1:] {
			t.Run(how+" killed before "+strings.ReplaceAll(file, "/", "_"), func(t *testing.T) {
				w := newStepsWorkspace(t, t.TempDir(), stepsTOML)
				initGitRepo(t, w.clone)
				dir := w.clone
				if how == "worktree" {
					if err := w.create(); err != nil {
						t.Fatal(err)
					}
					dir = w.addWorktree()
				}
				pipe := filepath.Join(dir, file)
				if err := os.MkdirAll(filepath.Dir(pipe), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := syscall.Mkfifo(pipe, 0o600); err != nil {
					t.Fatal(err)
				}

				child := exec.Command(os.Args[0], "-test.run=^TestAKilledRunLeavesGitNothingToAdd$")
				child.Env = append(os.Environ(), stepsChild+"="+w.root)
				var out bytes.Buffer
				child.Stdout, child.Stderr = &out, &out
				if err := child.Start(); err != nil {
					t.Fatal(err)
				}
				ended := make(chan error, 1)
				go func() { ended <- child.Wait() }()
				written := filepath.Join(dir, files[i])
				for deadline := time.Now().Add(time.Minute); ; time.Sleep(5 * time.Millisecond) {
					data, _ := os.ReadFile(written)
					if strings.Contains(string(data), stepsValue) {
						break
					}
					select {
					case err := <-ended:
						t.Fatalf("the run ended before it wrote %s: %v\n%s", files[i], err, &out)
					default:
					}
					if time.Now().After(deadline) {
						_ = child.Process.Kill()
						t.Fatalf("the run never wrote %s", files[i])
					}
				}
				if err := child.Process.Kill(); err != nil {
					t.Fatal(err)
				}
				<-ended
				w.wantNothingToAdd("after the kill", w.clone, dir)

				// The next run isn't held up by anything the killed one left.
				if err := os.Remove(pipe); err != nil {
					t.Fatal(err)
				}
				run := w.create
				if how == "worktree" {
					run = func() error { return w.fillWorktree(dir) }
				}
				if err := run(); err != nil {
					t.Fatal(err)
				}
				w.wantNothingToAdd("after the next run", w.clone, dir)
			})
		}
	}
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// closeInfo makes the clone's .git/info a folder nothing can be written to,
// with no exclude file in it.
func (w *stepsWorkspace) closeInfo() {
	w.t.Helper()
	w.watch = false
	if os.Geteuid() == 0 {
		w.t.Skip("root writes to read-only directories")
	}
	info := filepath.Join(w.clone, ".git", "info")
	if err := os.RemoveAll(info); err != nil {
		w.t.Fatal(err)
	}
	if err := os.MkdirAll(info, 0o555); err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() { _ = os.Chmod(info, 0o755) })
}

// Where git can't be told to ignore a file that would hold a value, niwa stops
// before it writes the file and says which one and why, without the value.
func TestAnUncoverableRepositoryGetsNoValue(t *testing.T) {
	const head = "[workspace]\nname = \"work\"\n[[sources]]\norg = \"testorg\"\n[groups.tools]\nvisibility = \"public\"\n"
	for file, toml := range map[string]string{
		".codex/config.toml":          stepsTOML,
		".claude/settings.local.json": head + "[claude.env.vars]\nTOKEN = \"" + stepsValue + "\"\n",
		".local.env":                  head + "[env.vars]\nTOKEN = \"" + stepsValue + "\"\n",
		".claude/settings.local.json with a secret setting": "[vault.provider]\nkind = \"fake\"\n[vault.provider.values]\nMODE = \"ask\"\n" + head + "[claude.settings]\npermissions = \"vault://MODE\"\n",
		"sub/notes": head + "[files]\n\"files/notes\" = \"sub/notes\"\n",
	} {
		t.Run(strings.ReplaceAll(file, "/", "_"), func(t *testing.T) {
			w := newStepsWorkspace(t, t.TempDir(), toml)
			initGitRepo(t, w.clone)
			w.closeInfo()
			err := w.create()
			file, secretSetting := strings.CutSuffix(file, " with a secret setting")
			if err == nil {
				t.Fatal("the create went through")
			}
			for _, want := range []string{file, filepath.Join(".git", "info", "exclude"), "permission denied"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q doesn't name %q", err, want)
				}
			}
			if strings.Contains(err.Error()+w.out.String(), stepsValue) {
				t.Errorf("the value is in the message: %v\n%s", err, &w.out)
			}
			if _, statErr := os.Stat(filepath.Join(w.clone, file)); secretSetting && statErr == nil {
				t.Errorf("%s was written", file)
			}
			for _, f := range append(slices.Clone(stepsFiles), ".local.env") {
				if data, _ := os.ReadFile(filepath.Join(w.clone, f)); strings.Contains(string(data), stepsValue) {
					t.Errorf("%s was written", f)
				}
			}
		})
	}
}

// With no value to write, the same repository is no reason to stop: the run
// warns and goes on, for a clone and for a worktree.
func TestAnUncoverableRepositoryWithoutValuesOnlyWarns(t *testing.T) {
	w := newStepsWorkspace(t, t.TempDir(), `
[workspace]
name = "work"

[[sources]]
org = "testorg"

[groups.tools]
visibility = "public"

[claude.settings]
permissions = "bypass"
`)
	initGitRepo(t, w.clone)
	w.closeInfo()
	if err := w.create(); err != nil {
		t.Fatalf("create: %v", err)
	}
	const warning = "git can't be told to ignore niwa's files"
	if !strings.Contains(w.out.String(), warning) {
		t.Errorf("no warning in:\n%s", &w.out)
	}
	if _, err := os.Stat(filepath.Join(w.clone, ".claude", "settings.local.json")); err != nil {
		t.Errorf("the settings weren't written: %v", err)
	}

	wt := filepath.Join(w.instance, ".niwa", "worktrees", "app-1")
	runGitWT(t, w.clone, "worktree", "add", "-q", "-b", "side", wt)
	w.out.Reset()
	if err := w.fillWorktree(wt); err != nil {
		t.Fatalf("filling the worktree: %v", err)
	}
	if !strings.Contains(w.out.String(), warning) {
		t.Errorf("no warning for the worktree in:\n%s", &w.out)
	}
}

// A clone whose git folder has become read-only keeps working, values
// included, since niwa's block there already has everything.
func TestAReadOnlyCoveredRepositoryKeepsWorking(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes to read-only directories")
	}
	for _, name := range []string{"app.env", "my app.env"} {
		t.Run(name, func(t *testing.T) {
			w := newStepsWorkspace(t, t.TempDir(), strings.Replace(stepsTOML, `"app.env"`, `"`+name+`"`, 1))
			initGitRepo(t, w.clone)
			if err := w.create(); err != nil {
				t.Fatal(err)
			}
			// The line as every niwa so far has written it: the name itself.
			exclude := filepath.Join(w.clone, ".git", "info", "exclude")
			data, err := os.ReadFile(exclude)
			if err != nil {
				t.Fatal(err)
			}
			data = []byte(strings.ReplaceAll(string(data), `\ `, " "))
			if !strings.Contains(string(data), "\n"+name+"\n") {
				t.Fatalf("no line %q in:\n%s", name, data)
			}
			if err := os.WriteFile(exclude, data, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(exclude, 0o444); err != nil {
				t.Fatal(err)
			}
			for _, dir := range []string{filepath.Dir(exclude), filepath.Join(w.clone, ".git")} {
				if err := os.Chmod(dir, 0o555); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
			}
			w.watch = false
			if err := w.apply(); err != nil {
				t.Fatalf("apply: %v\n%s", err, &w.out)
			}
			for _, f := range stepsFiles {
				if f == "app.env" {
					f = name
				}
				w.wantValue(w.clone, f)
			}
		})
	}
}

// An instance that lies inside another repository keeps its own settings and
// agent configuration out of that one too.
func TestAnInstanceInsideARepositoryKeepsItsSettingsOut(t *testing.T) {
	w := newStepsWorkspace(t, t.TempDir(), stepsTOML)
	initGitRepo(t, w.instance)
	initGitRepo(t, w.clone)
	if err := w.create(); err != nil {
		t.Fatal(err)
	}
	w.wantValue(w.instance, ".claude/settings.json")
	added := gitWouldAdd(t, w.instance)
	if !strings.Contains(added, ".gitignore") {
		t.Fatalf("git add in the instance shows nothing of niwa's: %s", added)
	}
	for _, file := range []string{".claude/settings.json", ".mcp.json", ".codex/"} {
		if strings.Contains(added, "'"+file) {
			t.Errorf("git add -A in the instance would take %s:\n%s", file, added)
		}
	}
}

// Every repository has niwa's block before the first one is written into, and
// a worktree has it, the rules file included, before its content comes.
func TestTheEntriesComeBeforeTheFirstFile(t *testing.T) {
	// Without the servers: the generated agent configuration comes first and
	// makes the entries of every repository itself.
	head, tail, _ := strings.Cut(stepsTOML, "[mcp.servers.probe]")
	_, tail, _ = strings.Cut(tail, "[files]")
	w := newStepsWorkspace(t, t.TempDir(), head+"[files]"+tail)
	other := filepath.Join(w.instance, "tools", "other")
	initGitRepo(t, w.clone)
	initGitRepo(t, other)
	exclude := func(clone string) string {
		data, err := os.ReadFile(filepath.Join(clone, ".git", "info", "exclude"))
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		return string(data)
	}
	a := w.applier()
	a.GitHubClient = &mockGitHubClient{repos: map[string][]github.Repo{"testorg": {
		{Name: "app", Visibility: "public", SSHURL: "git@github.invalid:testorg/app.git"},
		{Name: "other", Visibility: "public", SSHURL: "git@github.invalid:testorg/other.git"},
	}}}
	looked := false
	a.Materializers[0] = stepsWatch{a.Materializers[0], func(string) {
		if looked {
			return
		}
		looked = true
		for _, clone := range []string{w.clone, other} {
			if !strings.Contains(exclude(clone), "*.local*") {
				t.Errorf("%s has no block at the first step", clone)
			}
		}
	}}
	if _, err := a.Create(context.Background(), w.config(), w.niwaDir, w.root, "work"); err != nil {
		t.Fatal(err)
	}
	if !looked {
		t.Fatal("no step ran")
	}

	wt := w.addWorktree()
	defer w.block(wt, worktreeRulesFile)()
	if strings.Contains(exclude(w.clone), worktreeRulesFile) {
		t.Fatal("the rules file is in the block before the worktree is filled")
	}
	if err := w.fillWorktree(wt); err == nil {
		t.Fatal("filling the worktree didn't fail")
	}
	if !strings.Contains(exclude(w.clone), worktreeRulesFile) {
		t.Error("the worktree's rules file has no entry after a fill that failed")
	}
}

// However an env file's name is written, git doesn't see the file, in the clone
// and in a worktree.
func TestEnvFileNamesOfAnyKindStayOut(t *testing.T) {
	for _, name := range []string{"./secrets.env", "config//secrets.env", "[id].env", "#secrets.env", "secrets.env "} {
		t.Run(name, func(t *testing.T) {
			w := newStepsWorkspace(t, t.TempDir(), strings.Replace(stepsTOML, `"app.env"`, `"`+name+`"`, 1))
			initGitRepo(t, w.clone)
			if err := w.create(); err != nil {
				t.Fatal(err)
			}
			wt := w.addWorktree()
			if err := w.fillWorktree(wt); err != nil {
				t.Fatal(err)
			}
			for _, dir := range []string{w.clone, wt} {
				w.wantValue(dir, name)
			}
			if err := w.apply(); err != nil {
				t.Fatal(err)
			}
			w.wantNothingToAdd("after create, worktree and apply", w.clone, wt)
		})
	}
}
