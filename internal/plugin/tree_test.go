package plugin

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// embeddedTestTree extracts the embedded tree into a fresh directory.
func embeddedTestTree(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "niwa")
	if err := MaterializeTo(root); err != nil {
		t.Fatal(err)
	}
	return root
}

const testSkill = "skills/migrate-config/SKILL.md"

// TestEmbeddedTreeDifferences_None: the tree MaterializeTo writes is the
// embedded tree, with nothing to report.
func TestEmbeddedTreeDifferences_None(t *testing.T) {
	if diffs := EmbeddedTreeDifferences(embeddedTestTree(t)); len(diffs) != 0 {
		t.Errorf("a fresh extraction differs from the embedded tree: %q", diffs)
	}
}

// TestEmbeddedTreeDifferences_Reports covers each way a tree on disk can
// stop being the embedded one, each named by its path.
func TestEmbeddedTreeDifferences_Reports(t *testing.T) {
	write := func(t *testing.T, p, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name  string
		spoil func(t *testing.T, root string)
		want  string
	}{
		{"a file edited", func(t *testing.T, root string) {
			write(t, filepath.Join(root, filepath.FromSlash(testSkill)), "planted\n")
		}, testSkill + " was changed"},
		{"a file emptied", func(t *testing.T, root string) {
			write(t, filepath.Join(root, filepath.FromSlash(testSkill)), "")
		}, testSkill + " was changed"},
		{"a file removed", func(t *testing.T, root string) {
			if err := os.Remove(filepath.Join(root, filepath.FromSlash(testSkill))); err != nil {
				t.Fatal(err)
			}
		}, testSkill + " is missing"},
		{"a skill added", func(t *testing.T, root string) {
			write(t, filepath.Join(root, "skills", "planted", "SKILL.md"), "planted\n")
		}, "skills/planted is not part of niwa's own plugin"},
		{"a hooks file added", func(t *testing.T, root string) {
			write(t, filepath.Join(root, "hooks", "hooks.json"), "{}\n")
		}, "hooks is not part of niwa's own plugin"},
		{"a script added beside a skill", func(t *testing.T, root string) {
			write(t, filepath.Join(root, "skills", "migrate-config", "run.sh"), "#!/bin/sh\n")
		}, "skills/migrate-config/run.sh is not part of niwa's own plugin"},
		{"a command file added at the root", func(t *testing.T, root string) {
			write(t, filepath.Join(root, "commands.md"), "planted\n")
		}, "commands.md is not part of niwa's own plugin"},
		{"a link added that leads out of the tree", func(t *testing.T, root string) {
			outside := filepath.Join(t.TempDir(), "hooks")
			write(t, filepath.Join(outside, "hooks.json"), "{}\n")
			if err := os.Symlink(outside, filepath.Join(root, "hooks")); err != nil {
				t.Fatal(err)
			}
		}, "hooks is not part of niwa's own plugin"},
		{"a file made executable", func(t *testing.T, root string) {
			if err := os.Chmod(filepath.Join(root, filepath.FromSlash(testSkill)), 0o755); err != nil {
				t.Fatal(err)
			}
		}, testSkill + " is executable"},
		{"a file hard-linked to a path outside the tree", func(t *testing.T, root string) {
			// Same filesystem as the tree, so the link can be made.
			outside := filepath.Join(filepath.Dir(root), "outside.md")
			if err := os.Link(filepath.Join(root, filepath.FromSlash(testSkill)), outside); err != nil {
				t.Fatal(err)
			}
		}, testSkill + " has another hard link"},
		{"a FIFO added", func(t *testing.T, root string) {
			if err := syscall.Mkfifo(filepath.Join(root, "pipe"), 0o644); err != nil {
				t.Skipf("no FIFO here: %v", err)
			}
		}, "pipe is not part of niwa's own plugin"},
		{"a directory replaced by a file", func(t *testing.T, root string) {
			dir := filepath.Join(root, "skills", "migrate-config")
			if err := os.RemoveAll(dir); err != nil {
				t.Fatal(err)
			}
			write(t, dir, "planted\n")
		}, "skills/migrate-config is not a directory"},
		{"a file replaced by a FIFO", func(t *testing.T, root string) {
			p := filepath.Join(root, filepath.FromSlash(testSkill))
			if err := os.Remove(p); err != nil {
				t.Fatal(err)
			}
			if err := syscall.Mkfifo(p, 0o644); err != nil {
				t.Skipf("no FIFO here: %v", err)
			}
		}, testSkill + " is not a regular file"},
		{"a file replaced by a link to the same bytes", func(t *testing.T, root string) {
			p := filepath.Join(root, filepath.FromSlash(testSkill))
			data, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			elsewhere := filepath.Join(t.TempDir(), "SKILL.md")
			write(t, elsewhere, string(data))
			if err := os.Remove(p); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(elsewhere, p); err != nil {
				t.Fatal(err)
			}
		}, testSkill + " is a link"},
		{"a directory replaced by a link", func(t *testing.T, root string) {
			elsewhere := filepath.Join(t.TempDir(), "skills")
			if err := os.Rename(filepath.Join(root, "skills"), elsewhere); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(elsewhere, filepath.Join(root, "skills")); err != nil {
				t.Fatal(err)
			}
		}, "skills is a link"},
		{"a file replaced by a directory", func(t *testing.T, root string) {
			p := filepath.Join(root, filepath.FromSlash(testSkill))
			if err := os.Remove(p); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(p, 0o755); err != nil {
				t.Fatal(err)
			}
		}, testSkill + " is not a regular file"},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := embeddedTestTree(t)
			c.spoil(t, root)
			diffs := EmbeddedTreeDifferences(root)
			if !slices.Contains(diffs, c.want) {
				t.Errorf("differences %q, want one %q", diffs, c.want)
			}
		})
	}
}

// TestEmbeddedTreeDifferences_Root: a root that isn't a real directory is
// one difference naming the root.
func TestEmbeddedTreeDifferences_Root(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		diffs := EmbeddedTreeDifferences(filepath.Join(t.TempDir(), "absent"))
		if len(diffs) != 1 || !strings.HasPrefix(diffs[0], ". can't be read") {
			t.Errorf("differences %q, want the root unreadable", diffs)
		}
	})
	t.Run("a link to the embedded tree", func(t *testing.T) {
		link := filepath.Join(t.TempDir(), "niwa")
		if err := os.Symlink(embeddedTestTree(t), link); err != nil {
			t.Fatal(err)
		}
		if diffs := EmbeddedTreeDifferences(link); !slices.Equal(diffs, []string{". is a link"}) {
			t.Errorf("differences %q, want the root named as a link", diffs)
		}
	})
}

// TestEmbeddedTreeDifferencesWith covers a tree that holds one expected file
// beside the embedded ones, as apply's copy holds its owner sentinel: it
// passes with exactly the expected bytes and is held to every file rule
// otherwise.
func TestEmbeddedTreeDifferencesWith(t *testing.T) {
	const name = ".sentinel"
	want := []byte("owner line\n")
	extra := map[string][]byte{name: want}
	withSentinel := func(t *testing.T) string {
		t.Helper()
		root := embeddedTestTree(t)
		if err := os.WriteFile(filepath.Join(root, name), want, 0o644); err != nil {
			t.Fatal(err)
		}
		return root
	}

	t.Run("exact bytes pass", func(t *testing.T) {
		if diffs := EmbeddedTreeDifferencesWith(withSentinel(t), extra); len(diffs) != 0 {
			t.Errorf("differences %q, want none", diffs)
		}
	})
	t.Run("without extra the file is foreign", func(t *testing.T) {
		diffs := EmbeddedTreeDifferences(withSentinel(t))
		if !slices.Contains(diffs, name+" is not part of niwa's own plugin") {
			t.Errorf("differences %q, want the extra file named as foreign", diffs)
		}
	})
	cases := []struct {
		name  string
		spoil func(t *testing.T, root string)
		want  string
	}{
		{"missing", func(t *testing.T, root string) {
			if err := os.Remove(filepath.Join(root, name)); err != nil {
				t.Fatal(err)
			}
		}, name + " is missing"},
		{"other bytes", func(t *testing.T, root string) {
			if err := os.WriteFile(filepath.Join(root, name), []byte("owner line\nmore\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, name + " was changed"},
		{"executable", func(t *testing.T, root string) {
			if err := os.Chmod(filepath.Join(root, name), 0o755); err != nil {
				t.Fatal(err)
			}
		}, name + " is executable"},
		{"a link", func(t *testing.T, root string) {
			target := filepath.Join(t.TempDir(), "target")
			if err := os.WriteFile(target, want, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(filepath.Join(root, name)); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
				t.Fatal(err)
			}
		}, name + " is a link"},
		{"another hard link", func(t *testing.T, root string) {
			if err := os.Link(filepath.Join(root, name), filepath.Join(t.TempDir(), "other")); err != nil {
				t.Fatal(err)
			}
		}, name + " has another hard link"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := withSentinel(t)
			c.spoil(t, root)
			if diffs := EmbeddedTreeDifferencesWith(root, extra); !slices.Contains(diffs, c.want) {
				t.Errorf("differences %q, want one %q", diffs, c.want)
			}
		})
	}
	t.Run("a name the embed holds can't be extra", func(t *testing.T) {
		diffs := EmbeddedTreeDifferencesWith(embeddedTestTree(t), map[string][]byte{"skills": nil})
		if !slices.Contains(diffs, "skills can't be compared with the embedded tree as an extra file") {
			t.Errorf("differences %q, want the colliding name refused", diffs)
		}
	})
}
