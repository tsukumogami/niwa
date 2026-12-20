package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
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
				t.Skip("the file system tells cases apart")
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
