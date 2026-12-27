package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tsukumogami/niwa/internal/authcheck"
	"github.com/tsukumogami/niwa/internal/claudetrust"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/shellword"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Claude Code won't start a background session in a git worktree unless its
// user configuration trusts that repository. A trusted workspace root, which is
// enough at the instance root, isn't enough there. retask and resume check
// before they stop or launch anything, and only for a start away from the
// instance root. Only a person, or the workspace's own trust_instances, grants
// the trust.

// claudeNotTrusted is how Claude Code says it won't start a session in a
// directory, and claudeSavedTask how it says it kept the message the session
// was to be started with.
const (
	claudeNotTrusted = "Workspace not trusted"
	claudeSavedTask  = "Your message is saved"
)

// checkStartDirTrust refuses dir, a directory in the instance at instancePath,
// when Claude Code's user configuration can be read and says it won't start a
// session there. One that can't be read doesn't refuse: then only Claude Code
// can tell.
func checkStartDirTrust(home, instancePath, dir string) error {
	env := claudetrust.EnvFor(home)
	var trusted, known bool
	if own := startDirTrustDirs(instancePath, dir); len(own) > 0 {
		trusted, known = claudetrust.IsTrustedItself(env, own...)
	} else {
		trusted, known = claudetrust.IsTrusted(env, dir)
	}
	if trusted || !known {
		return nil
	}
	return errors.New(startDirTrustRemedy(instancePath, dir))
}

// startDirTrustDirs are the directories whose own trust entry lets a session
// start in dir: dir, the top of its checkout, and the clone it belongs to.
// None means dir is in no repository.
func startDirTrustDirs(instancePath, dir string) []string {
	dirs := []string{dir}
	inRepo := false
	instance := workspace.CanonicalPath(instancePath)
	for d := workspace.CanonicalPath(dir); launchplan.WithinDir(instance, d) && d != instance; d = filepath.Dir(d) {
		if _, err := os.Lstat(filepath.Join(d, ".git")); err != nil {
			continue
		}
		inRepo = true
		dirs = append(dirs, d)
		if clone, _ := worktreeClone(d); clone != "" {
			dirs = append(dirs, clone)
		}
		break
	}
	for _, repo := range startDirRepos(instancePath, dir) {
		if clone := instanceClone(instancePath, repo); clone != "" {
			inRepo = true
			dirs = append(dirs, clone)
		}
	}
	if !inRepo {
		return nil
	}
	return dirs
}

// worktreeClone is the clone that the .git file in dir points to, "" when it
// points somewhere else. ok is false when dir has no .git file to read.
func worktreeClone(dir string) (clone string, ok bool) {
	data, err := readBoundedRegularFile(filepath.Join(dir, ".git"), 64<<10)
	if err != nil {
		return "", false
	}
	pointer := filepath.ToSlash(strings.TrimSpace(strings.TrimPrefix(string(data), "gitdir:")))
	clone, _, found := strings.Cut(pointer, "/.git/worktrees/")
	if !found {
		return "", true
	}
	if clone = filepath.FromSlash(clone); !filepath.IsAbs(clone) {
		clone = filepath.Join(dir, clone)
	}
	return clone, true
}

// instanceClone is repo's clone in the instance, or "".
func instanceClone(instancePath, repo string) string {
	if repo == "" {
		return ""
	}
	group, err := workspace.FindRepoGroup(instancePath, repo)
	if err != nil {
		return ""
	}
	return filepath.Join(instancePath, group, repo)
}

// startDirTrustRemedy says what a person can do so Claude Code starts in dir.
// trust_instances is offered only where niwa apply would trust what dir needs.
func startDirTrustRemedy(instancePath, dir string) string {
	remedy := fmt.Sprintf("open Claude Code once in %s and accept its trust prompt", dir)
	if applyTrustsStartDir(instancePath, dir) {
		remedy += ", or set [claude] trust_instances = true in the workspace configuration and run: cd " + shellword.Token(instancePath) + " && niwa apply"
	}
	return remedy
}

// applyTrustsStartDir reports whether niwa apply, with trust_instances on,
// writes an entry that covers dir: the instance root's for a directory in no
// repository, else the clone's, which niwa writes only for a repo of the
// workspace with Claude on. A workspace that keeps niwa out of Claude Code's
// user configuration can't turn trust_instances on.
func applyTrustsStartDir(instancePath, dir string) bool {
	layers, err := authcheck.LoadPolicyLayers(filepath.Dir(filepath.Clean(instancePath)))
	if err != nil {
		return false
	}
	cfg := layers.Config
	if layers.Overlay != nil {
		if cfg, err = workspace.MergeWorkspaceOverlay(cfg, layers.Overlay, layers.OverlayDir); err != nil {
			return false
		}
	}
	if cfg.LeavesUserConfig() {
		return false
	}
	if len(startDirTrustDirs(instancePath, dir)) == 0 {
		return true
	}
	for _, repo := range startDirRepos(instancePath, dir) {
		if instanceClone(instancePath, repo) != "" && workspace.AgentEnabled(cfg, repo, "claude") {
			return true
		}
	}
	return false
}
