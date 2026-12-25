package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// leavesDirAfterRm makes the stand-in claude rm drop the session and leave its
// job directory, and report that as niwa's own check after the call does.
func leavesDirAfterRm(t *testing.T) {
	t.Helper()
	prev := removalpass.RemoveClaudeSessionFunc
	t.Cleanup(func() { removalpass.RemoveClaudeSessionFunc = prev })
	removalpass.RemoveClaudeSessionFunc = func(ctx context.Context, id string) (string, error) {
		if out, err := prev(ctx, id); err != nil {
			return out, err
		}
		return "", &removalpass.JobDirLeftError{ID: id, SessionID: removalpass.RemovalSessionFrom(ctx),
			Dir: filepath.Join(testJobsRoot(), id), Root: testJobsRoot()}
	}
}

// assertDirNamedNotSession checks that msg names the directory jobDir as a
// thing to delete, and sends nobody to remove a session that is gone.
func assertDirNamedNotSession(t *testing.T, msg, jobDir string) {
	t.Helper()
	for _, want := range []string{jobDir, "its job directory is still there", "delete it by hand"} {
		if !strings.Contains(msg, want) {
			t.Errorf("the refusal lacks %q: %s", want, msg)
		}
	}
	for _, not := range []string{"in Claude Code", "could not remove it", "not removed"} {
		if strings.Contains(msg, not) {
			t.Errorf("the refusal says %q of a session that is gone: %s", not, msg)
		}
	}
	if _, err := os.Lstat(jobDir); err != nil {
		t.Errorf("the job directory: %v, want it left where the refusal says", err)
	}
}

// A copy that holds nothing and whose directory claude rm leaves is gone as a
// session, so the refusal is the one for a removed copy, and names what is left.
func TestRetaskNamesTheDirectoryARemovedCopyLeft(t *testing.T) {
	rf := newRetaskFixture(t, nil)
	cp := removalpass.ClaudeSessionRow{ID: stubCopyShort, SessionID: "c0de0001-0001-4001-8001-000000000001", Cwd: rf.instancePath()}
	jobDir := sessionJobDir(t, cp.ID)
	for _, still := range []bool{false, true} {
		name := "the session is gone"
		if still {
			name = "Claude Code still lists it"
		}
		t.Run(name, func(t *testing.T) {
			// The listing before the removal, and the one after it.
			after := []removalpass.ClaudeSessionRow(nil)
			if still {
				after = []removalpass.ClaudeSessionRow{cp}
			}
			scriptedList(t, []removalpass.ClaudeSessionRow{cp}, after)
			prev := removalpass.RemoveClaudeSessionFunc
			t.Cleanup(func() { removalpass.RemoveClaudeSessionFunc = prev })
			removalpass.RemoveClaudeSessionFunc = func(context.Context, string) (string, error) { return "", nil }
			leavesDirAfterRm(t)
			noProcessBehindPIDs(t)
			seen := cp
			seen.PID = 4242

			cc := newClaudeCalls(rf.root)
			defer cc.Close()
			r := &retaskRun{
				ctx:    removalpass.WithClaudeCalls(context.Background(), cc),
				v:      workerView{SessionID: resumeTestSessionID, ShortID: retaskTestShort, InstancePath: rf.instancePath(), Root: rf.root},
				target: resumeTestInstance,
			}
			res, err := r.handleCopies([]removalpass.ClaudeSessionRow{seen}, map[string]bool{resumeTestSessionID: true})
			if still {
				msg := assertRefusal(t, err, resumeTestInstance, retaskCopyLeft)
				if strings.Contains(msg, "delete it by hand") {
					t.Errorf("the refusal has a listed copy's directory deleted by hand: %s", msg)
				}
				for _, want := range []string{"still lists it", jobDir, "\nshort id " + cp.ID} {
					if !strings.Contains(msg, want) {
						t.Errorf("the refusal lacks %q: %s", want, msg)
					}
				}
				return
			}
			msg := assertRefusal(t, err, resumeTestInstance, retaskCopyStarted)
			assertDirNamedNotSession(t, msg, jobDir)
			if res.Outcome != retaskCopyRemoved {
				t.Errorf("outcome %v, want the copy removed", res.Outcome)
			}

			wc := &watchContinuation{pr: watchCharPR, inst: rf.instancePath(), head: github.PullHead{SHA: watchCharHeadSHA}}
			if halt := wc.haltText(res.State, res); !strings.Contains(halt, jobDir) || !strings.Contains(halt, "delete it by hand") {
				t.Errorf("a halted review doesn't name the directory: %s", halt)
			}
		})
	}
}

func TestResumeNamesTheDirectoryARemovedJobLeft(t *testing.T) {
	f := newLifecycleResumeFixture(t)
	jobs, jobDir := makeUnfinishable(t, f)
	// Under the deleting stand-in, so that the directory is there again.
	leavesDirAfterRm(t)
	left := removalpass.RemoveClaudeSessionFunc
	removalpass.RemoveClaudeSessionFunc = func(ctx context.Context, id string) (string, error) {
		out, err := left(ctx, id)
		if merr := os.MkdirAll(jobDir, 0o700); merr != nil {
			t.Error(merr)
		}
		return out, err
	}

	_, _, err := runResumeJSON(t, resumeTestInstance, retaskTestPrompt)
	if err == nil {
		t.Fatal("a resume whose state move failed succeeded")
	}
	if len(jobs.removed) != 1 {
		t.Fatalf("claude rm ran for %q, want the resumed job", jobs.removed)
	}
	assertDirNamedNotSession(t, err.Error(), jobDir)
	if want := "stays resumable under " + resumeTestSessionID; !strings.Contains(err.Error(), want) {
		t.Errorf("the refusal lacks %q: %v", want, err)
	}
}

// copyRun is a retask that handles copies over a listing and a claude rm of its
// own. claude rm drops a session from the listing and answers with rm; once it
// ran, a set relistErr is what the listing answers.
type copyRun struct {
	r         *retaskRun
	rows      []removalpass.ClaudeSessionRow
	rm        func(id string) error
	relistErr error
}

func newCopyRun(t *testing.T, rf *retaskFixture, copies ...removalpass.ClaudeSessionRow) *copyRun {
	t.Helper()
	noProcessBehindPIDs(t)
	c := &copyRun{rows: copies}
	ran := false
	prevList, prevRemove := removalpass.ListClaudeSessionsFunc, removalpass.RemoveClaudeSessionFunc
	t.Cleanup(func() {
		removalpass.ListClaudeSessionsFunc, removalpass.RemoveClaudeSessionFunc = prevList, prevRemove
	})
	removalpass.ListClaudeSessionsFunc = func(context.Context) ([]removalpass.ClaudeSessionRow, error) {
		if ran && c.relistErr != nil {
			return nil, c.relistErr
		}
		return slices.Clone(c.rows), nil
	}
	removalpass.RemoveClaudeSessionFunc = func(_ context.Context, id string) (string, error) {
		ran = true
		err := c.rm(id)
		var left *removalpass.JobDirLeftError
		if err == nil || errors.As(err, &left) {
			c.rows = slices.DeleteFunc(slices.Clone(c.rows), func(r removalpass.ClaudeSessionRow) bool { return r.ID == id })
		}
		return "", err
	}
	cc := newClaudeCalls(rf.root)
	t.Cleanup(func() { cc.Close() })
	c.r = &retaskRun{
		ctx:    removalpass.WithClaudeCalls(context.Background(), cc),
		v:      workerView{SessionID: resumeTestSessionID, ShortID: retaskTestShort, InstancePath: rf.instancePath(), Root: rf.root},
		target: resumeTestInstance,
	}
	return c
}

// handle runs handleCopies over the copies as the wake's listing found them,
// each with a pid.
func (c *copyRun) handle() (retaskResult, error) {
	seen := slices.Clone(c.rows)
	for i := range seen {
		seen[i].PID = 4242 + i
	}
	return c.r.handleCopies(seen, map[string]bool{resumeTestSessionID: true})
}

func copyRow(rf *retaskFixture, short, sid string) removalpass.ClaudeSessionRow {
	return removalpass.ClaudeSessionRow{ID: short, SessionID: sid, Cwd: rf.instancePath()}
}

// A removed copy's directory is named too when another copy is kept or left,
// and the reason word stays the other copy's.
func TestRetaskNamesARemovedCopysDirectoryBesideAnotherCopy(t *testing.T) {
	for _, tc := range []struct {
		name, word string
		kept       bool
	}{
		{"kept", retaskCopyKept, true},
		{"left", retaskCopyLeft, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rf := newRetaskFixture(t, nil)
			gone := copyRow(rf, stubCopyShort, "c0de0001-0001-4001-8001-000000000001")
			other := copyRow(rf, "c0de0002", "c0de0002-0002-4002-8002-000000000002")
			goneDir, otherDir := sessionJobDir(t, gone.ID), sessionJobDir(t, other.ID)
			if tc.kept {
				place, _ := untrackedCopyWork().prepare(t, rf.root, otherDir)
				place()
			}
			c := newCopyRun(t, rf, gone, other)
			c.rm = func(id string) error {
				if id == gone.ID {
					return &removalpass.JobDirLeftError{ID: id, SessionID: gone.SessionID, Dir: goneDir, Root: testJobsRoot()}
				}
				return errors.New("exit status 1")
			}

			res, err := c.handle()
			msg := assertRefusal(t, err, resumeTestInstance, tc.word)
			if want := "removed session " + gone.ID + ", but its job directory is still there: " + goneDir + "; "; !strings.Contains(msg, want) {
				t.Errorf("the refusal lacks %q: %s", want, msg)
			}
			if n := strings.Count(msg, "delete it by hand"); n != 1 {
				t.Errorf("the refusal has %d directories deleted by hand, want the removed copy's alone: %s", n, msg)
			}
			if strings.Contains(msg, "\nshort id "+gone.ID) {
				t.Errorf("the removed copy is listed among those to stop and remove: %s", msg)
			}
			if res.CopyID != other.ID || !strings.Contains(res.CopyDirLeft, goneDir) || strings.Contains(res.CopyDirLeft, otherDir) {
				t.Errorf("CopyID %q and CopyDirLeft %q, want the other copy and the removed one's directory", res.CopyID, res.CopyDirLeft)
			}
			var k *keptRefusal
			if carries := errors.As(err, &k) && len(k.RefusalLosses()) > 0; carries != tc.kept {
				t.Errorf("the refusal carries losses: %v, want %v", carries, tc.kept)
			}
		})
	}
}

// With a jobs folder that can't be read, nobody knows whether the directory is
// there, so the refusal sends a person to look for it first.
func TestRetaskSaysWhereToLookWhenTheJobsFolderCantBeRead(t *testing.T) {
	rf := newRetaskFixture(t, nil)
	gone := copyRow(rf, stubCopyShort, "c0de0001-0001-4001-8001-000000000001")
	sessionJobDir(t, gone.ID)
	c := newCopyRun(t, rf, gone)
	c.rm = func(id string) error {
		return &removalpass.JobDirLeftError{ID: id, SessionID: gone.SessionID, Root: testJobsRoot()}
	}

	res, err := c.handle()
	msg := assertRefusal(t, err, resumeTestInstance, retaskCopyStarted)
	for _, want := range []string{testJobsRoot() + " can't be read", "look there for " + gone.ID, "if it is still there, delete it by hand"} {
		if !strings.Contains(msg, want) {
			t.Errorf("the refusal lacks %q: %s", want, msg)
		}
	}
	if strings.Contains(msg, "its job directory is still there") {
		t.Errorf("the refusal says the directory is there, which nobody could read: %s", msg)
	}
	if res.Outcome != retaskCopyRemoved {
		t.Errorf("outcome %v, want the copy removed", res.Outcome)
	}
}

// A copy counts as removed only once a listing no longer holds it. With no
// listing to read it is left, and the directory is part of the reason.
func TestRetaskLeavesACopyItCantListAfterTheRemoval(t *testing.T) {
	rf := newRetaskFixture(t, nil)
	cp := copyRow(rf, stubCopyShort, "c0de0001-0001-4001-8001-000000000001")
	jobDir := sessionJobDir(t, cp.ID)
	c := newCopyRun(t, rf, cp)
	c.relistErr = errors.New("listing failed")
	c.rm = func(id string) error {
		return &removalpass.JobDirLeftError{ID: id, SessionID: cp.SessionID, Dir: jobDir, Root: testJobsRoot()}
	}

	res, err := c.handle()
	msg := assertRefusal(t, err, resumeTestInstance, retaskCopyLeft)
	for _, want := range []string{"could not be listed after its removal", "its job directory is still there: " + jobDir, "\nshort id " + cp.ID} {
		if !strings.Contains(msg, want) {
			t.Errorf("the refusal lacks %q: %s", want, msg)
		}
	}
	if res.Outcome == retaskCopyRemoved || res.CopyDirLeft != "" {
		t.Errorf("outcome %v with CopyDirLeft %q, want the copy left", res.Outcome, res.CopyDirLeft)
	}
}
