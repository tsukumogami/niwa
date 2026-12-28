package removal

import (
	"context"
	"path/filepath"
	"testing"
)

// The empty files a session's sandbox can leave at the instance's root don't
// keep it. The same names keep it with content, further down, or as a link, and
// so does an empty file of any other name.
func TestEvaluateSandboxPlaceholders(t *testing.T) {
	names := []string{"CLAUDE.local.md", "AGENTS.md", ".git"}
	t.Run("empty at the root", func(t *testing.T) {
		f := classFixture(t)
		for _, n := range names {
			writeFile(t, filepath.Join(f.instance, n), "")
		}
		v := Evaluate(context.Background(), f.unit(), classPolicy(t, f))
		if v.Kind != Reap {
			t.Fatalf("verdict %s %+v; want reap", v.Kind, v.Checks)
		}
		wantClass(t, v, "AGENTS.md", ClassGenerated, "")
	})
	for name, put := range map[string]func(t *testing.T, f fixture){
		"AGENTS.md with content":     func(t *testing.T, f fixture) { writeFile(t, filepath.Join(f.instance, "AGENTS.md"), "x") },
		".git with content":          func(t *testing.T, f fixture) { writeFile(t, filepath.Join(f.instance, ".git"), "x") },
		"an empty file further down": func(t *testing.T, f fixture) { writeFile(t, filepath.Join(f.instance, "docs", "AGENTS.md"), "") },
		"an empty .git further down": func(t *testing.T, f fixture) { writeFile(t, filepath.Join(f.instance, "docs", ".git"), "") },
		"an empty file of another name": func(t *testing.T, f fixture) {
			writeFile(t, filepath.Join(f.instance, "NOTES.md"), "")
		},
		"a link to an empty file": func(t *testing.T, f fixture) {
			target := filepath.Join(t.TempDir(), "empty")
			writeFile(t, target, "")
			symlink(t, target, filepath.Join(f.instance, "AGENTS.md"))
		},
		"niwa's own file emptied": func(t *testing.T, f fixture) {
			withManaged(t, f, "# context\n")
			writeFile(t, filepath.Join(f.instance, "CLAUDE.md"), "")
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := classFixture(t)
			put(t, f)
			if v := Evaluate(context.Background(), f.unit(), classPolicy(t, f)); v.Kind != Keep {
				t.Errorf("verdict %s %+v; want keep", v.Kind, v.Checks)
			}
		})
	}
}
