package cli

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/watch"
)

// setStdinTTY makes IsStdinTTY answer tty for the test.
func setStdinTTY(t *testing.T, tty bool) {
	t.Helper()
	prev := IsStdinTTY
	IsStdinTTY = func() bool { return tty }
	t.Cleanup(func() { IsStdinTTY = prev })
}

// refusalLastLine is the last line of s.
func refusalLastLine(s string) string {
	s = strings.TrimRight(s, "\n")
	return s[strings.LastIndex(s, "\n")+1:]
}

// linesNaming counts the lines of s that contain word.
func linesNaming(s, word string) int {
	n := 0
	for _, l := range strings.Split(s, "\n") {
		if strings.Contains(l, word) {
			n++
		}
	}
	return n
}

// At a terminal destroy's refusal ends with one line naming --force; without
// one, no line names it.
func TestDestroyRefusalEndsWithTheForceLineOnlyAtATerminal(t *testing.T) {
	for _, tty := range []bool{true, false} {
		root, _, _ := waivedFixture(t)
		_ = root
		setStdinTTY(t, tty)
		quietDestroyCmd()
		setDestroyFlags(t, false, false, "")

		err := runDestroy(destroyCmd, []string{"alpha"})
		var he *handRefusalError
		if !errors.As(err, &he) {
			t.Fatalf("tty=%v: destroy = %v, want the hand refusal", tty, err)
		}
		text := err.Error()
		if tty {
			if last := refusalLastLine(text); !strings.Contains(last, "--force") || linesNaming(text, "--force") != 1 {
				t.Errorf("tty: the refusal's last line is %q, want the one line naming --force:\n%s", last, text)
			}
		} else if strings.Contains(text, "--force") {
			t.Errorf("no tty: the refusal names --force:\n%s", text)
		}
	}
}

// Cleanup's refusal ends with one line naming --discard-unpushed as what a
// session above it in its dispatch lineage, or a person from a terminal
// outside any agent session, runs, at a terminal or not: a dispatched
// session reading it has no terminal, and runs that step itself or hands it
// on.
func TestCleanupRefusalEndsWithTheDiscardLineASessionAboveOrAPersonRuns(t *testing.T) {
	for _, tty := range []bool{true, false} {
		f := newCleanupFixture(t)
		f.seed(t, tgtAlpha)
		writeTestFile(t, filepath.Join(f.inst, "notes.txt"), "mine\n")
		setStdinTTY(t, tty)

		_, _, err := f.run(t, tgtAlpha.sessionID)
		var he *handRefusalError
		if !errors.As(err, &he) {
			t.Fatalf("tty=%v: cleanup = %v, want the hand refusal", tty, err)
		}
		text := err.Error()
		flag := "--" + cleanupDiscardUnpushedFlag
		last := refusalLastLine(text)
		if !strings.Contains(last, flag) || linesNaming(text, flag) != 1 {
			t.Errorf("tty=%v: the refusal's last line is %q, want the one line naming %s:\n%s", tty, last, flag, text)
		}
		if !strings.Contains(last, cleanupWayOutRunners) {
			t.Errorf("tty=%v: the last line %q doesn't say %s runs it", tty, last, cleanupWayOutRunners)
		}
	}
}

// --force doesn't pass a job directory holding a link: destroy stops with
// the instance in place and writes no removal record.
func TestRunDestroy_ForceRefusesAJobDirectoryWithALinkAndWritesNoRecord(t *testing.T) {
	home, _, jobDir := vetHome(t, ownerSID[:8])
	prevHome := enginebase.HomeDir
	enginebase.HomeDir = func() string { return home }
	t.Cleanup(func() { enginebase.HomeDir = prevHome })
	if err := os.Symlink(".", filepath.Join(jobDir, "scratch", "link")); err != nil {
		t.Fatal(err)
	}
	root := destroyTestSetup(t, []string{"alpha", "beta"})
	mapNamedSession(t, root, ownerSID, filepath.Join(root, "alpha"), "fix-thing")
	writeTestFile(t, filepath.Join(root, "alpha", "notes.txt"), "mine\n")
	fake := &fakeClaudeSessions{rows: []removalpass.ClaudeSessionRow{{ID: ownerSID[:8], SessionID: ownerSID}}}
	installFakeClaudeSessions(t, fake)
	chdirTo(t, root)
	quietDestroyCmd()
	setDestroyFlags(t, true, false, "")

	err := runDestroy(destroyCmd, []string{"alpha"})
	if err == nil || !strings.Contains(err.Error(), "nothing was destroyed") || !strings.Contains(err.Error(), "symbolic link") {
		t.Fatalf("destroy --force = %v, want the job directory's link to stop it", err)
	}
	if len(fake.removed) != 0 {
		t.Fatalf("claude rm ran: %q", fake.removed)
	}
	assertInstancesExist(t, root, "alpha", "beta")
	if recs, err := release.Removals(home, root, time.Now(), ""); err != nil || len(recs) != 0 {
		t.Errorf("removal records %+v, %v; want none", recs, err)
	}
}

// --discard-unpushed doesn't pass a failed job-directory vet either, and no
// record is written.
func TestCleanupDiscardRefusesAFailedJobDirectoryVetAndWritesNoRecord(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	writeTestFile(t, filepath.Join(f.inst, "notes.txt"), "mine\n")
	vetErr, _ := longLinkVetFailure(t)
	f.vetErr = vetErr
	home := enginebase.HomeDir()

	_, _, err := f.run(t, "--"+cleanupDiscardUnpushedFlag, tgtAlpha.sessionID)
	if err == nil {
		t.Fatal("cleanup --discard-unpushed went past a job directory holding a link")
	}
	assertCleanupKeptAll(t, f, tgtAlpha)
	if recs, err := release.Removals(home, f.root, time.Now(), ""); err != nil || len(recs) != 0 {
		t.Errorf("removal records %+v, %v; want none", recs, err)
	}
}

func flagNames(c *cobra.Command) []string {
	var names []string
	c.Flags().VisitAll(func(f *pflag.Flag) {
		if f.Name == "help" {
			return
		}
		n := f.Name
		if f.Shorthand != "" {
			n += "/" + f.Shorthand
		}
		names = append(names, n)
	})
	sort.Strings(names)
	return names
}

// The two commands list the flags they listed at 4cd56de06, before the hand
// refusal reached cleanup, and cleanup --confirm, which came later: no other
// flag was added or dropped.
func TestCleanupAndDestroyListTheFlagsTheyListedBefore(t *testing.T) {
	cases := []struct {
		cmd  *cobra.Command
		want []string
	}{
		{newCleanupCmd(), []string{"confirm", "discard-unpushed", "json", "workspace/w"}},
		{destroyCmd, []string{"confirm", "force", "json", "keep-session", "workspace"}},
	}
	for _, c := range cases {
		if got := flagNames(c.cmd); strings.Join(got, ",") != strings.Join(c.want, ",") {
			t.Errorf("%s lists %v, want %v", c.cmd.Name(), got, c.want)
		}
		// The help text names no flag the command doesn't have.
		help := c.cmd.UsageString()
		for _, w := range c.want {
			if !strings.Contains(help, "--"+strings.SplitN(w, "/", 2)[0]) {
				t.Errorf("%s --help lacks --%s:\n%s", c.cmd.Name(), w, help)
			}
		}
	}
}

// continuePRClone moves a review's clone onto a new pull-request head, as a
// continued review does: a fast-forward to a newer commit, recorded as the
// head.
func continuePRClone(t *testing.T, root, inst string) {
	t.Helper()
	dir := filepath.Join(inst, watch.DefaultCloneRelDir)
	writeTestFile(t, filepath.Join(dir, "pr2.txt"), "new head\n")
	gitRunForCLITest(t, dir, "add", "pr2.txt")
	gitRunForCLITest(t, dir, "commit", "-m", "new head")
	recordPRCloneHead(t, root, inst)
}

// A review continued onto a new head holds only that head in its clone, so
// destroy removes it.
func TestRunDestroy_ContinuedReviewHoldingOnlyTheNewHeadIsRemoved(t *testing.T) {
	root := destroyTestSetup(t, []string{"alpha"})
	chdirTo(t, root)
	inst := filepath.Join(root, "alpha")
	if err := markReviewInstance(io.Discard, inst); err != nil {
		t.Fatal(err)
	}
	writePRClone(t, inst)
	recordPRCloneHead(t, root, inst)
	continuePRClone(t, root, inst)

	if err, stderr := runDestroyQuiet(t, []string{"alpha"}); err != nil {
		t.Fatalf("destroy refused a continued review holding only its new head: %v\n%s", err, stderr)
	}
	if _, err := os.Stat(inst); !os.IsNotExist(err) {
		t.Errorf("instance should be removed; Stat err = %v", err)
	}
}

// And so does cleanup.
func TestCleanupContinuedReviewHoldingOnlyTheNewHeadIsRemoved(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	if err := markReviewInstance(io.Discard, f.inst); err != nil {
		t.Fatal(err)
	}
	writePRClone(t, f.inst)
	recordPRCloneHead(t, f.root, f.inst)
	continuePRClone(t, f.root, f.inst)

	if _, _, err := f.run(t, tgtAlpha.sessionID); err != nil {
		t.Fatalf("cleanup refused a continued review holding only its new head: %v", err)
	}
	if _, err := os.Stat(f.inst); !os.IsNotExist(err) {
		t.Errorf("instance should be removed; Stat err = %v", err)
	}
}

// A running session is refused and named before the hand refusal's union of
// held items is read: an instance holding both answers with the session.
func TestRunDestroy_RunningSessionIsRefusedBeforeTheHeldItems(t *testing.T) {
	root := destroyTestSetup(t, []string{"alpha"})
	instance := filepath.Join(root, "alpha")
	mapNamedSession(t, root, ownerSID, instance, "fix-thing")
	writeTestFile(t, filepath.Join(instance, "notes.txt"), "mine\n")
	fake := fakeClaudeSessions{rows: []removalpass.ClaudeSessionRow{runningRow(ownerSID)}}
	installFakeClaudeSessions(t, &fake)
	chdirTo(t, root)
	stderr := quietDestroyCmd()
	setDestroyFlags(t, false, false, "")

	err := runDestroy(destroyCmd, []string{"alpha"})
	if err == nil {
		t.Fatal("destroy went ahead with a running session")
	}
	var he *handRefusalError
	if errors.As(err, &he) {
		t.Fatalf("the held items were judged before the running session:\n%v", err)
	}
	if out := stderr.String() + err.Error(); !strings.Contains(out, "Claude session 11111111 (fix-thing) is still running") {
		t.Errorf("the refusal doesn't name the session:\n%s", out)
	}
	if strings.Contains(stderr.String(), "outside check") {
		t.Errorf("the held items were listed beside the running session:\n%s", stderr.String())
	}
	assertInstancesExist(t, root, "alpha")
}

// And cleanup refuses a session the listing shows running, naming it, before
// it reads the instance.
func TestCleanupRunningSessionIsRefusedBeforeTheHeldItems(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	f.rows = []removalpass.ClaudeSessionRow{stopLiveRow(tgtAlpha)}
	writeTestFile(t, filepath.Join(f.inst, "notes.txt"), "mine\n")

	_, _, err := f.run(t, tgtAlpha.sessionID)
	if err == nil {
		t.Fatal("cleanup went ahead with a running session")
	}
	var he *handRefusalError
	if errors.As(err, &he) {
		t.Fatalf("the held items were judged before the running session:\n%v", err)
	}
	if !strings.Contains(err.Error(), tgtAlpha.sessionID) || !strings.Contains(err.Error(), "still running") {
		t.Errorf("the refusal doesn't name the running session: %v", err)
	}
	if _, err := os.Stat(f.inst); err != nil {
		t.Errorf("instance should still exist: %v", err)
	}
}
