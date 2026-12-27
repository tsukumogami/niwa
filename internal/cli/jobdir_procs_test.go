package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// A process that outlived its session can still work in the session's job
// directory. Every removal keeps the session for as long as it does, and no
// flag changes that.

const jobProcPID = 424242

// jobDirProcess is a listing whose one process works in dir.
func jobDirProcess(dir string) *removal.Listing {
	return &removal.Listing{Procs: []removal.Process{{PID: jobProcPID, Cwd: dir}}}
}

// jobDirOpenFile is a listing whose one process works elsewhere and holds a
// file in dir open.
func jobDirOpenFile(dir string) *removal.Listing {
	return &removal.Listing{Procs: []removal.Process{{PID: jobProcPID, Cwd: "/", Files: []string{filepath.Join(dir, "tmp", "out.log")}}}}
}

func unlistedProcesses(string) *removal.Listing {
	return &removal.Listing{Err: errors.New("the process table is unreadable")}
}

// jobDirKeeps is each listing that keeps a session, with what its reason says.
var jobDirKeeps = []struct {
	name    string
	listing func(dir string) *removal.Listing
	want    string
}{
	{"a process that works there", jobDirProcess, "process 424242 works in it or holds a file in it open"},
	{"a process with an open file there", jobDirOpenFile, "process 424242 works in it or holds a file in it open"},
	{"processes that can't be listed", unlistedProcesses, "the running processes could not be listed"},
}

// listProcessesBy makes the nth process listing, counted from one, be at(n) for
// the rest of the test.
func listProcessesBy(t *testing.T, at func(n int) *removal.Listing) {
	t.Helper()
	prev, n := removalpass.ListProcessesFunc, 0
	removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing {
		n++
		return at(n)
	}
	t.Cleanup(func() { removalpass.ListProcessesFunc = prev })
}

// assertSaysWhatToDo fails unless text names dir, holds want and, for a
// process found there, tells the person to wait for it or end it.
func assertSaysWhatToDo(t *testing.T, text, dir, want string) {
	t.Helper()
	if !names(text, dir) || !strings.Contains(text, want) {
		t.Errorf("the reason should name %s and say %q:\n%s", dir, want, text)
	}
	if strings.HasPrefix(want, "process ") && !strings.Contains(text, "ait for process 424242 to end, or end it") {
		t.Errorf("the reason doesn't say what to do about the process:\n%s", text)
	}
}

// assertExtraSaysWhatToDo is assertSaysWhatToDo for a session retask or resume
// started: when the processes couldn't be listed, the person is told to look
// for one, not to wait for the session's own.
func assertExtraSaysWhatToDo(t *testing.T, text, dir, want string) {
	t.Helper()
	assertSaysWhatToDo(t, text, dir, want)
	says := []string{"which is still in use: "}
	if !strings.HasPrefix(want, "process ") {
		says = []string{"which a process may still use: ", "First make sure that no process uses that directory"}
	}
	for _, s := range says {
		if !strings.Contains(text, s) {
			t.Errorf("the reason doesn't say %q:\n%s", s, text)
		}
	}
}

func TestPassJobDirProcess_KeepsTheUnitAndThePreviewSaysSo(t *testing.T) {
	for _, k := range jobDirKeeps {
		t.Run(k.name, func(t *testing.T) {
			f := newMarkedPass(t, 0, true)
			dir := filepath.Join(f.jobsDir, passSessionID[:8])
			listProcessesBy(t, func(int) *removal.Listing { return k.listing(dir) })

			preview := f.outcome(t, f.preview(t, "")).Checks
			if len(preview) == 0 {
				t.Fatal("the preview finds nothing that keeps the unit")
			}
			// Processes that can't be listed fail the instance's own check
			// too, which comes first and is the reason printed.
			last := preview[len(preview)-1].Evidence
			assertSaysWhatToDo(t, last, dir, k.want)
			res := f.run(t)
			f.kept(t, res, removal.ScrubEvidence(preview[0].Evidence, 400))
			if got := f.outcome(t, res).Checks; len(got) == 0 || got[len(got)-1].Evidence != last {
				t.Errorf("the preview says %q, the pass %+v", last, got)
			}
		})
	}
}

// Once the process has ended, the next pass removes the unit.
func TestPassJobDirProcess_TheUnitGoesOnceTheProcessEnded(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	dir := filepath.Join(f.jobsDir, passSessionID[:8])
	running := true
	listProcessesBy(t, func(int) *removal.Listing {
		if running {
			return jobDirProcess(dir)
		}
		return &removal.Listing{}
	})
	f.kept(t, f.run(t), "process 424242")
	running = false
	if res := f.run(t); res.Reaped != 1 {
		t.Fatalf("reaped %d; want the unit reaped\n%s", res.Reaped, f.stderr.String())
	}
}

// A process that starts after the unit was judged is found right before the
// removal.
func TestPassJobDirProcess_KeepsForOneThatStartsAfterTheJudgment(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	dir := filepath.Join(f.jobsDir, passSessionID[:8])
	listProcessesBy(t, func(n int) *removal.Listing {
		if n == 1 {
			return &removal.Listing{}
		}
		return jobDirProcess(dir)
	})
	f.kept(t, f.run(t), "process 424242 works in it")
}

// One that starts later still is found by the vet right before claude rm, and
// that reason says what to do too.
func TestPassJobDirProcess_KeepsForOneThatStartsRightBeforeClaudeRm(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	dir := filepath.Join(f.jobsDir, passSessionID[:8])
	stubProcessListing(t)
	prev, asked := removalpass.RemoveClaudeSessionFunc, 0
	removalpass.RemoveClaudeSessionFunc = func(ctx context.Context, id string) (string, error) {
		asked++
		removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing { return jobDirProcess(dir) }
		if err := removalpass.ClaudeCallsFrom(ctx).Vet(ctx, removalpass.RemovalSessionFrom(ctx), id); err != nil {
			return "", err
		}
		return prev(ctx, id)
	}
	t.Cleanup(func() { removalpass.RemoveClaudeSessionFunc = prev })

	f.kept(t, f.run(t), "process 424242 works in it")
	if !strings.Contains(f.stderr.String(), "niwa: kept test-ws-pass: held: ") {
		t.Errorf("a process that was found should hold the unit, not count as a check that couldn't run:\n%s", f.stderr.String())
	}
	if asked != 1 {
		t.Fatalf("the pass came to claude rm %d times, want once", asked)
	}
	assertSaysWhatToDo(t, f.stderr.String(), dir, "process 424242 works in it")
}

// A process in a working session's directory can be the session's own, so the
// verdict on such a unit, which stays anyway, doesn't tell anyone to end it.
func TestPassJobDirProcess_NothingIsSaidOfAWorkingSessionsOwn(t *testing.T) {
	dir := filepath.Join(t.TempDir(), passSessionID[:8])
	a := &removalpass.PassActor{Policy: removal.Policy{Processes: jobDirProcess(dir)}}
	for _, l := range []struct {
		name     string
		liveness removal.Liveness
		said     bool
	}{
		{"working", removal.LivenessLive, false},
		{"unreadable", removal.LivenessUnreadable, false},
		{"unknown", removal.LivenessUnknown, false},
		{"stopped", removal.LivenessStopped, true},
		{"gone", removal.LivenessGone, true},
	} {
		unit := removal.Unit{SessionID: passSessionID, JobDir: dir, Liveness: l.liveness}
		v := a.WithJobDirs(removal.Verdict{}, unit, removalpass.UnitJobDirs{})
		if said := len(v.Checks) > 0; said != l.said {
			t.Errorf("%s: checks %+v; want one: %t", l.name, v.Checks, l.said)
		}
	}
}

// A second session of the unit has a job directory of its own, which goes
// with the unit too.
func TestPassJobDirProcess_KeepsForASecondSessionsDirectory(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	dir := f.addSecondSession(t)
	listProcessesBy(t, func(int) *removal.Listing { return jobDirProcess(dir) })
	f.kept(t, f.run(t), "process 424242 works in it")
	if !names(f.stderr.String(), dir) {
		t.Errorf("the reason should name %s:\n%s", dir, f.stderr.String())
	}
}

// A process in another session's job directory, or in one whose name only
// starts the same, keeps nothing.
func TestPassJobDirProcess_AProcessElsewhereKeepsNothing(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	own := filepath.Join(f.jobsDir, passSessionID[:8])
	listProcessesBy(t, func(int) *removal.Listing {
		return &removal.Listing{Procs: []removal.Process{
			{PID: 101, Cwd: filepath.Join(f.jobsDir, "99999999")},
			{PID: 102, Cwd: own + "-other"},
			{PID: 103, Cwd: f.jobsDir},
		}}
	})
	if res := f.run(t); res.Reaped != 1 {
		t.Fatalf("reaped %d; want the unit reaped\n%s", res.Reaped, f.stderr.String())
	}
}

// A helper the instance's program registered is no reason to keep, in the job
// directory as in the instance.
func TestPassJobDirProcess_ARegisteredHelperKeepsNothing(t *testing.T) {
	for _, registered := range []bool{true, false} {
		t.Run(fmt.Sprintf("registered=%t", registered), func(t *testing.T) {
			f := newMarkedPass(t, 0, true)
			h := startLiveHelper(t, filepath.Join(f.jobsDir, passSessionID[:8]))
			if registered {
				h.register(t, f.ledger(), f.inst, 0)
			}
			realProcessListing(t)
			res := f.run(t)
			if !registered {
				f.kept(t, res, "process "+strconv.Itoa(h.pid())+" works in it")
			} else if res.Reaped != 1 {
				t.Fatalf("reaped %d; want the unit reaped\n%s", res.Reaped, f.stderr.String())
			}
			h.stillRunning(t)
		})
	}
}

func TestCleanupJobDirProcess_KeepsTheSession(t *testing.T) {
	for _, k := range jobDirKeeps {
		for _, discard := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, discard=%t", k.name, discard), func(t *testing.T) {
				f := newClearFixture(t)
				f.procs = func(int) *removal.Listing { return k.listing(f.jobDir) }
				args := []string{"--json", tgtAlpha.sessionID}
				if discard {
					args = append(args, "--discard-unpushed")
				}
				_, _, err := f.run(t, args...)
				if err == nil {
					t.Fatal("cleanup removed a session whose job directory is in use")
				}
				assertCleanupKeptAll(t, f.cleanupFixture, tgtAlpha)
				if _, serr := os.Stat(f.jobDir); serr != nil {
					t.Errorf("the job directory is gone: %v", serr)
				}
				if k.name == "processes that can't be listed" {
					if !strings.Contains(err.Error(), "could not be listed") {
						t.Errorf("the refusal doesn't say that the processes couldn't be listed: %v", err)
					}
					return
				}
				assertSaysWhatToDo(t, err.Error(), f.jobDir, k.want)
			})
		}
	}
}

// A process that is there for the first look and gone for the next run no
// longer keeps the session, and one that starts right before claude rm does.
func TestCleanupJobDirProcess_LooksAgainRightBeforeTheRemoval(t *testing.T) {
	f := newClearFixture(t)
	f.procs = func(int) *removal.Listing { return jobDirProcess(f.jobDir) }
	if _, _, err := f.run(t, "--json", tgtAlpha.sessionID); err == nil {
		t.Fatal("cleanup removed a session whose job directory is in use")
	}
	f.procs = nil
	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	cleaned(t, out, err)
	if f.procCalls < 3 {
		t.Fatalf("%d listings in both runs", f.procCalls)
	}

	late := newClearFixture(t)
	late.procs = nil
	readOnly := filepath.Join(late.jobDir, "read-only")
	if err := os.Mkdir(readOnly, 0o500); err != nil {
		t.Fatal(err)
	}
	vet, asked := removalpass.RemoveClaudeSessionFunc, 0
	removalpass.RemoveClaudeSessionFunc = func(ctx context.Context, id string) (string, error) {
		asked++
		late.procs = func(int) *removal.Listing { return jobDirProcess(late.jobDir) }
		return vet(ctx, id)
	}
	_, _, err = late.run(t, "--json", tgtAlpha.sessionID)
	if err == nil {
		t.Fatal("cleanup reported a removal though a process came to use the job directory")
	}
	assertSaysWhatToDo(t, err.Error(), late.jobDir, "process 424242 works in it")
	assertCleanupKeptAll(t, late.cleanupFixture, tgtAlpha)
	// claude rm never ran, so nothing in the directory in use is made
	// writable for a second try.
	if fi, err := os.Stat(readOnly); err != nil || fi.Mode().Perm() != 0o500 || asked != 1 {
		t.Errorf("after %d tries the read-only directory in the job directory is %v, %v; want one try and mode 0500", asked, fi, err)
	}
}

func TestDestroyJobDirProcess_KeepsTheInstanceEvenUnderForce(t *testing.T) {
	for _, k := range jobDirKeeps {
		for _, force := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, force=%t", k.name, force), func(t *testing.T) {
				root, jobDir, fake := destroyVetSetup(t, force, false, "")
				listProcessesBy(t, func(int) *removal.Listing { return k.listing(jobDir) })

				err := runDestroy(destroyCmd, []string{"alpha"})
				if err == nil {
					t.Fatal("destroy removed an instance whose session's job directory is in use")
				}
				if len(fake.removed) != 0 {
					t.Errorf("claude rm ran: %q", fake.removed)
				}
				assertInstancesExist(t, root, "alpha", "beta")
				if !mappingExists(t, root, ownerSID) {
					t.Error("the session's mapping is gone")
				}
				if k.name == "processes that can't be listed" {
					if !strings.Contains(err.Error(), "could not be listed") {
						t.Errorf("the refusal doesn't say that the processes couldn't be listed: %v", err)
					}
					return
				}
				assertSaysWhatToDo(t, err.Error(), jobDir, k.want)
			})
		}
	}
}

// One that starts after destroy's first look, found by the look right before
// claude rm, keeps the instance too.
func TestDestroyJobDirProcess_KeepsForOneThatStartsAfterTheFirstLook(t *testing.T) {
	root, jobDir, fake := destroyVetSetup(t, true, false, "")
	stubProcessListing(t)
	prev := removalpass.RemoveClaudeSessionFunc
	removalpass.RemoveClaudeSessionFunc = func(ctx context.Context, id string) (string, error) {
		removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing { return jobDirProcess(jobDir) }
		if err := removalpass.ClaudeCallsFrom(ctx).Vet(ctx, removalpass.RemovalSessionFrom(ctx), id); err != nil {
			return "", err
		}
		return prev(ctx, id)
	}
	t.Cleanup(func() { removalpass.RemoveClaudeSessionFunc = prev })

	err := runDestroy(destroyCmd, []string{"alpha"})
	if err == nil {
		t.Fatal("destroy went on though a process came to use the job directory")
	}
	assertSaysWhatToDo(t, err.Error(), jobDir, "process 424242 works in it")
	if len(fake.removed) != 0 {
		t.Errorf("claude rm ran: %q", fake.removed)
	}
	assertInstancesExist(t, root, "alpha")
	if !mappingExists(t, root, ownerSID) {
		t.Error("the session's mapping is gone")
	}
}

// The refusal right before claude rm counts as one that never started it, or
// a removal record would stay for a loss that didn't happen.
func TestRealRemoveClaudeSessionJobDirProcess_NeverRanClaudeRm(t *testing.T) {
	for _, k := range jobDirKeeps {
		t.Run(k.name, func(t *testing.T) {
			_, _, jobDir := vetHome(t, "abcdef12")
			listedForRemoval(t, nil, removalpass.ClaudeSessionRow{ID: "abcdef12", SessionID: abcdefSID})
			log := loggingClaude(t, "removed", 0)
			listProcessesBy(t, func(int) *removal.Listing { return k.listing(jobDir) })
			cc := newClaudeCalls(canonicalTempDir(t))
			defer cc.Close()
			_, err := removalpass.RealRemoveClaudeSession(removalpass.WithRemovalSession(removalpass.WithClaudeCalls(context.Background(), cc), abcdefSID), "abcdef12")
			if err == nil || !strings.Contains(err.Error(), k.want) || !names(err.Error(), jobDir) {
				t.Fatalf("err = %v; want %s named and %q", err, jobDir, k.want)
			}
			if !removalpass.ClaudeRmNeverRan(err) {
				t.Errorf("%v doesn't count as a claude rm that never ran", err)
			}
			if got := claudeLog(t, log); got != nil {
				t.Fatalf("claude ran: %q", got)
			}
		})
	}
}

// The process listing is a different reader on each platform, so this one
// uses the real listing and real processes. It fails, rather than skips,
// where the listing can't be taken.
func TestRealListingJobDirProcess_FindsAWorkingDirectoryAndAnOpenFile(t *testing.T) {
	for _, openFile := range []bool{false, true} {
		t.Run(fmt.Sprintf("open file=%t", openFile), func(t *testing.T) {
			_, _, jobDir := vetHome(t, "abcdef12")
			realProcessListing(t)
			cc := newClaudeCalls(canonicalTempDir(t))
			defer cc.Close()
			if err := cc.Vet(context.Background(), abcdefSID, "abcdef12"); err != nil {
				t.Fatalf("a job directory no process uses: %v", err)
			}

			cmd := exec.Command("/bin/sleep", "60")
			if openFile {
				out, err := os.OpenFile(filepath.Join(jobDir, "scratch", "out"), os.O_WRONLY, 0)
				if err != nil {
					t.Fatal(err)
				}
				defer out.Close()
				cmd.Dir, cmd.Stdout = t.TempDir(), out
			} else {
				cmd.Dir = filepath.Join(jobDir, "scratch")
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			end := func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }
			defer end()

			err := cc.Vet(context.Background(), abcdefSID, "abcdef12")
			if want := fmt.Sprintf("process %d works in it or holds a file in it open", cmd.Process.Pid); err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("the vet with the process running: %v; want %q", err, want)
			}
			end()
			if err := cc.Vet(context.Background(), abcdefSID, "abcdef12"); err != nil {
				t.Fatalf("the vet once the process has ended: %v", err)
			}
		})
	}
}

// A process in the session's own job directory doesn't stop a retask: waking
// a session removes nothing.
func TestRetaskJobDirProcess_WakesASessionWithAProcessInItsOwnDirectory(t *testing.T) {
	rf := newRetaskFixture(t, nil)
	listProcessesBy(t, func(int) *removal.Listing {
		return jobDirProcess(filepath.Join(testJobsRoot(), resumeTestSessionID[:8]))
	})
	if _, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
		t.Fatalf("retask: %v", err)
	}
}

func TestRetaskJobDirProcess_KeepsTheExtraCopy(t *testing.T) {
	for _, k := range jobDirKeeps {
		t.Run(k.name, func(t *testing.T) {
			rf := copyingRetask(t)
			dir := filepath.Join(testJobsRoot(), stubCopyShort)
			listProcessesBy(t, func(int) *removal.Listing { return k.listing(dir) })

			_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
			if err == nil {
				t.Fatal("retask reported a wake that started a copy as delivered")
			}
			if _, rms, _ := actionCount(rf.stubCalls(t)); rms != 0 {
				t.Errorf("%d claude rm calls, want none", rms)
			}
			assertExtraSaysWhatToDo(t, err.Error(), dir, k.want)
		})
	}
}

// One that starts between retask's judgment of the copy and claude rm keeps it
// the same way.
func TestRetaskJobDirProcess_KeepsForOneThatStartsRightBeforeTheRemoval(t *testing.T) {
	rf := copyingRetask(t)
	dir := filepath.Join(testJobsRoot(), stubCopyShort)
	stubProcessListing(t)
	prev, asked := removalpass.RemoveClaudeSessionFunc, 0
	removalpass.RemoveClaudeSessionFunc = func(ctx context.Context, id string) (string, error) {
		asked++
		removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing { return jobDirProcess(dir) }
		if err := removalpass.ClaudeCallsFrom(ctx).Vet(ctx, removalpass.RemovalSessionFrom(ctx), id); err != nil {
			return "", err
		}
		return prev(ctx, id)
	}
	t.Cleanup(func() { removalpass.RemoveClaudeSessionFunc = prev })

	_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
	if err == nil {
		t.Fatal("retask reported a wake that started a copy as delivered")
	}
	if asked != 1 {
		t.Fatalf("retask came to claude rm %d times, want once", asked)
	}
	if _, rms, _ := actionCount(rf.stubCalls(t)); rms != 0 {
		t.Errorf("%d claude rm calls, want none", rms)
	}
	assertExtraSaysWhatToDo(t, err.Error(), dir, "process 424242 works in it")
}

// Nor does it stop a resume that keeps the job it started.
func TestResumeJobDirProcess_WakesASessionWithAProcessInItsOwnDirectory(t *testing.T) {
	f := newResumeFixture(t, "")
	f.writeRecord(t, f.record())
	f.writeTranscript(t, resumeTestSessionID)
	f.presentInstance(t)
	jobDir := sessionJobDir(t, resumeTestSessionID[:8])
	listProcessesBy(t, func(int) *removal.Listing { return jobDirProcess(jobDir) })

	stdout, stderr, err := runResumeCmd(t, resumeTestSessionID)
	if err != nil {
		t.Fatalf("resume: %v\nstderr:\n%s", err, stderr)
	}
	if !strings.Contains(stdout, "Resumed session "+resumeTestSessionID) {
		t.Errorf("stdout lacks the resumed session:\n%s", stdout)
	}
}

func TestResumeJobDirProcess_KeepsTheJobItTakesBack(t *testing.T) {
	for _, k := range jobDirKeeps {
		t.Run(k.name, func(t *testing.T) {
			_, jobs, jobDir := unfinishableResume(t)
			listProcessesBy(t, func(int) *removal.Listing { return k.listing(jobDir) })

			_, _, err := runResumeJSON(t, resumeTestInstance, retaskTestPrompt)
			if err == nil {
				t.Fatal("a resume whose state move failed succeeded")
			}
			if len(jobs.removed) != 0 {
				t.Errorf("claude rm ran for %q, want no call", jobs.removed)
			}
			assertExtraSaysWhatToDo(t, err.Error(), jobDir, k.want)
		})
	}
}

// One that starts between resume's judgment and claude rm is told the same
// way, not as a failure of Claude Code's removal.
func TestResumeJobDirProcess_KeepsForOneThatStartsRightBeforeTheRemoval(t *testing.T) {
	_, jobs, jobDir := unfinishableResume(t)
	stubProcessListing(t)
	prev := removalpass.RemoveClaudeSessionFunc
	removalpass.RemoveClaudeSessionFunc = func(ctx context.Context, id string) (string, error) {
		removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing { return jobDirProcess(jobDir) }
		if err := removalpass.ClaudeCallsFrom(ctx).Vet(ctx, removalpass.RemovalSessionFrom(ctx), id); err != nil {
			return "", err
		}
		return prev(ctx, id)
	}
	t.Cleanup(func() { removalpass.RemoveClaudeSessionFunc = prev })

	_, _, err := runResumeJSON(t, resumeTestInstance, retaskTestPrompt)
	if err == nil {
		t.Fatal("a resume whose state move failed succeeded")
	}
	if len(jobs.removed) != 0 {
		t.Errorf("claude rm ran for %q, want no call", jobs.removed)
	}
	assertSaysWhatToDo(t, err.Error(), jobDir, "process 424242 works in it")
}
