package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/provision"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// checkInstanceForSession refuses to start, wake or open a session in an instance
// whose root holds a link the session would load (watch.CheckSessionRoot), whose
// repositories store a login (removal.CheckStoredLogins), or where niwa can't
// tell (checkCloneRecords).
func checkInstanceForSession(ctx context.Context, instancePath string) error {
	if err := watch.CheckSessionRoot(instancePath); err != nil {
		return err
	}
	home, err := reviewHomeDir()
	if err != nil {
		return fmt.Errorf("finding the home directory to check for stored logins: %w", err)
	}
	reviewClone, readErr := recordedReviewClone(instancePath)
	err = removal.CheckStoredLogins(ctx, instancePath, reviewClone, home, os.Getenv("PATH"))
	none := errors.Is(err, removal.ErrNoRepository)
	if err != nil && !none {
		return err
	}
	return checkCloneRecords(instancePath, reviewClone, readErr, none)
}

// checkCloneRecords refuses an instance in which no login was found when niwa's
// own records don't bear that out: one of them can't be read, or one names a
// clone where none was found. The clone list is written by the create, the
// review-head record before a review's fetch. When only the pull request's clone
// is missing the refusal is a removal.ErrReviewFiles: a fetch brings it back.
func checkCloneRecords(instancePath, reviewClone string, readErr error, none bool) error {
	state, err := workspace.LoadState(instancePath)
	if err == nil && state.Repos == nil {
		err = errors.New("no list of clones")
	}
	if err != nil {
		return fmt.Errorf("%w: niwa's list of the clones in the instance, in .niwa/instance.json, is missing or can't be read, so niwa can't tell whether it checked them all", removal.ErrStoredLogin)
	}
	if readErr != nil {
		return readErr
	}
	if !none {
		return nil
	}
	for _, name := range slices.Sorted(maps.Keys(state.Repos)) {
		if state.Repos[name].Cloned {
			return fmt.Errorf("%w: niwa cloned %s into the instance and finds no git repository there now, so it can't tell whether a login is stored there", removal.ErrStoredLogin, name)
		}
	}
	if reviewClone == "" {
		return nil
	}
	// The fetch can leave the clone without its .git, and then it has no login.
	if info, err := os.Lstat(filepath.Join(instancePath, reviewClone)); err != nil || !info.IsDir() {
		return fmt.Errorf("%w: the pull request's clone, %s, isn't in the instance, so niwa can't tell whether a login is stored there", removal.ErrReviewFiles, reviewClone)
	}
	return nil
}

// recordedReviewClone is the pull request's clone in the instance, relative to
// it, or "" when niwa's review-head record names none. The record is written
// outside the instance before a review's fetch, and only then: a document
// session's instance has none, though its state carries the same review marker.
// With one that can't be read it is "", so every folder is judged, and the error
// is the refusal for when no login is found.
func recordedReviewClone(instancePath string) (string, error) {
	heads, unread := removalpass.LoadReviewHeads(filepath.Dir(instancePath), instancePath)
	if unread != "" {
		return "", fmt.Errorf("%w: niwa's record of the pull request heads it fetched into the instance can't be read, so niwa can't tell whether it checked every clone", removal.ErrStoredLogin)
	}
	if !slices.ContainsFunc(heads, func(h removal.ReviewHead) bool { return h.Repo == watch.DefaultCloneRelDir }) {
		return "", nil
	}
	return watch.DefaultCloneRelDir, nil
}

// newSessionPlaces lists what the session about to be staged at instancePath
// may read (watch.NewReadPlaces). store, pluginDir and plugin, its name, are a
// document session's, nil and "" for a review.
func newSessionPlaces(ctx context.Context, root, instancePath string, sandbox bool, store *watch.KotoStore, pluginDir, plugin string) (*watch.ReadPlaces, error) {
	home, err := reviewHomeDir()
	if err != nil {
		return nil, fmt.Errorf("finding the home directory for the session's read places: %w", err)
	}
	in := watch.ReadPlacesInput{
		Instance: instancePath, WorkspaceRoot: root, Home: home,
		Sandbox: sandbox, Getenv: os.Getenv, Store: store, PluginDir: pluginDir, Plugin: plugin,
	}
	var own []string
	if sandbox {
		in.GoDirs = goBuildDirsFunc(ctx)
		if own, err = ownEnvNames(); err != nil {
			return nil, err
		}
	}
	in.Withheld = namesWithheldFromCommands(append(os.Environ(), own...))
	return watch.NewReadPlaces(in)
}

// plainEnvName is what Claude Code's sandbox takes as a variable's name.
var plainEnvName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// namesWithheldFromCommands lists the variables a session's sandbox keeps from
// its commands besides the model credentials: the credential-shaped names in
// env, and three a session can be given whatever env holds.
func namesWithheldFromCommands(env []string) []string {
	names := append(withheldEnvNames(env), config.CallerKeyEnv,
		"CLAUDE_CODE_MESSAGING_TOKEN", "CLAUDE_CODE_SESSION_ACCESS_TOKEN")
	names = slices.DeleteFunc(names, func(n string) bool { return !plainEnvName.MatchString(n) })
	slices.Sort(names)
	return slices.Compact(names)
}

// goBuildDirsFunc is a seam so a test needs no go on the PATH.
var goBuildDirsFunc = goBuildDirs

// goBuildDirs asks go for its root, module cache and build cache. It runs at
// the top of the file system, where no go.mod can choose another toolchain.
// Without a go that answers there are none, and the session can't build Go.
func goBuildDirs(ctx context.Context) []string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "env", "-json", "GOROOT", "GOMODCACHE", "GOCACHE")
	cmd.Dir = "/"
	out, err := cmd.Output()
	var env struct{ GOROOT, GOMODCACHE, GOCACHE string }
	if err != nil || json.Unmarshal(out, &env) != nil {
		return nil
	}
	return []string{env.GOROOT, env.GOMODCACHE, env.GOCACHE}
}

var (
	// managedSettingsDirs are where Claude Code reads the host's managed
	// settings, on Linux and on macOS; a variable so a test can make them up.
	managedSettingsDirs = []string{"/etc/claude-code", "/Library/Application Support/ClaudeCode"}
	// checkSandboxedHostFunc is a seam: the test suite never asks claude.
	checkSandboxedHostFunc = checkSandboxedHost
)

// sandboxMinClaudeVersion is the first Claude Code build a sandboxed review is
// started with: an older one doesn't know every key its sandbox is written
// with, and drops what it doesn't know without a word.
var sandboxMinClaudeVersion = [3]int{2, 1, 290}

// ownEnvNames returns the names in the env of the person's Claude Code settings
// and the host's managed ones, and refuses settings that loosen what niwa holds
// a session to (watch.CheckOwnSandboxSettings). It names the file and the key,
// never what the file holds.
func ownEnvNames() ([]string, error) {
	home, err := reviewHomeDir()
	if err != nil {
		return nil, fmt.Errorf("finding your home directory, to read your Claude Code settings: %w", err)
	}
	if claudeconfig.IgnoredRelative(os.Getenv) {
		return nil, errors.New("CLAUDE_CONFIG_DIR isn't an absolute path, so niwa can't tell which settings Claude Code reads. Set it to one, or unset it, then run the command again")
	}
	person := filepath.Join(claudeconfig.Dir(home, os.Getenv), "settings.json")
	var managed []string
	for _, dir := range managedSettingsDirs {
		managed = append(managed, filepath.Join(dir, "managed-settings.json"))
		dropIns := filepath.Join(dir, "managed-settings.d")
		entries, err := os.ReadDir(dropIns)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%s can't be read, so niwa can't tell whether it loosens what niwa holds a session to", dropIns)
		}
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".json") {
				managed = append(managed, filepath.Join(dropIns, e.Name()))
			}
		}
	}
	return watch.CheckOwnSandboxSettings(person, managed...)
}

// checkSandboxedHost refuses to start or wake a sandboxed session on a host
// where Claude Code wouldn't hold it to the sandbox niwa writes: the person's
// or the host's own settings loosen it (ownEnvNames), or the build is too old.
func checkSandboxedHost(ctx context.Context) error {
	if _, err := ownEnvNames(); err != nil {
		return err
	}
	bin, err := provision.LookClaude()
	if err != nil {
		return errors.New("claude binary not found in PATH, so its version can't be read")
	}
	least := fmt.Sprintf("%d.%d.%d", sandboxMinClaudeVersion[0], sandboxMinClaudeVersion[1], sandboxMinClaudeVersion[2])
	out, err := retaskClaudeVersionFunc(ctx, bin)
	ver, ok := parseClaudeVersion(out)
	if err != nil || !ok {
		return fmt.Errorf("the Claude Code version can't be read from claude --version, and a sandboxed review needs %s or later", least)
	}
	if versionBefore(ver, sandboxMinClaudeVersion) {
		return fmt.Errorf("Claude Code %d.%d.%d is older than %s, which a sandboxed review needs. Update Claude Code, then run the command again", ver[0], ver[1], ver[2], least)
	}
	return nil
}

// errStagedEarlier is the refusal, in every command, of a session whose record
// holds no list of read places: nothing can hold it to one.
var errStagedEarlier = errors.New("an older niwa staged this session, and its settings aren't the ones this niwa requires")

// stagedEarlierText is errStagedEarlier with what to do about rec.
func stagedEarlierText(rec watch.StagedRecord) string {
	return errStagedEarlier.Error() + ". " + stagedEarlierAdvice(rec)
}

func stagedEarlierAdvice(rec watch.StagedRecord) string {
	if rec.IsDocument() {
		return discardDocumentAdvice(rec)
	}
	return discardDocumentAdvice(rec) + ". Once it's gone, " + freshReviewAfterDiscard
}

// sayStagedEarlier prints, once per review, that an older niwa staged rec, and
// returns the record with that noted. When the note can't be written the next
// pass prints the line again. The caller holds the instance's lock.
func sayStagedEarlier(out io.Writer, root string, rec watch.StagedRecord) watch.StagedRecord {
	if rec.ReadPlaces != nil || rec.StagedEarlierSaid {
		return rec
	}
	fmt.Fprintf(out, "niwa watch: kept %s (handle %s): %s\n", stagedLabel(rec), rec.Handle, stagedEarlierText(rec))
	said := rec
	said.StagedEarlierSaid = true
	if err := saveStagedRecordFunc(root, said); err != nil {
		return rec
	}
	return said
}
