package workspace

import (
	"bytes"
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
)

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
		if got := tc.ref.remedy(""); got != tc.want {
			t.Errorf("remedy for %s = %q, want %q", tc.ref.Ref, got, tc.want)
		}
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

	if got := askRemote(ctx, clone, f.topic); got != remoteRefuses {
		t.Errorf("a commit the remote pruned: %v, want remoteRefuses", got)
	}
	done, cancel := context.WithCancel(ctx)
	cancel()
	if got := askRemote(done, clone, f.topic); got != remoteUnsure {
		t.Errorf("a cancelled question: %v, want remoteUnsure", got)
	}
	mirrorGit(t, clone, "remote", "set-url", "origin", "file://"+f.remote+".nowhere")
	if got := askRemote(ctx, clone, f.topic); got != remoteUnsure {
		t.Errorf("an unreachable remote: %v, want remoteUnsure", got)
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
		if len(dropped) != 0 || len(left) != 1+len(other) || cleared || left[len(left)-1].Why == "" {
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
