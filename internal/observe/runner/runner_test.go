package runner

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// fakeClaude writes the fake runner into a fresh directory and returns that
// directory. Every run, whatever its arguments, first creates the file "ran"
// beside the script, so a test can tell whether the program was started at all.
func fakeClaude(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\n: > \"$(dirname \"$0\")/ran\"\n" + body
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

const fakeBody = `case "$*" in
  "agents --json --all") printf '[{"id":"aaaaaaaa","sessionId":"aaaaaaaa-1111","pid":4242,"status":"busy","state":"working","kind":"background"}]\n' ;;
  "--version") printf '2.1.332 (Claude Code)\nsecond line\n' ;;
  *) exit 3 ;;
esac
`

func ran(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, "ran"))
	return err == nil
}

func TestRunRefusesEveryOtherArgumentVector(t *testing.T) {
	dir := fakeClaude(t, fakeBody)
	e, err := New(dir, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, argv := range [][]string{
		nil,
		{},
		{"rm", "x"},
		{"agents", "--json"},
		{"agents", "--all", "--json"},
		{"agents", "--json", "--all", "--extra"},
		{"--bg"},
		{"--bg", "do a thing"},
		{"stop", "x"},
		{"attach", "x"},
		{"--resume", "x"},
		{"--version", "--json"},
		{"-p", "hello"},
		{"agents --json --all"},
	} {
		if _, err := e.run(context.Background(), argv...); err == nil {
			t.Errorf("argv %q was run", argv)
		}
		if ran(dir) {
			t.Fatalf("argv %q started the runner", argv)
		}
	}
}

func TestListAndVersion(t *testing.T) {
	dir := fakeClaude(t, fakeBody)
	e, err := New(dir, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	l, err := e.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []Row{{ID: "aaaaaaaa", SessionID: "aaaaaaaa-1111", PID: 4242, Status: "busy", State: "working"}}
	if !reflect.DeepEqual(l.Rows, want) {
		t.Fatalf("rows = %+v, want %+v", l.Rows, want)
	}
	v, err := e.Version(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if v != "2.1.332 (Claude Code)" {
		t.Fatalf("version = %q", v)
	}
	if !ran(dir) {
		t.Fatal("the allowed calls never ran the runner")
	}
}

func TestRunsFromTheGivenDirectoryWithStdinClosed(t *testing.T) {
	dir := fakeClaude(t, `pwd > "$(dirname "$0")/cwd"
if read -r line; then echo "stdin had input" > "$(dirname "$0")/stdin"; fi
printf '[]'
`)
	work := t.TempDir()
	e, err := New(dir, work)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.List(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "cwd"))
	if err != nil {
		t.Fatal(err)
	}
	wantDir, _ := filepath.EvalSymlinks(work)
	if gotDir, _ := filepath.EvalSymlinks(strings.TrimSpace(string(got))); gotDir != wantDir {
		t.Fatalf("ran from %s, want %s", gotDir, wantDir)
	}
	if _, err := os.Lstat(filepath.Join(dir, "stdin")); err == nil {
		t.Fatal("the runner read input on stdin")
	}
}

func TestFailuresAreErrors(t *testing.T) {
	for name, body := range map[string]string{
		"non-zero exit":   "printf '[]'; exit 1\n",
		"invalid listing": "printf 'not json'\n",
		"endless output":  "exec cat /dev/zero\n",
		"empty version":   "printf '\\n'\n",
	} {
		t.Run(name, func(t *testing.T) {
			e, err := New(fakeClaude(t, body), t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if name == "empty version" {
				if _, err := e.Version(context.Background()); err == nil {
					t.Fatal("an empty version was accepted")
				}
				return
			}
			if _, err := e.List(context.Background()); err == nil {
				t.Fatal("the listing was accepted")
			}
		})
	}
}

func TestVersionLineIsCappedAndClean(t *testing.T) {
	got, err := versionLine([]byte("  2.1\x1b[31m.332\u202e " + strings.Repeat("x", 500) + "\nnext"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) > maxVersion || strings.ContainsAny(got, "\x1b\u202e\n") || !strings.HasPrefix(got, "2.1[31m.332") {
		t.Fatalf("version line = %q", got)
	}
}

func TestResolve(t *testing.T) {
	t.Run("first absolute entry wins, symlinks resolved", func(t *testing.T) {
		first := fakeClaude(t, fakeBody)
		linkDir := t.TempDir()
		if err := os.Symlink(filepath.Join(first, "claude"), filepath.Join(linkDir, "claude")); err != nil {
			t.Fatal(err)
		}
		second := fakeClaude(t, fakeBody)
		got, err := Resolve(strings.Join([]string{linkDir, second}, string(os.PathListSeparator)))
		if err != nil {
			t.Fatal(err)
		}
		want, _ := filepath.EvalSymlinks(filepath.Join(first, "claude"))
		if got != want {
			t.Fatalf("resolved %s, want %s", got, want)
		}
	})

	t.Run("relative and empty entries are never searched", func(t *testing.T) {
		dir := fakeClaude(t, fakeBody)
		chdir(t, dir)
		if _, err := Resolve(".:bin::" + string(os.PathListSeparator)); err == nil {
			t.Fatal("a relative PATH entry was searched")
		}
	})

	t.Run("not a program is passed over", func(t *testing.T) {
		notExec := t.TempDir()
		if err := os.WriteFile(filepath.Join(notExec, "claude"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		isDir := t.TempDir()
		if err := os.Mkdir(filepath.Join(isDir, "claude"), 0o755); err != nil {
			t.Fatal(err)
		}
		real := fakeClaude(t, fakeBody)
		got, err := Resolve(strings.Join([]string{notExec, isDir, real}, string(os.PathListSeparator)))
		if err != nil {
			t.Fatal(err)
		}
		if want, _ := filepath.EvalSymlinks(filepath.Join(real, "claude")); got != want {
			t.Fatalf("resolved %s, want %s", got, want)
		}
	})

	t.Run("group or world writable is refused", func(t *testing.T) {
		for _, mode := range []os.FileMode{0o775, 0o757} {
			dir := fakeClaude(t, fakeBody)
			if err := os.Chmod(filepath.Join(dir, "claude"), mode); err != nil {
				t.Fatal(err)
			}
			later := fakeClaude(t, fakeBody)
			if _, err := Resolve(dir + string(os.PathListSeparator) + later); err == nil {
				t.Errorf("mode %04o was accepted", mode)
			}
		}
	})

	t.Run("another user's binary is refused", func(t *testing.T) {
		orig := currentUID
		currentUID = func() int { return os.Getuid() + 1 }
		t.Cleanup(func() { currentUID = orig })
		if os.Getuid() == 0 {
			t.Skip("a root-owned binary is trusted, and every file is root's here")
		}
		if _, err := Resolve(fakeClaude(t, fakeBody)); err == nil {
			t.Fatal("a binary owned by another user was accepted")
		}
	})

	t.Run("none", func(t *testing.T) {
		if _, err := Resolve(t.TempDir()); err == nil {
			t.Fatal("resolved a claude that isn't there")
		}
		if _, err := New(t.TempDir(), "relative"); err == nil {
			t.Fatal("a relative working directory was accepted")
		}
	})
}

func TestUnavailable(t *testing.T) {
	r := Unavailable(os.ErrNotExist)
	if _, err := r.List(context.Background()); err == nil {
		t.Fatal("List succeeded")
	}
	if _, err := r.Version(context.Background()); err == nil {
		t.Fatal("Version succeeded")
	}
}

func chdir(t *testing.T, dir string) {
	t.Helper()
	prev, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(prev) })
}
