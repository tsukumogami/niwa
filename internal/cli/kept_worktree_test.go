package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removalpass"
)

// A keep record can name an untracked file in a linked worktree. The move
// into the kept set takes it before the worktree goes, so the status read
// before that doesn't count it as a change. Everything else there still does.
func TestPass_ANamedFileInAWorktree(t *testing.T) {
	// foldersAsOne sets git's own default, an untracked folder reported as
	// one line, in the repository. niwa's status reads ask for every file
	// whatever the configuration says, so the folder's other files count.
	foldersAsOne := func(t *testing.T, wt string) { passGit(t, wt, "config", "status.showUntrackedFiles", "normal") }
	tests := []struct {
		name string
		// file is the one the record names, in the worktree.
		file string
		// change runs once the record is written.
		change func(t *testing.T, wt string)
		// want is in the reason the unit is kept for, "" when it goes.
		want string
	}{
		{name: "the named file alone", file: "results.csv"},
		{name: "a name with a space and a letter outside ASCII", file: "résultats du jour.csv"},
		{name: "a name git quotes", file: "a \"b\"\tc.csv"},
		{name: "a named file alone in an untracked folder", file: "out/results.csv", change: foldersAsOne},
		{
			name: "one named file of two in an untracked folder",
			file: "out/results.csv",
			change: func(t *testing.T, wt string) {
				foldersAsOne(t, wt)
				writeTestFile(t, filepath.Join(wt, "out", "other.csv"), "3,4\n")
			},
			want: "out/other.csv",
		},
		{
			name:   "another untracked file",
			file:   "results.csv",
			change: func(t *testing.T, wt string) { writeTestFile(t, filepath.Join(wt, "other.csv"), "3,4\n") },
			want:   "other.csv",
		},
		{
			name:   "the named file changed since",
			file:   "results.csv",
			change: func(t *testing.T, wt string) { writeTestFile(t, filepath.Join(wt, "results.csv"), "5,6\n") },
			want:   "named by the keep record",
		},
		{
			name:   "the named file staged",
			file:   "results.csv",
			change: func(t *testing.T, wt string) { passGit(t, wt, "add", "results.csv") },
			want:   "results.csv",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := swapPassUnit(t)
			wt := filepath.Join(f.inst, "wt")
			named := filepath.Join(wt, filepath.FromSlash(tc.file))
			writeTestFile(t, named, "1,2\n")
			writeNamingKeep(t, f.inst, "wt/"+tc.file)
			if tc.change != nil {
				tc.change(t, wt)
			}
			removed := realRemoval(t)
			res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "" {
				if res.Reaped != 1 || len(*removed) != 1 || exists(f.inst) {
					t.Fatalf("reaped %d, removed %v, kept %+v; want the unit reaped\nstderr:\n%s", res.Reaped, *removed, res.Kept, f.stderr.String())
				}
				entries := keptEntriesOf(t, f.root, f.inst)
				if len(entries) != 1 {
					t.Fatalf("kept-set entries: %v; want one", entries)
				}
				if got, err := os.ReadFile(filepath.Join(entries[0], "files", "wt", filepath.FromSlash(tc.file))); err != nil || string(got) != "1,2\n" {
					t.Fatalf("the kept file: %q, %v", got, err)
				}
				return
			}
			if res.Reaped != 0 || len(*removed) != 0 || !exists(named) {
				t.Fatalf("reaped %d, removed %v; want the unit kept with its file\nstderr:\n%s", res.Reaped, *removed, f.stderr.String())
			}
			if len(res.Kept) != 1 || !strings.Contains(res.Kept[0].Reason+res.Kept[0].Check.Evidence, tc.want) {
				t.Fatalf("kept %+v; want the unit kept with %q", res.Kept, tc.want)
			}
		})
	}
}

// The same changes made after the re-read, planted at the pass's one claude
// listing, just before the worktree's status is read. Another file there, or
// the named one staged, stops at that status. The named file's own content
// isn't in the status, so the move, which hashes it again, has to refuse.
func TestPass_ALateChangeBesideANamedFileInAWorktree(t *testing.T) {
	tests := []struct {
		name  string
		plant func(t *testing.T, wt string)
		want  string
	}{
		{
			name:  "another untracked file",
			plant: func(t *testing.T, wt string) { writeTestFile(t, filepath.Join(wt, "out", "other.csv"), "3,4\n") },
			want:  "changed during the pass: wt/out/other.csv",
		},
		{
			name:  "the named file staged",
			plant: func(t *testing.T, wt string) { passGit(t, wt, "add", "out/results.csv") },
			want:  "changed during the pass: wt/out/results.csv",
		},
		{
			name:  "the named file changed",
			plant: func(t *testing.T, wt string) { writeTestFile(t, filepath.Join(wt, "out", "results.csv"), "5,6\n") },
			want:  "named by the keep record and changed since it was recorded: wt/out/results.csv",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := swapPassUnit(t)
			wt := filepath.Join(f.inst, "wt")
			named := filepath.Join(wt, "out", "results.csv")
			writeTestFile(t, named, "1,2\n")
			writeNamingKeep(t, f.inst, "wt/out/results.csv")
			list := removalpass.ListClaudeSessionsFunc
			planted := false
			removalpass.ListClaudeSessionsFunc = func(ctx context.Context) ([]removalpass.ClaudeSessionRow, error) {
				if !planted {
					planted = true
					tc.plant(t, wt)
				}
				return list(ctx)
			}
			removed := realRemoval(t)
			res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
			if err != nil {
				t.Fatal(err)
			}
			if !planted || res.Reaped != 0 || len(*removed) != 0 || !exists(named) {
				t.Fatalf("planted %t, reaped %d, removed %v; want the unit kept with its file\nstderr:\n%s", planted, res.Reaped, *removed, f.stderr.String())
			}
			if len(res.Kept) != 1 || !strings.Contains(res.Kept[0].Reason, tc.want) {
				t.Fatalf("kept %+v; want the unit kept with %q", res.Kept, tc.want)
			}
		})
	}
}
