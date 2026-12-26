package launchplan

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/tsukumogami/niwa/internal/authcheck"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/shellword"
	"github.com/tsukumogami/niwa/internal/workspace"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// Claude Code reads a session's hooks from the directory it starts in. The
// instance root has the ones the workspace configuration declares, a tool gate
// among them, and so do a repo's clone and a worktree niwa made. A worktree
// made another way has none, and neither does a plain folder. Where a session
// is continued is the session's own to shape, so retask and resume start one
// away from its instance root only where the declared PreToolUse hooks are in
// force.
//
// Two versions of them count: the current configuration's, and the one
// installed in the instance, in the repo's clone. The instance root runs the
// installed version until the instance is applied, so a worktree that matches
// it is gated as a wake at the root is, and niwa worktree apply writes the
// current one. A directory has to match one of the two in full.

// startHooksFileLimit is the most read of a settings file or a hook script.
const startHooksFileLimit = 16 << 20

// CheckStartDirHooks reports what keeps dir, a directory in the instance at
// instancePath, from having every PreToolUse hook declared for it, with what
// to do about it. Nil means they are all in force.
func CheckStartDirHooks(instancePath, dir string) error {
	root := filepath.Dir(filepath.Clean(instancePath))
	layers, err := authcheck.LoadPolicyLayers(root)
	if err != nil {
		return fmt.Errorf("the workspace configuration that says which hooks it needs can't be read: %w", err)
	}
	cfg := layers.Config
	if layers.Overlay != nil {
		if cfg, err = workspace.MergeWorkspaceOverlay(cfg, layers.Overlay, layers.OverlayDir); err != nil {
			return fmt.Errorf("the workspace configuration that says which hooks it needs can't be read: %w", err)
		}
	}
	configDir := filepath.Join(layers.WorkspaceRoot, workspace.StateDir)

	var entries []any
	read := false
	for _, repo := range startDirRepos(instancePath, dir) {
		declared, err := workspace.DeclaredPreToolUseHooks(cfg, configDir, repo)
		if err != nil {
			return err
		}
		if len(declared) == 0 {
			continue
		}
		if !read {
			entries, err = hookEntries(dir, "PreToolUse")
			if errors.Is(err, errLocalSettings) {
				return fmt.Errorf("%w; %s", err, startDirHooksRemedy(cfg, instancePath, dir, repo))
			}
			if err != nil {
				return err
			}
			read = true
		}
		problem := hooksProblem(instancePath, dir, declared, entries)
		if problem == "" {
			continue
		}
		if installed := installedHooks(instancePath, repo); len(installed) > 0 && hooksProblem(instancePath, dir, installed, entries) == "" {
			continue
		}
		return fmt.Errorf("%s; %s", problem, startDirHooksRemedy(cfg, instancePath, dir, repo))
	}
	return nil
}

// CheckStartHook reports what keeps dir, a directory in the instance at
// instancePath, from having the start hook niwa writes into a prepared
// instance, which falls back to link, with what to do about it. Nil means it's
// there. A library call asks this of the instance's root too.
func CheckStartHook(cfg *config.WorkspaceConfig, instancePath, dir, link string) error {
	repo := startDirRepos(instancePath, dir)[0]
	remedy := func() string {
		if workspace.CanonicalPath(dir) == workspace.CanonicalPath(instancePath) {
			return "install it with: cd " + shellword.Quote(instancePath) + " && niwa apply"
		}
		return startDirHooksRemedy(cfg, instancePath, dir, repo)
	}
	entries, err := hookEntries(dir, ResumedHookEvent)
	if errors.Is(err, errLocalSettings) {
		return fmt.Errorf("%w; %s", err, remedy())
	}
	if err != nil {
		return err
	}
	want, err := json.Marshal(workspace.ContextHook(link))
	if err != nil {
		return err
	}
	for _, e := range entries {
		if have, err := json.Marshal(e); err == nil && bytes.Equal(have, want) {
			return nil
		}
	}
	return fmt.Errorf("its settings don't have niwa's start hook; %s", remedy())
}

// startDirRepos names the repos whose hooks dir needs: the one its place in
// the instance gives, and the one its git pointer does, for a worktree made
// somewhere else. Both are asked since either can be shaped, and naming a
// second repo only adds hooks. One empty name means it is in no repo.
func startDirRepos(instancePath, dir string) []string {
	var repos []string
	add := func(name string) {
		if name == "" || name == "." || name == string(filepath.Separator) {
			return
		}
		for _, r := range repos {
			if r == name {
				return
			}
		}
		repos = append(repos, name)
	}

	instance, at := workspace.CanonicalPath(instancePath), workspace.CanonicalPath(dir)
	if rel, err := filepath.Rel(instance, at); err == nil {
		parts := strings.Split(filepath.ToSlash(rel), "/")
		switch {
		case len(parts) >= 3 && parts[0] == workspace.StateDir && parts[1] == "worktrees":
			// <instance>/.niwa/worktrees/<repo>-<worktree id>
			if i := strings.LastIndex(parts[2], "-"); i > 0 {
				add(parts[2][:i])
			}
		case len(parts) >= 2 && parts[0] != workspace.StateDir:
			// <instance>/<group>/<repo>, and what is inside it
			add(parts[1])
		}
	}
	for d := at; WithinDir(instance, d) && d != instance; d = filepath.Dir(d) {
		clone, ok := worktreeClone(d)
		if !ok {
			continue
		}
		if clone != "" {
			add(filepath.Base(clone))
		}
		break
	}
	if len(repos) == 0 {
		return []string{""}
	}
	return repos
}

// installedHooks returns the PreToolUse hooks niwa installed in repo's clone,
// each with the clone's script as its source. It returns none when the clone
// has none, or when one of them couldn't run there: an instance without
// working hooks is no measure of a directory that has none either.
//
// A session that runs in the clone itself is compared with itself, so there a
// changed script isn't told apart, only one that is missing, empty or not
// executable. The gate denies a session's writes to those files.
func installedHooks(instancePath, repo string) []workspace.DeclaredHook {
	clone := instanceClone(instancePath, repo)
	if clone == "" {
		return nil
	}
	entries, err := hookEntries(clone, "PreToolUse")
	if err != nil {
		return nil
	}
	var installed []workspace.DeclaredHook
	for _, e := range entries {
		entry, _ := e.(map[string]any)
		matcher, _ := entry["matcher"].(string)
		handlers, _ := entry["hooks"].([]any)
		for _, v := range handlers {
			handler, _ := v.(map[string]any)
			command, _ := handler["command"].(string)
			for _, d := range dirSpellings(instancePath, clone) {
				rel, ok := strings.CutPrefix(command, filepath.ToSlash(d)+"/")
				// niwa's copies, and not a hook the repo commits, carry
				// .local in their names.
				if !ok || path.Clean(rel) != rel || !strings.HasPrefix(rel, ".claude/hooks/") || !strings.Contains(path.Base(rel), ".local") {
					continue
				}
				h := workspace.DeclaredHook{Matcher: matcher, Installed: rel, Source: filepath.Join(clone, filepath.FromSlash(rel))}
				if data, err := ReadRegularFile(h.Source, startHooksFileLimit); err != nil || len(data) == 0 {
					return nil
				}
				if hooksProblem(instancePath, clone, []workspace.DeclaredHook{h}, entries) != "" {
					return nil
				}
				installed = append(installed, h)
				break
			}
		}
	}
	return installed
}

// errLocalSettings marks a settings.local.json that can't be read. niwa writes
// that file, so installing the hooks again replaces it; settings.json is the
// repo's own.
var errLocalSettings = errors.New("its settings can't be read")

// hookEntries reads the entries for an event of dir's two Claude Code
// settings files. A file that isn't there has none; one that can't be read,
// or that turns hooks off, is an error. The documents are read into maps,
// since encoding/json matches a struct's keys in any letter case and Claude
// Code doesn't.
func hookEntries(dir, event string) ([]any, error) {
	var entries []any
	for _, name := range []string{"settings.json", "settings.local.json"} {
		unreadable := errors.New("its settings can't be read")
		if name == "settings.local.json" {
			unreadable = errLocalSettings
		}
		path := filepath.Join(dir, ".claude", name)
		data, err := ReadRegularFile(path, startHooksFileLimit)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("%w: %w", unreadable, err)
		}
		var doc map[string]any
		if err := json.Unmarshal(data, &doc); err != nil {
			return nil, fmt.Errorf("%w: %s: %w", unreadable, path, err)
		}
		if off := doc["disableAllHooks"]; off != nil && off != false {
			return nil, fmt.Errorf("%s turns hooks off (disableAllHooks), which niwa never writes; take that key out", path)
		}
		hooks, _ := doc["hooks"].(map[string]any)
		list, _ := hooks[event].([]any)
		entries = append(entries, list...)
	}
	return entries, nil
}

// hooksProblem says which of hooks aren't in force in dir and why, or "" when
// all of them are.
func hooksProblem(instancePath, dir string, hooks []workspace.DeclaredHook, entries []any) string {
	var problems []string
	seen := map[workspace.DeclaredHook]bool{}
	for _, h := range hooks {
		if seen[h] {
			continue
		}
		seen[h] = true
		if p := hookProblem(instancePath, dir, h, entries); p != "" {
			problems = append(problems, p)
		}
	}
	return strings.Join(problems, "; ")
}

func hookProblem(instancePath, dir string, h workspace.DeclaredHook, entries []any) string {
	name := h.Installed
	if h.Matcher != "" {
		name += " for " + h.Matcher
	}
	if !registersHook(instancePath, dir, h, entries) {
		return "its settings have no PreToolUse hook " + name
	}
	script := filepath.Join(dir, filepath.FromSlash(h.Installed))
	installed, err := ReadRegularFile(script, startHooksFileLimit)
	if err != nil {
		return fmt.Sprintf("the script of its PreToolUse hook %s can't be read: %v", name, err)
	}
	if info, err := os.Stat(script); err != nil || info.Mode().Perm()&0o100 == 0 {
		return "the script of its PreToolUse hook " + name + " isn't executable"
	}
	source, err := ReadRegularFile(h.Source, startHooksFileLimit)
	if err != nil {
		return fmt.Sprintf("the workspace configuration's script for the PreToolUse hook %s can't be read: %v", name, err)
	}
	if !bytes.Equal(installed, source) {
		return "the script of its PreToolUse hook " + name + " isn't the one the workspace configuration has"
	}
	return ""
}

// registersHook reports whether entries run h's installed script in dir. The
// matcher has to be the declared one, and the entry and its handler hold
// nothing but what niwa writes: any other key could keep the hook from running
// or from refusing. The command is compared as text, since a shell runs it.
func registersHook(instancePath, dir string, h workspace.DeclaredHook, entries []any) bool {
	for _, e := range entries {
		entry, _ := e.(map[string]any)
		want := 1
		if h.Matcher != "" {
			want = 2
		}
		if matcher, _ := entry["matcher"].(string); len(entry) != want || matcher != h.Matcher {
			continue
		}
		handlers, _ := entry["hooks"].([]any)
		for _, v := range handlers {
			handler, _ := v.(map[string]any)
			if len(handler) != 2 || handler["type"] != "command" {
				continue
			}
			for _, d := range dirSpellings(instancePath, dir) {
				if handler["command"] == filepath.ToSlash(d)+"/"+h.Installed {
					return true
				}
			}
		}
	}
	return false
}

// dirSpellings is dir as a settings file niwa wrote may spell it: as given,
// with symlinks resolved, and as a path from instancePath.
func dirSpellings(instancePath, dir string) []string {
	dirs := []string{filepath.Clean(dir), workspace.CanonicalPath(dir)}
	if rel, err := filepath.Rel(workspace.CanonicalPath(instancePath), dirs[1]); err == nil {
		dirs = append(dirs, filepath.Join(instancePath, rel))
	}
	return dirs
}

// startDirHooksRemedy says what puts the hooks of repo in dir, when something
// does: a command as it can be pasted from anywhere, since the caller is
// usually in another instance.
func startDirHooksRemedy(cfg *config.WorkspaceConfig, instancePath, dir, repo string) string {
	if repo != "" && !workspace.AgentEnabled(cfg, repo, "claude") {
		return fmt.Sprintf("the workspace configuration turns Claude off for %s, so niwa installs no hooks there", repo)
	}
	inInstance := "cd " + shellword.Quote(instancePath) + " && "
	if id := worktreeSession(instancePath, dir); id != "" {
		return "install them with: " + inInstance + "niwa worktree apply " + id
	}
	if group, err := workspace.FindRepoGroup(instancePath, repo); err == nil &&
		workspace.CanonicalPath(filepath.Join(instancePath, group, repo)) == workspace.CanonicalPath(dir) {
		return "install them with: " + inInstance + "niwa apply"
	}
	return "niwa didn't make that directory and installs no hooks there"
}

// worktreeSession is the id of the live niwa worktree of the instance at
// instancePath whose folder is dir, "" when there is none. "niwa worktree"
// looks a path up the same way (resolveSessionIDByPath in internal/cli): the
// two have to agree on which worktrees are live.
func worktreeSession(instancePath, dir string) string {
	states, err := worktree.ListSessionLifecycleStates(filepath.Join(instancePath, workspace.StateDir, "sessions"))
	if err != nil {
		return ""
	}
	for _, st := range states {
		if st.WorktreePath == "" || st.Status == worktree.SessionStatusEnded || st.Status == worktree.SessionStatusAbandoned {
			continue
		}
		if workspace.CanonicalPath(st.WorktreePath) == workspace.CanonicalPath(dir) {
			return st.SessionID
		}
	}
	return ""
}
