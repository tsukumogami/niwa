package worktreeguard

import (
	"encoding/json"
	"os"
	"testing"
)

// TestDecide_RefusalText pins every refusal word for word. The two that stop
// a checkout from being built name the copy that is allowed for tests or a
// build; the one for EnterWorktree with a path doesn't, since nobody entering
// a worktree is after a copy of the files.
func TestDecide_RefusalText(t *testing.T) {
	const (
		copyLine      = " If you only need a commit's files to run tests or a build, export them with `git archive <commit> -- . ':(exclude).claude' ':(exclude).niwa'` into a new folder in your own temporary folder; never edit, commit or push from that copy."
		reportNeither = " If neither form fits what you were asked to do, report this refusal to whoever dispatched you; don't look for another way to get the checkout."
		reportThat    = " If that form doesn't fit what you were asked to do, report this refusal to whoever dispatched you; don't look for another way to get the checkout."
		inInstance    = " Instead, use EnterWorktree with name koto/<slug> (or <group>/<repo>/<slug>); niwa creates and tracks the worktree. Repos in this instance: koto, niwa."
		atRoot        = " This session is at a workspace root; cd into one of: alpha, beta, then use EnterWorktree with name <repo>/<slug>."
		atEmptyRoot   = " This session is at a workspace root; this workspace has no instances, then use EnterWorktree with name <repo>/<slug>."
	)
	guarded := []GuardedRepo{{Name: "niwa", Dir: "/ws/alpha/public/niwa", Remotes: []string{"https://github.com/tsukumogami/niwa.git"}}}
	instance := Scope{
		InstanceRoot: "/ws/alpha",
		WorktreesDir: "/ws/alpha/.niwa/worktrees",
		Repos:        []string{"koto", "niwa"},
		Guarded:      guarded,
	}
	unnamed := instance
	unnamed.Guarded = []GuardedRepo{{Dir: guarded[0].Dir, Remotes: guarded[0].Remotes}}
	root := Scope{Instances: []string{"alpha", "beta"}}

	add := bashPayload(t, "git worktree add ../x")
	clone := bashPayload(t, "git clone https://github.com/tsukumogami/niwa /tmp/x")
	in, err := json.Marshal(map[string]string{"path": "/ws/alpha/public/niwa/.claude/worktrees/x"})
	if err != nil {
		t.Fatal(err)
	}
	enter := Payload{ToolName: "EnterWorktree", ToolInput: in, Cwd: "/ws/alpha"}

	const (
		addWhy   = "niwa: a worktree built with git worktree add isn't one niwa manages."
		enterWhy = "niwa: EnterWorktree with a path can't enter a worktree from here."
	)
	cases := []struct {
		name  string
		p     Payload
		scope Scope
		want  string
	}{
		{"worktree add, in an instance", add, instance, addWhy + inInstance + copyLine + reportNeither},
		{"worktree add, at a workspace root", add, root, addWhy + atRoot + copyLine + reportNeither},
		{"worktree add, at a root with no instances", add, Scope{}, addWhy + atEmptyRoot + copyLine + reportNeither},
		{"clone, in an instance", clone, instance, "niwa: a new clone of the niwa repo is a checkout niwa doesn't track." + inInstance + copyLine + reportNeither},
		{"clone of a repo with no name", clone, unnamed, "niwa: a new clone of one of this instance's repos is a checkout niwa doesn't track." + inInstance + copyLine + reportNeither},
		{"EnterWorktree path, in an instance", enter, instance, enterWhy + inInstance + reportThat},
		{"EnterWorktree path, at a workspace root", enter, root, enterWhy + atRoot + reportThat},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := Decide(tc.p, tc.scope, os.Readlink)
			if d.Allow {
				t.Fatal("should be refused")
			}
			if d.Reason != tc.want {
				t.Errorf("reason:\n got %q\nwant %q", d.Reason, tc.want)
			}
		})
	}
}

// TestDecide_ArchiveCopyPasses holds the refusals to their word: the copy they
// name, made the way the guide shows, goes through.
func TestDecide_ArchiveCopyPasses(t *testing.T) {
	scope, instance := cloneScope(t)
	for _, cmd := range []string{
		"mkdir /tmp/job/niwa-copy",
		"git -C " + instance + "/public/niwa archive HEAD | tar -x -C /tmp/job/niwa-copy",
		"mkdir /tmp/job/niwa-copy && git -C public/niwa archive HEAD | tar -x -C /tmp/job/niwa-copy",
		"git -C public/niwa archive HEAD -- . ':(exclude,glob)**/.claude/**' ':(exclude,glob)**/.niwa/**' ':(exclude,glob)**/.mcp.json' | tar -x -C /tmp/job/niwa-copy",
		// The form the refusals give, piped and written to a file.
		"git -C public/niwa archive HEAD -- . ':(exclude).claude' ':(exclude).niwa' | tar -x -C /tmp/job/niwa-clone",
		"git -C public/niwa archive --output=/tmp/job/niwa-clone.tar HEAD -- . ':(exclude).claude' ':(exclude).niwa'",
		// Text with the words the hook looks closer at.
		"git -C .niwa/worktrees/niwa-abc archive HEAD | tar -x -C /tmp/job/niwa-clone",
	} {
		for name, s := range map[string]Scope{"instance": scope, "workspace root": {Instances: []string{"alpha"}}} {
			p := bashPayload(t, cmd)
			p.Cwd = instance
			if d := Decide(p, s, os.Readlink); !d.Allow {
				t.Errorf("%s: %q should pass, got %q", name, cmd, d.Reason)
			}
		}
	}
}
