package gate

import "testing"

// The shell fills in $PWD and $HOME before env or sudo runs, so a directory
// env -C, env --chdir, sudo -D or sudo --chdir names through them is the
// directory it names written out, as a cd's is (TestCdThroughHomeAndPWD).
func TestChdirOptionReadsPWDAndHome(t *testing.T) {
	env, _ := protectFixture(t)
	twinVerdicts(t, env, []struct{ line, like string }{
		{`env -C "$PWD"/.claude rm -f settings.json`, `env -C .claude rm -f settings.json`},
		{`env -C "$PWD/.claude" rm -f settings.json`, `env -C .claude rm -f settings.json`},
		{`env -C "${PWD}"/.claude rm -f settings.json`, `env -C .claude rm -f settings.json`},
		{`env --chdir="$PWD"/.claude rm -f settings.json`, `env --chdir=.claude rm -f settings.json`},
		{`env -C"$PWD"/.claude rm -f settings.json`, `env -C.claude rm -f settings.json`},
		{`env -iC "$PWD"/.claude rm -f settings.json`, `env -iC .claude rm -f settings.json`},
		{`env -C "$PWD"/.claude sed -i s/a/b/ settings.json`, `env -C .claude sed -i s/a/b/ settings.json`},
		{`env -C "$PWD"/.niwa rm -f authority.json`, `env -C .niwa rm -f authority.json`},
		{`sudo -D "$PWD"/.claude rm -f settings.json`, `sudo -D .claude rm -f settings.json`},
		{`sudo -D"$PWD"/.claude rm -f settings.json`, `sudo -D.claude rm -f settings.json`},
		{`sudo --chdir="$PWD"/.claude rm -f settings.json`, `sudo --chdir=.claude rm -f settings.json`},
		{`cd repo && env -C "$PWD"/../.claude rm -f settings.json`, `env -C .claude rm -f settings.json`},
		{`env -C "$HOME"/.claude rm -f settings.json`, `env -C ~/.claude rm -f settings.json`},
		{`sudo -D "$HOME"/.claude rm -f settings.json`, `sudo -D ~/.claude rm -f settings.json`},
	})
}

// xargs and find run the command they're given with the words the shell
// filled in, so a "$PWD" or "$HOME" path in that command is read as it is
// with the path written out.
func TestRunnerKeepsThePWDReading(t *testing.T) {
	env, _ := protectFixture(t)
	twinVerdicts(t, env, []struct{ line, like string }{
		{`echo x | xargs rm -f "$PWD"/.claude/settings.json`, `echo x | xargs rm -f .claude/settings.json`},
		{`echo x | xargs -0 rm -f "$PWD"/.claude/settings.json`, `echo x | xargs -0 rm -f .claude/settings.json`},
		{`echo x | xargs -n1 rm -f "$PWD"/.claude/settings.json`, `echo x | xargs -n1 rm -f .claude/settings.json`},
		{`echo x | xargs -I{} rm -f "$PWD"/.claude/settings.json`, `echo x | xargs -I{} rm -f .claude/settings.json`},
		{`echo x | xargs env rm -f "$PWD"/.claude/settings.json`, `echo x | xargs env rm -f .claude/settings.json`},
		{`echo x | xargs cp x "$PWD"/.claude/settings.json`, `echo x | xargs cp x .claude/settings.json`},
		{`echo x | xargs rm -f "$PWD"/.niwa/authority.json`, `echo x | xargs rm -f .niwa/authority.json`},
		{`find . -name x -exec rm -f "$PWD"/.claude/settings.json \;`, `find . -name x -exec rm -f .claude/settings.json \;`},
		{`find . -name x -exec rm -f "$PWD"/.claude/settings.json +`, `find . -name x -exec rm -f .claude/settings.json +`},
		{`find . -name x -ok rm -f "$PWD"/.claude/settings.json \;`, `find . -name x -ok rm -f .claude/settings.json \;`},
		// -execdir runs in the found file's directory; the filled-in path is
		// the shell's .claude whichever that is.
		{`find . -name x -execdir rm -f "$PWD"/.claude/settings.json \;`, `find . -name x -exec rm -f .claude/settings.json \;`},
		{`find . -name x -exec cp {} "$PWD"/.claude/ \;`, `find . -name x -exec cp {} .claude/ \;`},
		{`echo x | xargs rm -f "$HOME"/.claude/settings.json`, `echo x | xargs rm -f ~/.claude/settings.json`},
		{`echo x | xargs -I{} cp {} "$HOME"/.claude/`, `echo x | xargs -I{} cp {} ~/.claude/`},
		{`find . -name x -exec rm -f "$HOME"/.claude/settings.json \;`, `find . -name x -exec rm -f ~/.claude/settings.json \;`},
		{`fd x -x rm -f "$PWD"/.claude/settings.json`, `fd x -x rm -f .claude/settings.json`},
		{`fdfind x -X rm -f "$PWD"/.niwa/authority.json`, `fdfind x -X rm -f .niwa/authority.json`},
		{`fd x -x rm -f "$HOME"/.claude/settings.json`, `fd x -x rm -f ~/.claude/settings.json`},
	})
}

// A wrapper runs its command with the words the shell filled in, so a
// "$HOME" path under env, sudo, nohup or nice is read as its ~ spelling is,
// as a "$PWD" one is (TestWrapperKeepsThePWDReading).
func TestWrapperKeepsTheHomeReading(t *testing.T) {
	env, _ := protectFixture(t)
	twinVerdicts(t, env, []struct{ line, like string }{
		{`env rm -f "$HOME"/.claude/settings.json`, `env rm -f ~/.claude/settings.json`},
		{`sudo rm -f "$HOME"/.claude/settings.json`, `sudo rm -f ~/.claude/settings.json`},
		{`nohup rm -f "$HOME"/.claude/settings.json`, `nohup rm -f ~/.claude/settings.json`},
		{`nice rm -f "${HOME}/.claude/settings.json"`, `nice rm -f ~/.claude/settings.json`},
		{`env -i sed -i s/a/b/ "$HOME"/.claude/settings.json`, `env -i sed -i s/a/b/ ~/.claude/settings.json`},
	})
}

// A directory or a runner's command the filled-in path keeps away from the
// gate's files gets no verdict, and nor does a find that only reads them.
func TestPWDRunnersHarmless(t *testing.T) {
	env, _ := protectFixture(t)
	for _, shell := range sedWriteShells {
		for _, s := range sedWriteSessions() {
			for _, line := range []string{
				`env -C "$PWD"/build rm -f out.txt`,
				`sudo -D "$PWD"/build rm -f out.txt`,
				`env -C "$HOME"/build rm -f out.txt`,
				`echo x | xargs rm -f "$PWD"/build/out.txt`,
				`echo x | xargs -I{} cp {} "$PWD"/build/`,
				`find . -name x -exec rm -f "$PWD"/build/out.txt \;`,
				`fd x -x rm -f "$PWD"/build/out.txt`,
				`find "$HOME" -name x -exec cp {} build/ \;`,
				`find "$HOME"/.claude -name x -exec cp {} build/ \;`,
				`find "$HOME" -name x -exec cp {} "$PWD"/build/ \;`,
				`find "$PWD"/.claude -name x -exec cat {} \;`,
				`env rm -f "$HOME"/build/out.txt`,
				`sudo -u nobody rm -f "$HOME"/build/out.txt`,
			} {
				if got := decideClassifiedLine(line, shell, env, s.b); got.Verdict != VerdictNone {
					t.Errorf("%s, %s: %q: %s/%s, want none", shell, s.name, line, got.Verdict, got.Rule)
				}
			}
		}
	}
}

// A runner's command that writes nothing is still refused when it prints a
// settings file.
func TestPWDRunnersSecretRead(t *testing.T) {
	env, _ := protectFixture(t)
	line := `env -C "$PWD"/.claude cat settings.json`
	for _, shell := range sedWriteShells {
		for _, s := range sedWriteSessions() {
			if got := decideClassifiedLine(line, shell, env, s.b); got.Verdict != VerdictDeny || got.Rule != "operation:secret-read" {
				t.Errorf("%s, %s: %q: %s/%s, want a refused read", shell, s.name, line, got.Verdict, got.Rule)
			}
		}
	}
}
