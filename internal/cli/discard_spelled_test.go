package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// discardCounts discards bench and the job directory's notes.md with args,
// which name the workspace and the instance in some spelling, and asserts
// that a pass from the workspace's own path then moves both and removes the
// instance.
func (f discardCmdFixture) discardCounts(t *testing.T, args ...string) {
	t.Helper()
	writeTestFile(t, filepath.Join(f.jobsDir, passSessionID[:8], "notes.md"), "notes\n")
	withTerminal("abcd2345\n")
	cmd := newDiscardCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(append(args, "bench", "job:notes.md"))
	if err := cmd.Execute(); err != nil {
		t.Fatalf("discard: %v\n%s", err, out.String())
	}
	if res := f.markedPass.run(t); res.Reaped != 1 {
		t.Fatalf("reaped %d, want 1: the discard doesn't count\n%s", res.Reaped, f.stderr.String())
	}
	if _, err := os.Lstat(f.inst); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the instance is still there: %v", err)
	}
	_, files := f.keptParts(t)
	if want := "discarded/bench/a.csv discarded/bench/b.csv discarded/job:/notes.md entry.json"; strings.Join(files, " ") != want {
		t.Errorf("the entry holds %q, want %s", files, want)
	}
}

// A discard made through another spelling of the workspace is the one a reap
// from its real path reads: the ledger entry is under the same root, and the
// session's mapping, recorded through a spelling of its own, is found for a
// job: path.
func TestDiscard_CountsThroughASpelledWorkspace(t *testing.T) {
	for _, how := range []string{"symlink", "case"} {
		for _, flag := range []bool{false, true} {
			name := how + ", from the working directory"
			if flag {
				name = how + ", with --workspace"
			}
			t.Run(name, func(t *testing.T) {
				f := newDiscardCmdFixture(t)
				f.appendConfig(t, "\n[session.removal]\njob_scratch = \"unique\"\n")
				asked := spelledRoot(t, f.root, how)
				respellMapping(t, f.root, passSessionID, filepath.Join(asked, "test-ws-pass"))
				if flag {
					f.discardCounts(t, "--workspace", asked, "test-ws-pass")
					return
				}
				chdirTo(t, asked)
				t.Setenv("PWD", asked)
				f.discardCounts(t, "test-ws-pass")
			})
		}
	}
}

// A name that finds the instance, though it isn't its directory's own, is
// recorded under the instance's own name, the one a reap reads.
func TestDiscard_CountsForASpelledInstanceName(t *testing.T) {
	for how, name := range map[string]string{"a link beside it": "alias", "another case": "TEST-WS-pass"} {
		t.Run(how, func(t *testing.T) {
			f := newDiscardCmdFixture(t)
			f.appendConfig(t, "\n[session.removal]\njob_scratch = \"unique\"\n")
			named := filepath.Join(f.root, name)
			if how == "a link beside it" {
				if err := os.Symlink(f.inst, named); err != nil {
					t.Fatal(err)
				}
			} else if _, err := os.Stat(named); err != nil {
				notSpelledHere(t, err)
			}
			withTerminal("abcd2345\n")
			if _, err := f.discard(t, name, "bench"); err != nil {
				t.Fatal(err)
			}
			if have := f.read(); have.Record == nil {
				t.Fatalf("the discard isn't recorded for the instance: %+v", have)
			}
			f.discardCounts(t, "--workspace", f.root, name)
		})
	}
}

// ownFileSpellings name niwa's own files, and Claude Code's, in ways only
// some disks open: in another letter case, and with the single character some
// file systems fold to "st".
var ownFileSpellings = []string{
	".NIWA/instance.json", ".niwa/INSTANCE.JSON", ".niwa/in\ufb06ance.json", "job:STATE.JSON", "job:\ufb06ate.json",
}

// spellingName is p as a subtest's name, in ASCII: the test's name is in its
// temporary directory's path, and niwa refuses a remote whose URL isn't ASCII.
func spellingName(p string) string { return strings.ReplaceAll(p, "\ufb06", "(st)") }

// notSpelledHere skips a test that needs the disk to open a file by another
// spelling of its name, on a disk that tells the spellings apart. On macOS
// in CI (GOOS darwin with CI set) it fails instead: the runners' disk opens
// the other spelling, a skip there wouldn't show in the log, and no other
// job runs the test.
func notSpelledHere(t *testing.T, err error) {
	t.Helper()
	if runtime.GOOS == "darwin" && os.Getenv("CI") != "" {
		t.Fatalf("the disk tells the spellings apart, so this tests nothing: %v", err)
	}
	t.Skipf("the disk tells the spellings apart: %v", err)
}

// namedPath is where the unit's file that a record names p is.
func (f markedPass) namedPath(p string) string {
	if rel, ok := strings.CutPrefix(p, "job:"); ok {
		return filepath.Join(f.jobsDir, passSessionID[:8], rel)
	}
	return filepath.Join(f.inst, p)
}

// opensOwnFile skips the test unless this disk opens the unit's file at p.
func (f markedPass) opensOwnFile(t *testing.T, p string) {
	t.Helper()
	if _, err := os.Stat(f.namedPath(p)); err != nil {
		notSpelledHere(t, err)
	}
}

// niwa's own files are refused in every spelling the disk opens them by,
// before the person is asked anything.
func TestDiscard_RefusesNiwasOwnFilesInAnotherSpelling(t *testing.T) {
	for _, p := range ownFileSpellings {
		t.Run(spellingName(p), func(t *testing.T) {
			f := newDiscardCmdFixture(t)
			f.opensOwnFile(t, p)
			argLists := [][]string{{"test-ws-pass", p}}
			if !strings.HasPrefix(p, "job:") {
				argLists = append(argLists, []string{"--patch", p, "test-ws-pass", "bench"})
			}
			for _, args := range argLists {
				tty := withTerminal("abcd2345\n")
				if _, err := f.discard(t, args...); err == nil {
					t.Errorf("%q was taken", args)
				}
				if tty.shown.Len() != 0 {
					t.Errorf("%q prompted: %q", args, tty.shown.String())
				}
			}
			f.nothingWritten(t)
		})
	}
}

// A record already written that names one of those files never moves it: when
// the removal fails, the instance and the session still have their own state.
func TestDiscard_APassNeverMovesNiwasOwnFiles(t *testing.T) {
	for _, p := range ownFileSpellings {
		t.Run(spellingName(p), func(t *testing.T) {
			f := newDiscardCmdFixture(t)
			f.opensOwnFile(t, p)
			if err := os.RemoveAll(filepath.Join(f.inst, "bench")); err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			b, err := json.Marshal(removal.DiscardRecord{Schema: removal.DiscardSchema, Instance: "test-ws-pass",
				Paths: removal.NewDiscardPaths(nil, []string{p}, passSessionID, "dana", now)})
			if err != nil {
				t.Fatal(err)
			}
			if err := f.ledger().WriteRecord(f.inst, removal.DiscardName, b, removal.WriterDiscard, now); err != nil {
				t.Fatal(err)
			}
			f.fake.rmErr = errors.New("claude rm: exit status 1")
			if res := f.markedPass.run(t); res.Reaped != 0 {
				t.Fatalf("reaped %d, want the removal to fail\n%s", res.Reaped, f.stderr.String())
			}
			if len(f.fake.removed) != 1 {
				t.Fatalf("claude rm calls %q, want the one that failed\n%s", f.fake.removed, f.stderr.String())
			}
			for _, own := range []string{filepath.Join(f.inst, ".niwa", "instance.json"), filepath.Join(f.jobsDir, passSessionID[:8], "state.json")} {
				if _, err := os.Stat(own); err != nil {
					t.Errorf("the pass moved %s: %v\n%s", own, err, f.stderr.String())
				}
			}
		})
	}
}

// A discard releases files, not the question of whose instance it is: one
// that a mapping might name, at a path that can't be resolved, is kept with
// everything in it.
func TestDiscard_AnUnresolvedMappingStillKeepsTheUnit(t *testing.T) {
	for name, set := range map[string]func(*testing.T, discardCmdFixture){
		"the only mapping": func(t *testing.T, f discardCmdFixture) {
			respellMapping(t, f.root, passSessionID, loopedPath(t, "test-ws-pass"))
		},
		"a second mapping": func(t *testing.T, f discardCmdFixture) {
			if err := workspace.WriteSessionMapping(f.root, workspace.SessionMapping{
				SessionID: otherMappedID, InstanceName: "test-ws-pass", InstancePath: loopedPath(t, "other"), Agent: "claude", Ephemeral: true,
			}); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newDiscardCmdFixture(t)
			set(t, f)
			withTerminal("abcd2345\n")
			if _, err := f.discard(t, "test-ws-pass", "bench"); err != nil {
				t.Fatal(err)
			}
			if have := f.read(); have.Record == nil {
				t.Fatalf("the discard isn't recorded: %+v", have)
			}
			if res := f.markedPass.run(t); res.Reaped != 0 || len(*f.removed) != 0 {
				t.Fatalf("reaped %d, removed %v, want the unit kept\n%s", res.Reaped, *f.removed, f.stderr.String())
			}
			for _, p := range []string{"bench/a.csv", "bench/b.csv"} {
				if _, err := os.Stat(filepath.Join(f.inst, p)); err != nil {
					t.Errorf("%s was moved: %v", p, err)
				}
			}
			answer, checks := askFrom(t, f.root)
			if answer == "" || answer == clidoc.AnswerRemoved || !strings.Contains(checks, "can't be resolved") {
				t.Errorf("the question answers %s: %s; want the unit kept for the mapping", answer, checks)
			}
		})
	}
}
