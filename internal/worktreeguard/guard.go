// Package worktreeguard decides whether a tool call from a session launched
// at a niwa instance root or workspace root should be refused because it
// tries to build a checkout of a guarded repo a way niwa doesn't track:
// EnterWorktree with a model-supplied path, a hand-run `git worktree add`, or
// a new clone of one of the instance's repos (`git clone` of its directory
// or remote, `gh repo clone` of its remote). The refusal tells the agent the
// form that works instead, and to report the refusal to whoever dispatched it
// rather than look for another route. The refusals for a hand-run worktree and
// for a clone also name the one copy that is allowed, a git archive export for
// tests or a build, and give its command.
//
// The guard steers agents; it is not a security boundary. It reads simple
// commands only (see splitSimpleCommands), and the WorktreeCreate hook stays
// the enforcement for the EnterWorktree route.
//
// Decide is pure apart from the path resolver its caller injects, so the
// hook command that wraps it stays cheap on every Bash call: this package
// starts no process and opens no connection.
package worktreeguard

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
)

// Tool names the guard inspects.
const (
	toolBash          = "Bash"
	toolEnterWorktree = "EnterWorktree"
)

// Payload is the part of a PreToolUse hook payload the guard reads.
type Payload struct {
	ToolName  string          `json:"tool_name"`
	ToolInput json.RawMessage `json:"tool_input"`
	Cwd       string          `json:"cwd"`
}

// Scope is what the caller resolved about where the session is.
type Scope struct {
	// InstanceRoot is the instance the session acts in, or "" when none
	// resolved (a workspace-root session that hasn't moved into one).
	InstanceRoot string
	// WorktreesDir is the instance's niwa worktree directory, symlink-resolved.
	WorktreesDir string
	// Repos names the instance's repos, for the refusal text.
	Repos []string
	// Guarded holds the instance's repo clones with their remotes, for the
	// clone check. Empty when no instance resolved, and for any call that
	// isn't a Bash command mentioning "clone" (the CLI only reads it then).
	Guarded []GuardedRepo
	// Instances names the workspace's instances, for the refusal text when no
	// instance resolved.
	Instances []string
	// OptedOut is set when the instance was created with
	// --no-worktree-delegation; the guard then allows every call.
	OptedOut bool
}

// Decision is the guard's answer. Reason is set when Allow is false.
type Decision struct {
	Allow  bool
	Reason string
}

// PathResolver resolves symlinks in an absolute, cleaned path. It errors when
// the path doesn't exist.
type PathResolver func(string) (string, error)

// Decide judges one tool call.
func Decide(p Payload, s Scope, resolve PathResolver) Decision {
	if s.OptedOut {
		return Decision{Allow: true}
	}
	switch p.ToolName {
	case toolBash:
		var in struct {
			Command string `json:"command"`
		}
		if err := json.Unmarshal(p.ToolInput, &in); err != nil {
			return Decision{Allow: true}
		}
		if commandAddsWorktree(in.Command) {
			return Decision{Reason: refusal(s, "a worktree built with git worktree add isn't one niwa manages", copyLine)}
		}
		if r, ok := commandClonesGuarded(in.Command, p.Cwd, s, resolve); ok {
			what := "one of this instance's repos"
			if r.Name != "" {
				what = "the " + r.Name + " repo"
			}
			return Decision{Reason: refusal(s, "a new clone of "+what+" is a checkout niwa doesn't track", copyLine)}
		}
	case toolEnterWorktree:
		var in struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal(p.ToolInput, &in); err != nil || in.Path == "" {
			return Decision{Allow: true}
		}
		if !underWorktrees(p.Cwd, in.Path, s.WorktreesDir, resolve) {
			return Decision{Reason: refusal(s, "EnterWorktree with a path can't enter a worktree from here", "")}
		}
	}
	return Decision{Allow: true}
}

// underWorktrees reports whether path, joined with cwd when relative,
// cleaned and symlink-resolved, lies strictly under worktreesDir, which the
// caller passes symlink-resolved. A path that doesn't resolve is not under
// it: every allowed target exists. The directory itself is not a worktree,
// and an empty worktreesDir (no instance resolved) has nothing under it.
func underWorktrees(cwd, path, worktreesDir string, resolve PathResolver) bool {
	if worktreesDir == "" {
		return false
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(cwd, path)
	}
	resolved, err := resolve(filepath.Clean(path))
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(worktreesDir, resolved)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// maxListedInstances caps how many instance names a refusal lists.
const maxListedInstances = 20

// copyLine names the copy that is allowed: a commit's files exported with git
// archive, to read and run. It has no .git, so it isn't a second checkout. The
// rule it states is in docs/guides/worktree.md, "A copy for tests or a build".
const copyLine = " If you only need a commit's files to run tests or a build, export them with `git archive <commit> -- . ':(exclude).claude' ':(exclude).niwa'` into a new folder in your own temporary folder; never edit, commit or push from that copy."

// refusal builds the reason text: what went wrong, the form that works, the
// repos (or instances) available, the copy sentence when the caller passes
// one, and the instruction to report the refusal. That instruction closes
// every refusal: the guard's purpose is a single tracked checkout per repo, so
// a refused agent stops and reports rather than trying another command that
// gets the same checkout. The example repo is the first in s.Repos, which
// callers sort, so the text is stable across calls.
func refusal(s Scope, why, copyForm string) string {
	misfit := "that form doesn't fit"
	if copyForm != "" {
		misfit = "neither form fits"
	}
	closing := copyForm + " If " + misfit + " what you were asked to do, report this refusal to whoever dispatched you; don't look for another way to get the checkout."
	if s.InstanceRoot == "" {
		where := "this workspace has no instances"
		if len(s.Instances) > 0 {
			names, more := s.Instances, ""
			if len(names) > maxListedInstances {
				more = fmt.Sprintf(" (and %d more)", len(names)-maxListedInstances)
				names = names[:maxListedInstances]
			}
			where = "cd into one of: " + strings.Join(names, ", ") + more
		}
		return fmt.Sprintf("niwa: %s. This session is at a workspace root; %s, then use EnterWorktree with name <repo>/<slug>.%s", why, where, closing)
	}
	example := "<repo>"
	if len(s.Repos) > 0 {
		example = s.Repos[0]
	}
	return fmt.Sprintf("niwa: %s. Instead, use EnterWorktree with name %s/<slug> (or <group>/<repo>/<slug>); niwa creates and tracks the worktree. Repos in this instance: %s.%s",
		why, example, strings.Join(s.Repos, ", "), closing)
}
