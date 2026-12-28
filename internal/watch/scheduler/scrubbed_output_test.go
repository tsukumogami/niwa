package scheduler

import (
	"context"
	"strings"
	"testing"
)

// A failed command's words go through niwa's redactor on their way into a
// message. What is decided by them is decided on the words themselves.
func TestAFailedCommandsWordsGoThroughTheRedactor(t *testing.T) {
	t.Setenv("MADE_UP_TOKEN", "made-up-inherited-token")
	says := func(words string) *fakeRunner {
		return &fakeRunner{t: t, handler: func(Command) (Result, error) {
			return Result{ExitCode: 1, Stderr: []byte(words)}, nil
		}}
	}

	const said = "refused made-up-inherited-token at https://user:made-up-pw@host.example/x\nmore\n"
	const shown = "refused *** at https://host.example/x"
	if err := (Systemd{Runner: says(said)}).run(context.Background(), Command{Name: "systemctl"}); err == nil || err.Error() != "systemctl failed: "+shown {
		t.Errorf("run = %v", err)
	}
	if _, err := ReadCrontab(context.Background(), says(said)); err == nil || !strings.Contains(err.Error(), ": "+shown+";") {
		t.Errorf("ReadCrontab = %v", err)
	}
	if got := commandError(Result{ExitCode: 1, Stderr: []byte("plain words\n")}); got != "plain words" {
		t.Errorf("commandError = %q", got)
	}
	if got := commandError(Result{ExitCode: 3}); got != "exit status 3" {
		t.Errorf("commandError without words = %q", got)
	}

	t.Setenv("MADE_UP_TOKEN", "no crontab for tester")
	if content, err := ReadCrontab(context.Background(), says("no crontab for tester\n")); content != "" || err != nil {
		t.Errorf("ReadCrontab of a user without a crontab = %q, %v", content, err)
	}
}
