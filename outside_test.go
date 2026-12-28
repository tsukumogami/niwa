package niwa_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/tsukumogami/niwa/internal/modserve"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/testutil/fixturews"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// shared is the directory the tests of this package build in once; TestMain
// removes it.
var shared string

func TestMain(m *testing.M) {
	removalpass.CallerRecordsHome = fixturews.RecordsHome
	if len(os.Args) >= 4 && os.Args[1] == prepareArg {
		os.Exit(prepareForATest(os.Args[2], os.Args[3], os.Args[4:]...))
	}
	os.Exit(func() int {
		dir, err := os.MkdirTemp("", "niwa-outside-")
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		shared = dir
		defer os.RemoveAll(dir)
		code := m.Run()
		for _, b := range []*sharedBuild{builtNiwa, builtStandIn} {
			if err := b.changed(); err != nil {
				fmt.Fprintln(os.Stderr, err)
				code = max(code, 1)
			}
		}
		return code
	}())
}

// consumer is the outside program's module, pointed at this checkout served
// as a published version.
var consumer = sync.OnceValues(func() (*modserve.Consumer, error) {
	root, err := filepath.Abs(".")
	if err != nil {
		return nil, err
	}
	return modserve.Prepare(context.Background(), root, filepath.Join(root, "compat", "consumer"), filepath.Join(shared, "module"))
})

func prepared(t *testing.T) *modserve.Consumer {
	t.Helper()
	c, err := consumer()
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// pair runs niwa sessions --json and the outside program on one fixture.
type pair struct {
	niwa, outside string
	w             *fixturews.Workspace
}

func (p pair) command(t *testing.T) result {
	t.Helper()
	return run(t, p.w.Root, niwaEnv(p.w), p.niwa, "sessions", "--json")
}

func (p pair) program(t *testing.T, args ...string) result {
	t.Helper()
	return run(t, filepath.Dir(p.w.Root), p.w.Env(), p.outside, args...)
}

// equal runs both and fails unless they print the same document, exit 0 and
// print nothing to standard error. It returns the document.
func (p pair) equal(t *testing.T) string {
	t.Helper()
	want, got := p.command(t), p.program(t)
	if want.exit != 0 || want.stderr != "" {
		t.Fatalf("niwa sessions --json exited %d and wrote to standard error:\n%s", want.exit, want.stderr)
	}
	if got.exit != 0 || got.stderr != "" {
		t.Fatalf("the outside program exited %d and wrote to standard error:\n%s", got.exit, got.stderr)
	}
	if got.stdout != want.stdout {
		t.Fatalf("the outside program printed\n%s\nand niwa sessions --json printed\n%s", got.stdout, want.stdout)
	}
	return want.stdout
}

// outside is the outside program, built once.
var outside = sync.OnceValues(func() (string, error) {
	c, err := consumer()
	if err != nil {
		return "", err
	}
	bin := filepath.Join(shared, "outside")
	_, err = c.Go(context.Background(), nil, "build", "-o", bin, ".")
	return bin, err
})

// TestOutsideProgramSessions builds the outside program against this
// checkout and compares what it prints with what niwa sessions --json prints
// on the same unchanged workspaces.
func TestOutsideProgramSessions(t *testing.T) {
	outside, err := outside()
	must(t, err)
	niwa := buildNiwa(t)
	fixture := func(t *testing.T) pair { return pair{niwa, outside, fixturews.New(t)} }

	t.Run("every workspace", func(t *testing.T) {
		p := fixture(t)
		doc := read(t, p.equal(t))
		if len(doc.Workspaces) != 2 || !slices.Equal(names(doc, p.w.Root), []string{fixturews.Name, fixturews.SecondName}) {
			t.Errorf("the document lists the workspaces %+v", doc.Workspaces)
		}
		for _, s := range []fixturews.Session{p.w.Running, p.w.Stopped, p.w.OtherSession} {
			row(t, doc, s)
		}
		t.Logf("the two outputs are equal, byte for byte: %d workspaces, %d sessions", len(doc.Workspaces), len(doc.Sessions))
	})

	t.Run("one workspace", func(t *testing.T) {
		p := fixture(t)
		all := p.equal(t)
		want := read(t, all)
		if encode(t, want) != all {
			t.Fatal("the command's document doesn't survive being read and written again, so this test can't edit it")
		}
		want.Workspaces = slices.DeleteFunc(want.Workspaces, func(w sessionlist.Workspace) bool { return w.Root != p.w.Root })
		want.Sessions = slices.DeleteFunc(want.Sessions, func(r sessionlist.Row) bool { return r.Session.WorkspaceRoot != p.w.Root })
		if len(want.Workspaces) != 1 || len(want.Sessions) != 2 {
			t.Fatalf("the command's document narrowed to %s has %d workspaces and %d sessions", p.w.Root, len(want.Workspaces), len(want.Sessions))
		}
		got := p.program(t, "-workspace", p.w.Root)
		if got.exit != 0 || got.stderr != "" || got.stdout != encode(t, want) || got.stdout == all {
			t.Errorf("asked for one workspace, the outside program exited %d and printed\n%s%s\nwant\n%s", got.exit, got.stdout, got.stderr, encode(t, want))
		}
		t.Log("the listing narrowed to one workspace is the command's document without the other")

		p.w.Register(t, map[string]string{fixturews.Name: p.w.Root, fixturews.SecondName: p.w.Root})
		if got, want := p.program(t, "-workspace", p.w.Root), p.command(t); got != want {
			t.Errorf("with no other workspace registered, the outside program gave %+v and the command %+v", got, want)
		}
	})

	t.Run("a workspace that isn't registered", func(t *testing.T) {
		p := fixture(t)
		for name, root := range map[string]string{
			"unregistered": filepath.Dir(p.w.Root),
			// The program runs in the directory this path is relative to.
			"relative": filepath.Base(p.w.Root),
		} {
			got := p.program(t, "-workspace", root)
			if got.exit != 1 || got.stdout != "" || !strings.HasPrefix(got.stderr, "workspace-unknown: ") {
				t.Errorf("%s: the outside program gave %+v, want the reason workspace-unknown", name, got)
			}
		}
	})

	t.Run("a registry that can't be used", func(t *testing.T) {
		for name, damage := range map[string]func(t *testing.T, path string){
			"unreadable":    func(t *testing.T, path string) { must(t, os.Remove(path)); must(t, os.Mkdir(path, 0o755)) },
			"doesn't parse": func(t *testing.T, path string) { replace(t, path, "[registry\n") },
		} {
			p := fixture(t)
			damage(t, p.w.RegistryPath())
			var refusal struct{ Reason string }
			want := p.command(t)
			if err := json.Unmarshal([]byte(want.stdout), &refusal); err != nil || refusal.Reason == "" || want.exit == 0 {
				t.Fatalf("%s: niwa sessions --json gave %+v, which holds no reason", name, want)
			}
			got := p.program(t)
			if got.exit != 1 || got.stdout != "" || !strings.HasPrefix(got.stderr, refusal.Reason+": ") {
				t.Errorf("%s: the outside program gave %+v, want the reason %s", name, got, refusal.Reason)
			}
			t.Logf("%s: both give the reason %s", name, refusal.Reason)
		}
	})

	t.Run("a workspace that is gone", func(t *testing.T) {
		p := fixture(t)
		must(t, os.RemoveAll(p.w.Other))
		if doc := read(t, p.equal(t)); len(doc.Workspaces) != 2 || len(doc.Sessions) != 2 {
			t.Errorf("the document has %d workspaces and %d sessions, want 2 and 2", len(doc.Workspaces), len(doc.Sessions))
		}
	})

	t.Run("a workspace with no sessions", func(t *testing.T) {
		p := fixture(t)
		must(t, os.RemoveAll(workspace.SessionsDir(p.w.Root)))
		p.w.Register(t, map[string]string{fixturews.Name: p.w.Root})
		if doc := read(t, p.equal(t)); len(doc.Workspaces) != 1 || doc.Workspaces[0].State != "ok" || len(doc.Sessions) != 0 {
			t.Errorf("the document is %+v, want one workspace that was read and no session", doc)
		}
	})

	t.Run("a damaged record", func(t *testing.T) {
		paths := map[string]func(fixturews.Session) string{
			"session mapping": fixturews.MappingPath,
			"session state":   fixturews.SessionStatePath,
			"lineage entry":   fixturews.LineagePath,
		}
		damages := map[string]func(body string) string{
			"not JSON":  func(string) string { return "not JSON" },
			"null":      func(string) string { return "null" },
			"truncated": func(body string) string { return body[:len(body)/2] },
		}
		for _, record := range slices.Sorted(maps.Keys(paths)) {
			for _, damage := range slices.Sorted(maps.Keys(damages)) {
				p := fixture(t)
				path := paths[record](p.w.Running)
				replace(t, path, damages[damage](string(contents(t, path))))
				doc := read(t, p.equal(t))
				row(t, doc, p.w.Stopped)
				t.Logf("%s, %s: equal", record, damage)
			}
		}
	})

	t.Run("a session state of a later version", func(t *testing.T) {
		p := fixture(t)
		path := fixturews.SessionStatePath(p.w.Running)
		body := string(contents(t, path))
		later := strings.Replace(body, workspace.SessionStateSchema, laterVersion(t, workspace.SessionStateSchemaV2), 1)
		if later == body {
			t.Fatalf("the fixture's session state doesn't state %s:\n%s", workspace.SessionStateSchema, body)
		}
		replace(t, path, later)
		if r := row(t, read(t, p.equal(t)), p.w.Running); r.Mode == nil || !r.Mode.Unreadable {
			t.Errorf("the session's mode reads as %+v, want unreadable", r.Mode)
		}
	})

	t.Run("a session another program resumed", func(t *testing.T) {
		p := fixture(t)
		before := row(t, read(t, p.equal(t)), p.w.Stopped)
		// This test's own process stands for the other program.
		p.w.ResumeOutside(t, p.w.Stopped, os.Getpid())
		after := row(t, read(t, p.equal(t)), p.w.Stopped)
		if !reflect.DeepEqual(before, after) {
			t.Errorf("the session read as %+v once resumed and as %+v while stopped", after, before)
		}
	})

	t.Run("session records that can't be read", func(t *testing.T) {
		p := fixture(t)
		dir := workspace.SessionsDir(p.w.Root)
		must(t, os.RemoveAll(dir))
		replace(t, dir, "a file where the directory of session records belongs")
		want := p.command(t)
		if want.exit != 0 || strings.Count(want.stderr, "\n") != 1 {
			t.Fatalf("niwa sessions --json gave %+v, want one warning", want)
		}
		file := filepath.Join(t.TempDir(), "warnings")
		got := p.program(t, "-warnings", file)
		if got.exit != 0 || got.stderr != "" || got.stdout != want.stdout {
			t.Errorf("the outside program gave %+v, want the command's document and nothing on standard error", got)
		}
		if w := string(contents(t, file)); w != want.stderr {
			t.Errorf("the result's Warnings are %q, and the command's standard error is %q", w, want.stderr)
		}
	})
}

// laterVersion is schema with its version one higher.
func laterVersion(t *testing.T, schema string) string {
	t.Helper()
	i := strings.LastIndex(schema, "/v")
	var n int
	if _, err := fmt.Sscanf(schema[i:], "/v%d", &n); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%s/v%d", schema[:i], n+1)
}

func read(t *testing.T, out string) sessionlist.Document {
	t.Helper()
	var doc sessionlist.Document
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("%v in\n%s", err, out)
	}
	return doc
}

func encode(t *testing.T, doc sessionlist.Document) string {
	t.Helper()
	var out bytes.Buffer
	must(t, sessionlist.Encode(&out, doc))
	return out.String()
}

// row is s's row in doc.
func row(t *testing.T, doc sessionlist.Document, s fixturews.Session) sessionlist.Row {
	t.Helper()
	for _, r := range doc.Sessions {
		if r.Session.SessionID == s.ID {
			return r
		}
	}
	t.Fatalf("the document has no row for %s:\n%s", s.Instance, encode(t, doc))
	return sessionlist.Row{}
}

func names(doc sessionlist.Document, root string) []string {
	for _, w := range doc.Workspaces {
		if w.Root == root {
			return w.Names
		}
	}
	return nil
}

func contents(t testing.TB, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	must(t, err)
	return data
}

// replace writes body to path as the owner's own file, whatever is there.
func replace(t *testing.T, path, body string) {
	t.Helper()
	must(t, os.WriteFile(path, []byte(body), 0o600))
}

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// platforms are the operating systems and architectures niwa releases for.
var platforms = []string{"linux/amd64", "linux/arm64", "darwin/amd64", "darwin/arm64"}

const module = "github.com/tsukumogami/niwa"

// compiled is what the consumer's build compiles on any release platform:
// the modules, its own left out, and the packages of niwa's.
func compiled(t *testing.T, c *modserve.Consumer) (modules, packages map[string]bool) {
	t.Helper()
	modules, packages = map[string]bool{}, map[string]bool{}
	for _, p := range platforms {
		goos, goarch, _ := strings.Cut(p, "/")
		out, err := c.Go(t.Context(), []string{"GOOS=" + goos, "GOARCH=" + goarch},
			"list", "-deps", "-f", "{{with .Module}}{{if not .Main}}{{.Path}} {{$.ImportPath}}{{end}}{{end}}", "./...")
		must(t, err)
		for line := range strings.Lines(string(out)) {
			if mod, pkg, ok := strings.Cut(strings.TrimSpace(line), " "); ok {
				modules[mod] = true
				if mod == module {
					packages[strings.TrimPrefix(pkg, module+"/")] = true
				}
			}
		}
	}
	return modules, packages
}

// moduleDifferences names each module that is compiled and not on the
// committed list, and each on the list that isn't compiled.
func moduleDifferences(t *testing.T, modules map[string]bool) []string {
	t.Helper()
	listed := map[string]bool{}
	for _, m := range strings.Fields(string(contents(t, "compat/consumer/modules.txt"))) {
		listed[m] = true
	}
	var diff []string
	for _, m := range slices.Sorted(maps.Keys(modules)) {
		if !listed[m] {
			diff = append(diff, "the outside program compiles packages of "+m+", which isn't on the list")
		}
	}
	for _, m := range slices.Sorted(maps.Keys(listed)) {
		if !modules[m] {
			diff = append(diff, m+" is on the list, and the outside program compiles nothing of it")
		}
	}
	return diff
}

// The outside program's build, with no cgo, compiles packages of exactly the
// modules on the committed list, and nothing of niwa's command package.
func TestOutsideProgramModules(t *testing.T) {
	modules, packages := compiled(t, prepared(t))
	for _, d := range moduleDifferences(t, modules) {
		t.Error(d)
	}
	for _, engine := range []string{"internal/sessionlist", "internal/removalpass", "internal/instancelock", "internal/authcheck", "internal/callerplace"} {
		if !packages[engine] {
			t.Errorf("the outside program doesn't compile %s; it compiles %v", engine, slices.Sorted(maps.Keys(packages)))
		}
	}
	if packages["internal/cli"] {
		t.Error("the outside program compiles niwa's command package")
	}
}

// Importing another module in the listing's code shows in the comparison,
// by that module's name.
func TestAnotherModuleInTheListingIsNamed(t *testing.T) {
	root := copyCheckout(t)
	replace(t, filepath.Join(root, "internal", "sessionlist", "another.go"),
		"package sessionlist\n\nimport _ \"github.com/spf13/pflag\"\n")
	git(t, root, "add", "-A")
	c, err := modserve.Prepare(t.Context(), root, filepath.Join(root, "compat", "consumer"), t.TempDir())
	must(t, err)
	modules, _ := compiled(t, c)
	diff := moduleDifferences(t, modules)
	if len(diff) != 1 || !strings.Contains(diff[0], "github.com/spf13/pflag") {
		t.Errorf("the comparison says %q, want it to name github.com/spf13/pflag alone", diff)
	}
}

// unnamedFields is what go vet says of c, for structs of other packages built
// without field names, and empty when it says nothing.
func unnamedFields(t *testing.T, c *modserve.Consumer) string {
	t.Helper()
	if _, err := c.Go(t.Context(), nil, "vet", "-composites", "./..."); err != nil {
		return err.Error()
	}
	return ""
}

// The outside program names the fields of each struct it builds, in the
// folders below it too: a release may add a field to any exported struct.
func TestTheOutsideProgramNamesItsFields(t *testing.T) {
	c := prepared(t)
	if found := unnamedFields(t, c); found != "" {
		t.Error(found)
	}
	planted := *c
	planted.Dir = t.TempDir()
	must(t, os.CopyFS(planted.Dir, os.DirFS(c.Dir)))
	must(t, os.Mkdir(filepath.Join(planted.Dir, "below"), 0o755))
	replace(t, filepath.Join(planted.Dir, "below", "below.go"), "package below\n\nimport \""+module+"\"\n\nvar _ = []niwa.SessionsOptions{{\"\"}}\n")
	if found := unnamedFields(t, &planted); !strings.Contains(found, "below.go:5:") || !strings.Contains(found, "unkeyed fields") {
		t.Errorf("with a struct built without field names in a folder below the program, go vet says %q", found)
	}
}

// copyCheckout copies the files git tracks here to a repository of its own.
func copyCheckout(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	git(t, root, "init", "-q")
	for _, f := range strings.Split(strings.TrimSuffix(git(t, ".", "ls-files", "-z"), "\x00"), "\x00") {
		info, err := os.Lstat(f)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		to := filepath.Join(root, f)
		must(t, os.MkdirAll(filepath.Dir(to), 0o755))
		must(t, os.WriteFile(to, contents(t, f), info.Mode().Perm()))
	}
	return root
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %s: %v", strings.Join(args, " "), err)
	}
	return string(out)
}
