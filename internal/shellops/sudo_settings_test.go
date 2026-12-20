package shellops

import "testing"

// sudo takes NAME=value settings after its options and before the command,
// as env does: the command after them is read, with one setting, several,
// options before them and -s or -i after them, shell text given to a
// shell's -c included. A harmless command in the same forms gets nothing.
func TestSudoSettings(t *testing.T) {
	runCases(t, []tcase{
		{cmd: `sudo FOO=1 gh pr merge 1`, want: "pr-merge"},
		{cmd: `sudo FOO=1 BAR=2 gh pr merge 1`, want: "pr-merge"},
		{cmd: `sudo -u x -H FOO=1 gh pr merge 1`, want: "pr-merge"},
		// A long option holding = is an option, not a setting. (After --
		// a NAME=value word is the command's name: sudo(8) passes settings
		// as options, and -- ends them.)
		{cmd: `sudo --user=x FOO=1 gh pr merge 1`, want: "pr-merge"},
		{cmd: `sudo FOO=1 -s gh pr merge 1`, want: "pr-merge"},
		{cmd: `sudo -E FOO=1 BAR=x bash -c 'gh pr merge 1'`, want: "pr-merge"},
		{cmd: `sudo FOO=1 sh -c 'gh pr merge 1'`, want: "pr-merge"},
		{cmd: `sudo FOO=1 ls`, want: ""},
		{cmd: `sudo -u x FOO=1 BAR=2 echo hi`, want: ""},
		{cmd: `sudo FOO=1 sh -c 'ls'`, want: ""},
	})
}

// A setting after sudo is read as env reads one, so a name that matters to
// the command counts the same way behind either.
func TestSudoSettingsReadAsEnvReadsThem(t *testing.T) {
	for _, tail := range []string{
		`GH_REPO=o/r gh pr merge 1`,
		`HOME=/tmp/h gh pr merge 1`,
		`PATH=/tmp/x gh pr merge 1`,
		`GIT_DIR=/tmp/g git push origin HEAD:main`,
		`BASH_FUNC_gh%%='() { :; }' gh pr view 1`,
		`PAGER=x ls`,
	} {
		env := summary(Classify("env "+tail, testOpts()))
		sudo := summary(Classify("sudo "+tail, testOpts()))
		if sudo != env {
			t.Errorf("sudo %s = %q, env %s = %q, want the same", tail, sudo, tail, env)
		}
	}
}
