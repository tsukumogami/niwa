package workspace

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/mirror"
)

// The line about a stale ref promises a drop only for a ref of origin's.
func TestReportMirrorResult_PromisesNoDropForAnotherRemote(t *testing.T) {
	var out bytes.Buffer
	ReportMirrorResult(NewReporterWithTTY(&out, false), mirror.Result{
		RepoID: "app", Fault: mirror.FaultMissing, Outcome: mirror.OutcomeRestored,
		Unrecoverable: []mirror.LostRef{{Instance: "/w/app", Repo: "app", Ref: "refs/remotes/fork/topic",
			MissingCommit: strings.Repeat("a", 40), RemoteTracking: true}},
	})
	if !strings.Contains(out.String(), "niwa leaves the ref to you") || strings.Contains(out.String(), "niwa apply drops") {
		t.Errorf("printed %q, want it to say niwa leaves the ref", out.String())
	}
}

// Each dropped ref is named in the output, with its clone and its commit.
func TestApply_NamesEachDroppedRef(t *testing.T) {
	f := newStaleRefFixture(t)
	f.dropTopic(t)
	f.loseMirror(t)
	out, err := f.apply(t)
	if err != nil {
		t.Fatalf("Apply: %v\n%s", err, out)
	}
	for _, clone := range f.clones() {
		want := "app: dropped the stale refs/remotes/origin/topic in " + clone + ": its commit " + f.topic
		if strings.Count(out, want) != 1 {
			t.Errorf("output has %d lines %q, want 1:\n%s", strings.Count(out, want), want, out)
		}
	}
	if strings.Contains(out, "could not fetch app") {
		t.Errorf("output still warns about the fetch:\n%s", out)
	}
}

// A clone already stuck, whose mirror an earlier niwa restored, is freed too:
// nothing in this run says the mirror was lost.
func TestApply_FreesACloneWhoseMirrorIsHealthyAgain(t *testing.T) {
	f := newStaleRefFixture(t)
	f.dropTopic(t)
	f.loseMirror(t)
	restore := f.sb.applier(f.c.home)
	restore.NoPull = true
	if err := restore.Apply(context.Background(), f.c.cfg, f.configDir(), f.never); err != nil {
		t.Fatal(err)
	}
	if !hasRef(f.used(), "refs/remotes/origin/topic") {
		t.Fatal("the apply that pulls nothing dropped the ref")
	}
	main := f.advanceMain(t)
	if out, err := f.apply(t); err != nil {
		t.Fatalf("Apply: %v\n%s", err, out)
	}
	for _, clone := range f.clones() {
		if got := gitLine(t, clone, "rev-parse", "refs/remotes/origin/main"); got != main {
			t.Errorf("origin/main in %s = %s, want %s", clone, got, main)
		}
	}
}

// A local branch at the lost commit itself keeps the clone from being
// fetched, and niwa leaves it alone: the command fails, naming the clone, the
// branch and what to run, once both instances are applied. The branch, and
// another branch's unpushed commit on the same history, stay as they were, and
// what the message says to run frees the clone.
func TestApply_FailsForACloneThatStaysBlocked(t *testing.T) {
	f := newStaleRefFixture(t)
	used := f.used()
	mirrorGit(t, used, "branch", "--no-track", "at", f.topic)
	f.dropTopic(t)
	f.loseMirror(t)
	main := f.advanceMain(t)

	var out bytes.Buffer
	a := f.sb.applier(f.c.home)
	a.Reporter = NewReporterWithTTY(&out, false)
	err := a.Apply(context.Background(), f.c.cfg, f.configDir(), f.c.instanceRoot)
	var blocked *FetchBlockedError
	if !errors.As(err, &blocked) {
		t.Fatalf("Apply = %v, want a FetchBlockedError\n%s", err, out.String())
	}
	remedy := "git -C " + used + " update-ref refs/heads/at refs/remotes/origin/main"
	for _, want := range []string{"app in " + used, "refs/heads/at", f.topic, remedy, "run niwa apply again"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error lacks %q:\n%v", want, err)
		}
	}
	if strings.Contains(err.Error(), "refs/heads/keep") {
		t.Errorf("the error names keep, which stops no fetch:\n%v", err)
	}
	if !strings.Contains(out.String(), "applied inst") {
		t.Errorf("the rest of the instance wasn't applied:\n%s", out.String())
	}
	if got := gitLine(t, used, "rev-parse", "refs/heads/at"); got != f.topic {
		t.Errorf("at = %s, want it left at %s", got, f.topic)
	}
	if got := gitLine(t, used, "rev-parse", "refs/heads/keep"); got != f.own {
		t.Errorf("keep = %s, want it left at %s", got, f.own)
	}
	if got := gitLine(t, used, "cat-file", "-t", f.own); got != "commit" {
		t.Errorf("the unpushed commit reads as %q, want a commit", got)
	}

	// Still loud on the next run, and quiet once the branch is moved.
	if err := a.Apply(context.Background(), f.c.cfg, f.configDir(), f.c.instanceRoot); !errors.As(err, &blocked) {
		t.Errorf("the second Apply = %v, want a FetchBlockedError", err)
	}
	mirrorGit(t, used, strings.Fields(strings.TrimPrefix(remedy, "git -C "+used+" "))...)
	if err := a.Apply(context.Background(), f.c.cfg, f.configDir(), f.c.instanceRoot); err != nil {
		t.Errorf("Apply after the remedy: %v", err)
	}
	if got := gitLine(t, used, "rev-parse", "refs/remotes/origin/main"); got != main {
		t.Errorf("origin/main = %s, want %s", got, main)
	}
}

// A machine whose git configuration asks for the old protocol, which takes no
// request by commit id, still gets the remote's refusal: the ref is dropped and
// the clone is fetched.
func TestApply_DropsAStaleRefUnderProtocolVersion0(t *testing.T) {
	f := newStaleRefFixture(t)
	f.dropTopic(t)
	f.loseMirror(t)
	main := f.advanceMain(t)
	cfg := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(cfg, []byte("[protocol]\n\tversion = 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", cfg)

	if out, err := f.apply(t); err != nil {
		t.Fatalf("Apply: %v\n%s", err, out)
	}
	for _, clone := range f.clones() {
		if hasRef(clone, "refs/remotes/origin/topic") {
			t.Errorf("%s still has refs/remotes/origin/topic", clone)
		}
		if got := gitLine(t, clone, "rev-parse", "refs/remotes/origin/main"); got != main {
			t.Errorf("origin/main in %s = %s, want %s", clone, got, main)
		}
	}
}

// The error speaks for the blocked clones alone. Beside another failure, one
// it's joined with or one that is only a warning, it never says the rest was
// applied.
func TestApply_ABlockedCloneBesideAnotherFailure(t *testing.T) {
	for name, tc := range map[string]struct {
		fail   func(t *testing.T, f *staleRefFixture)
		wants  string // what the error says besides the blocked clone
		warned string // what the output says
	}{
		"nothing else failed": {func(*testing.T, *staleRefFixture) {}, "", ""},
		// A directory where the trust step keeps its lock file fails that step.
		"a setup step failed": {func(t *testing.T, f *staleRefFixture) {
			locks, err := filepath.Glob(filepath.Join(f.c.home, ".niwa", "locks", "codex-trust-*.lock"))
			if err != nil || len(locks) != 1 {
				t.Fatalf("trust locks = %v (%v), want one", locks, err)
			}
			if err := os.Remove(locks[0]); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(locks[0], 0o755); err != nil {
				t.Fatal(err)
			}
		}, "delivering ", ""},
		"a setup script failed": {func(t *testing.T, f *staleRefFixture) {
			dir := filepath.Join(f.used(), "scripts", "setup")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "01-fail.sh"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		}, "", "setup incomplete for"},
		"another repo's remote is unreachable": {func(t *testing.T, f *staleRefFixture) {
			if err := os.Rename(f.sb.remotes["lib"], f.sb.remotes["lib"]+".away"); err != nil {
				t.Fatal(err)
			}
		}, "", "could not fetch lib"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("CODEX_HOME", "")
			f := newStaleRefFixture(t)
			mirrorGit(t, f.used(), "branch", "--no-track", "at", f.topic)
			f.dropTopic(t)
			f.loseMirror(t)
			tc.fail(t, f)
			var out bytes.Buffer
			a := f.sb.applier(f.c.home)
			a.Reporter = NewReporterWithTTY(&out, false)
			err := a.Apply(context.Background(), f.c.cfg, f.configDir(), f.c.instanceRoot)
			var blocked *FetchBlockedError
			if !errors.As(err, &blocked) {
				t.Fatalf("Apply = %v, want a FetchBlockedError", err)
			}
			for _, want := range []string{tc.wants, "app in " + f.used() + " was not fetched", "run niwa apply again"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the error lacks %q:\n%v", want, err)
				}
			}
			if !strings.Contains(out.String(), tc.warned) {
				t.Errorf("the output lacks %q:\n%s", tc.warned, out.String())
			}
			if strings.Contains(err.Error(), "everything else") {
				t.Errorf("the error speaks for the rest of the apply:\n%v", err)
			}
		})
	}
}

// When the lost commit was the tip of the default branch too, niwa drops
// origin's copy of it, and the local branch, or a detached HEAD, still blocks
// the fetch that would make it again. What the message says to run works
// without that ref, leaves the files alone and frees the clone.
func TestApply_TheRemedyWorksWhenTheDefaultBranchWasLostToo(t *testing.T) {
	for name, detach := range map[string]bool{"on the branch": false, "on a detached HEAD": true} {
		t.Run(name, func(t *testing.T) {
			f := newStaleRefFixture(t)
			used := f.used()
			lost := f.advanceMain(t)
			if out, err := f.apply(t); err != nil {
				t.Fatalf("the apply that brings the commit in: %v\n%s", err, out)
			}
			if got := gitLine(t, used, "rev-parse", "refs/heads/main"); got != lost {
				t.Fatalf("main = %s, want it pulled to %s", got, lost)
			}
			if detach {
				mirrorGit(t, used, "checkout", "--quiet", "--detach")
			}
			for _, clone := range f.clones() {
				mirrorGit(t, clone, "repack", "-a", "-d", "-l", "-q")
			}
			// main is force-pushed off the commit, and the remote prunes it.
			mirrorGit(t, f.src, "reset", "--quiet", "--hard", "HEAD^")
			mirrorGit(t, f.src, "commit", "--quiet", "--allow-empty", "-m", "instead")
			mirrorGit(t, f.src, "push", "--quiet", "--force", "origin", "main")
			main := gitLine(t, f.src, "rev-parse", "HEAD")
			mirrorGit(t, f.remote, "reflog", "expire", "--expire=now", "--all")
			mirrorGit(t, f.remote, "gc", "--quiet", "--prune=now")
			f.loseMirror(t)
			file := filepath.Join(used, "main.txt")
			before, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}

			a := f.sb.applier(f.c.home)
			err = a.Apply(context.Background(), f.c.cfg, f.configDir(), f.c.instanceRoot)
			var blocked *FetchBlockedError
			if !errors.As(err, &blocked) {
				t.Fatalf("Apply = %v, want a FetchBlockedError", err)
			}
			if hasRef(used, "refs/remotes/origin/main") {
				t.Fatal("origin/main wasn't dropped, so this shows nothing")
			}
			ran := 0
			for _, line := range strings.Split(err.Error(), "\n") {
				command, ok := strings.CutPrefix(strings.TrimSpace(line), "to clear it, if you don't need that commit: ")
				if !ok {
					continue
				}
				ran++
				if out, err := exec.Command("sh", "-c", command).CombinedOutput(); err != nil {
					t.Errorf("%s: %v\n%s", command, err, out)
				}
			}
			if want := map[bool]int{false: 1, true: 2}[detach]; ran != want {
				t.Errorf("the message has %d commands, want %d:\n%v", ran, want, err)
			}
			if got, err := os.ReadFile(file); err != nil || !bytes.Equal(got, before) {
				t.Errorf("main.txt = %q (%v), want it left as it was", got, err)
			}
			if err := a.Apply(context.Background(), f.c.cfg, f.configDir(), f.c.instanceRoot); err != nil {
				t.Errorf("Apply after the commands: %v", err)
			}
			if got := gitLine(t, used, "rev-parse", "refs/remotes/origin/main"); got != main {
				t.Errorf("origin/main = %s, want %s", got, main)
			}
		})
	}
}

// A branch that was force-pushed off the lost commit keeps its name on the
// remote: the stale copy is dropped and the fetch makes it again at the new
// commit.
func TestApply_RefetchesABranchForcePushedOffTheLostCommit(t *testing.T) {
	f := newStaleRefFixture(t)
	f.dropTopic(t)
	f.loseMirror(t)
	mirrorGit(t, f.src, "push", "--quiet", "origin", "main:refs/heads/topic")
	main := gitLine(t, f.src, "rev-parse", "main")
	if out, err := f.apply(t); err != nil {
		t.Fatalf("Apply: %v\n%s", err, out)
	}
	for _, clone := range f.clones() {
		if got := gitLine(t, clone, "rev-parse", "refs/remotes/origin/topic"); got != main {
			t.Errorf("origin/topic in %s = %s, want %s", clone, got, main)
		}
	}
}

// What the message tells a person to run gets each kind of ref out of the
// way, and quotes what a shell would read as more than a name.
func TestUnreadableRef_Remedy(t *testing.T) {
	for _, tc := range []struct {
		ref  unreadableRef
		want string
	}{
		{unreadableRef{Ref: "refs/remotes/origin/x", Dir: "/w/app"}, "git -C /w/app update-ref --no-deref -d refs/remotes/origin/x"},
		{unreadableRef{Ref: "refs/tags/v1", Dir: "/w/app"}, "git -C /w/app update-ref --no-deref -d refs/tags/v1"},
		{unreadableRef{Ref: "refs/heads/x", Dir: "/w/app"}, "git -C /w/app update-ref refs/heads/x refs/remotes/origin/main"},
		{unreadableRef{Ref: "HEAD", Dir: "/w/my app"}, "git -C '/w/my app' update-ref --no-deref HEAD refs/remotes/origin/main"},
		{unreadableRef{Ref: "refs/heads/$(x)", Dir: "/w/app"}, "git -C /w/app update-ref 'refs/heads/$(x)' refs/remotes/origin/main"},
	} {
		if got := tc.ref.remedy("refs/remotes/origin/main"); got != tc.want {
			t.Errorf("remedy for %s = %q, want %q", tc.ref.Ref, got, tc.want)
		}
	}
}

// With nothing to move a branch to, the message says what to put there.
func TestUnreadableRef_RemedyWithNothingToMoveTo(t *testing.T) {
	got := unreadableRef{Ref: "refs/heads/x", Dir: "/w/app"}.remedy("")
	if want := "git -C /w/app update-ref refs/heads/x COMMIT, where COMMIT is one this clone can read"; got != want {
		t.Errorf("remedy = %q, want %q", got, want)
	}
}

// A blocked branch is moved to origin's copy of the default branch, else to
// what the remote has for it, else to the remote's HEAD.
func TestMoveTarget(t *testing.T) {
	f := newStaleRefFixture(t)
	clone := f.used()
	ctx := context.Background()
	if got, want := moveTarget(ctx, clone, "main"), "refs/remotes/origin/main"; got != want {
		t.Errorf("with a readable origin/main: %q, want %q", got, want)
	}
	main := f.advanceMain(t)
	mirrorGit(t, clone, "update-ref", "--no-deref", "-d", "refs/remotes/origin/main")
	// A branch whose name ends the same way isn't the default branch.
	mirrorGit(t, f.src, "push", "--quiet", "origin", "topic:refs/heads/a/refs/heads/main")
	for _, branch := range []string{"main", "no-such-branch"} {
		if got := moveTarget(ctx, clone, branch); got != main {
			t.Errorf("without origin's copy of %s: %q, want the remote's commit %s", branch, got, main)
		}
	}
	if got := gitLine(t, clone, "cat-file", "-t", main); got != "commit" {
		t.Errorf("the commit reads as %q in the clone, want a commit", got)
	}
	if hasRef(clone, "refs/remotes/origin/main") {
		t.Error("looking for a target made origin/main again")
	}
	mirrorGit(t, clone, "remote", "set-url", "origin", "file://"+f.remote+".nowhere")
	if got := moveTarget(ctx, clone, "main"); got != "" {
		t.Errorf("with the remote unreachable: %q, want none", got)
	}
}

// A remote that can't be reached proves nothing: the ref stays, and the
// failure is the ordinary warning, not a failed command.
func TestApply_KeepsAStaleRefWhenTheRemoteIsUnreachable(t *testing.T) {
	f := newStaleRefFixture(t)
	f.dropTopic(t)
	f.loseMirror(t)
	restore := f.sb.applier(f.c.home)
	restore.NoPull = true
	if err := restore.Apply(context.Background(), f.c.cfg, f.configDir(), f.never); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(f.remote, f.remote+".away"); err != nil {
		t.Fatal(err)
	}
	out, err := f.apply(t)
	if err != nil {
		t.Errorf("Apply = %v, want an unreachable remote to stay a warning", err)
	}
	if !strings.Contains(out, "could not fetch app") {
		t.Errorf("no warning about the fetch:\n%s", out)
	}
	for _, clone := range f.clones() {
		if !hasRef(clone, "refs/remotes/origin/topic") {
			t.Errorf("%s lost refs/remotes/origin/topic", clone)
		}
	}
}

// A connection lost after the remote first answered proves nothing either: the
// ref stays, the warning says why, and the command doesn't fail. The next
// apply, with the remote back, drops the ref and fetches.
func TestApply_KeepsAStaleRefWhenTheConnectionIsLostPartWay(t *testing.T) {
	f := newStaleRefFixture(t)
	f.dropTopic(t)
	clone, _ := f.lostClone(t)
	main := f.advanceMain(t)

	// The fetch and the first question get through; every later one is cut.
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	script := filepath.Join(dir, "upload-pack")
	body := "#!/bin/sh\necho call >> '" + calls + "'\n" +
		"[ \"$(wc -l < '" + calls + "')\" -le 2 ] || exit 1\nexec git-upload-pack \"$@\"\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	mirrorGit(t, clone, "config", "remote.origin.uploadpack", script)

	var out bytes.Buffer
	a := f.sb.applier(f.c.home)
	a.Reporter = NewReporterWithTTY(&out, false)
	if err := a.Apply(context.Background(), f.c.cfg, f.configDir(), f.never); err != nil {
		t.Errorf("Apply = %v, want a lost connection to stay a warning", err)
	}
	if got, err := os.ReadFile(calls); err != nil || strings.Count(string(got), "call") != 4 {
		t.Fatalf("the remote was called %q (%v), want the fetch, ls-remote, one question by id and ls-remote again", got, err)
	}
	for _, want := range []string{"warning: could not fetch app", "refs/remotes/origin/topic names commit " + f.topic,
		"the remote couldn't be reached to ask", "niwa left the ref in place"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	if !hasRef(clone, "refs/remotes/origin/topic") {
		t.Fatal("the ref is gone")
	}

	mirrorGit(t, clone, "config", "--unset", "remote.origin.uploadpack")
	if err := a.Apply(context.Background(), f.c.cfg, f.configDir(), f.never); err != nil {
		t.Fatalf("Apply with the remote back: %v", err)
	}
	if hasRef(clone, "refs/remotes/origin/topic") {
		t.Error("the ref is still there")
	}
	if got := gitLine(t, clone, "rev-parse", "refs/remotes/origin/main"); got != main {
		t.Errorf("origin/main = %s, want %s", got, main)
	}
}

// A remote that can be reached but refuses the commit in words niwa has never
// seen proves nothing, and asking again won't help: the ref stays and the
// command fails, quoting the remote, so the clone can't go quiet.
func TestApply_FailsWhenAReachableRemoteAnswersInUnknownWords(t *testing.T) {
	f := newStaleRefFixture(t)
	f.dropTopic(t)
	clone, _ := f.lostClone(t)

	// Calls alternate between a question by id and ls-remote, after the fetch
	// that finds the clone stuck. The questions by id, from the third call on,
	// get an error packet no git server sends.
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	script := filepath.Join(dir, "upload-pack")
	body := "#!/bin/sh\necho call >> '" + calls + "'\nn=$(wc -l < '" + calls + "')\n" +
		"if [ \"$n\" -ge 3 ] && [ $((n % 2)) -eq 1 ]; then\n" +
		"  msg='ERR no such thing here'\n  printf '%04x%s' $((${#msg} + 4)) \"$msg\"\n  exit 1\nfi\n" +
		"exec git-upload-pack \"$@\"\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	mirrorGit(t, clone, "config", "remote.origin.uploadpack", script)

	a := f.sb.applier(f.c.home)
	err := a.Apply(context.Background(), f.c.cfg, f.configDir(), f.never)
	var blocked *FetchBlockedError
	if !errors.As(err, &blocked) {
		t.Fatalf("Apply = %v, want a FetchBlockedError", err)
	}
	for _, want := range []string{"refs/remotes/origin/topic names commit " + f.topic, "doesn't prove the commit is gone",
		"no such thing here", "if you don't need that commit"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error lacks %q:\n%v", want, err)
		}
	}
	if !hasRef(clone, "refs/remotes/origin/topic") {
		t.Error("the ref is gone")
	}
}

// A commit the remote still serves comes back for every ref on it: a local
// branch on the same commit as the stale ref reads as fine, nothing is
// dropped or moved, and the clone is fetched. The same holds for a branch no
// ref of origin shares its commit with.
func TestApply_ALocalBranchOnAServedCommitReadsAgain(t *testing.T) {
	for name, shared := range map[string]bool{"beside the stale ref": true, "alone": false} {
		t.Run(name, func(t *testing.T) {
			f := newStaleRefFixture(t)
			clone := f.clones()[1]
			mirrorGit(t, clone, "branch", "--no-track", "at", f.topic)
			f.dropTopic(t)
			f.lostClone(t)
			// The remote has the commit again, under another name.
			mirrorGit(t, f.src, "push", "--quiet", "origin", "topic:refs/heads/again")
			if !shared {
				mirrorGit(t, clone, "update-ref", "--no-deref", "-d", "refs/remotes/origin/topic")
			}
			main := f.advanceMain(t)

			var out bytes.Buffer
			a := f.sb.applier(f.c.home)
			a.Reporter = NewReporterWithTTY(&out, false)
			if err := a.Apply(context.Background(), f.c.cfg, f.configDir(), f.never); err != nil {
				t.Fatalf("Apply = %v, want the branch to read as fine\n%s", err, out.String())
			}
			if strings.Contains(out.String(), "could not fetch") || strings.Contains(out.String(), "dropped the stale") {
				t.Errorf("output reports a problem:\n%s", out.String())
			}
			if got := gitLine(t, clone, "rev-parse", "refs/heads/at"); got != f.topic {
				t.Errorf("at = %s, want it left at %s", got, f.topic)
			}
			if got := gitLine(t, clone, "cat-file", "-t", f.topic); got != "commit" {
				t.Errorf("the commit reads as %q, want a commit", got)
			}
			if got := gitLine(t, clone, "rev-parse", "refs/remotes/origin/main"); got != main {
				t.Errorf("origin/main = %s, want %s", got, main)
			}
		})
	}
}

// The HEAD of a worktree whose directory is gone is cleared from the clone:
// no command can run in the directory.
func TestUnreadableRefs_AWorktreeWhoseDirectoryIsGone(t *testing.T) {
	f := newStaleRefFixture(t)
	clone := f.clones()[1]
	wt := filepath.Join(t.TempDir(), "gone")
	mirrorGit(t, clone, "worktree", "add", "--quiet", "--detach", wt, f.topic)
	if err := os.RemoveAll(wt); err != nil {
		t.Fatal(err)
	}
	f.dropTopic(t)
	f.lostClone(t)
	refs, err := unreadableRefs(context.Background(), clone)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(refs, func(r unreadableRef) bool { return r.Ref == "HEAD" })
	if i < 0 {
		t.Fatalf("unreadable refs = %+v, want the worktree's HEAD among them", refs)
	}
	if got, want := refs[i].remedy(""), "git -C "+clone+" worktree prune"; !strings.HasPrefix(got, want) {
		t.Errorf("remedy = %q, want it to start with %q", got, want)
	}
}

// git never calls a locked worktree prunable, so when it's gone it has to be
// unlocked first. What the message says to run does both. An empty directory,
// as an unmounted drive leaves, is gone too: a command run in it would act on
// whatever repository is around it.
func TestUnreadableRefs_ALockedWorktreeThatIsGone(t *testing.T) {
	for name, empty := range map[string]bool{"directory removed": false, "directory left empty": true} {
		t.Run(name, func(t *testing.T) {
			f := newStaleRefFixture(t)
			clone := f.clones()[1]
			wt := filepath.Join(t.TempDir(), "gone")
			mirrorGit(t, clone, "worktree", "add", "--quiet", "--detach", wt, f.topic)
			mirrorGit(t, clone, "worktree", "lock", "--reason", "on a drive", wt)
			f.dropTopic(t)
			f.lostClone(t)
			heads := func() []unreadableRef {
				t.Helper()
				refs, err := unreadableRefs(context.Background(), clone)
				if err != nil {
					t.Fatal(err)
				}
				return slices.DeleteFunc(refs, func(r unreadableRef) bool { return r.Ref != "HEAD" })
			}
			// While the worktree is there, its HEAD is moved like any other.
			if got := heads(); len(got) != 1 || got[0].PruneFrom != "" {
				t.Fatalf("with the worktree there: %+v, want one HEAD to move", got)
			}
			if err := os.RemoveAll(wt); err != nil {
				t.Fatal(err)
			}
			if empty {
				if err := os.Mkdir(wt, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			got := heads()
			if len(got) != 1 {
				t.Fatalf("unreadable HEADs = %+v, want one", got)
			}
			command, _, _ := strings.Cut(got[0].remedy(""), ", which")
			if out, err := exec.Command("sh", "-c", command).CombinedOutput(); err != nil {
				t.Fatalf("%s: %v\n%s", command, err, out)
			}
			if got := heads(); len(got) != 0 {
				t.Errorf("after %s: %+v, want no unreadable HEAD", command, got)
			}
		})
	}
}

// When time runs out part way through the questions, the refs already refused
// are still dropped, so the next apply has fewer to ask about. The rest stay,
// to be asked about again.
func TestClearStaleRefs_DropsWhatWasRefusedBeforeTimeRanOut(t *testing.T) {
	f := newStaleRefFixture(t)
	mirrorGit(t, f.src, "checkout", "--quiet", "-b", "topic2", "main")
	f.push(t, "topic2")
	if out, err := f.apply(t); err != nil {
		t.Fatalf("the apply that brings topic2 in: %v\n%s", err, out)
	}
	for _, clone := range f.clones() {
		mirrorGit(t, clone, "repack", "-a", "-d", "-l", "-q")
	}
	mirrorGit(t, f.remote, "update-ref", "-d", "refs/heads/topic2")
	f.dropTopic(t)
	clone, gone := f.lostClone(t)

	// The remote answers ls-remote and the first question, then hangs.
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	script := filepath.Join(dir, "upload-pack")
	body := "#!/bin/sh\necho call >> '" + calls + "'\n" +
		"[ \"$(wc -l < '" + calls + "')\" -le 2 ] || exec sleep 60\nexec git-upload-pack \"$@\"\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	mirrorGit(t, clone, "config", "remote.origin.uploadpack", script)
	old := staleRefLimit
	staleRefLimit = 15 * time.Second
	defer func() { staleRefLimit = old }()

	dropped, left, cleared := clearStaleRefs(context.Background(), clone, gone)
	if len(dropped) != 1 || len(left) != 1 || !left[0].Retry || cleared {
		t.Fatalf("dropped %+v, left %+v, cleared %v; want one dropped and one to ask about again", dropped, left, cleared)
	}
	if hasRef(clone, dropped[0].Ref) || !hasRef(clone, left[0].Ref) {
		t.Errorf("want %s gone and %s kept", dropped[0].Ref, left[0].Ref)
	}

	staleRefLimit = old
	mirrorGit(t, clone, "config", "--unset", "remote.origin.uploadpack")
	if dropped, left, cleared := clearStaleRefs(context.Background(), clone, gone); len(dropped) != 1 || len(left) != 0 || !cleared {
		t.Errorf("the next time: dropped %+v, left %+v, cleared %v; want the other one dropped", dropped, left, cleared)
	}
}

// An object a mirror store has but can't read is "can't tell", never
// "missing": the ref stays, and the command fails saying why until the store
// reads again.
func TestApply_KeepsAStaleRefWhenAStoreHasAnUnreadableObject(t *testing.T) {
	f := newStaleRefFixture(t)
	f.dropTopic(t)
	clone, _ := f.lostClone(t)
	stable := mirror.StablePath(f.c.home, f.c.workspaceRoot, "app")
	path := filepath.Join(stable, "objects", f.topic[:2], f.topic[2:])
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("not an object"), 0o644); err != nil {
		t.Fatal(err)
	}

	a := f.sb.applier(f.c.home)
	err := a.Apply(context.Background(), f.c.cfg, f.configDir(), f.never)
	var blocked *FetchBlockedError
	if !errors.As(err, &blocked) {
		t.Fatalf("Apply = %v, want a FetchBlockedError", err)
	}
	for _, want := range []string{"refs/remotes/origin/topic", "can't tell whether the host mirror has the commit"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error lacks %q:\n%v", want, err)
		}
	}
	if !hasRef(clone, "refs/remotes/origin/topic") {
		t.Fatal("the ref is gone")
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := a.Apply(context.Background(), f.c.cfg, f.configDir(), f.never); err != nil {
		t.Fatalf("Apply once the store reads again: %v", err)
	}
	if hasRef(clone, "refs/remotes/origin/topic") {
		t.Error("the ref is still there")
	}
}

// What the message says to run for an unreadable stash removes that entry and
// keeps the others.
func TestUnreadableRef_StashRemedyKeepsOtherEntries(t *testing.T) {
	repo := t.TempDir()
	mirrorGit(t, repo, "init", "--quiet")
	file := filepath.Join(repo, "f")
	write := func(s string) {
		if err := os.WriteFile(file, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("base")
	mirrorGit(t, repo, "add", ".")
	mirrorGit(t, repo, "commit", "--quiet", "-m", "base")
	write("first")
	mirrorGit(t, repo, "stash", "push", "--quiet")
	first := gitLine(t, repo, "rev-parse", "refs/stash")
	write("second")
	mirrorGit(t, repo, "stash", "push", "--quiet")
	second := gitLine(t, repo, "rev-parse", "refs/stash")
	if err := os.Remove(filepath.Join(repo, ".git", "objects", second[:2], second[2:])); err != nil {
		t.Fatal(err)
	}

	remedy := unreadableRef{Ref: "refs/stash", Dir: repo}.remedy("")
	command, _, _ := strings.Cut(remedy, ", which")
	if out, err := exec.Command("sh", "-c", command).CombinedOutput(); err != nil {
		t.Fatalf("%s: %v\n%s", command, err, out)
	}
	if got := gitLine(t, repo, "rev-parse", "refs/stash"); got != first {
		t.Errorf("refs/stash = %s, want the older entry %s", got, first)
	}
}

// lostClone returns the clone that never used topic, in a fixture whose
// mirror was lost and restored, and the mirror half of the proof for it.
func (f *staleRefFixture) lostClone(t *testing.T) (string, goneFromMirror) {
	t.Helper()
	f.loseMirror(t)
	a := f.sb.applier(f.c.home)
	a.NoPull = true
	if err := a.Apply(context.Background(), f.c.cfg, f.configDir(), f.never); err != nil {
		t.Fatal(err)
	}
	return f.clones()[1], a.goneFromMirrorOf(f.never, "app")
}

// askRemote takes only the server's refusal of the very commit as a no.
func TestAskRemote(t *testing.T) {
	f := newStaleRefFixture(t)
	f.dropTopic(t)
	clone, _ := f.lostClone(t)
	ctx := context.Background()

	if got, _ := askRemote(ctx, clone, f.topic); got != remoteRefuses {
		t.Errorf("a commit the remote pruned: %v, want remoteRefuses", got)
	}
	done, cancel := context.WithCancel(ctx)
	cancel()
	if got, _ := askRemote(done, clone, f.topic); got != remoteUnreachable {
		t.Errorf("a cancelled question: %v, want remoteUnreachable", got)
	}
	// A server that speaks only the old protocol takes no request by id.
	mirrorGit(t, clone, "config", "remote.origin.uploadpack", "env -u GIT_PROTOCOL git-upload-pack")
	if got, words := askRemote(ctx, clone, f.topic); got != remoteUnclear || !strings.Contains(words, "unadvertised object") {
		t.Errorf("a remote that takes no request by id: %v, %q; want remoteUnclear and git's words", got, words)
	}
	mirrorGit(t, clone, "config", "--unset", "remote.origin.uploadpack")
	mirrorGit(t, clone, "remote", "set-url", "origin", "file://"+f.remote+".nowhere")
	if got, _ := askRemote(ctx, clone, f.topic); got != remoteUnreachable {
		t.Errorf("an unreachable remote: %v, want remoteUnreachable", got)
	}
}

// clearStaleRefs keeps the ref unless the mirror half of the proof is a
// definite yes too.
func TestClearStaleRefs_KeepsWhatTheMirrorDoesntProve(t *testing.T) {
	f := newStaleRefFixture(t)
	f.dropTopic(t)
	// Another remote's ref, a tag and a detached HEAD on the same commit are
	// never dropped, whatever the proof.
	other := []string{"HEAD", "refs/remotes/fork/topic", "refs/tags/old"}
	for _, ref := range other {
		mirrorGit(t, f.clones()[1], "update-ref", "--no-deref", ref, f.topic)
	}
	clone, gone := f.lostClone(t)
	ctx := context.Background()
	for name, g := range map[string]goneFromMirror{
		"no mirror": nil,
		"can't tell": func(context.Context, string, []string) (map[string]bool, error) {
			return map[string]bool{f.topic: true}, errors.New("unreadable")
		},
		"still held": func(context.Context, string, []string) (map[string]bool, error) {
			return map[string]bool{}, nil
		},
	} {
		dropped, left, cleared := clearStaleRefs(ctx, clone, g)
		if len(dropped) != 0 || len(left) != 1+len(other) || cleared ||
			slices.ContainsFunc(left, func(r unreadableRef) bool { return r.Why == "" }) {
			t.Errorf("%s: dropped %v, left %v, cleared %v; want every ref left with a reason", name, dropped, left, cleared)
		}
		if !hasRef(clone, "refs/remotes/origin/topic") {
			t.Fatalf("%s: the ref is gone", name)
		}
	}
	dropped, left, _ := clearStaleRefs(ctx, clone, gone)
	if len(dropped) != 1 || dropped[0].Ref != "refs/remotes/origin/topic" {
		t.Errorf("dropped %v, want origin/topic alone", dropped)
	}
	var kept []string
	for _, r := range left {
		kept = append(kept, r.Ref)
	}
	slices.Sort(kept)
	if !slices.Equal(kept, other) {
		t.Errorf("left %v, want %v", kept, other)
	}
}

// A commit the remote still serves by id is fetched back, and its ref stays.
func TestClearStaleRefs_FetchesBackWhatTheRemoteServes(t *testing.T) {
	f := newStaleRefFixture(t)
	f.dropTopic(t)
	clone, gone := f.lostClone(t)
	// The commit reaches the remote again after the mirror was restored
	// without it.
	mirrorGit(t, f.src, "push", "--quiet", "origin", "topic:refs/heads/again")
	dropped, left, cleared := clearStaleRefs(context.Background(), clone, gone)
	if len(dropped) != 0 {
		t.Errorf("dropped %v from a remote that still serves the commit", dropped)
	}
	if len(left) != 0 || !cleared {
		t.Errorf("left %v, cleared %v; want nothing unreadable", left, cleared)
	}
	if !hasRef(clone, "refs/remotes/origin/topic") {
		t.Error("the ref is gone")
	}
	if got := gitLine(t, clone, "cat-file", "-t", f.topic); got != "commit" {
		t.Errorf("topic's commit reads as %q, want a commit", got)
	}
}
