package removal

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// What a refusal counts as work found, but niwa can't take apart into refs,
// commits and files, couldn't be checked once a list has to be whole.
func TestListWork_WhatCantBeListedCouldNotBeChecked(t *testing.T) {
	for _, tc := range []struct {
		name, evidence string
		do             func(t *testing.T, h heldFixture)
	}{
		{"a worktree elsewhere", "worktree outside the instance", func(t *testing.T, h heldFixture) {
			gitRun(t, h.clone, "worktree", "add", "-q", "--detach", filepath.Join(t.TempDir(), "elsewhere"), "main")
		}},
		{"a bare repository with a work tree", "the repository is bare but the walk found a work tree", func(t *testing.T, h heldFixture) {
			gitRun(t, h.clone, "config", "core.bare", "true")
		}},
		{"no remote niwa knows", "remote not recognized", func(t *testing.T, h heldFixture) {
			commitFile(t, h.clone, "work.txt", "x\n", "work")
			gitRun(t, h.clone, "remote", "set-url", "origin", "file://"+t.TempDir())
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHeldFixture(t)
			tc.do(t, h)
			for _, list := range []bool{false, true} {
				p := h.policy(t)
				want := KeepHeld
				if list {
					p.Env.ListWork()
					want = KeepCouldNotCheck
				}
				found := false
				checks := Evaluate(context.Background(), h.unit(), p).Checks
				for _, c := range checks {
					if strings.Contains(c.Evidence, tc.evidence) {
						found = true
						if c.Class != want {
							t.Errorf("listing %v: class %v, want %v", list, c.Class, want)
						}
					}
				}
				if !found {
					t.Errorf("listing %v: no check says %q: %+v", list, tc.evidence, checks)
				}
			}
		})
	}
}
