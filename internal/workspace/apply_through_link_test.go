package workspace

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/github"
)

// linkedWorkspace is a workspace with one instance, "work", which holds one
// clone, tools/app. Its paths are the real ones, with every link resolved, so
// a test holds where the temporary folder is itself reached through a link.
type linkedWorkspace struct {
	t        *testing.T
	root     string
	instance string
	clone    string
}

// realTempDir is t.TempDir with its links resolved.
func realTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// newLinkedWorkspace creates a workspace at root, and its instance, at the
// real path. extra is added to its configuration.
func newLinkedWorkspace(t *testing.T, root, extra string) *linkedWorkspace {
	t.Helper()
	w := &linkedWorkspace{
		t:        t,
		root:     root,
		instance: filepath.Join(root, "work"),
		clone:    filepath.Join(root, "work", "tools", "app"),
	}
	niwaDir := filepath.Join(root, ".niwa")
	for path, body := range map[string]string{
		"workspace.toml": `
[workspace]
name = "work"
content_dir = "claude"

[[sources]]
org = "testorg"

[groups.tools]
visibility = "public"

[content.workspace]
source = "workspace.md"

[env.vars]
GREETING = "hi"
` + extra,
		"claude/workspace.md": "# the workspace\n",
		"files/notes":         "from niwa\n",
	} {
		writeLinkedFile(t, filepath.Join(niwaDir, path), body)
	}
	initGitRepo(t, w.clone)

	cfg := w.config(root)
	a, out := w.applier()
	if _, err := a.Create(context.Background(), cfg, niwaDir, root, "work"); err != nil {
		t.Fatalf("Create: %v\n%s", err, out)
	}
	// What the tests below look for has to be there to begin with.
	files := w.files()
	for _, want := range []string{
		".claude/settings.json",
		"tools/app/.claude/settings.local.json",
		"tools/app/.local.env",
	} {
		if _, ok := files[want]; !ok {
			t.Fatalf("create wrote no %s; it wrote %v", want, slices.Sorted(maps.Keys(files)))
		}
	}
	return w
}

func writeLinkedFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (w *linkedWorkspace) config(root string) *config.WorkspaceConfig {
	w.t.Helper()
	loaded, err := config.Load(filepath.Join(root, ".niwa", "workspace.toml"))
	if err != nil {
		w.t.Fatalf("loading the configuration: %v", err)
	}
	return loaded.Config
}

func (w *linkedWorkspace) applier() (*Applier, *bytes.Buffer) {
	a := NewApplier(&mockGitHubClient{repos: map[string][]github.Repo{
		"testorg": {{Name: "app", Visibility: "public", SSHURL: "git@github.invalid:testorg/app.git"}},
	}})
	a.Cloner = &Cloner{}
	a.NoPull = true
	var out bytes.Buffer
	a.Reporter = NewReporterWithTTY(&out, false)
	return a, &out
}

// apply runs an apply with the workspace's path given as root, and returns
// what it printed.
func (w *linkedWorkspace) apply(root string) string {
	w.t.Helper()
	a, out := w.applier()
	err := a.Apply(context.Background(), w.config(root), filepath.Join(root, ".niwa"), filepath.Join(root, "work"))
	if err != nil {
		w.t.Fatalf("apply at %s: %v\n%s", root, err, out)
	}
	return out.String()
}

// files returns the instance's files with their contents, without git's own
// and niwa's records.
func (w *linkedWorkspace) files() map[string]string {
	w.t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(w.instance, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == StateDir {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(w.instance, path)
		files[filepath.ToSlash(rel)] = string(data)
		return err
	})
	if err != nil {
		w.t.Fatal(err)
	}
	return files
}

// wantAll fails for each file of before that is gone.
func (w *linkedWorkspace) wantAll(when string, before map[string]string) {
	w.t.Helper()
	now := w.files()
	for _, name := range slices.Sorted(maps.Keys(before)) {
		if _, ok := now[name]; !ok {
			w.t.Errorf("%s: %s is gone", when, name)
		}
	}
}

// recorded returns the paths the instance's state holds.
func (w *linkedWorkspace) recorded() []string {
	w.t.Helper()
	state, err := LoadState(w.instance)
	if err != nil {
		w.t.Fatal(err)
	}
	var paths []string
	for _, mf := range state.ManagedFiles {
		paths = append(paths, mf.Path)
	}
	return paths
}

func linkTo(t *testing.T, target, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
}

// An apply never deletes what it has just written, whichever spelling of the
// workspace's path it is given and whichever the records hold (niwa#1936).
func TestApplyThroughALink(t *testing.T) {
	for _, tc := range []struct {
		name string
		// link makes a link and returns the workspace's path through it.
		link func(t *testing.T, base, root string) string
	}{
		{"to the workspace", func(t *testing.T, base, root string) string {
			link := filepath.Join(base, "current")
			linkTo(t, root, link)
			return link
		}},
		{"above the workspace", func(t *testing.T, base, root string) string {
			link := filepath.Join(base, "elsewhere", "home")
			linkTo(t, filepath.Dir(root), link)
			return filepath.Join(link, filepath.Base(root))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := realTempDir(t)
			w := newLinkedWorkspace(t, filepath.Join(base, "home", "alpha"), "")
			linked := tc.link(t, base, w.root)
			before := w.files()

			for i, root := range []string{linked, w.root, linked, linked, w.root, w.root} {
				out := w.apply(root)
				w.wantAll(fmt.Sprintf("apply %d, at %s", i+1, root), before)
				if strings.Contains(out, "outside this instance") {
					t.Errorf("apply %d names files of the instance as outside it:\n%s", i+1, out)
				}
			}
		})
	}
}

// The records of an apply through a link name files of another workspace once
// the link points there. An apply deletes nothing in that one, names what it
// left alone, and names it once.
func TestApplyAfterTheLinkMoved(t *testing.T) {
	base := realTempDir(t)
	alpha := newLinkedWorkspace(t, filepath.Join(base, "alpha"), "\n[files]\n\"files/notes\" = \"notes.local\"\n")
	beta := newLinkedWorkspace(t, filepath.Join(base, "beta"), "")
	link := filepath.Join(base, "current")
	linkTo(t, alpha.root, link)
	alpha.apply(link)
	alphaFiles := alpha.files()

	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	linkTo(t, beta.root, link)
	writeLinkedFile(t, filepath.Join(beta.clone, "notes.local"), "written by a person\n")
	betaFiles := beta.files()

	out := alpha.apply(alpha.root)
	if got := beta.files(); !maps.Equal(got, betaFiles) {
		t.Errorf("applying alpha changed beta: it holds %v, want %v",
			slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(betaFiles)))
	}
	alpha.wantAll("after the link moved", alphaFiles)
	wantNamedOnce(t, alpha, out, link)
}

// With the link gone, the recorded paths don't exist. Nothing is deleted, and
// they are named once.
func TestApplyAfterTheLinkIsGone(t *testing.T) {
	base := realTempDir(t)
	w := newLinkedWorkspace(t, filepath.Join(base, "alpha"), "")
	link := filepath.Join(base, "current")
	linkTo(t, w.root, link)
	w.apply(link)
	before := w.files()
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}

	out := w.apply(w.root)
	w.wantAll("after the link is gone", before)
	wantNamedOnce(t, w, out, link)
}

// wantNamedOnce checks that out, an apply's output, names the files recorded
// through link as left alone, that their records are gone, and that the next
// apply says nothing about them.
func wantNamedOnce(t *testing.T, w *linkedWorkspace, out, link string) {
	t.Helper()
	var line string
	for l := range strings.Lines(out) {
		if strings.Contains(l, "outside this instance") {
			line = l
		}
	}
	for _, name := range []string{".claude/settings.json", "tools/app/.local.env"} {
		if want := filepath.Join(link, "work", filepath.FromSlash(name)); !strings.Contains(line, want) {
			t.Errorf("no line names %s as left alone:\n%s", want, out)
		}
	}
	for _, path := range w.recorded() {
		if strings.HasPrefix(path, link) {
			t.Errorf("the state still records %s", path)
		}
	}
	if again := w.apply(w.root); strings.Contains(again, "outside this instance") {
		t.Errorf("the next apply names them again:\n%s", again)
	}
}

// A repository's own committed file at one of niwa's names, with a change that
// was never committed, survives an apply under either spelling.
func TestApplyThroughALinkKeepsARepositorysOwnFile(t *testing.T) {
	const name = "AGENTS.override.md"
	const body = "# the repository's own\n\nnot committed yet\n"
	for _, tc := range []struct {
		name          string
		earlier, then func(real, linked string) string
	}{
		{"recorded at the real path, applied through the link",
			func(real, _ string) string { return real }, func(_, linked string) string { return linked }},
		{"recorded through the link, applied at the real path",
			func(_, linked string) string { return linked }, func(real, _ string) string { return real }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := realTempDir(t)
			w := newLinkedWorkspace(t, filepath.Join(base, "alpha"), "")
			link := filepath.Join(base, "current")
			linkTo(t, w.root, link)
			// Twice, so that the records hold that spelling and the files
			// are there whatever the first one deleted.
			w.apply(tc.earlier(w.root, link))
			w.apply(tc.earlier(w.root, link))

			own := filepath.Join(w.clone, name)
			if _, err := os.Stat(own); err != nil {
				t.Fatalf("niwa wrote no %s to be replaced: %v", name, err)
			}
			writeLinkedFile(t, own, "# the repository's own\n")
			runGitWT(t, w.clone, "add", "-f", name)
			runGitWT(t, w.clone, "commit", "-qm", "our own")
			writeLinkedFile(t, own, body)

			out := w.apply(tc.then(w.root, link))
			got, err := os.ReadFile(own)
			if err != nil {
				t.Fatalf("the repository's own file is gone: %v\n%s", err, out)
			}
			if string(got) != body {
				t.Errorf("the repository's own file holds %q, want %q", got, body)
			}
		})
	}
}
