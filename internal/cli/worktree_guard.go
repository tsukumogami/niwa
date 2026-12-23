package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/workspace"
	"github.com/tsukumogami/niwa/internal/worktreeguard"
)

// guardStdinLimit bounds how much of the hook payload the guard reads. A
// PreToolUse payload is a few kilobytes; the cap keeps a pathological one
// from stalling every Bash call in a root session.
const guardStdinLimit = 1 << 20

// guardBlockExit is the exit code that makes Claude Code block a PreToolUse
// call and show stderr to the model. It is honored in every permission mode
// and whether or not the workspace is trusted, which JSON decisions are not.
// Every other exit lets the call proceed.
const guardBlockExit = 2

// worktreeGuardCmd is the PreToolUse hook niwa writes into the instance
// root's and workspace root's settings, matched on EnterWorktree and Bash. It
// refuses the ways of building a checkout niwa doesn't track from a root --
// EnterWorktree with a model-supplied path, a hand-run `git worktree add`,
// and a new clone of one of the instance's repos -- and its stderr tells the
// agent to use EnterWorktree with a `<repo>/<slug>` name instead, or report
// the refusal to whoever dispatched it. See internal/worktreeguard.
//
// It fails open: anything it can't read, parse or resolve lets the call
// through, because it runs on every Bash call in a root session and a broken
// guard must never block the shell. A niwa too old to have this subcommand
// fails it as an unknown command (exit 1) or prints help (exit 0); neither is
// exit 2, so Claude Code lets the call proceed either way.
var worktreeGuardCmd = &cobra.Command{
	Use:           "guard",
	Short:         "Internal: PreToolUse guard against building worktrees by hand at a root (reads JSON on stdin)",
	Hidden:        true,
	Args:          cobra.NoArgs,
	SilenceUsage:  true,
	SilenceErrors: true,
	Run: func(cmd *cobra.Command, _ []string) {
		os.Exit(runWorktreeGuard(cmd.InOrStdin(), cmd.ErrOrStderr()))
	},
}

func init() {
	sessionCmd.AddCommand(worktreeGuardCmd)
}

// runWorktreeGuard reads one PreToolUse payload and returns the exit code:
// guardBlockExit with the reason on stderr to block, 0 otherwise.
func runWorktreeGuard(stdin io.Reader, stderr io.Writer) (code int) {
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintf(stderr, "niwa worktree guard: internal error, allowing: %v\n", r)
			code = 0
		}
	}()

	raw, err := io.ReadAll(io.LimitReader(stdin, guardStdinLimit))
	if err != nil {
		fmt.Fprintf(stderr, "niwa worktree guard: reading payload, allowing: %v\n", err)
		return 0
	}
	var payload worktreeguard.Payload
	if err := json.Unmarshal(raw, &payload); err != nil {
		fmt.Fprintf(stderr, "niwa worktree guard: parsing payload, allowing: %v\n", err)
		return 0
	}
	if !guardMayRefuse(payload) {
		return 0
	}
	anchor := workspace.HookAnchor()
	cwd := payload.Cwd
	if cwd == "" {
		// A payload without cwd is judged from the launch directory, so the
		// guard doesn't switch itself off for it.
		cwd = anchor
		payload.Cwd = anchor
	}

	hs, err := workspace.ResolveHookScope(anchor, cwd)
	if err != nil {
		// Not in a niwa instance or workspace this guard can reason about.
		return 0
	}
	decision := worktreeguard.Decide(payload, worktreeguard.Scope{
		InstanceRoot: hs.InstanceRoot,
		WorktreesDir: hs.WorktreesDir,
		Repos:        hs.Repos,
		Guarded:      guardedRepos(payload, hs.InstanceRoot, hs.Repos),
		Instances:    hs.Instances,
		OptedOut:     hs.OptedOut,
	}, filepath.EvalSymlinks)
	if decision.Allow {
		return 0
	}
	fmt.Fprintln(stderr, decision.Reason)
	return guardBlockExit
}

// guardMayRefuse is a cheap prefilter run before any filesystem work: only an
// EnterWorktree call, or a Bash command that mentions "worktree" or "clone",
// can be refused, so every other call returns at once. A command that builds
// the word at run time (a variable, command substitution) passes here, as it
// would pass the tokenizer: the guard steers, it doesn't enforce.
func guardMayRefuse(p worktreeguard.Payload) bool {
	switch p.ToolName {
	case "EnterWorktree":
		return true
	case "Bash":
		in := string(p.ToolInput)
		return strings.Contains(in, "worktree") || strings.Contains(in, "clone")
	}
	return false
}

// guardedRepos lists the instance's repo clones for the clone check: each
// repo's directory (<instance>/<group>/<repo> holding a .git), symlink-resolved,
// with the remote URLs its .git/config names. It runs only for a Bash
// command that mentions "clone", and reads files without starting git, so
// the guard stays cheap. A repo with no .git or an unresolvable symlink is
// left out; one whose .git/config can't be read is kept by directory, with
// no remotes.
func guardedRepos(p worktreeguard.Payload, instanceRoot string, repos []string) []worktreeguard.GuardedRepo {
	if instanceRoot == "" || p.ToolName != "Bash" || !strings.Contains(string(p.ToolInput), "clone") {
		return nil
	}
	var out []worktreeguard.GuardedRepo
	for _, name := range repos {
		matches, err := filepath.Glob(filepath.Join(instanceRoot, "*", name))
		if err != nil {
			continue
		}
		for _, dir := range matches {
			if filepath.Base(filepath.Dir(dir)) == workspace.StateDir {
				continue
			}
			if _, err := os.Lstat(filepath.Join(dir, ".git")); err != nil {
				continue
			}
			resolved, err := filepath.EvalSymlinks(dir)
			if err != nil {
				continue
			}
			r := worktreeguard.GuardedRepo{Name: name, Dir: resolved}
			if cfg, err := os.ReadFile(filepath.Join(dir, ".git", "config")); err == nil {
				r.Remotes = worktreeguard.ParseRemoteURLs(string(cfg))
			}
			out = append(out, r)
		}
	}
	return out
}
