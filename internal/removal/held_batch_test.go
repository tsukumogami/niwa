package removal

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// countingGit points the policy's git at a script that logs each call's
// directory and arguments and runs the real git, so a test can count the
// calls the repository check starts in the pass's scratch stores. failStdin makes every `merge-tree --stdin` fail,
// as a git that can't run the batch would.
func countingGit(t *testing.T, p Policy, failStdin bool) (calls func(sub string) int) {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "calls.log")
	script := "#!/bin/sh\nprintf '%s %s\\n' \"$PWD\" \"$*\" >> " + log + "\n"
	if failStdin {
		script += "case \" $* \" in *' merge-tree --stdin '*) exit 128;; esac\n"
	}
	script += "exec " + real + " \"$@\"\n"
	wrapper := filepath.Join(dir, "git")
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	p.Env.Git = wrapper
	return func(sub string) int {
		b, _ := os.ReadFile(log)
		n := 0
		for _, line := range strings.Split(string(b), "\n") {
			if strings.Contains(line, "--git-dir="+p.Env.Scratch.Dir) && strings.Contains(" "+line+" ", " "+sub+" ") {
				n++
			}
		}
		return n
	}
}

// withContentEachOnly makes the repository check ask one pair at a time, as
// it did before the batch.
func withContentEachOnly(t *testing.T) {
	t.Helper()
	contentEachOnly = true
	t.Cleanup(func() { contentEachOnly = false })
}

// contentHeldFixture has a clone whose pending commits cover each answer the
// content check gives: ten branches squash-merged into main together, so
// each is merged by content; a branch merged and then edited again on main,
// which no longer merges cleanly; a branch whose change conflicts with main;
// and a branch with a change nobody has.
func contentHeldFixture(t *testing.T) heldFixture {
	t.Helper()
	h := newHeldFixture(t)
	for i := 0; i < 10; i++ {
		gitRun(t, h.clone, "checkout", "-q", "main")
		gitRun(t, h.clone, "checkout", "-q", "-b", fmt.Sprintf("squashed-%d", i))
		commitFile(t, h.clone, fmt.Sprintf("s%d.txt", i), "s\n", fmt.Sprintf("squashed %d", i))
	}
	for i := 0; i < 10; i++ {
		writeFile(t, filepath.Join(h.other, fmt.Sprintf("s%d.txt", i)), "s\n")
	}
	gitRun(t, h.other, "add", ".")
	gitRun(t, h.other, "commit", "-q", "-m", "squash of the ten branches")

	gitRun(t, h.clone, "checkout", "-q", "main")
	gitRun(t, h.clone, "checkout", "-q", "-b", "edited-after")
	commitFile(t, h.clone, "e.txt", "first\n", "e")
	commitFile(t, h.other, "e.txt", "first\n", "squash of e")
	commitFile(t, h.other, "e.txt", "second\n", "main edits e")

	gitRun(t, h.clone, "checkout", "-q", "main")
	gitRun(t, h.clone, "checkout", "-q", "-b", "conflicting")
	commitFile(t, h.clone, "README", "mine\n", "conflict")
	commitFile(t, h.other, "README", "theirs\n", "main's readme")

	gitRun(t, h.clone, "checkout", "-q", "main")
	gitRun(t, h.clone, "checkout", "-q", "-b", "nobody-has")
	commitFile(t, h.clone, "n.txt", "n\n", "nobody has this")
	gitRun(t, h.clone, "checkout", "-q", "main")

	gitRun(t, h.other, "push", "-q", "origin", "main")
	return h
}

func checksText(v Verdict) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n", v.Kind)
	for _, c := range v.Checks {
		fmt.Fprintf(&b, "%+v\n", c)
	}
	return b.String()
}

// The batch gives the unit the verdict asking one pair at a time gives,
// check for check, and holds exactly what that holds: the squash-merged
// branches are held, and the branch main edited after its merge, the
// conflicting branch and the change nobody has keep the unit.
func TestHeldByContentBatchAgreesWithEach(t *testing.T) {
	h := contentHeldFixture(t)
	batched := Evaluate(context.Background(), h.unit(), h.policy(t))

	withContentEachOnly(t)
	each := Evaluate(context.Background(), h.unit(), h.policy(t))

	if checksText(batched) != checksText(each) {
		t.Fatalf("the batch and the one-pair check disagree:\nbatch:\n%s\neach:\n%s", checksText(batched), checksText(each))
	}
	c := keepWith(t, batched, "tools/app: ", "commits the clone URL does not show", "branch conflicting", "branch nobody-has", "branch edited-after")
	if strings.Contains(c.Evidence, "branch squashed") {
		t.Errorf("a squash-merged branch is named: %s", c.Evidence)
	}
}

// The slow case: ten branches squash-merged into main. One pair at a time,
// each branch's commit starts its own merge-tree, rev-parse of main's tree
// and object read; the batch starts one of each for the whole unit, and
// walks main's side of a merge base once.
func TestHeldByContentStartsFewProcesses(t *testing.T) {
	h := contentHeldFixture(t)
	p := h.policy(t)
	calls := countingGit(t, p, false)
	Evaluate(context.Background(), h.unit(), p)
	if n := calls("merge-tree"); n > 1 {
		t.Errorf("the batch started %d merge-tree calls; want 1", n)
	}
	batchedWalks := calls("--ancestry-path")

	withContentEachOnly(t)
	pe := h.policy(t)
	each := countingGit(t, pe, false)
	Evaluate(context.Background(), h.unit(), pe)
	if n := each("merge-tree"); n < 10 {
		t.Fatalf("one pair at a time started %d merge-tree calls; the comparison expects at least 10", n)
	}
	if eachWalks := each("--ancestry-path"); batchedWalks >= eachWalks {
		t.Errorf("the batch walked %d ancestry paths, one pair at a time %d; want fewer", batchedWalks, eachWalks)
	}
}

// A batch git can't run is answered one pair at a time, with the same
// verdict.
func TestHeldByContentBatchFailureFallsBackToEach(t *testing.T) {
	h := contentHeldFixture(t)
	want := checksText(Evaluate(context.Background(), h.unit(), h.policy(t)))

	p := h.policy(t)
	calls := countingGit(t, p, true)
	got := checksText(Evaluate(context.Background(), h.unit(), p))
	if got != want {
		t.Fatalf("after a failed batch the verdict changed:\ngot:\n%s\nwant:\n%s", got, want)
	}
	if n := calls("merge-tree"); n < 14 {
		t.Fatalf("a failed batch should be answered one pair at a time; saw %d merge-tree calls", n)
	}
}

// deadlineOn is a context whose deadline passes when passed closes. Deadline
// still gives the embedded context's time, which only says there is one.
type deadlineOn struct {
	context.Context
	passed chan struct{}
}

func (c deadlineOn) Done() <-chan struct{} { return c.passed }

func (c deadlineOn) Err() error {
	select {
	case <-c.passed:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

// deadlineOnFile returns a context whose deadline passes when a file appears
// at path, so a test can end an evaluation in the middle of a call that
// writes the file, however long the machine takes to get there. A minute
// without the file ends it as well.
func deadlineOnFile(t *testing.T, path string) context.Context {
	t.Helper()
	limit, cancel := context.WithTimeout(context.Background(), time.Minute)
	c := deadlineOn{Context: limit, passed: make(chan struct{})}
	go func() {
		defer close(c.passed)
		for limit.Err() == nil {
			if _, err := os.Stat(path); err == nil {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	t.Cleanup(func() {
		cancel()
		<-c.passed
	})
	return c
}

// A unit whose every pending commit is merged by content, but whose batched
// merge runs past the evaluation's deadline, is kept, with the repository
// check named as what ran out of time, both when the question only reads
// (niwa reap --verdict-only's read-only scan) and when the pass acts: a
// check cut short is never read as one that found nothing.
func TestHeldByContentCutShortKeeps(t *testing.T) {
	for _, readOnly := range []bool{true, false} {
		t.Run(fmt.Sprintf("read-only=%v", readOnly), func(t *testing.T) {
			h := newHeldFixture(t)
			for i := 0; i < 3; i++ {
				gitRun(t, h.clone, "checkout", "-q", "main")
				gitRun(t, h.clone, "checkout", "-q", "-b", fmt.Sprintf("squashed-%d", i))
				commitFile(t, h.clone, fmt.Sprintf("s%d.txt", i), "s\n", fmt.Sprintf("squashed %d", i))
				writeFile(t, filepath.Join(h.other, fmt.Sprintf("s%d.txt", i)), "s\n")
			}
			gitRun(t, h.clone, "checkout", "-q", "main")
			gitRun(t, h.other, "add", ".")
			gitRun(t, h.other, "commit", "-q", "-m", "squash of the three branches")
			gitRun(t, h.other, "push", "-q", "origin", "main")

			policy := func() Policy {
				p := h.policy(t)
				if readOnly {
					p.Env.EnableReadOnlyScan()
				}
				return p
			}
			if v := Evaluate(context.Background(), h.unit(), policy()); v.Kind != Reap {
				t.Fatalf("verdict %s %+v with time enough; want the merged branches held", v.Kind, v.Checks)
			}

			p := policy()
			real, _ := exec.LookPath("git")
			dir := t.TempDir()
			slow := filepath.Join(dir, "git")
			merging := filepath.Join(dir, "merging")
			// The sleep outlasts deadlineOnFile's minute, so the merge never
			// ends by itself before the deadline does.
			script := "#!/bin/sh\ncase \" $* \" in *' merge-tree --stdin '*) : >'" + merging + "'; exec sleep 90;; esac\nexec " + real + " \"$@\"\n"
			if err := os.WriteFile(slow, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			p.Env.Git = slow
			v := Evaluate(deadlineOnFile(t, merging), h.unit(), p)
			if _, err := os.Stat(merging); err != nil {
				t.Fatalf("the batched merge never started, so nothing cut it short: %v", err)
			}
			if v.Kind == Reap {
				t.Fatalf("a unit whose content check was cut short came back removable: %+v", v.Checks)
			}
			if v.OutOfTime != CheckRepository {
				t.Errorf("OutOfTime = %q; want the repository check", v.OutOfTime)
			}
		})
	}
}
