package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/childoutput"
)

// saysMadeUpToken is a script that prints an inherited, made-up token in two
// writes.
const saysMadeUpToken = `printf 'said made-up-'; sleep 0.1; echo inherited-token`

// What a launched agent prints is shown without a token it inherited.
func TestLaunchOutputHoldsNoInheritedToken(t *testing.T) {
	t.Setenv("MADE_UP_TOKEN", "made-up-inherited-token")
	check := func(name, text string) {
		t.Helper()
		if !strings.Contains(text, "said ***") || strings.Contains(text, "inherited-token") {
			t.Errorf("%s: %q", name, text)
		}
	}
	dir := t.TempDir()

	fails := "(" + saysMadeUpToken + ") >&2; exit 1"
	err := realDispatchLaunch(context.Background(), launchRequest{
		Spec: agentplan.LaunchSpec{Binary: "sh"}, Mode: agentplan.LaunchBackgrounded, InstanceDir: dir,
		Body: "do it", Passthrough: []string{"-c", fails},
	})
	if err == nil {
		t.Fatal("the hand-off succeeded")
	}
	check("a refused hand-off", err.Error())

	if err = realResumeLaunch(context.Background(), "/bin/sh", []string{"-c", fails}, dir, nil); err == nil {
		t.Fatal("the resume succeeded")
	}
	check("a refused resume", err.Error())

	var wake bytes.Buffer
	if err = realRetaskWake(context.Background(), "/bin/sh", []string{"-c", fails}, dir, nil, &wake); err == nil {
		t.Fatal("the wake succeeded")
	}
	check("a wake", wake.String())
}

// The end of a detached worker's log is shown without a token it inherited.
func TestWorkerLogTailHoldsNoInheritedToken(t *testing.T) {
	t.Setenv("MADE_UP_TOKEN", "made-up-inherited-token")
	instance := t.TempDir()
	log, err := openWorkerLog(instance, "agent", "err")
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	if _, err := log.WriteString("said made-up-inherited-token\n"); err != nil {
		t.Fatal(err)
	}
	if got := readWorkerLogTail(instance, "agent"); got != "  said ***" {
		t.Errorf("the tail is %q", got)
	}
	if _, err := os.Stat(filepath.Join(instance, ".niwa")); err != nil {
		t.Error(err)
	}
}

// Whether Claude Code refused a directory it doesn't trust, and whether it saved
// the task, is read from what it printed, not from what niwa shows of it.
func TestRefusedLaunchIsReadFromWhatClaudePrinted(t *testing.T) {
	const fails = `echo "$MADE_UP_TOKEN" >&2; exit 1`
	args, dir := []string{"-c", fails}, t.TempDir()
	for _, words := range []string{claudeNotTrusted, claudeSavedTask} {
		t.Setenv("MADE_UP_TOKEN", words)
		err := realResumeLaunch(context.Background(), "/bin/sh", args, dir, nil)
		if err == nil || strings.Contains(err.Error(), words) || !strings.Contains(childoutput.Text(err), words) {
			t.Errorf("the resume's error is %v", err)
		}
		run := &retaskRun{wakeOut: newWakeTail()}
		err = realRetaskWake(context.Background(), "/bin/sh", args, dir, nil, run.wakeOut)
		if err == nil || strings.Contains(err.Error()+run.wakeOut.note(), words) {
			t.Errorf("the wake's error is %v, its note %q", err, run.wakeOut.note())
		}
		if !run.wakeSaid(err, words) {
			t.Errorf("the wake didn't say %q", words)
		}
	}
}
