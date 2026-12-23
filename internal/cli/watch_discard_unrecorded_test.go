package cli

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The session in the instance of a review whose record holds no session id,
// and a second one.
const (
	unrecordedID    = "abcd1234-0000-4000-8000-000000000001"
	unrecordedShort = "abcd1234"
	secondID        = "beef1234-0000-4000-8000-000000000002"
	secondShort     = "beef1234"
)

// unrecordedReview stages one review whose session Claude Code lists as
// running and whose record holds no session id. It returns the session's job
// directory too.
func unrecordedReview(t *testing.T) (*discardEnv, watch.StagedRecord, string) {
	t.Helper()
	d, rec, jobDir := judgeFirstReview(t)
	d.destroyForReal()
	writeReviewMapping(io.Discard, d.root, rec)
	if _, err := workspace.ReadSessionMapping(d.root, unrecordedID); err != nil {
		t.Fatal(err)
	}
	rec.SessionID, rec.ShortID = "", ""
	if err := watch.SaveStagedRecord(d.root, rec); err != nil {
		t.Fatal(err)
	}
	return d, rec, jobDir
}

// With no session id on the record, only a watch mapping that names the
// review's instance goes with it.
func TestRemoveReviewMapping_ARecordWithNoSessionID(t *testing.T) {
	root := t.TempDir()
	instance := filepath.Join(root, "instance")
	ids := map[string]workspace.SessionMapping{
		unrecordedID:                           {Origin: workspace.MappingOriginWatch, InstancePath: instance},
		secondID:                               {Origin: workspace.MappingOriginDispatch, InstancePath: instance},
		"abcd1234-0000-4000-8000-0000000000aa": {Origin: workspace.MappingOriginWatch, InstancePath: instance + "-2"},
	}
	for id, m := range ids {
		m.SessionID, m.InstanceName = id, filepath.Base(m.InstancePath)
		if err := workspace.WriteSessionMapping(root, m); err != nil {
			t.Fatal(err)
		}
	}
	if err := removeReviewMapping(root, watch.StagedRecord{InstancePath: instance}); err != nil {
		t.Fatal(err)
	}
	for id := range ids {
		_, err := workspace.ReadSessionMapping(root, id)
		if gone := errors.Is(err, fs.ErrNotExist); gone != (id == unrecordedID) {
			t.Errorf("mapping %s: %v", id, err)
		}
	}
}

// addSession lists another, stopped session in dir.
func (d *discardEnv) addSession(t *testing.T, dir string) {
	t.Helper()
	writeJobStateFile(t, d.jobsDir, secondShort, secondID, dir, map[string]any{"state": "done"})
}

// dismissSession removes the session as claude agents does: its listing row
// and its job directory go together.
func (d *discardEnv) dismissSession(t *testing.T) {
	t.Helper()
	if err := os.RemoveAll(filepath.Join(d.jobsDir, unrecordedShort)); err != nil {
		t.Fatal(err)
	}
}

// afterStop runs do once claude stop returned.
func afterStop(do func()) {
	stop := stopSessionFunc
	stopSessionFunc = func(ctx context.Context, short string) error {
		err := stop(ctx, short)
		do()
		return err
	}
}

// unpushedWork puts a clone of a repository the workspace names in the job
// directory, holding one commit its remote doesn't.
func unpushedWork(t *testing.T, root, jobDir string) {
	t.Helper()
	scanFileRemotes(t)
	remote := filepath.Join(canonicalTempDir(t), "scratch.git")
	passGit(t, filepath.Dir(remote), "init", "-q", "--bare", remote)
	path := sessionlist.WorkspaceConfigPath(root)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, path, string(data)+"\n[groups.tools]\n\n[repos.scratch]\nurl = \"file://"+remote+"\"\ngroup = \"tools\"\n")
	dir := filepath.Join(jobDir, "scratch")
	unpushedRepo(t, dir)
	passGit(t, dir, "remote", "add", "origin", "file://"+remote)
	passGit(t, dir, "push", "-q", "origin", "main")
	passGit(t, dir, "commit", "-q", "--allow-empty", "-m", "more work nobody pushed")
}

// unreadableDir makes a directory in dir that can't be read.
func unreadableDir(t *testing.T, dir string) {
	t.Helper()
	if os.Getuid() == 0 {
		t.Skip("root reads every directory")
	}
	locked := filepath.Join(dir, "locked")
	if err := os.Mkdir(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
}

// discardForms are the two ways to name the one staged review.
var discardForms = map[string]func(*discardRun, *discardEnv, watch.StagedRecord) error{
	"by name": func(r *discardRun, d *discardEnv, rec watch.StagedRecord) error {
		return r.named([]string{d.root}, rec.Handle)
	},
	"by source": func(r *discardRun, _ *discardEnv, _ watch.StagedRecord) error { return r.source(watch.SourceGitHub) },
}

// TestWatchDiscard_ARecordWithNoSessionID: a review whose record holds no
// session id is kept whole while any session is listed in its instance, or
// while that can't be told, and is discarded once none is. Discard never stops
// or removes a session for it.
func TestWatchDiscard_ARecordWithNoSessionID(t *testing.T) {
	const saveFirst = "so first save what you want to keep from "
	cases := map[string]struct {
		arrange func(t *testing.T, d *discardEnv, rec watch.StagedRecord, jobDir string)
		kept    []string // pieces of the reason it is kept; none when it is discarded
		lacks   string
		answer  string
	}{
		"a session with a clean job directory": {
			kept:   []string{"session " + unrecordedID, filepath.Join("jobs", unrecordedShort) + ": no unpushed work found there", "; remove that session in Claude Code's agent view, then run discard again"},
			lacks:  saveFirst,
			answer: clidoc.AnswerHeld,
		},
		"a session with an unpushed commit in its job directory": {
			arrange: func(t *testing.T, d *discardEnv, _ watch.StagedRecord, jobDir string) {
				unpushedWork(t, d.root, jobDir)
			},
			kept: []string{"session " + unrecordedID, filepath.Join("jobs", unrecordedShort) + ": it holds work: job:scratch: ", saveFirst,
				", and only after that remove that session in Claude Code's agent view, then run discard again"},
			answer: clidoc.AnswerHeld,
		},
		"a session whose job directory can't be read": {
			arrange: func(t *testing.T, _ *discardEnv, _ watch.StagedRecord, jobDir string) { unreadableDir(t, jobDir) },
			kept: []string{"session " + unrecordedID, filepath.Join("jobs", unrecordedShort) + ": niwa couldn't check it for unpushed work: ", saveFirst,
				", and only after that remove that session in Claude Code's agent view, then run discard again"},
			answer: clidoc.AnswerHeld,
		},
		"two job directories for one session": {
			arrange: func(t *testing.T, d *discardEnv, _ watch.StagedRecord, _ string) {
				if err := os.Mkdir(filepath.Join(d.jobsDir, unrecordedID), 0o755); err != nil {
					t.Fatal(err)
				}
			},
			kept:   []string{"more than one directory matches the session", saveFirst},
			answer: clidoc.AnswerHeld,
		},
		"a listed session with no job directory": {
			arrange: func(_ *testing.T, d *discardEnv, rec watch.StagedRecord, _ string) {
				removalpass.ListClaudeSessionsFunc = func(context.Context) ([]removalpass.ClaudeSessionRow, error) {
					return []removalpass.ClaudeSessionRow{{ID: "feed1234", SessionID: "feed1234-0000-4000-8000-000000000003", Cwd: rec.InstancePath}}, nil
				}
			},
			kept:   []string{"session feed1234-0000-4000-8000-000000000003 (no job directory"},
			lacks:  saveFirst,
			answer: clidoc.AnswerHeld,
		},
		"a stopped second session below the instance, with work": {
			arrange: func(t *testing.T, d *discardEnv, rec watch.StagedRecord, _ string) {
				d.addSession(t, filepath.Join(rec.InstancePath, "public"))
				unpushedWork(t, d.root, filepath.Join(d.jobsDir, secondShort))
			},
			kept: []string{"session " + unrecordedID, "session " + secondID, filepath.Join("jobs", unrecordedShort) + ": no unpushed work",
				filepath.Join("jobs", secondShort) + ": it holds work: ", "remove those sessions in Claude Code's agent view"},
			answer: clidoc.AnswerHeld,
		},
		"a listing that can't be read": {
			arrange: func(*testing.T, *discardEnv, watch.StagedRecord, string) {
				removalpass.ListClaudeSessionsFunc = func(context.Context) ([]removalpass.ClaudeSessionRow, error) {
					return nil, errors.New("row 1: cwd isn't a string")
				}
			},
			kept: []string{"sessions could not be listed"}, answer: clidoc.AnswerCouldNotCheck,
		},
		"a session listed with no directory": {
			arrange: func(t *testing.T, d *discardEnv, _ watch.StagedRecord, _ string) {
				d.dismissSession(t)
				d.addSession(t, "")
			},
			kept: []string{secondID, "no directory niwa can read"}, answer: clidoc.AnswerCouldNotCheck,
		},
		"a stopped session whose directory can't be resolved": {
			arrange: func(t *testing.T, d *discardEnv, rec watch.StagedRecord, _ string) {
				d.dismissSession(t)
				d.addSession(t, loopedPath(t, filepath.Base(rec.InstancePath)))
			},
			kept: []string{secondID, "in a directory niwa can't resolve"}, answer: clidoc.AnswerCouldNotCheck,
		},
		"a mapping that may name the instance": {
			arrange: func(t *testing.T, d *discardEnv, rec watch.StagedRecord, _ string) {
				d.dismissSession(t)
				mapOtherSession(t, d.root, loopedPath(t, filepath.Base(rec.InstancePath)))
			},
			kept: []string{"session mapping " + secondID + " may name it"}, answer: clidoc.AnswerCouldNotCheck,
		},
		"a session that appears after the list is printed": {
			arrange: func(t *testing.T, d *discardEnv, rec watch.StagedRecord, _ string) {
				d.dismissSession(t)
				beforeListing(t, 2, func() { d.addSession(t, rec.InstancePath) })
			},
			kept: []string{"session " + secondID}, answer: clidoc.AnswerHeld,
		},
		"a session that appears while the rule is asked": {
			arrange: func(t *testing.T, d *discardEnv, rec watch.StagedRecord, _ string) {
				d.dismissSession(t)
				beforeListing(t, 3, func() { d.addSession(t, rec.InstancePath) })
			},
			kept: []string{"session " + secondID}, answer: clidoc.AnswerHeld,
		},
		"no session but a live process": {
			arrange: func(t *testing.T, d *discardEnv, rec watch.StagedRecord, _ string) {
				d.dismissSession(t)
				realProcessListing(t)
				hookIn(t, rec.InstancePath, time.Minute)
			},
			kept: []string{"liveness check"}, answer: clidoc.AnswerHeld,
		},
		"no session but a file nobody recorded": {
			arrange: func(t *testing.T, d *discardEnv, rec watch.StagedRecord, _ string) {
				d.dismissSession(t)
				writeTestFile(t, filepath.Join(rec.InstancePath, "notes.md"), "mine\n")
			},
			kept: []string{"notes.md"}, answer: clidoc.AnswerHeld,
		},
		"no session": {
			arrange: func(t *testing.T, d *discardEnv, _ watch.StagedRecord, _ string) { d.dismissSession(t) },
		},
		"no session, and the instance gone": {
			arrange: func(t *testing.T, d *discardEnv, rec watch.StagedRecord, _ string) {
				d.dismissSession(t)
				if err := os.RemoveAll(rec.InstancePath); err != nil {
					t.Fatal(err)
				}
			},
		},
		"a session elsewhere": {
			arrange: func(t *testing.T, d *discardEnv, _ watch.StagedRecord, _ string) {
				d.dismissSession(t)
				d.addSession(t, t.TempDir())
			},
		},
	}
	for name, c := range cases {
		for form, run := range discardForms {
			t.Run(name+"/"+form, func(t *testing.T) {
				d, rec, jobDir := unrecordedReview(t)
				if c.arrange != nil {
					c.arrange(t, d, rec, jobDir)
				}
				out, errOut, err := runDiscardWith(t, discardOpts{jsonOut: true}, func(r *discardRun) error { return run(r, d, rec) })
				doc := decodeDiscard(t, out)
				if len(doc.Reviews) != 1 {
					t.Fatalf("reviews %+v\n%s", doc.Reviews, errOut)
				}
				got := doc.Reviews[0]
				if len(d.claude.stops) != 0 || len(d.claude.rms) != 0 {
					t.Errorf("stops %v, rms %v; want none", d.claude.stops, d.claude.rms)
				}
				if len(c.kept) == 0 {
					if err != nil || got.Outcome != clidoc.WatchDiscarded || len(d.stagedNumbers(t)) != 0 || len(got.LeftJobDirs) != 0 {
						t.Errorf("%v: %+v, staged %v\n%s", err, got, d.stagedNumbers(t), errOut)
					}
					if _, err := os.Lstat(rec.InstancePath); err == nil {
						t.Error("the instance is still there")
					}
					if _, err := workspace.ReadSessionMapping(d.root, unrecordedID); !errors.Is(err, fs.ErrNotExist) {
						t.Errorf("the watch mapping that names the instance: %v, want it gone", err)
					}
					return
				}
				if discardExit(err) != 1 || got.Outcome != clidoc.WatchKept || got.Answer != c.answer || len(*d.destroyed) != 0 {
					t.Errorf("exit %d (%v), destroyed %v: %+v", discardExit(err), err, *d.destroyed, got)
				}
				for _, want := range c.kept {
					if !strings.Contains(got.Reason, want) || !strings.Contains(errOut, want) {
						t.Errorf("the reason or the lines lack %q\n%s\n%s", want, got.Reason, errOut)
					}
				}
				if c.lacks != "" && strings.Contains(got.Reason, c.lacks) {
					t.Errorf("the reason holds %q: %s", c.lacks, got.Reason)
				}
				if _, err := os.Lstat(rec.InstancePath); err != nil {
					t.Errorf("the instance: %v", err)
				}
				if got := d.stagedNumbers(t); !slices.Equal(got, []int{rec.Number}) {
					t.Errorf("staged %v", got)
				}
			})
		}
	}
}

// TestWatchDiscard_FinishesOnceTheListedSessionIsRemoved: the command that
// kept the review finishes it once the person removed the session it named.
func TestWatchDiscard_FinishesOnceTheListedSessionIsRemoved(t *testing.T) {
	for form, run := range discardForms {
		t.Run(form, func(t *testing.T) {
			d, rec, _ := unrecordedReview(t)
			discard := func() (string, error) {
				out, errOut, err := runDiscardWith(t, discardOpts{yes: true}, func(r *discardRun) error { return run(r, d, rec) })
				return out + errOut, err
			}
			out, err := discard()
			if discardExit(err) != 1 || !strings.Contains(out, unrecordedID) || len(d.stagedNumbers(t)) != 1 {
				t.Fatalf("exit %d (%v), staged %v\n%s", discardExit(err), err, d.stagedNumbers(t), out)
			}
			d.dismissSession(t)
			out, err = discard()
			if err != nil || len(d.stagedNumbers(t)) != 0 || !slices.Equal(*d.destroyed, []string{rec.InstancePath}) {
				t.Errorf("%v: staged %v, destroyed %v\n%s", err, d.stagedNumbers(t), *d.destroyed, out)
			}
			if len(d.claude.stops) != 0 || len(d.claude.rms) != 0 {
				t.Errorf("stops %v, rms %v", d.claude.stops, d.claude.rms)
			}
		})
	}
}

// TestWatchDiscard_LeavesAJobDirectoryNoSessionOwns: with no session listed, a
// job directory of one that ran in the instance doesn't keep the review.
// Discard names it, in its lines and its document, and leaves it as it was.
func TestWatchDiscard_LeavesAJobDirectoryNoSessionOwns(t *testing.T) {
	for form, run := range discardForms {
		for _, jsonOut := range []bool{false, true} {
			t.Run(form, func(t *testing.T) {
				d, rec, jobDir := unrecordedReview(t)
				unpushedRepo(t, filepath.Join(jobDir, "scratch"))
				// newDiscardEnv restores the seam.
				removalpass.ListClaudeSessionsFunc = func(context.Context) ([]removalpass.ClaudeSessionRow, error) { return nil, nil }
				out, errOut, err := runDiscardWith(t, discardOpts{yes: !jsonOut, jsonOut: jsonOut}, func(r *discardRun) error { return run(r, d, rec) })
				if err != nil || len(d.stagedNumbers(t)) != 0 || !slices.Equal(*d.destroyed, []string{rec.InstancePath}) {
					t.Fatalf("%v: staged %v, destroyed %v\n%s%s", err, d.stagedNumbers(t), *d.destroyed, out, errOut)
				}
				if want := "job directory " + jobDir; !strings.Contains(out+errOut, want) {
					t.Errorf("the lines lack %q\n%s%s", want, out, errOut)
				}
				if jsonOut {
					if got := decodeDiscard(t, out).Reviews[0]; !slices.Equal(got.LeftJobDirs, []string{jobDir}) {
						t.Errorf("left job directories %v, want %s", got.LeftJobDirs, jobDir)
					}
				}
				for _, f := range []string{"state.json", "scratch/work.go"} {
					if _, err := os.Stat(filepath.Join(jobDir, filepath.FromSlash(f))); err != nil {
						t.Errorf("the job directory lost %s: %v", f, err)
					}
				}
			})
		}
	}
}

// TestWatchDiscard_AGoneInstanceJudgesTheJobDirectoryBeforeItsAdvice: the
// other place discard tells a person to remove a session by hand says first
// what the session's job directory holds.
func TestWatchDiscard_AGoneInstanceJudgesTheJobDirectoryBeforeItsAdvice(t *testing.T) {
	for name, c := range map[string]struct {
		arrange func(t *testing.T, root, jobDir string)
		want    string
		warns   bool
	}{
		"clean":      {want: ": no unpushed work found there"},
		"work":       {unpushedWork, ": it holds work: job:scratch: ", true},
		"unreadable": {func(t *testing.T, _, jobDir string) { unreadableDir(t, jobDir) }, ": niwa couldn't check it for unpushed work: ", true},
	} {
		t.Run(name, func(t *testing.T) {
			d, rec, jobDir := judgeFirstReview(t)
			if c.arrange != nil {
				c.arrange(t, d.root, jobDir)
			}
			if err := os.RemoveAll(rec.InstancePath); err != nil {
				t.Fatal(err)
			}
			out, errOut, err := d.discardNamed(t, rec.Handle, discardOpts{yes: true})
			out += errOut
			if discardExit(err) != 1 || !strings.Contains(out, jobDir+c.want) || len(d.claude.rms) != 0 {
				t.Errorf("exit %d, rms %v, want %q\n%s", discardExit(err), d.claude.rms, c.want, out)
			}
			if got := strings.Contains(out, "first save what you want to keep from "+jobDir); got != c.warns {
				t.Errorf("says to save the work first: %v, want %v\n%s", got, c.warns, out)
			}
		})
	}
}

// TestWatchDiscard_AnUnusableSessionIDIsNotCalledMissing: a record that holds
// an id niwa can't use is kept, and the reason doesn't say it holds none,
// whether or not the sessions could be listed.
func TestWatchDiscard_AnUnusableSessionIDIsNotCalledMissing(t *testing.T) {
	f := setupDecide(t)
	d, _, _, c := documentDiscarder(t, f)
	f.rec.SessionID = "not-a-session-id"
	for _, listErr := range []error{nil, errors.New("no listing")} {
		removalpass.ListClaudeSessionsFunc = func(context.Context) ([]removalpass.ClaudeSessionRow, error) { return nil, listErr } // documentDiscarder restores it
		why := d.discardWhy(f.discardRow())
		if !strings.Contains(why.Reason, "holds a session id niwa can't use") || strings.Contains(why.Reason, noSessionID) {
			t.Errorf("listing error %v: reason %q", listErr, why.Reason)
		}
		if listErr != nil && !strings.Contains(why.Reason, "; Claude Code's sessions could not be listed: no listing") {
			t.Errorf("reason %q doesn't say the listing failed", why.Reason)
		}
		if !f.hasRecord(t) || len(c.rms) != 0 || len(c.stops) != 0 {
			t.Errorf("record there %v, rms %v, stops %v", f.hasRecord(t), c.rms, c.stops)
		}
	}
}

// TestWatchDiscardDocument_WithNoSessionIDIsRefused: finishing with no session
// id is for reviews only. A document session with none is kept, and what
// discard says to remove by hand it has looked at first.
func TestWatchDiscardDocument_WithNoSessionIDIsRefused(t *testing.T) {
	for _, work := range []bool{false, true} {
		f := setupDecide(t)
		d, _, destroyed, c := documentDiscarder(t, f)
		f.rec.SessionID, f.rec.ShortID = "", ""
		jobDir := filepath.Join(f.home, ".claude", "jobs", secondShort)
		if work {
			writeJobStateFile(t, filepath.Dir(jobDir), secondShort, secondID, f.rec.InstancePath, nil)
			unpushedRepo(t, filepath.Join(jobDir, "scratch"))
			removalpass.ListClaudeSessionsFunc = func(context.Context) ([]removalpass.ClaudeSessionRow, error) { // documentDiscarder restores it
				return []removalpass.ClaudeSessionRow{{ID: secondShort, SessionID: secondID, Cwd: f.rec.InstancePath}}, nil
			}
		}
		rows := []discardRow{f.discardRow()}
		(&discardRun{}).findUnrecordedSessions(f.root, rows)
		why := d.discardWhy(rows[0])
		if !strings.Contains(why.Reason, noSessionID) || !f.hasRecord(t) {
			t.Errorf("reason %q, record there %v", why.Reason, f.hasRecord(t))
		}
		if got := strings.Contains(why.Reason, "first save what you want to keep from "+jobDir); got != work {
			t.Errorf("says to save the work first: %v, want %v: %s", got, work, why.Reason)
		}
		if len(*destroyed) != 0 || len(c.rms) != 0 || len(c.stops) != 0 {
			t.Errorf("destroyed %v, rms %v, stops %v", *destroyed, c.rms, c.stops)
		}
	}
}
