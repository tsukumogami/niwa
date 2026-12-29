package cli

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// mapOtherSession records a dispatch mapping for another session at path.
func mapOtherSession(t *testing.T, root, path string) {
	t.Helper()
	if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{
		SessionID: secondID, InstanceName: filepath.Base(path), InstancePath: path, Origin: workspace.MappingOriginDispatch,
	}); err != nil {
		t.Fatal(err)
	}
}

// alsoListed adds row to what Claude Code lists. newDiscardEnv restores the seam.
func alsoListed(row removalpass.ClaudeSessionRow) {
	list := removalpass.ListClaudeSessionsFunc
	removalpass.ListClaudeSessionsFunc = func(ctx context.Context) ([]removalpass.ClaudeSessionRow, error) {
		rows, err := list(ctx)
		return append(rows, row), err
	}
}

// TestWatchDiscard_AnotherSessionKeepsTheWholeReview: discard makes the
// reading destroy and the reap make of the listing and the session store. A
// session other than the review's that runs in the instance keeps the review
// whole, and so does one niwa can't place that may be there. The review's own
// session isn't stopped for a review that is kept.
func TestWatchDiscard_AnotherSessionKeepsTheWholeReview(t *testing.T) {
	running := func(dir string) removalpass.ClaudeSessionRow {
		return removalpass.ClaudeSessionRow{ID: secondShort, SessionID: secondID, Cwd: dir, PID: 4243, Status: "busy"}
	}
	for name, c := range map[string]struct {
		arrange func(t *testing.T, d *discardEnv, rec watch.StagedRecord)
		want    string // "" when the review is discarded
		answer  string
	}{
		"running in the instance": {
			arrange: func(_ *testing.T, _ *discardEnv, rec watch.StagedRecord) {
				alsoListed(running(filepath.Join(rec.InstancePath, "public")))
			},
			want: "Claude session " + secondShort + " is still running", answer: clidoc.AnswerHeld,
		},
		"running in a directory that can't be resolved": {
			arrange: func(t *testing.T, _ *discardEnv, rec watch.StagedRecord) {
				alsoListed(running(loopedPath(t, filepath.Base(rec.InstancePath))))
			},
			want: "could not resolve the directory a running Claude session works in", answer: clidoc.AnswerCouldNotCheck,
		},
		"mapped to a path that can't be resolved": {
			arrange: func(t *testing.T, d *discardEnv, rec watch.StagedRecord) {
				mapOtherSession(t, d.root, loopedPath(t, filepath.Base(rec.InstancePath)))
			},
			want: "session mapping " + secondID + " may name it", answer: clidoc.AnswerCouldNotCheck,
		},
		"the listing can't be read": {
			arrange: func(*testing.T, *discardEnv, watch.StagedRecord) {
				removalpass.ListClaudeSessionsFunc = func(context.Context) ([]removalpass.ClaudeSessionRow, error) { return nil, errors.New("no listing") }
			},
			want: "sessions could not be listed", answer: clidoc.AnswerCouldNotCheck,
		},
		"mapped to the instance and running elsewhere": {
			arrange: func(t *testing.T, d *discardEnv, rec watch.StagedRecord) {
				alsoListed(running(t.TempDir()))
				mapOtherSession(t, d.root, rec.InstancePath)
			},
			want: "Claude session " + secondShort + " is still running", answer: clidoc.AnswerHeld,
		},
		"mapped to the instance, stopped and still listed": {
			arrange: func(t *testing.T, d *discardEnv, rec watch.StagedRecord) {
				alsoListed(removalpass.ClaudeSessionRow{ID: secondShort, SessionID: secondID, Cwd: t.TempDir()})
				mapOtherSession(t, d.root, rec.InstancePath)
			},
			want: "session " + secondID + " (no job directory: nothing to lose there)", answer: clidoc.AnswerHeld,
		},
		"mapped to the instance and no longer listed": {
			arrange: func(t *testing.T, d *discardEnv, rec watch.StagedRecord) {
				mapOtherSession(t, d.root, rec.InstancePath)
			},
		},
		"running elsewhere": {
			arrange: func(t *testing.T, d *discardEnv, _ watch.StagedRecord) {
				dir := t.TempDir()
				alsoListed(running(dir))
				mapOtherSession(t, d.root, loopedPath(t, "another-instance"))
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			d, rec, jobDir := judgeFirstReview(t)
			c.arrange(t, d, rec)
			out, errOut, err := d.discardNamed(t, rec.Handle, discardOpts{jsonOut: true})
			got := decodeDiscard(t, out).Reviews[0]
			if c.want == "" {
				if err != nil || got.Outcome != clidoc.WatchDiscarded {
					t.Errorf("%v: %+v\n%s", err, got, errOut)
				}
				return
			}
			if discardExit(err) != 1 || !strings.Contains(got.Reason, c.want) || got.Answer != c.answer {
				t.Errorf("exit %d, answer %s, want %s with %q:\n%s", discardExit(err), got.Answer, c.answer, c.want, got.Reason)
			}
			if len(d.claude.stops) != 0 {
				t.Errorf("claude stop ran for %v", d.claude.stops)
			}
			assertReviewWhole(t, d, rec, jobDir, errOut)
		})
	}
}

// TestWatchDiscard_AMappedSessionKeepsAReviewWithNoSessionID: with no session
// id on the record, a session mapped to the instance keeps the review even
// where Claude Code lists it in another directory.
func TestWatchDiscard_AMappedSessionKeepsAReviewWithNoSessionID(t *testing.T) {
	d, rec, _ := unrecordedReview(t)
	d.dismissSession(t)
	alsoListed(removalpass.ClaudeSessionRow{ID: secondShort, SessionID: secondID, Cwd: t.TempDir(), PID: 4243, Status: "busy"})
	mapOtherSession(t, d.root, rec.InstancePath)

	out, errOut, err := d.discardNamed(t, rec.Handle, discardOpts{yes: true})
	out += errOut
	if discardExit(err) != 1 || len(*d.destroyed) != 0 || len(d.stagedNumbers(t)) != 1 {
		t.Errorf("exit %d, destroyed %v, staged %v", discardExit(err), *d.destroyed, d.stagedNumbers(t))
	}
	if want := "Claude session " + secondShort + " is still running"; !strings.Contains(out, want) {
		t.Errorf("output lacks %q:\n%s", want, out)
	}
}

// TestWatchDiscard_ASessionThatStartsDuringTheStopKeepsTheInstance: the
// listing is read again once the review's own session is gone.
func TestWatchDiscard_ASessionThatStartsDuringTheStopKeepsTheInstance(t *testing.T) {
	d, rec, _ := judgeFirstReview(t)
	rm := removalpass.RemoveClaudeSessionFunc
	removalpass.RemoveClaudeSessionFunc = func(ctx context.Context, short string) (string, error) {
		out, err := rm(ctx, short)
		alsoListed(removalpass.ClaudeSessionRow{ID: secondShort, SessionID: secondID, Cwd: rec.InstancePath, PID: 4243, Status: "busy"})
		return out, err
	}
	out, errOut, err := d.discardNamed(t, rec.Handle, discardOpts{yes: true})
	out += errOut
	if discardExit(err) != 1 || len(*d.destroyed) != 0 || len(d.stagedNumbers(t)) != 1 {
		t.Errorf("exit %d, destroyed %v, staged %v", discardExit(err), *d.destroyed, d.stagedNumbers(t))
	}
	if want := "Claude session " + secondShort + " is still running"; !strings.Contains(out, want) {
		t.Errorf("output lacks %q:\n%s", want, out)
	}
}

// TestRemoveReviewMapping_AnotherSpelling: a record with no session id and its
// mapping can both hold the workspace root's path through a link, and the
// mapping is read back under the real one.
func TestRemoveReviewMapping_AnotherSpelling(t *testing.T) {
	root := canonicalTempDir(t)
	link := filepath.Join(canonicalTempDir(t), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	instance := filepath.Join(link, "instance")
	if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{
		SessionID: unrecordedID, InstanceName: "instance", InstancePath: instance, Origin: workspace.MappingOriginWatch,
	}); err != nil {
		t.Fatal(err)
	}
	if err := removeReviewMapping(root, watch.StagedRecord{InstancePath: instance}); err != nil {
		t.Fatal(err)
	}
	if _, err := workspace.ReadSessionMapping(root, unrecordedID); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the mapping: %v, want it gone", err)
	}
}

// Claude Code can say it removed a session, drop it from its listing and leave
// the job directory with a whole state.json. Discard keeps that review and names
// the directory, and goes on with the next ones.
func TestWatchDiscard_AJobDirectoryIsLeft(t *testing.T) {
	d := newDiscardEnv(t, threeStagedPRs())
	d.destroyForReal()
	rec := d.recordFor(t, 2)
	jobDir, named := filepath.Join(d.jobsDir, rec.ShortID), filepath.Join(".claude", "jobs", rec.ShortID) // the cleaned text can cut a temporary folder out of the path
	left := false
	list, rm := removalpass.ListClaudeSessionsFunc, removalpass.RemoveClaudeSessionFunc // discardClaude.install restores them
	removalpass.ListClaudeSessionsFunc = func(ctx context.Context) ([]removalpass.ClaudeSessionRow, error) {
		rows, err := list(ctx)
		return slices.DeleteFunc(rows, func(r removalpass.ClaudeSessionRow) bool { return left && r.ID == rec.ShortID }), err
	}
	removalpass.RemoveClaudeSessionFunc = func(ctx context.Context, short string) (string, error) {
		if short != rec.ShortID {
			return rm(ctx, short)
		}
		left = true
		return "", &removalpass.JobDirLeftError{ID: short, SessionID: rec.SessionID, Dir: jobDir, Root: d.jobsDir}
	}

	out, err := runDiscard(t, "github", true, "")
	if err == nil || !strings.Contains(out, "acme/widget#2 (handle "+rec.Handle+"): held: Claude Code's removal refused it: ") || !strings.Contains(out, "its job directory is still there: ") || !strings.Contains(out, named) {
		t.Fatalf("%v; want #2 kept, naming %s\n%s", err, named, out)
	}
	if !left || !exists(rec.InstancePath) || !exists(filepath.Join(jobDir, "state.json")) {
		t.Fatalf("claude rm ran: %v; want the instance and the job directory still there\n%s", left, out)
	}
	if got := d.stagedNumbers(t); !slices.Equal(got, []int{2}) {
		t.Fatalf("staged after the first discard %v, want [2]\n%s", got, out)
	}
	if kept, next := strings.Index(out, "kept staged review for acme/widget#2"), strings.Index(out, "discarding staged review for acme/widget#3"); kept < 0 || next < kept {
		t.Errorf("no review was discarded after the kept one\n%s", out)
	}
}
