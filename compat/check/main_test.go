package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/checkrun"
)

// The clone the tests check is a small library with no dependencies, so the
// check runs as it does on niwa without building niwa.
var clone = map[string]string{
	"go.mod":                 "module example.com/lib\n\ngo 1.26\n",
	"lib.go":                 "package lib\n\nfunc Answer() int { return 1 }\n",
	checkrun.ListFile:        "",
	consumerDir + "/go.mod":  "module example.com/outside\n\ngo 1.25\n\nrequire example.com/lib v0.0.0\n",
	consumerDir + "/main.go": "package main\n\nimport \"example.com/lib\"\n\nfunc main() { println(lib.Answer()) }\n",
}

// The go command gets nothing over the network here.
func TestMain(m *testing.M) {
	os.Setenv("GOPROXY", "off")
	os.Setenv("GOSUMDB", "off")
	os.Exit(m.Run())
}

const didNotRun = "compat-last-release: did not run: "

// newClone commits the clone's files, with changes in place of its own, and
// tags the commit after it v1.0.0's: a release that came before.
func newClone(t *testing.T, changes map[string]string) string {
	t.Helper()
	root := t.TempDir()
	run(t, root, "init", "-q")
	run(t, root, "commit", "-q", "--allow-empty", "-m", "a release with no outside program")
	run(t, root, "tag", "v1.0.0")
	for _, files := range []map[string]string{clone, changes} {
		for name, body := range files {
			write(t, root, name, body)
		}
	}
	run(t, root, "add", "-A")
	run(t, root, "commit", "-q", "-m", "an outside program")
	return root
}

func write(t *testing.T, root, name, body string) {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func run(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{
		"-c", "user.name=test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false", "-c", "core.hooksPath=/dev/null",
	}, args...)...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", args[0], err, out)
	}
}

func check(t *testing.T, root string) (string, error) {
	t.Helper()
	var out strings.Builder
	err := compatibility(t.Context(), &out, root)
	return out.String(), err
}

func TestTheFirstReleaseIsReportedAndDeclared(t *testing.T) {
	root := newClone(t, map[string]string{checkrun.ListFile: lastRelease + " no-earlier-release\n"})
	undeclared := newClone(t, map[string]string{checkrun.ListFile: "formats-frozen no-earlier-release\n"})
	for _, c := range []struct {
		name, root, ci string
		fails          bool
	}{
		{"declared in CI", root, "true", false},
		{"undeclared in CI", undeclared, "true", true},
		{"undeclared outside CI", undeclared, "", false},
	} {
		t.Setenv("CI", c.ci)
		out, err := check(t, c.root)
		if (err != nil) != c.fails {
			t.Errorf("%s: the check returned %v", c.name, err)
		}
		want := ""
		for _, p := range []string{"linux/amd64", "linux/arm64", "darwin/amd64", "darwin/arm64"} {
			want += "the outside program builds and vets against the checkout for " + p + "\n"
		}
		if want += didNotRun + "no-earlier-release\n"; out != want {
			t.Errorf("%s: the check printed\n%swant\n%s", c.name, out, want)
		}
	}
}

// Each check that finds a release to compare with refuses its own
// no-earlier-release line, and still makes the comparison.
func TestADeclaredFirstReleaseThatIsPastFails(t *testing.T) {
	stale := func(check string) string {
		return checkrun.ListFile + ` still declares "` + check + ` no-earlier-release"`
	}
	root := published(t)
	commit(t, root, map[string]string{
		checkrun.ListFile: lastRelease + " no-earlier-release\nformats-frozen no-earlier-release\n",
		"lib.go":          "package lib\n\nfunc Answer() int { return 1 }\n\nfunc Added() {}\n",
		noteV1:            editedBody,
	})
	for check, want := range map[string][]string{
		"compatibility":  {stale(lastRelease)},
		"formats-frozen": {stale("formats-frozen"), noteV1 + " was edited since v1.1.0"},
	} {
		status, stdout, stderr := runIn(t, root, check)
		if status != 1 {
			t.Errorf("%s exited %d, want 1", check, status)
		}
		for _, w := range want {
			if !strings.Contains(stderr, w) {
				t.Errorf("%s printed %q, want it to say %q", check, stderr, w)
			}
		}
		if check == "compatibility" && !strings.Contains(stdout, "v1.1.0") {
			t.Errorf("compatibility printed\n%s\nwant its comparison with v1.1.0", stdout)
		}
	}
}

func TestTheOutsideProgramHasToBuild(t *testing.T) {
	for name, c := range map[string]struct {
		changes map[string]string
		want    string
	}{
		"a name the library doesn't have": {
			map[string]string{"lib.go": "package lib\n\nfunc Other() int { return 1 }\n"},
			"doesn't pass go build for linux/amd64",
		},
		"a name one platform doesn't have": {
			map[string]string{"lib.go": "//go:build linux\n\npackage lib\n\nfunc Answer() int { return 1 }\n", "other.go": "package lib\n"},
			"doesn't pass go build for darwin/amd64",
		},
		"what vet refuses": {
			map[string]string{consumerDir + "/main.go": "package main\n\nimport (\n\t\"fmt\"\n\n\t\"example.com/lib\"\n)\n\nfunc main() { fmt.Printf(\"%s\\n\", lib.Answer()) }\n"},
			"doesn't pass go vet for linux/amd64",
		},
		"a replace directive": {
			map[string]string{consumerDir + "/go.mod": clone[consumerDir+"/go.mod"] + "\nreplace example.com/lib => ../..\n"},
			"has a replace directive",
		},
		"a module that isn't there": {
			map[string]string{consumerDir + "/go.mod": "module example.com/outside\n\ngo 1.25\n", consumerDir + "/main.go": "package main\n\nimport _ \"example.com/lib/gone\"\n\nfunc main() {}\n"},
			"couldn't be resolved",
		},
	} {
		if out, err := check(t, newClone(t, c.changes)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: the check returned %v and printed\n%s\nwant an error that says %q", name, err, out, c.want)
		}
	}
}

// What git doesn't track, and what is in a nested module, isn't in what the
// outside program gets.
func TestOnlyTheReleasedFilesAreServed(t *testing.T) {
	root := newClone(t, map[string]string{
		"lib.go":           "package lib\n",
		"nested/go.mod":    "module example.com/lib/nested\n\ngo 1.26\n",
		"nested/nested.go": "package nested\n",
	})
	write(t, root, "untracked.go", "package lib\n\nfunc Answer() int { return 1 }\n")
	if _, err := check(t, root); err == nil || !strings.Contains(err.Error(), "undefined: lib.Answer") {
		t.Errorf("with the function in a file git doesn't track, the check returned %v", err)
	}
	write(t, root, consumerDir+"/main.go", "package main\n\nimport _ \"example.com/lib/nested\"\n\nfunc main() {}\n")
	if _, err := check(t, root); err == nil || !strings.Contains(err.Error(), "couldn't be resolved") {
		t.Errorf("with a package of a nested module imported, the check returned %v", err)
	}
}

// While a merge isn't settled, git's index holds up to three sides of a file.
func TestAFileInAnUnsettledMergeIsServedOnce(t *testing.T) {
	root := released(t, map[string]string{"notes.txt": "first\n"})
	commit(t, root, map[string]string{"notes.txt": "second\n"})
	commit(t, root, map[string]string{"notes.txt": "third\n"})
	run(t, root, "read-tree", "-i", "-m", "HEAD~2", "HEAD", "HEAD~1")
	cmd := exec.Command("git", "ls-files", "--unmerged")
	cmd.Dir = root
	if out, err := cmd.Output(); err != nil || strings.Count(string(out), "\tnotes.txt\n") != 3 {
		t.Fatalf("the index holds %q (%v), want three sides of notes.txt", out, err)
	}
	passing(t, root, "with a merge not settled")
}

func TestEarlierRelease(t *testing.T) {
	for name, c := range map[string]struct {
		git [][]string
		tag string
		why checkrun.Condition
	}{
		"no release holds the program": {nil, "", checkrun.NoEarlierRelease},
		"no release tag":               {[][]string{{"tag", "-d", "v1.0.0"}, {"tag", "v1"}, {"tag", "v1.0.1-rc.1"}}, "", checkrun.ReleaseUnfetchable},
		"the commit is a release":      {[][]string{{"tag", "v1.1.0"}}, "", checkrun.NoEarlierRelease},
		"the last release holds it": {[][]string{{"tag", "v1.9.0"}, {"commit", "--allow-empty", "-m", "next"}, {"tag", "v1.10.0"},
			{"commit", "--allow-empty", "-m", "next"}}, "v1.10.0", ""},
		"a release on another branch holds it": {[][]string{{"tag", "v1.1.0"}, {"checkout", "-q", "v1.0.0"}, {"commit", "--allow-empty", "-m", "next"}},
			"", checkrun.NoEarlierRelease},
	} {
		root := newClone(t, nil)
		for _, args := range c.git {
			run(t, root, args...)
		}
		tag, why, err := earlierRelease(t.Context(), root, consumerModule)
		if err != nil || tag != c.tag || why != c.why {
			t.Errorf("%s: earlierRelease gave %q, %q and %v, want %q and %q", name, tag, why, err, c.tag, c.why)
		}
	}
	shallow := t.TempDir()
	run(t, shallow, "clone", "-q", "--depth", "1", "file://"+newClone(t, nil), "clone")
	shallow = filepath.Join(shallow, "clone")
	run(t, shallow, "tag", "v1.0.0")
	if tag, why, err := earlierRelease(t.Context(), shallow, consumerModule); err != nil || tag != "" || why != checkrun.ReleaseUnfetchable {
		t.Errorf("in a shallow clone, earlierRelease gave %q, %q and %v", tag, why, err)
	}
}

// installed makes the PATH hold nothing but the given programs, each this
// host's own or, for one in broken, a program that exits with an error.
func installed(t *testing.T, programs, broken []string) {
	t.Helper()
	dir := t.TempDir()
	add := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range programs {
		path, err := exec.LookPath(name)
		if err != nil {
			t.Fatal(err)
		}
		add(name, "exec '"+path+"' \"$@\"")
	}
	for _, name := range broken {
		add(name, "echo '"+name+" is broken' >&2; exit 1")
	}
	t.Setenv("PATH", dir)
}

func TestAMissingProgramIsReported(t *testing.T) {
	undeclared := newClone(t, nil)
	declared := newClone(t, map[string]string{checkrun.ListFile: "compatibility tool-missing\nformats-frozen tool-missing\n"})
	for _, c := range []struct {
		check string
		has   []string
	}{
		{"compatibility", nil}, {"compatibility", []string{"go"}}, {"compatibility", []string{"git"}},
		{"formats-frozen", nil}, {"formats-frozen", []string{"go"}},
	} {
		for _, k := range []struct {
			name, root, ci string
			status         int
		}{
			{"undeclared in CI", undeclared, "true", 1},
			{"declared in CI", declared, "true", 0},
			{"undeclared outside CI", undeclared, "", 0},
		} {
			t.Run(strings.Join(append([]string{c.check, "with"}, c.has...), " ")+", "+k.name, func(t *testing.T) {
				installed(t, c.has, nil)
				t.Setenv("CI", k.ci)
				status, stdout, stderr := runIn(t, k.root, c.check)
				if status != k.status || stdout != c.check+": did not run: tool-missing\n" || strings.Contains(stderr, checkrun.ListFile) != (status == 1) {
					t.Errorf("the check exited %d and printed %q and %q, want %d", status, stdout, stderr, k.status)
				}
			})
		}
	}

	root := published(t)
	installed(t, []string{"git"}, nil)
	if status, stdout, stderr := frozen(t, root); status != 0 || stdout != "every definition v1.1.0 holds is as it was released (2)\n" || stderr != "" {
		t.Errorf("without the go command, formats-frozen exited %d and printed %q and %q", status, stdout, stderr)
	}
}

// A program that is there and fails is a failure, wherever the check runs.
func TestAProgramThatFailsIsNotMissing(t *testing.T) {
	root := newClone(t, nil)
	for _, c := range []struct{ check, broken, other string }{
		{"compatibility", "git", "go"}, {"compatibility", "go", "git"}, {"formats-frozen", "git", "go"},
	} {
		for _, ci := range []string{"true", ""} {
			t.Run(c.check+" with a broken "+c.broken+", CI="+ci, func(t *testing.T) {
				installed(t, []string{c.other}, []string{c.broken})
				t.Setenv("CI", ci)
				if status, stdout, stderr := runIn(t, root, c.check); status != 1 || stdout != "" || !strings.Contains(stderr, c.broken+" is broken") {
					t.Errorf("the check exited %d and printed %q and %q, want the program's own error", status, stdout, stderr)
				}
			})
		}
	}
}

// The commit descends from a release that holds the outside program and the
// definitions, and the clone can't show it. The committed list lets neither
// check pass in CI.
func TestAReleaseTheCloneCantShowFailsInCI(t *testing.T) {
	list, err := os.ReadFile(filepath.Join("..", "..", checkrun.ListFile))
	if err != nil {
		t.Fatal(err)
	}
	full := published(t)
	write(t, full, checkrun.ListFile, string(list))
	commit(t, full, nil)
	shallow := filepath.Join(t.TempDir(), "clone")
	run(t, t.TempDir(), "clone", "-q", "--depth", "1", "file://"+full, shallow)
	noTags := filepath.Join(t.TempDir(), "clone")
	run(t, t.TempDir(), "clone", "-q", "--no-tags", "file://"+full, noTags)
	for where, root := range map[string]string{"a shallow clone": shallow, "a clone with no release tag": noTags} {
		for check, name := range map[string]string{"compatibility": lastRelease, "formats-frozen": "formats-frozen"} {
			for ci, want := range map[string]int{"true": 1, "": 0} {
				t.Setenv("CI", ci)
				status, stdout, stderr := runIn(t, root, check)
				if status != want || !strings.HasSuffix(stdout, name+": did not run: release-unfetchable\n") || strings.Contains(stderr, checkrun.ListFile) != (want == 1) {
					t.Errorf("in %s with CI=%q, %s exited %d and printed\n%s\nand %q, want %d", where, ci, check, status, stdout, stderr, want)
				}
			}
		}
	}
}
