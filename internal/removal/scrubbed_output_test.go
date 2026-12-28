package removal

import (
	"errors"
	"os/exec"
	"strings"
	"testing"
)

// What a failed git call and one with a warning say holds no credential the
// call was given or inherited. All of them are made up.
func TestGitMessagesHoldNoCredential(t *testing.T) {
	t.Setenv("MADE_UP_TOKEN", "made-up-inherited-token")
	command := func(script string) *exec.Cmd {
		// The URL is $0, which stands for an argument of git's.
		return exec.Command("sh", "-c", script, "https://user:made-up%21password@host/r")
	}
	const says = `echo "$1 $MADE_UP_TOKEN made-up!password at $0" >&2; `
	_, err := run(command("set -- fatal:; " + says + "exit 1"))
	var call *callError
	if !errors.As(err, &call) {
		t.Fatalf("the error is %v", err)
	}
	_, _, warnErr := runWarn(command("set -- fatal:; " + says + "exit 1"))
	if warnErr == nil {
		t.Fatal("the call succeeded")
	}
	_, warning, err := runWarn(command("set -- warning:; " + says))
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"the error": call.Error(), "its output": call.stderr, "the other error": warnErr.Error(), "the warning": warning,
	} {
		if !strings.Contains(text, "*** *** at https://host/r") {
			t.Errorf("%s is %q", name, text)
		}
	}
}
