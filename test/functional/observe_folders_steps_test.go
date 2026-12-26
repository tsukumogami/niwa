package functional

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"github.com/cucumber/godog"
)

// The steps of session-watcher-folders.feature: which folders the account's
// watcher works in when commands run with folders of their own.

func registerObserveFoldersSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^the niwa on PATH is release "([^"]*)"$`, theNiwaIsRelease)
	ctx.Step(`^commands run with temporary folders of their own$`, commandsRunWithTemporaryFolders)
	ctx.Step(`^commands run with the account's folders$`, commandsRunWithTheAccountsFolders)
	ctx.Step(`^this scenario runs only in hosted CI$`, thisScenarioRunsOnlyInHostedCI)
	ctx.Step(`^the temporary folders are gone$`, theTemporaryFoldersAreGone)
	ctx.Step(`^the running session watcher is remembered$`, theRunningWatcherIsRemembered)
	ctx.Step(`^the remembered session watcher is still running$`, theRememberedWatcherIsStillRunning)
	ctx.Step(`^the remembered session watcher has ended$`, theRememberedWatcherHasEnded)
	ctx.Step(`^the session watcher was given none of the temporary folders$`, theWatcherWasGivenNoTemporaryFolder)
	ctx.Step(`^the session watcher works in the temporary folders$`, theWatcherWorksInTheTemporaryFolders)
}

// releaseBuilds holds one niwa built per release version, shared by the
// scenarios: whether a running watcher is an older niwa's is read from the
// version a release build carries, which the suite's own binary has none of.
var releaseBuilds struct {
	sync.Mutex
	byVersion map[string]string
}

func buildRelease(version string) (string, error) {
	releaseBuilds.Lock()
	defer releaseBuilds.Unlock()
	if bin, ok := releaseBuilds.byVersion[version]; ok {
		return bin, nil
	}
	if processSandboxRoot == "" {
		return "", fmt.Errorf("the suite has no sandbox to build in")
	}
	bin := filepath.Join(processSandboxRoot, "release-"+version, "niwa")
	out, err := exec.Command("go", "build", "-tags", "niwa_functional",
		"-ldflags", "-X github.com/tsukumogami/niwa/internal/buildinfo.version="+version,
		"-o", bin, "../../cmd/niwa").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("building niwa %s: %w\n%s", version, err, out)
	}
	if releaseBuilds.byVersion == nil {
		releaseBuilds.byVersion = map[string]string{}
	}
	releaseBuilds.byVersion[version] = bin
	return bin, nil
}

// theNiwaIsRelease has the scenario's later commands run this niwa's code
// built as version.
func theNiwaIsRelease(ctx context.Context, version string) error {
	s := getState(ctx)
	bin, err := buildRelease(version)
	if err != nil {
		return err
	}
	s.binPath = bin
	return nil
}

var folderVariables = []string{"CLAUDE_CONFIG_DIR", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "TMPDIR"}

// temporaryFolders lies under the scenario's home, where the steps that write
// and read a file reach, and outside which checkRemovable removes nothing.
func temporaryFolders(s *testState) string { return filepath.Join(s.homeDir, "temporary-folders") }

// commandsRunWithTemporaryFolders is a program that runs niwa with a data
// folder of its own and leaves HOME alone.
func commandsRunWithTemporaryFolders(ctx context.Context) error {
	s, o, err := observeState(ctx)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(temporaryFolders(s), 0o700); err != nil {
		return err
	}
	if o.madeFolders == nil {
		o.madeFolders = map[string]string{}
	}
	for _, name := range folderVariables {
		if o.madeFolders[name] == "" {
			// Mkdir, not MkdirAll: a folder that was there already isn't
			// the scenario's to remove.
			dir := filepath.Join(temporaryFolders(s), name)
			if err := os.Mkdir(dir, 0o700); err != nil {
				return err
			}
			o.madeFolders[name] = dir
		}
		s.envOverrides[name] = o.madeFolders[name]
	}
	return nil
}

// thisScenarioRunsOnlyInHostedCI skips the scenario anywhere but in GitHub
// Actions. It goes first, before a step that writes anything.
func thisScenarioRunsOnlyInHostedCI(context.Context) error {
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		return skipBecause("this scenario runs only in hosted CI")
	}
	return nil
}

// theTemporaryFoldersAreGone removes the folders the scenario made for its
// commands, and nothing else.
func theTemporaryFoldersAreGone(ctx context.Context) error {
	s, o, err := observeState(ctx)
	if err != nil {
		return err
	}
	if len(o.madeFolders) == 0 {
		return fmt.Errorf("this scenario made no temporary folders")
	}
	for name, dir := range o.madeFolders {
		if err := checkRemovable(s.homeDir, dir); err != nil {
			return fmt.Errorf("%s: not removing %q: %w", name, dir, err)
		}
		if err := os.RemoveAll(dir); err != nil {
			return err
		}
		delete(o.madeFolders, name)
	}
	return nil
}

// checkRemovable refuses dir unless it is a real directory inside home, with
// no symbolic link in place of it or on the way to it.
func checkRemovable(home, dir string) error {
	if home == "" || dir == "" {
		return fmt.Errorf("the path is empty")
	}
	if !filepath.IsAbs(home) || !filepath.IsAbs(dir) {
		return fmt.Errorf("the path isn't absolute")
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("it is a symbolic link or no directory (%s)", info.Mode().Type())
	}
	realHome, err := filepath.EvalSymlinks(home)
	if err != nil {
		return err
	}
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	in, err := filepath.Rel(home, dir)
	if err != nil {
		return err
	}
	if in == "." || !filepath.IsLocal(in) || realDir != filepath.Join(realHome, in) {
		return fmt.Errorf("it isn't inside the scenario's home %s", home)
	}
	return nil
}

func commandsRunWithTheAccountsFolders(ctx context.Context) error {
	s := getState(ctx)
	for _, name := range folderVariables {
		delete(s.envOverrides, name)
	}
	return nil
}

// theOneWatcher is the pid of the scenario's one running watcher.
func theOneWatcher(s *testState) (int, error) {
	pids := scenarioWatchers(s)
	if len(pids) != 1 {
		return 0, fmt.Errorf("%d session watchers run (%v), want one", len(pids), pids)
	}
	return pids[0], nil
}

func theRunningWatcherIsRemembered(ctx context.Context) error {
	s, o, err := observeState(ctx)
	if err != nil {
		return err
	}
	o.rememberedWatcher, err = theOneWatcher(s)
	return err
}

func theRememberedWatcherIsStillRunning(ctx context.Context) error {
	s, o, err := observeState(ctx)
	if err != nil {
		return err
	}
	pid, err := theOneWatcher(s)
	if err == nil && pid != o.rememberedWatcher {
		err = fmt.Errorf("the running session watcher is process %d, not %d", pid, o.rememberedWatcher)
	}
	return err
}

func theRememberedWatcherHasEnded(ctx context.Context) error {
	s, o, err := observeState(ctx)
	if err != nil {
		return err
	}
	pid, err := theOneWatcher(s)
	if err == nil && pid == o.rememberedWatcher {
		err = fmt.Errorf("session watcher %d is still the one running", pid)
	}
	return err
}

// watcherEnvironment is the running watcher's environment as one text, each
// variable after a line break or a space.
func watcherEnvironment(ctx context.Context) (*testState, string, error) {
	s, _, err := observeState(ctx)
	if err != nil {
		return nil, "", err
	}
	pid, err := theOneWatcher(s)
	if err != nil {
		return nil, "", err
	}
	var env string
	if runtime.GOOS == "linux" {
		data, err := os.ReadFile(fmt.Sprintf("/proc/%d/environ", pid))
		if err != nil {
			return nil, "", err
		}
		env = "\n" + strings.ReplaceAll(string(data), "\x00", "\n")
	} else {
		out, err := exec.Command("ps", "eww", "-o", "command=", "-p", strconv.Itoa(pid)).Output()
		if err != nil {
			return nil, "", fmt.Errorf("reading the watcher's environment: %w", err)
		}
		env = string(out)
	}
	if !strings.Contains(env, "HOME="+s.homeDir) {
		return nil, "", fmt.Errorf("the watcher's environment doesn't read: no HOME in it")
	}
	return s, env, nil
}

func theWatcherWasGivenNoTemporaryFolder(ctx context.Context) error {
	s, env, err := watcherEnvironment(ctx)
	if err != nil {
		return err
	}
	for _, dir := range []string{temporaryFolders(s), "TMPDIR=" + s.tmpDir} {
		if strings.Contains(env, dir) {
			return fmt.Errorf("the session watcher was given %s", dir)
		}
	}
	return nil
}

func theWatcherWorksInTheTemporaryFolders(ctx context.Context) error {
	s, env, err := watcherEnvironment(ctx)
	if err != nil {
		return err
	}
	for _, name := range folderVariables {
		has := strings.Contains(env, name+"="+filepath.Join(temporaryFolders(s), name))
		if want := name != "TMPDIR"; has != want {
			return fmt.Errorf("the session watcher having the command's %s is %v, want %v", name, has, want)
		}
	}
	return nil
}
