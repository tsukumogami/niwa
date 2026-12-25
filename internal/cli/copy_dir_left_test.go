package cli

import (
	"context"
	"os"
	"path/filepath"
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
