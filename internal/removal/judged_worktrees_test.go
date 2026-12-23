package removal

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// outsideEvidence is the outside check's evidence in a verdict, or "" when
// it kept nothing for it.
func outsideEvidence(v Verdict) string {
	for _, c := range v.Checks {
		if c.Name == CheckOutside {
			return c.Evidence
		}
	}
	return ""
}

func mkdirAll(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestJudgedWorktreesOutsideCheck(t *testing.T) {
	const judgedRel = ".niwa/worktrees/wt-a"
	ctx := context.Background()

	t.Run("an empty worktrees directory is not kept", func(t *testing.T) {
		f := checkedOut(t)
		mkdirAll(t, filepath.Join(f.instance, ".niwa", "worktrees"))
		p := f.policy(t)
		p.JudgedWorktrees = []string{judgedRel}
		if ev := outsideEvidence(EvaluateHand(ctx, f.unit(), p)); ev != "" {
			t.Fatalf("outside check kept an empty .niwa/worktrees: %s", ev)
		}
	})

	t.Run("a caller that judged none still lets an empty worktrees directory go", func(t *testing.T) {
		f := checkedOut(t)
		mkdirAll(t, filepath.Join(f.instance, ".niwa", "worktrees"))
		p := f.policy(t)
		p.JudgedWorktrees = []string{}
		if ev := outsideEvidence(EvaluateHand(ctx, f.unit(), p)); ev != "" {
			t.Fatalf("outside check kept an empty .niwa/worktrees: %s", ev)
		}
		writeFile(t, filepath.Join(f.instance, ".niwa", "worktrees", "stray.txt"), "x\n")
		if ev := outsideEvidence(EvaluateHand(ctx, f.unit(), p)); !strings.Contains(ev, "stray.txt") {
			t.Fatalf("outside evidence %q; want the stray file", ev)
		}
	})

	t.Run("a judged worktree is skipped", func(t *testing.T) {
		f := checkedOut(t)
		wt := filepath.Join(f.instance, filepath.FromSlash(judgedRel))
		mkdirAll(t, wt)
		writeFile(t, filepath.Join(wt, "file.txt"), "work\n")
		p := f.policy(t)
		p.JudgedWorktrees = []string{judgedRel}
		if ev := outsideEvidence(EvaluateHand(ctx, f.unit(), p)); ev != "" {
			t.Fatalf("outside check read a judged worktree: %s", ev)
		}
	})

	t.Run("a judged worktree in a nested directory leaves its ancestors walked", func(t *testing.T) {
		f := checkedOut(t)
		nested := ".niwa/worktrees/group/wt-b"
		mkdirAll(t, filepath.Join(f.instance, filepath.FromSlash(nested)))
		p := f.policy(t)
		p.JudgedWorktrees = []string{nested}
		if ev := outsideEvidence(EvaluateHand(ctx, f.unit(), p)); ev != "" {
			t.Fatalf("outside check kept the path to a judged worktree: %s", ev)
		}
	})

	t.Run("a stray file beside a judged worktree is kept", func(t *testing.T) {
		f := checkedOut(t)
		mkdirAll(t, filepath.Join(f.instance, filepath.FromSlash(judgedRel)))
		writeFile(t, filepath.Join(f.instance, ".niwa", "worktrees", "stray.txt"), "x\n")
		p := f.policy(t)
		p.JudgedWorktrees = []string{judgedRel}
		ev := outsideEvidence(EvaluateHand(ctx, f.unit(), p))
		if !strings.Contains(ev, ".niwa/worktrees/stray.txt") || strings.Contains(ev, "wt-a") {
			t.Fatalf("outside evidence %q; want the stray file and not the judged worktree", ev)
		}
	})

	t.Run("a directory that isn't judged is kept", func(t *testing.T) {
		f := checkedOut(t)
		mkdirAll(t, filepath.Join(f.instance, filepath.FromSlash(judgedRel)))
		mkdirAll(t, filepath.Join(f.instance, ".niwa", "worktrees", "other"))
		p := f.policy(t)
		p.JudgedWorktrees = []string{judgedRel}
		if ev := outsideEvidence(EvaluateHand(ctx, f.unit(), p)); !strings.Contains(ev, ".niwa/worktrees/other") {
			t.Fatalf("outside evidence %q; want the unjudged directory", ev)
		}
	})

	t.Run("a link named like a judged worktree is kept", func(t *testing.T) {
		f := checkedOut(t)
		mkdirAll(t, filepath.Join(f.instance, ".niwa", "worktrees"))
		target := t.TempDir()
		if err := os.Symlink(target, filepath.Join(f.instance, filepath.FromSlash(judgedRel))); err != nil {
			t.Fatal(err)
		}
		p := f.policy(t)
		p.JudgedWorktrees = []string{judgedRel}
		if ev := outsideEvidence(EvaluateHand(ctx, f.unit(), p)); !strings.Contains(ev, judgedRel) {
			t.Fatalf("outside evidence %q; want the link kept", ev)
		}
	})

	t.Run("with none judged an empty worktrees directory still keeps", func(t *testing.T) {
		f := checkedOut(t)
		mkdirAll(t, filepath.Join(f.instance, ".niwa", "worktrees"))
		p := f.policy(t)
		for _, v := range []Verdict{EvaluateHand(ctx, f.unit(), p), Evaluate(ctx, f.unit(), p)} {
			if ev := outsideEvidence(v); !strings.Contains(ev, ".niwa/worktrees") {
				t.Fatalf("outside evidence %q; want .niwa/worktrees kept as today", ev)
			}
		}
	})
}
