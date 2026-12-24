package removal

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func worktreeEnv(t *testing.T, f wtFixture) *Env {
	t.Helper()
	e := NewEnv(filepath.Dir(f.instance), t.TempDir(), os.Getenv("PATH"))
	t.Cleanup(e.Close)
	return e
}

func TestFindWorktrees_ListsTheLinkedWorktreesInsideTheInstance(t *testing.T) {
	f := newWorktreeFixture(t)
	got := FindWorktrees(context.Background(), f.instance)
	if len(got) != 1 || got[0].Rel != "wt" || got[0].WorkTree != f.wt || got[0].AdminDir != f.admin {
		t.Fatalf("FindWorktrees = %+v; want wt with %s", got, f.admin)
	}
}

func TestWorktreeStatus_ReportsEveryChangeAndNothingWhenClean(t *testing.T) {
	f := newWorktreeFixture(t)
	gitRun(t, f.wt, "add", "deep")
	gitRun(t, f.wt, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "deep")
	e := worktreeEnv(t, f)
	w := Worktree{Rel: "wt", WorkTree: f.wt, AdminDir: f.admin}
	got, err := e.WorktreeStatus(context.Background(), w)
	if err != nil || len(got) != 0 {
		t.Fatalf("clean status = %q, %v; want no entry", got, err)
	}
	writeFile(t, filepath.Join(f.wt, "new.txt"), "new\n")
	writeFile(t, filepath.Join(f.wt, "README"), "changed\n")
	got, err = e.WorktreeStatus(context.Background(), w)
	if err != nil || len(got) != 2 || !strings.Contains(strings.Join(got, ","), "new.txt") || !strings.Contains(strings.Join(got, ","), "README") {
		t.Fatalf("status = %q, %v; want README and new.txt", got, err)
	}
}

func TestWorktreeStatus_AKeyThatNamesAProgramIsTheError(t *testing.T) {
	f := newWorktreeFixture(t)
	gitRun(t, f.clone, "config", "filter.x.clean", "cat")
	e := worktreeEnv(t, f)
	_, err := e.WorktreeStatus(context.Background(), Worktree{Rel: "wt", WorkTree: f.wt, AdminDir: f.admin})
	if err == nil || !strings.Contains(err.Error(), "repository configuration names a program: filter.x.clean") {
		t.Fatalf("status err = %v; want the key named", err)
	}
}

// A key added after the read ahead of the status can start a program, so the
// read after the status says one may have run.
func TestWorktreeStatus_AKeyAddedAfterTheFirstReadSaysAProgramMayHaveRun(t *testing.T) {
	for _, planted := range []bool{true, false} {
		t.Run(fmt.Sprintf("planted %t", planted), func(t *testing.T) {
			f := newWorktreeFixture(t)
			script, marker := markerScript(t)
			writeFile(t, filepath.Join(f.clone, ".git", "info", "attributes"), "* filter=x\n")
			later := time.Now().Add(time.Hour)
			if err := os.Chtimes(filepath.Join(f.wt, "README"), later, later); err != nil {
				t.Fatal(err)
			}
			e := worktreeEnv(t, f)
			var log callLog
			log.before = func(c gitCall, _ int) {
				if planted && c.args[0] == "status" {
					gitRun(t, f.clone, "config", "filter.x.clean", script)
				}
			}
			log.attach(e)

			_, err := e.WorktreeStatus(context.Background(), Worktree{Rel: "wt", WorkTree: f.wt, AdminDir: f.admin})

			if !planted {
				if err != nil {
					t.Fatalf("status err = %v with nothing planted; want none", err)
				}
				return
			}
			if _, statErr := os.Stat(marker); statErr != nil {
				t.Fatal("the status didn't run the planted filter, so this shows nothing")
			}
			if err == nil || !strings.Contains(err.Error(), "a program may have run during git status: repository configuration names a program: filter.x.clean") {
				t.Fatalf("status err = %v; want the key named and that a program may have run", err)
			}
		})
	}
}

// unnamed leaves out only the untracked files the keep record names, at the
// worktree they are in.
func TestKeepRead_Unnamed(t *testing.T) {
	const quoted = "r\u00e9sultats du \"jour\".csv"
	inst := keptInstance(t, map[string]string{"wt/results.csv": "1,2\n", "wt/out/a.csv": "3\n", "wt/" + quoted: "4\n"})
	recordKeep(t, inst,
		KeepFile{Path: "wt/results.csv", SHA256: sumOf("1,2\n")},
		KeepFile{Path: "wt/out/a.csv", SHA256: sumOf("3\n")},
		KeepFile{Path: "wt/" + quoted, SHA256: sumOf("4\n")})
	k := ReadKeep(Base{Instance: inst})
	if k.Err != nil {
		t.Fatal(k.Err)
	}
	tests := []struct {
		name         string
		rel          string
		status, want []string
	}{
		{"a named file", "wt", []string{"untracked results.csv"}, nil},
		{"a named file with spaces, quotes and a letter outside ASCII", "wt", []string{"untracked " + quoted}, nil},
		{"one beside it", "wt", []string{"untracked late.csv", "untracked results.csv"}, []string{"untracked late.csv"}},
		{"a named file staged since", "wt", []string{"staged results.csv"}, []string{"staged results.csv"}},
		{"a named file that is tracked and changed", "wt", []string{"changed results.csv"}, []string{"changed results.csv"}},
		{"a directory holding a named file", "wt", []string{"untracked out/"}, []string{"untracked out/"}},
		{"a directory where the named file was", "wt", []string{"untracked results.csv/"}, []string{"untracked results.csv/"}},
		{"the same name in another worktree", "wt2", []string{"untracked results.csv"}, []string{"untracked results.csv"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := k.unnamed(tc.rel, tc.status); !slices.Equal(got, tc.want) {
				t.Fatalf("unnamed = %q; want %q", got, tc.want)
			}
		})
	}
	unread := KeepRead{Err: errors.New("damaged"), Files: k.Files}
	if got := unread.unnamed("wt", []string{"untracked results.csv"}); len(got) != 1 {
		t.Fatalf("a record that can't be read left out a file: %q", got)
	}
}
