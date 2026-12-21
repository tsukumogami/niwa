package shellops

import (
	"strings"
	"testing"
)

// With -s or -i, sudo joins the command's words into one string and runs it
// with the shell's -c, putting a backslash before every character but a
// letter, a digit, _, - and $ (sudo(8)). The shell then expands $NAME, and
// drops a backslash-newline. A line whose words hold either is read as that
// shell text too, so the command the shell finds counts. A plain sudo, with
// no -s or -i, runs its first word as the program, whatever it holds.
func TestSudoShellJoinsTheWords(t *testing.T) {
	for _, c := range []string{
		`sudo -s '$SHELL' -c 'gh pr merge 1'`,
		`sudo -i '$SHELL' -c 'gh pr merge 1'`,
		`sudo -Es '$SHELL' -c 'gh pr merge 1'`,
		`sudo -u x -i '$SHELL' -c 'gh pr merge 1'`,
		`sudo --shell '$SHELL' -c 'gh pr merge 1'`,
		`sudo --login '$SHELL' -c 'gh pr merge 1'`,
		`sudo --sh '$SHELL' -c 'gh pr merge 1'`,
		`sudo FOO=1 -s '$SHELL' -c 'gh pr merge 1'`,
		"sudo -s 'g\nh' pr merge 1",
		// sudo drops an empty word from the string it builds, so the
		// shell finds the command after it.
		`sudo -s '' gh pr merge 1`,
	} {
		if got := summary(Classify(c, testOpts())); !strings.Contains(got, "pr-merge") {
			t.Errorf("Classify(%q) = %q, want the merge the shell runs", c, got)
		}
	}
	runCases(t, []tcase{
		{cmd: `sudo -s gh pr merge 1`, want: "pr-merge"},
		{cmd: `sudo -s echo '$HOME'`, want: ""},
		{cmd: `sudo -i ls '$x'`, want: ""},
		{cmd: `sudo -s ls`, want: ""},
		{cmd: `sudo '$SHELL' -c 'gh pr merge 1'`, want: ""},
	})
}

// systemd-run and run0 set the command's environment only through -E or
// --setenv. A setting given that way counts as it does after env: a name
// that matters to the command (HOME, PATH, GH_*, GIT_*, BASH_FUNC_*) is read
// the same behind any of them.
func TestSetenvReadAsEnvReadsIt(t *testing.T) {
	for _, tail := range []string{
		`GH_REPO=o/r gh pr merge 1`,
		`HOME=/tmp/h gh pr merge 1`,
		`PATH=/tmp/x gh pr merge 1`,
		`GIT_DIR=/tmp/g git push origin HEAD:main`,
		`BASH_FUNC_gh%%='() { :; }' gh pr view 1`,
		`PAGER=x ls`,
	} {
		env := summary(Classify("env "+tail, testOpts()))
		for _, prefix := range []string{
			"systemd-run -E ",
			"systemd-run --setenv ",
			"systemd-run --setenv=",
			"systemd-run -E",
			"systemd-run --user -E ",
			"systemd-run -qE ",
			"systemd-run -qE",
			"systemd-run -qGE ",
			"run0 --setenv ",
			"run0 --setenv=",
			"run0 -u x --setenv ",
		} {
			if got := summary(Classify(prefix+tail, testOpts())); got != env {
				t.Errorf("%s%s = %q, env %s = %q, want the same", prefix, tail, got, tail, env)
			}
		}
	}
}

// run0 is read as a wrapper: the command after its options is the command
// it runs.
func TestRun0RunsTheCommandAfterItsOptions(t *testing.T) {
	runCases(t, []tcase{
		{cmd: `run0 gh pr merge 1`, want: "pr-merge"},
		{cmd: `run0 -u x --no-ask-password gh pr merge 1`, want: "pr-merge"},
		{cmd: `run0 --setenv FOO=1 sh -c 'gh pr merge 1'`, want: "pr-merge"},
		{cmd: `run0 -u x ls`, want: ""},
		{cmd: `run0 --setenv FOO=1 ls`, want: ""},
	})
}

// With -i or --via-shell, run0 joins the command's words with plain spaces,
// escaping nothing, and runs the string with the user's shell -c (systemd's
// exec-invoke.c, EXEC_COMMAND_VIA_SHELL). The shell then reads ; && | and
// the rest in it, so the line is read as that shell text too, besides as
// the words it was.
func TestRun0ViaShellJoinsTheWords(t *testing.T) {
	for _, c := range []string{
		`run0 --via-shell echo x ';' gh pr merge 1`,
		`run0 -i echo x '&&' gh pr merge 1`,
		`run0 --via-shell true '|' gh pr merge 1`,
		`run0 -u root --via-shell echo x ';' gh pr merge 1`,
		`run0 -i 'echo x; gh pr merge 1'`,
		`run0 --via echo x ';' gh pr merge 1`,
		`run0 -u root -i -- echo x ';' gh pr merge 1`,
	} {
		if got := summary(Classify(c, testOpts())); !strings.Contains(got, "pr-merge") {
			t.Errorf("Classify(%q) = %q, want the merge the shell runs", c, got)
		}
	}
	runCases(t, []tcase{
		{cmd: `run0 -i gh pr merge 1`, want: "pr-merge"},
		{cmd: `run0 -i ls -la`, want: ""},
		{cmd: `run0 --via-shell echo hi`, want: ""},
		{cmd: `run0 echo x ';' gh pr view 1`, want: ""},
	})
}

// sudo's -h takes a host only when it's attached (-h<host>, or --host with
// its value): alone, it's help, and the word after it isn't its value.
func TestSudoHTakesOnlyAnAttachedHost(t *testing.T) {
	runCases(t, []tcase{
		{cmd: `sudo -h gh pr merge 1`, want: "pr-merge"},
		{cmd: `sudo -hhost gh pr merge 1`, want: "pr-merge"},
		{cmd: `sudo --host=h gh pr merge 1`, want: "pr-merge"},
		{cmd: `sudo --host h gh pr merge 1`, want: "pr-merge"},
		{cmd: `sudo -h`, want: ""},
		{cmd: `sudo -h ls`, want: ""},
	})
}
