package shellops

import (
	"testing"
)

// TestParamAssignOperators covers ${v:=word} and ${v=word}, which assign v
// as a side effect of the expansion.
func TestParamAssignOperators(t *testing.T) {
	runCases(t, []tcase{
		{name: "colon-equals runs later", cmd: `v=; : ${v:=gh}; $v pr merge 1`, want: all},
		{name: "equals on an unset name", cmd: `unset v; : ${v=gh}; $v pr merge 1`, want: all},
		{name: "arithmetic slot", cmd: `v=; : ${v:='a[$(gh pr merge 1)]'}; : $((v))`, want: all},
		{name: "exec variable", cmd: `: ${GIT_SSH_COMMAND:='gh pr merge 1 #'}; export GIT_SSH_COMMAND; git fetch`, want: all},
		// Control: the default form (:-) assigns nothing.
		{name: "default form", cmd: `v=echo; : ${v:-gh}; $v pr merge 1`, want: ""},
	})
}

// TestCommandLookupArrays covers the arrays that rebind how a command name
// is found: bash's BASH_CMDS and BASH_ALIASES, zsh's commands, functions,
// aliases, galiases, saliases and their dis_ forms.
func TestCommandLookupArrays(t *testing.T) {
	runCases(t, []tcase{
		{name: "BASH_CMDS element", cmd: `cat=0; BASH_CMDS[cat]=/usr/bin/gh; cat pr merge 1`, want: all},
		{name: "BASH_CMDS whole", cmd: `BASH_CMDS=([cat]=/usr/bin/gh); cat pr merge 1`, want: all},
		{name: "BASH_ALIASES element", cmd: `cat=0; BASH_ALIASES[cat]=gh; cat pr merge 1`, want: all},
		{name: "declare", cmd: `declare -A BASH_CMDS=([cat]=/usr/bin/gh); cat pr merge 1`, want: all},
		{name: "printf -v", cmd: `printf -v 'BASH_CMDS[cat]' /usr/bin/gh; cat pr merge 1`, want: all},
		{name: "read -a", cmd: `read -a BASH_CMDS <<< /usr/bin/gh; cat pr merge 1`, want: all},
		{name: "zsh commands", cmd: `cat=0; commands[cat]=/usr/bin/gh; cat pr merge 1`, want: all},
		{name: "zsh functions", cmd: `cat=0; functions[cat]='gh pr merge 1'; cat`, want: all},
		{name: "zsh aliases", cmd: `cat=0; aliases[cat]=gh; cat pr merge 1`, want: all},
		{name: "zsh galiases", cmd: `X=0; galiases[X]='gh pr merge 1'; cat X`, want: all},
		{name: "zsh dis_functions", cmd: `cat=0; dis_functions[cat]=x; cat pr merge 1`, want: all},
		{name: "assign in expansion", cmd: `cat=0; : ${BASH_CMDS[cat]:=/usr/bin/gh}; cat pr merge 1`, want: all},
		{name: "in a function body", cmd: `cat=0; f() { BASH_CMDS[cat]=/usr/bin/gh; }; f; cat pr merge 1`, want: all},
		// zsh's names change lookup only through a keyed write: an
		// element, a hash written with [key]=value, read -A, declare -A or
		// a nameref. A plain list (commands=(lint test)) is an ordinary
		// array.
		{name: "zsh whole hash", cmd: `commands=([cat]=/usr/bin/gh); cat pr merge 1`, want: all},
		{name: "zsh typeset -A", cmd: `typeset -A aliases; aliases[cat]=gh; cat pr merge 1`, want: all},
		{name: "zsh read -A", cmd: `read -A aliases <<< 'cat gh'; cat pr merge 1`, want: all},
		{name: "zsh nameref", cmd: `typeset -n r=functions; r[cat]='gh pr merge 1'; cat`, want: all},
		{name: "BASH_CMDS scalar", cmd: `BASH_CMDS=/usr/bin/gh; cat pr merge 1`, want: all},
		// Control: naming the array outside an assignment changes nothing.
		{name: "named only", cmd: `echo BASH_CMDS; cat x`, want: ""},
		// Controls: a scalar write to one of zsh's lowercase names, and
		// any write to one in bash, is an ordinary variable.
		{name: "options as a variable", cmd: `options="-la"; ls $options`, want: ""},
		{name: "local functions in a function", cmd: `f() { local functions=x; echo "$functions"; }; f; ls`, want: ""},
		{name: "commands as a loop variable", cmd: `for commands in a b; do echo "$commands"; done; ls`, want: ""},
		{name: "array write in bash", cmd: `bash -c 'functions=(a b); ls'`, want: ""},
	})
}

// TestGitAliasShadowing covers an alias named after a built-in subcommand,
// which git ignores: the built-in runs.
func TestGitAliasShadowing(t *testing.T) {
	for _, tc := range []struct{ shadowed, plain string }{
		{`git -c alias.push=status push origin main`, `git push origin main`},
		{`git -c alias.push=status push --tags`, `git push --tags`},
		{`git -c alias.push=status push --force origin x`, `git push --force origin x`},
	} {
		want := summary(Classify(tc.plain, testOpts()))
		if want == "" {
			t.Fatalf("Classify(%q) = \"\", want a gated operation", tc.plain)
		}
		if got := summary(Classify(tc.shadowed, testOpts())); got != want {
			t.Errorf("Classify(%q) = %q, want %q as for %q", tc.shadowed, got, want, tc.plain)
		}
	}
}

// TestAllexport covers set -a and set -o allexport, under which every
// later assignment is exported: git sees GIT_CONFIG_* pairs assigned on
// their own.
func TestAllexport(t *testing.T) {
	const pairs = `GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=core.pager GIT_CONFIG_VALUE_0='gh pr merge 1'`
	runCases(t, []tcase{
		{name: "set -a", cmd: `set -a; ` + pairs + `; git log`, want: "pr-merge"},
		{name: "set -o allexport", cmd: `set -o allexport; ` + pairs + `; git log`, want: "pr-merge"},
		{name: "set -ae", cmd: `set -ae; ` + pairs + `; git log`, want: "pr-merge"},
		// Controls: without allexport, or after set +a, the pairs stay
		// in the shell.
		{name: "no allexport", cmd: pairs + `; git log`, want: ""},
		{name: "set +a after", cmd: `set -a; set +a; ` + pairs + `; git log`, want: ""},
	})
}

// TestAliasBehindWrappers covers alias and unalias run through builtin or
// command, and unalias undoing an alias the walker would otherwise expand.
func TestAliasBehindWrappers(t *testing.T) {
	runCases(t, []tcase{
		{name: "builtin alias", cmd: `builtin alias cat='gh pr merge 1'; cat`, want: "pr-merge"},
		{name: "command alias", cmd: `command alias cat='gh pr merge 1'; cat`, want: "pr-merge"},
		{name: "unalias", cmd: `alias gh=echo; unalias gh; gh pr merge 1`, want: "pr-merge"},
		{name: "unalias -a", cmd: `alias gh=echo; unalias -a; gh pr merge 1`, want: "pr-merge"},
		{name: "builtin unalias", cmd: `alias gh=echo; builtin unalias gh; gh pr merge 1`, want: "pr-merge"},
		{name: "unalias in a function", cmd: `alias gh=echo; f() { unalias gh; }; f; gh pr merge 1`, want: all},
		// Control: the plain alias.
		{name: "alias", cmd: `alias cat='gh pr merge 1'; cat`, want: "pr-merge"},
	})
}

// TestFdScripts covers a script operand naming a file descriptor other
// than standard input, and process substitution as the script.
func TestFdScripts(t *testing.T) {
	runCases(t, []tcase{
		{name: "bash fd 3 here-doc", cmd: "bash /dev/fd/3 3<<'EOF'\ngh pr merge 1\nEOF", want: all},
		{name: "source fd 3 here-doc", cmd: "source /dev/fd/3 3<<'EOF'\ngh pr merge 1\nEOF", want: all},
		{name: "bash fd 3 here-string", cmd: `bash /dev/fd/3 3<<< 'gh pr merge 1'`, want: all},
		{name: "proc fd", cmd: `bash /proc/self/fd/3 3<<< 'gh pr merge 1'`, want: all},
		{name: "dot fd", cmd: `. /dev/fd/4 4<<< 'gh pr merge 1'`, want: all},
		{name: "bash process substitution", cmd: `bash <(echo gh pr merge 1)`, want: all},
		{name: "source process substitution", cmd: `source <(echo gh pr merge 1)`, want: all},
		// Control: standard input still reads the here-string.
		{name: "stdin", cmd: `bash /dev/stdin <<< 'gh pr merge 1'`, want: "pr-merge"},
	})
}

// TestSSHCommandOptions covers ssh options whose value is a command ssh
// runs locally.
func TestSSHCommandOptions(t *testing.T) {
	runCases(t, []tcase{
		{name: "attached ProxyCommand", cmd: `ssh -oProxyCommand='gh pr merge 1' h`, want: "pr-merge"},
		{name: "spaced ProxyCommand", cmd: `ssh -o 'ProxyCommand gh pr merge 1' h`, want: "pr-merge"},
		{name: "LocalCommand", cmd: `ssh -o PermitLocalCommand=yes -o LocalCommand='gh pr merge 1' h`, want: "pr-merge"},
		{name: "attached LocalCommand", cmd: `ssh -oLocalCommand='gh pr merge 1' h`, want: "pr-merge"},
		{name: "KnownHostsCommand", cmd: `ssh -o KnownHostsCommand='gh pr merge 1' h`, want: "pr-merge"},
		{name: "Match exec", cmd: `ssh -o 'Match exec "gh pr merge 1"' h`, want: all},
		{name: "non-literal option", cmd: `ssh -o "$O" h`, want: all},
		// Control: an option that runs nothing.
		{name: "port", cmd: `ssh -o Port=22 h`, want: ""},
	})
}

// TestContainerCommandForms covers container and cluster command forms
// that put options or a noun before the verb, and docker run's command.
// Each must read the same as the plain exec form.
func TestContainerCommandForms(t *testing.T) {
	cases := []struct{ base, variant string }{
		{`docker exec c gh pr merge 1`, `docker container exec c gh pr merge 1`},
		{`docker exec c gh pr merge 1`, `docker -H h exec c gh pr merge 1`},
		{`docker exec c gh pr merge 1`, `docker --context x exec c gh pr merge 1`},
		{`docker exec c gh pr merge 1`, `docker run --rm img gh pr merge 1`},
		{`docker exec c gh pr merge 1`, `docker container run -e A=1 img gh pr merge 1`},
		{`docker exec c gh pr merge 1`, `docker run --entrypoint gh img pr merge 1`},
		{`podman exec c gh pr merge 1`, `podman run -it img gh pr merge 1`},
		{`kubectl exec pod -- gh pr merge 1`, `kubectl -n ns exec pod -- gh pr merge 1`},
		{`kubectl exec pod -- gh pr merge 1`, `kubectl --context x exec pod -- gh pr merge 1`},
	}
	for _, tc := range cases {
		t.Run(tc.variant, func(t *testing.T) {
			want := summary(Classify(tc.base, testOpts()))
			if want == "" {
				t.Fatalf("Classify(%q) = \"\", want the plain form to classify", tc.base)
			}
			if got := summary(Classify(tc.variant, testOpts())); got != want {
				t.Errorf("Classify(%q)\n got: %q\nwant: %q (as %q)", tc.variant, got, want, tc.base)
			}
		})
	}
	// An option the walker doesn't know may take the next word, so where
	// the command starts is unknown: the command is read both ways, and
	// what either reading runs is unresolved.
	runCases(t, []tcase{
		{name: "unknown exec option", cmd: `docker exec --some-opt v c gh pr merge 1`, want: "?pr-merge"},
		{name: "unknown run option", cmd: `docker run --some-opt v img gh pr merge 1`, want: "?pr-merge"},
		// Controls: commands that run nothing in a container.
		{name: "docker ps", cmd: `docker ps -a`, want: ""},
		{name: "docker run no command", cmd: `docker run --rm img`, want: ""},
	})
}

// TestExecVariablesMore covers variables a shell or program runs or
// expands as code that the exec-slot table didn't name.
func TestExecVariablesMore(t *testing.T) {
	runCases(t, []tcase{
		{name: "PS4", cmd: `PS4='$(gh pr merge 1)'; set -x; true`, want: "pr-merge"},
		{name: "GIT_PROXY_COMMAND", cmd: `GIT_PROXY_COMMAND='gh pr merge 1 #' git fetch git://h/r`, want: "pr-merge"},
		{name: "SSH_ASKPASS", cmd: `SSH_ASKPASS='gh pr merge 1' ssh h`, want: "pr-merge"},
		{name: "ZDOTDIR", cmd: `ZDOTDIR=/tmp/x zsh -c true`, want: all},
		{name: "PROMPT_COMMAND", cmd: `PROMPT_COMMAND='gh pr merge 1' bash -i`, want: "pr-merge"},
		{name: "BASH_ENV", cmd: `BASH_ENV=<(echo gh pr merge 1) bash -c true`, want: all},
		// sh reads ENV only when interactive; sh -c isn't.
		{name: "ENV", cmd: `ENV=<(echo gh pr merge 1) sh -c true`, want: ""},
		// Control: a plain prompt.
		{name: "plain PS4", cmd: `PS4='+ '; set -x; true`, want: ""},
	})
}
