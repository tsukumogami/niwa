package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/watch"
)

// newSessionPlaces lists what the session about to be staged at instancePath
// may read (watch.NewReadPlaces). store and pluginDir are a document
// session's, nil and "" for a review. search is the folder, relative to the
// instance, that a refused search is pointed to, "" for none.
func newSessionPlaces(ctx context.Context, root, instancePath, search string, sandbox bool, store *watch.KotoStore, pluginDir string) (*watch.ReadPlaces, error) {
	home, err := reviewHomeDir()
	if err != nil {
		return nil, fmt.Errorf("finding the home directory for the session's read places: %w", err)
	}
	in := watch.ReadPlacesInput{
		Instance: instancePath, WorkspaceRoot: root, Home: home,
		Sandbox: sandbox, Getenv: os.Getenv, Store: store, PluginDir: pluginDir,
	}
	if search != "" {
		in.Search = filepath.Join(instancePath, search)
	}
	if sandbox {
		in.GoDirs = goBuildDirsFunc(ctx)
	}
	return watch.NewReadPlaces(in)
}

// documentRepoFolder is the clone of repo in the instance, relative to it, or
// "" when no single folder there has that name.
func documentRepoFolder(instancePath, repo string) string {
	dir, err := findRepoDir(instancePath, repo)
	if err != nil {
		return ""
	}
	rel, err := filepath.Rel(instancePath, dir)
	if err != nil {
		return ""
	}
	return filepath.ToSlash(rel)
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
var sandboxMinClaudeVersion = [3]int{2, 1, 257}

// checkSandboxedHost refuses to start or wake a sandboxed session on a host
// where Claude Code wouldn't hold it to the sandbox niwa writes: the person's
// or the host's own settings open it, or the build is too old. It names the
// file and the key, never what the file holds.
func checkSandboxedHost(ctx context.Context) error {
	home, err := reviewHomeDir()
	if err != nil {
		return fmt.Errorf("finding your home directory, to read your Claude Code settings: %w", err)
	}
	if claudeconfig.IgnoredRelative(os.Getenv) {
		return errors.New("CLAUDE_CONFIG_DIR isn't an absolute path, so niwa can't tell which settings Claude Code reads. Set it to one, or unset it, then run the command again")
	}
	files := []string{filepath.Join(claudeconfig.Dir(home, os.Getenv), "settings.json")}
	for _, dir := range managedSettingsDirs {
		files = append(files, filepath.Join(dir, "managed-settings.json"))
		dropIns := filepath.Join(dir, "managed-settings.d")
		entries, err := os.ReadDir(dropIns)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%s can't be read, so niwa can't tell whether it lets commands out of the sandbox", dropIns)
		}
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".json") {
				files = append(files, filepath.Join(dropIns, e.Name()))
			}
		}
	}
	if err := watch.CheckOwnSandboxSettings(files...); err != nil {
		return err
	}
	bin, err := lookClaude()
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
