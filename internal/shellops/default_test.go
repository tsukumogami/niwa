package shellops

import "testing"

// defaultRows pin the rule that a shell feature the classifier doesn't
// model is unresolved, not read as no operation: an unmodelled builtin, an
// assignment to a shell-special variable it doesn't model, an option a
// modelled program's parser doesn't know where that option could carry a
// command or move the verb, and a syntax node the walker has no case for.
var defaultRows = []tcase{
	// Builtins the classifier doesn't model, plain and behind builtin,
	// command and zsh's precommand modifiers.
	{name: "enable -f", cmd: `enable -f x.so cat; cat pr merge 1`, want: all},
	{name: "zmodload", cmd: `zmodload zsh/zpty`, want: all},
	{name: "zpty after zmodload", cmd: `zmodload zsh/zpty; zpty w gh pr merge 1`, want: all},
	{name: "builtin unknown name", cmd: `builtin frobnicate`, want: all},
	{name: "builtin zpty", cmd: `builtin zpty w 'gh pr merge 1'`, want: all},
	{name: "command zle", cmd: `command zle -N cat`, want: all},
	{name: "dash autoload", cmd: `- autoload -Uz merge_it; merge_it`, want: all},
	{name: "noglob sched", cmd: `noglob sched +1 'gh pr merge 1'`, want: all},
	{name: "nocorrect zstyle -e", cmd: `nocorrect zstyle -e ':x' y 'reply=($(gh pr merge 1))'`, want: all},
	{name: "fc -e", cmd: `fc -e - x`, want: all},
	{name: "r", cmd: `r gh`, want: all},
	{name: "autoload", cmd: `autoload -U gh_merge; gh_merge`, want: all},
	{name: "complete -C", cmd: `complete -C 'gh pr merge 1' x`, want: all},
	{name: "compgen -C", cmd: `compgen -C 'gh pr merge 1' x`, want: all},
	{name: "bind -x", cmd: `bind -x '"\C-x": gh pr merge 1'`, want: all},
	{name: "zle -N", cmd: `zle -N self-insert merge_widget`, want: all},
	{name: "disable", cmd: `disable -r if`, want: all},
	{name: "functions -M", cmd: `functions -M f 1 1 merge_fn`, want: all},
	{name: "getln", cmd: `getln line`, want: all},
	{name: "vared", cmd: `vared PS1`, want: all},
	{name: "zformat", cmd: `zformat -f out x y`, want: all},
	{name: "zcompile", cmd: `zcompile x.zsh`, want: all},
	{name: "private", cmd: `private x=1`, want: all},
	{name: "bindkey -s", cmd: `bindkey -s '^x' 'gh pr merge 1\n'`, want: all},
	{name: "compctl -K", cmd: `compctl -K merge_fn x`, want: all},
	{name: "set -k", cmd: `set -k; echo GIT_SSH_COMMAND=x`, want: all},
	{name: "set -o posix", cmd: `set -o posix; true`, want: all},
	{name: "set -A", cmd: `set -A functions x`, want: all},
	{name: "jobs -x", cmd: `jobs -x gh pr merge 1`, want: "pr-merge"},
	{name: "jobs -x in a cluster", cmd: `jobs -xl gh pr merge 1`, want: "pr-merge"},
	{name: "jobs -x then --", cmd: `jobs -x -- gh pr merge 1`, want: "pr-merge"},
	{name: "jobs -x after another option", cmd: `jobs -l -x gh pr merge 1`, want: "pr-merge"},
	// git for-each-repo runs git with the words after its options in each
	// repository a key lists, under the -c given before it.
	{name: "git for-each-repo", cmd: `git -c r.x=. for-each-repo --config=r.x push --force`, want: "force-push"},
	{name: "git for-each-repo --config value", cmd: `git for-each-repo --config r.x -- push --force`, want: "force-push"},
	{name: "git for-each-repo unknown option", cmd: `git for-each-repo --zz push --force`, want: all},
	{name: "git for-each-repo -c alias", cmd: `git -c alias.m='!gh pr merge 1' for-each-repo --config=r.x m`, want: "pr-merge"},

	// Shell-special variables the classifier doesn't model.
	{name: "precmd_functions", cmd: `precmd_functions=(merge_it)`, want: all},
	{name: "preexec_functions", cmd: `preexec_functions+=(merge_it)`, want: all},
	{name: "zshaddhistory_functions", cmd: `zshaddhistory_functions=(merge_it)`, want: all},
	{name: "zshexit_functions", cmd: `zshexit_functions=(merge_it)`, want: all},
	{name: "options with an option-name key", cmd: `options=(aliases on); cat x`, want: all},
	{name: "options with an inverted option-name key", cmd: `options=(NO_ALIASES off); cat x`, want: all},
	{name: "options with a run-time key", cmd: `options=($k on); cat x`, want: all},
	{name: "options with a glob key", cmd: `options=(alias* on); cat x`, want: all},
	{name: "chpwd_functions append", cmd: `chpwd_functions+=(merge_it); cd /tmp`, want: all},
	{name: "periodic_functions element", cmd: `periodic_functions[1]=merge_it`, want: all},
	{name: "BASH_COMPAT", cmd: `BASH_COMPAT=50 bash -c true`, want: all},
	{name: "BASH_XTRACEFD", cmd: `BASH_XTRACEFD=3`, want: all},
	{name: "export BASH_ARGV0", cmd: `export BASH_ARGV0=x`, want: all},
	{name: "HISTFILE", cmd: `HISTFILE=/tmp/h`, want: all},
	// The prompt variables other than PS4 are read only by an interactive
	// shell, which a command line doesn't start: ordinary, as PS1 and
	// PROMPT are in ordinary_test.go.
	{name: "PROMPT_EOL_MARK", cmd: `PROMPT_EOL_MARK='$(gh pr merge 1)'`, want: ""},
	{name: "PROMPT2", cmd: `PROMPT2='$(gh pr merge 1)'`, want: ""},
	{name: "SPROMPT", cmd: `SPROMPT='$(gh pr merge 1)'`, want: ""},
	{name: "zsh prompt", cmd: `prompt='$(gh pr merge 1)'`, want: ""},
	{name: "fpath", cmd: `fpath=(/tmp/x $fpath)`, want: all},
	{name: "NULLCMD", cmd: `NULLCMD=merge_it; > x`, want: all},
	{name: "READNULLCMD", cmd: `READNULLCMD=merge_it; < x`, want: all},
	{name: "GIT_EXEC_PATH", cmd: `GIT_EXEC_PATH=/tmp/x git status`, want: all},
	{name: "GIT_TEMPLATE_DIR", cmd: `GIT_TEMPLATE_DIR=/tmp/t git init`, want: all},
	{name: "GIT_CONFIG_GLOBAL", cmd: `GIT_CONFIG_GLOBAL=/tmp/c git log`, want: all},
	{name: "GH_CONFIG_DIR", cmd: `GH_CONFIG_DIR=/tmp/g gh pr view 1`, want: all},
	{name: "GIT_ALLOW_PROTOCOL", cmd: `GIT_ALLOW_PROTOCOL=ext git fetch`, want: all},
	{name: "env HISTFILE", cmd: `env HISTFILE=/tmp/x bash`, want: all},
	{name: "zsh mapfile", cmd: `mapfile[x]=y`, want: all},
	{name: "POSIXLY_CORRECT", cmd: `POSIXLY_CORRECT=1 bash -c true`, want: all},
	{name: "SHELLOPTS", cmd: `SHELLOPTS=posix bash -c true`, want: all},
	{name: "BASHOPTS", cmd: `BASHOPTS=expand_aliases bash -c true`, want: all},
	{name: "EXECIGNORE", cmd: `EXECIGNORE='*'`, want: all},
	{name: "printf -v PS4", cmd: `printf -v PS4 %s '$(gh pr merge 1)'; set -x; true`, want: all},
	{name: "read PS4", cmd: `read -r PS4 <<< '$(gh pr merge 1)'; set -x; true`, want: all},
	{name: "nameref to PS4", cmd: `declare -n r=PS4; r='$(gh pr merge 1)'; set -x; true`, want: all},
	{name: "for loop variable", cmd: `for precmd_functions in x; do :; done`, want: all},
	{name: "PROMPT_COMMAND array append", cmd: `PROMPT_COMMAND+=('gh pr merge 1')`, want: all},
	{name: "GIT_CONFIG_VALUE append", cmd: `export GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=core.pager GIT_CONFIG_VALUE_0=less; GIT_CONFIG_VALUE_0+=';gh pr merge 1'; git log`, want: all},
	{name: "arithmetic assignment", cmd: `(( HISTSIZE = 5 ))`, want: all},

	// Options a modelled program's parser doesn't know.
	{name: "git unknown global option", cmd: `git --unknown-global-opt status push --force origin main`, want: all},
	{name: "git unknown global option before an unknown word", cmd: `git --unknown-global-opt pr`, want: all},
	{name: "git run-time global option", cmd: `git -$x status push -f origin main`, want: all},
	{name: "git --exec-path=", cmd: `git --exec-path=/tmp/x status`, want: all},
	{name: "gh unknown global option", cmd: `gh --unknown-opt auth status`, want: ghAll},
	{name: "ssh unknown short option", cmd: `ssh -Z 'gh pr merge 1' h`, want: all},
	{name: "ssh long option", cmd: `ssh --proxy 'gh pr merge 1' h`, want: all},
	{name: "docker unknown global option", cmd: `docker --unknown-global exec c ls`, want: all},
	{name: "docker compose exec", cmd: `docker compose exec web gh pr merge 1`, want: "?pr-merge"},
	// An unknown exec or run option is read both ways, as docker run's is
	// in ordinary_test.go: both readings are classified.
	{name: "docker compose unknown option", cmd: `docker compose run --some-opt v web gh pr merge 1`, want: "?pr-merge"},
	{name: "docker compose unknown global option", cmd: `docker compose --some-opt v run web gh pr merge 1`, want: all},
	{name: "kubectl run-time verb", cmd: `kubectl $verb pod -- gh pr merge 1`, want: all},

	// Syntax the walker has no case for.
	{name: "zsh split expansion", cmd: `x='gh pr merge 1'; ${=x}`, want: all},
	{name: "zsh (P) indirection", cmd: `x='a[$(gh pr merge 1)]'; echo ${(P)x}`, want: all},
	{name: "zsh (%) prompt expansion", cmd: `echo ${(%)x}`, want: all},
	{name: "zsh math function call", cmd: `(( merge_fn(1) ))`, want: all},
	{name: "stdin duplicated from fd 3", cmd: `exec 3< <(echo gh pr merge 1); bash <&3`, want: all},
	{name: "stdin opened read-write", cmd: `bash 0<>/tmp/script`, want: all},
	{name: "zsh glob-subst expansion", cmd: `x='*'; ${~x} pr merge 1`, want: all},
	{name: "zsh rc-expand expansion", cmd: `x=(gh pr merge 1); ${^x}`, want: all},

	// Routes closed alongside the four classes.
	{name: "CDPATH", cmd: `CDPATH=/tmp/x; cd r && ls`, want: all},
	{name: "unhash -a removes an alias", cmd: `alias gh=true; unhash -a gh; gh pr merge 1`, want: "pr-merge"},
	{name: "podman --conmon", cmd: `podman --conmon /tmp/x ps`, want: all},
	{name: "docker run-time global word", cmd: `docker $opt exec c gh pr merge 1`, want: all},
	{name: "gh run-time global word", cmd: `gh $opt pr view 1`, want: ghAll},
	{name: "zsh (e) flag letters", cmd: `echo ${(r:$(gh pr merge 1):)x}`, want: all},

	// printf's format and the escapes echo and print read are applied at
	// run time, which the walk doesn't model: text they write that a
	// shell runs is unresolved when a format directive or an escape other
	// than \n could change it, so a word split across a directive or an
	// escape (gh pr m%s 1, m\x65rge) isn't read as the two halves.
	{name: "printf %s split piped into sh", cmd: `printf 'gh pr m%s 1' erge | sh`, want: all},
	{name: "printf %s split across two words", cmd: `printf '%s' 'gh pr m' 'erge 1' | sh`, want: all},
	{name: "printf %b piped into bash", cmd: `printf '%b' 'gh pr m\x65rge 1' | bash`, want: all},
	{name: "printf escape piped into sh", cmd: `printf 'gh pr m\145rge 1' | sh`, want: all},
	{name: "printf -- %s piped into sh", cmd: `printf -- 'gh pr m%s 1' erge | sh`, want: all},
	{name: "printf %s piped into xargs", cmd: `printf 'p%s' r | xargs -I{} gh {} merge 1`, want: ghAll},
	{name: "echo escape piped into sh", cmd: `echo 'gh pr m\x65rge 1' | sh`, want: all},
	{name: "print escape piped into zsh", cmd: `print 'gh pr m\x65rge 1' | zsh`, want: all},
	// Controls: printf with no directive and only \n, and echo with no
	// backslash, are still read.
	{name: "printf with only \\n piped into sh", cmd: `printf 'gh pr merge 1\n' | sh`, want: "pr-merge"},
	{name: "printf with no directive piped into sh", cmd: `printf 'ls' | sh`, want: ""},
	{name: "echo with no backslash piped into sh", cmd: `echo 'gh pr view 1' | sh`, want: ""},
}

// TestBuiltinPartition: every bash and zsh builtin is in exactly one of
// modelledBuiltins and unmodelledBuiltins, and those two hold nothing else.
func TestBuiltinPartition(t *testing.T) {
	all := map[string]bool{}
	for _, list := range [][]string{bashBuiltins, zshBuiltins} {
		for _, b := range list {
			all[b] = true
			if modelledBuiltins[b] == unmodelledBuiltins[b] {
				t.Errorf("builtin %q: modelled %v, unmodelled %v, want exactly one", b, modelledBuiltins[b], unmodelledBuiltins[b])
			}
		}
	}
	for _, set := range []map[string]bool{modelledBuiltins, unmodelledBuiltins} {
		for b := range set {
			if !all[b] {
				t.Errorf("%q is in a builtin set but neither shell's list", b)
			}
		}
	}
}

func TestDefaultUnresolved(t *testing.T) {
	runCases(t, defaultRows)
}

// knownLimitRows are routes the classifier PR's review rounds listed as
// known limits, closed here.
var knownLimitRows = []tcase{
	// A zsh list assigned to a lookup hash sets keys in pairs: aliases=(cat
	// gh) aliases cat to gh.
	{name: "zsh list to a lookup hash", cmd: `aliases=(cat gh); cat pr merge 1`, want: all},
	// podman's -l (--latest) takes no value: the container is the latest.
	{name: "podman exec -l", cmd: `podman exec -l gh pr merge 1`, want: "?pr-merge"},
	// sed's ; ends a command only outside a regex or replacement.
	{name: "sed ; inside a regex", cmd: `sed 's/a;b/date/e' f`, want: all},
	{name: "sed --line-length", cmd: `sed --line-length 80 's/x/y/e' f`, want: all},
	{name: "sed --expr=", cmd: `sed --expr='s/x/y/e' f`, want: all},
	// Appends assemble a value the walker doesn't hold: v is IFS=9 when
	// ((v)) evaluates it, so $X splits at 9.
	{name: "value assembled across appends", cmd: `v=I; v+=FS=9; ((v)); X=gh9pr9merge91; $X`, want: all},
	{name: "value assembled across three appends", cmd: `v=I; v+=F; v+=S=9; ((v)); X=gh9pr9merge91; $X`, want: all},
}

func TestKnownLimits(t *testing.T) {
	runCases(t, knownLimitRows)
}

// knownLimitClasses are one example of each class the classifier PR's
// Known limits named, as #915's acceptance lists them.
var knownLimitClasses = []tcase{
	{name: "enable -f", cmd: `enable -f x.so cat; cat pr merge 1`, want: all},
	{name: "zmodload zpty", cmd: `zmodload zsh/zpty; zpty w gh pr merge 1`, want: all},
	{name: "precmd_functions", cmd: `precmd_functions+=(f); f() { gh pr merge 1; }`, want: "pr-merge " + all},
	{name: "unknown git global option", cmd: `git --unknown-global-opt pr`, want: all},
	{name: "unmodelled syntax: stdin read-write", cmd: `bash 0<>/tmp/script`, want: all},
	{name: "GIT_CONFIG_GLOBAL", cmd: `GIT_CONFIG_GLOBAL=./c git push origin main`, want: "protected-push " + all},
	{name: "git include.path", cmd: `git -c include.path=./c push`, want: all},
	{name: "git includeIf path", cmd: `git -c includeIf.onbranch:main.path=./c push`, want: all},
	{name: "ssh -F", cmd: `ssh -F ./cfg host gh pr merge 1`, want: all},
	{name: "ssh -F attached", cmd: `ssh -F./cfg host uptime`, want: all},
	{name: "ssh -o Include", cmd: `ssh -o Include=./x host gh pr merge 1`, want: all},
	{name: "written then sourced", cmd: `printf 'gh pr merge 1' > s; . ./s`, want: all},
	{name: "written then bash", cmd: `printf 'gh pr merge 1' > s; bash s`, want: all},
	{name: "written then sh", cmd: `echo 'gh pr merge 1' >> s && sh ./s`, want: all},
	{name: "written then run", cmd: `printf 'gh pr merge 1' > s; chmod +x s; ./s`, want: all},
	// A copy, move or link of a file the line wrote holds the line's text.
	{name: "written, copied, then bash", cmd: `printf x > a; cp a b; bash b`, want: all},
	{name: "written, moved, then run", cmd: `printf 'gh pr merge 1' > a; mv a b; chmod +x b; ./b`, want: all},
	{name: "written, linked, then sourced", cmd: `printf 'gh pr merge 1' > a; ln -s a b; . ./b`, want: all},
	{name: "written, installed, then run", cmd: `printf 'gh pr merge 1' > a; install -m 755 a bin/b; ./bin/b`, want: all},
	{name: "written, copied into a directory", cmd: `printf 'gh pr merge 1' > a; cp a d/; bash d/a`, want: all},
	{name: "written, copied with -t", cmd: `printf 'gh pr merge 1' > a; cp -t d a; bash d/a`, want: all},
	{name: "written, copied with -t in a group", cmd: `printf 'gh pr merge 1' > a; cp -rt d a; bash d/a`, want: all},
	{name: "written, copied with an abbreviated target", cmd: `printf 'gh pr merge 1' > a; cp --target=d a; bash d/a`, want: all},
	{name: "written, copied with -t after the source", cmd: `printf 'gh pr merge 1' > a; cp a -td; bash d/a`, want: all},
	{name: "written, copied with -T", cmd: `printf 'gh pr merge 1' > a; cp -T a b; bash b`, want: all},
	{name: "written, copied from a run-time name", cmd: `printf 'gh pr merge 1' > a; cp "$f" b; bash b`, want: all},
	{name: "written through tee", cmd: `echo 'gh pr merge 1' | tee s; sh s`, want: all},
	{name: "written through dd", cmd: `echo 'gh pr merge 1' | dd of=s; sh s`, want: all},
	{name: "written through sed -i", cmd: `sed -i 's/^/gh pr merge 1;/' s; bash s`, want: all},
	{name: "written through perl -i", cmd: `perl -pi -e 's/^/gh pr merge 1;/' s; bash s`, want: all},
	{name: "copied from standard input", cmd: `echo 'gh pr merge 1' | cp /dev/stdin s; bash s`, want: all},
	{name: "copied from a process substitution", cmd: `cp <(echo 'gh pr merge 1') s; bash s`, want: all},
	{name: "written with &>", cmd: `echo 'gh pr merge 1' &> s; bash s`, want: all},
	{name: "written with >|", cmd: `echo 'gh pr merge 1' >| s; bash s`, want: all},
	{name: "zsh global alias", cmd: `alias -g X='pr merge 1'; gh X`, want: all},
	{name: "zsh global alias named with a dash", cmd: `alias -g -- -x='pr merge 1'; gh -x`, want: all},
	{name: "histchars", cmd: `histchars='@^#'`, want: all},
	{name: "bash's keyword option", cmd: `bash -k -c ls`, want: all},
	{name: "zsh suffix alias", cmd: `alias -s txt='gh pr merge 1 <'; ./a.txt`, want: all},
	// Arithmetic on a program's output and package runners are out of
	// scope by design.
	{name: "arithmetic on program output", cmd: `n=$(wc -l < f); (( n > 3 )) && echo many`, want: ""},
	{name: "npx", cmd: `npx some-pkg`, want: ""},
}

func TestKnownLimitClasses(t *testing.T) {
	runCases(t, knownLimitClasses)
}

// helpRows are gh and git commands asked for their help: the built-in
// subcommand prints it and runs nothing. A gh --help that may be another
// option's value, sits after --, carries =value, is turned off by a later
// --help=, or shares the line with a run-time word stays strict, and so
// does a git --help anywhere but straight after the subcommand.
var helpRows = []tcase{
	{name: "gh help flag", cmd: `gh pr merge --help`, want: ""},
	{name: "gh help flag after the number", cmd: `gh pr merge 1 --help`, want: ""},
	{name: "gh short help", cmd: `gh pr merge 1 -h`, want: ""},
	{name: "gh help before the group", cmd: `gh --help pr merge 1`, want: ""},
	{name: "gh release help", cmd: `gh release create v1 --help`, want: ""},
	{name: "gh api help", cmd: `gh api -X DELETE repos/o/r --help`, want: ""},
	{name: "git push help", cmd: `git push --help`, want: ""},
	{name: "git push short help alone", cmd: `git push -h`, want: ""},
	// Strict side.
	// pflag keeps a flag's last value, and a run-time word can be an
	// option that takes the --help after it as its value.
	{name: "gh help turned off again", cmd: `gh pr merge 1 --help --help=false`, want: "pr-merge"},
	{name: "gh short help turned off again", cmd: `gh pr merge 1 -h -h=false`, want: "pr-merge"},
	{name: "gh help after an option from a variable", cmd: `X=--subject; gh pr merge "$X" --help 1`, want: "pr-merge"},
	{name: "gh help after a run-time word", cmd: `X=$(cat f); gh pr merge $X --help 1`, want: "pr-merge"},
	// Text re-parsed with the line's words appended (env -S, a shell
	// alias, a git alias, ssh) keeps a run-time word a run-time word.
	{name: "gh help through env -S with a run-time word", cmd: `env -S 'gh pr merge 1 --help' $V`, want: "pr-merge"},
	{name: "gh help through an alias with a run-time word", cmd: `alias m='gh pr merge 1'; m --help $V`, want: "pr-merge"},
	{name: "gh help in an alias with a run-time word", cmd: `alias m='gh pr merge 1 --help'; m $V`, want: "pr-merge"},
	{name: "gh help in an alias with a part run-time word", cmd: `alias m='gh pr merge 1'; m --help x$V`, want: "pr-merge"},
	// The name a run-time word is written back as never resolves, so a
	// line that sets it, however it spells the assignment, still leaves
	// the word run-time. The parser drops a backslash-newline in an
	// unquoted word, so niwa_run\<newline>time=1 sets the name too.
	{name: "gh help in an alias that sets the run-time name", cmd: `alias m='niwa_runtime=1 gh pr merge 1 --help'; m $V`, want: "pr-merge"},
	{name: "gh help in an alias after the run-time name is set", cmd: `niwa_runtime=1; alias m='gh pr merge 1 --help'; m $V`, want: "pr-merge"},
	{name: "gh help in an alias with the run-time name as a prefix assignment", cmd: `alias m='gh pr merge 1 --help'; niwa_runtime=1 m $V`, want: "pr-merge"},
	{name: "gh help in an alias after eval sets the run-time name", cmd: `p=niwa_run; eval "${p}time=1"; alias m='gh pr merge 1 --help'; m $V`, want: "pr-merge"},
	{name: "gh help in an alias that sets the run-time name split by a line continuation", cmd: "alias m='niwa_run\\\ntime=1; gh pr merge 1 --help'; m $V", want: "pr-merge"},
	{name: "gh help over ssh after the run-time name split by a line continuation", cmd: "ssh h 'niwa_run\\\ntime=1;' gh pr merge 1 --help $V", want: "?pr-merge"},
	{name: "gh help through a git alias that sets the run-time name split by a line continuation", cmd: "git -c alias.m='!niwa_run\\\ntime=1; gh pr merge 1 --help' m $V", want: "pr-merge"},
	{name: "gh help in an alias with the split run-time name as a prefix assignment", cmd: "alias m='gh pr merge 1 --help'; niwa_run\\\ntime=1 m $V", want: "pr-merge"},
	{name: "gh help in an alias after the split run-time name is set", cmd: "niwa_run\\\ntime=1; alias m='gh pr merge 1 --help'; m $V", want: "pr-merge"},
	{name: "gh help through env -S beside an alias naming the run-time name", cmd: `p=niwa_run; alias x="${p}time"; env -S 'gh pr merge 1 --help' $V`, want: "pr-merge"},
	{name: "gh help through a git alias beside an alias naming the run-time name", cmd: `p=niwa_run; alias x="${p}time"; git -c alias.m='!gh pr merge 1 --help' m $V`, want: "pr-merge"},
	{name: "gh help in an alias beside an alias naming the run-time name", cmd: `p=niwa_run; alias x="${p}time"; alias m='gh pr merge 1 --help'; m $V`, want: "pr-merge"},
	{name: "gh help in an alias with a glob word holding a quoted tilde", cmd: `alias m='gh pr merge 1 --help'; m '~'*`, want: "pr-merge"},
	// Text before a written-back word can swallow it: a # comment, an
	// open quote. The word is then gone from what the walk reads, so the
	// text is classified with the help shortcut off and the merge counts.
	// GNU env -S ends a comment with its own string, so the words after it
	// still reach the command: env -S text with a comment is unresolved.
	{name: "gh help over ssh with a comment before a run-time word", cmd: `ssh host 'gh pr merge 1 --help #' "$V"`, want: "?pr-merge"},
	{name: "gh help over ssh with a run-time word in single quotes", cmd: `ssh host gh pr merge 1 --help "'$V'"`, want: "?pr-merge"},
	{name: "gh help through env -S with a comment before a run-time word", cmd: `env -S 'gh pr merge 1 --help #' "$V"`, want: all},
	{name: "env -S comment before literal words", cmd: `env -S 'gh pr #' merge 1`, want: all},
	// The joined text doesn't parse, so this was unresolved as
	// unparseable before envSplitHasSyntax refused the open quote first.
	{name: "env -S ending in an open quote", cmd: `env -S "gh pr merge 1 '" x`, want: all},
	{name: "env -S ending in a backslash", cmd: `env -S 'gh pr merge 1 \' x`, want: all},
	{name: "gh help in an alias with a comment before a run-time word", cmd: `alias m='gh pr merge 1 --help #'; m "$V"`, want: "pr-merge"},
	{name: "gh help through a git alias with a comment before a run-time word", cmd: `git -c alias.m='!gh pr merge 1 --help #' m "$V"`, want: "pr-merge"},
	{name: "gh help in an alias with an expansion of the name before a comment", cmd: `alias m='echo ${niwa_runtime}; gh pr merge 1 --help #'; m "$V"`, want: "pr-merge"},
	// env -S isn't a shell: GNU env ends its string at \c, splits words
	// at \_, and passes ; & | < > ( ) ` as plain words, where a shell
	// reads them as syntax.
	{name: "env -S ending its string at \\c", cmd: `env -S 'gh pr merge 1 \c --help'`, want: all},
	{name: "env -S splitting words at \\_", cmd: `env -S 'gh\_pr\_merge\_1'`, want: all},
	{name: "env -S starting a comment after \\_", cmd: `env -S 'gh pr merge 1 -t a\_# --help'`, want: all},
	{name: "env -S passing <<< as a word before a run-time word", cmd: `env -S 'gh pr merge 1 --help -t <<<' "$V"`, want: all},
	{name: "env -S passing > as a word before a run-time word", cmd: `env -S 'gh pr merge 1 --help -t >' "$V"`, want: all},
	{name: "env -S passing > as a word before --help=false", cmd: `env -S 'gh pr merge 1 --help -t > --help=false'`, want: all},
	// env splits words at a newline, where bash ends the command, and at
	// \v, \f and \r, which bash keeps in the word.
	{name: "env -S splitting words at a newline", cmd: "env -S 'gh pr\nmerge 1'", want: all},
	{name: "env -S splitting words at a vertical tab", cmd: `env -S $'gh\vpr\vmerge\v1'`, want: all},
	{name: "env -S splitting words at a newline in ANSI-C quotes", cmd: `env -S $'gh\npr merge 1'`, want: all},
	// The \v refusal is what catches this: env would read the # after it
	// as a comment and run the merge.
	{name: "env -S with a vertical tab before a comment", cmd: `env -S $'gh pr merge 1 \v# --help'`, want: all},
	{name: "env -S splitting words at a form feed", cmd: `env -S $'gh\fpr\fmerge\f1'`, want: all},
	{name: "env -S splitting words at a carriage return", cmd: `env -S $'gh\rpr\rmerge\r1'`, want: all},
	// A NUL in a $'...' string: bash drops the rest of that string, and
	// exec cuts an argument there, where the parser skips it on a second
	// parse (gh pr merge 1 --help). The bash walk reads the cut text (the
	// merge); the zsh walk, where the NUL stays in the word, reads it as
	// a run-time word.
	{name: "env -S text with a NUL before --help", cmd: `env -S $'gh pr merge 1\0 --help'`, want: "pr-merge " + all},
	{name: "ssh text with a NUL before --help", cmd: `ssh host $'gh pr merge 1\0 --help'`, want: "?pr-merge"},
	{name: "git alias with a NUL before --help", cmd: `git -c alias.m=$'!gh pr merge 1\0 --help' m`, want: "pr-merge " + all},
	// bash runs gh pr merge 1 --help (help); the zsh walk can't tell.
	{name: "gh with a NUL in its number", cmd: `gh pr merge $'1\0' --help`, want: "pr-merge"},
	{name: "gh with a NUL in its number under bash", cmd: `bash -c "gh pr merge \$'1\\0' --help"`, want: ""},
	// env -S words are env's own arguments: it parses options and NAME=
	// settings in them again.
	{name: "env -S starting with --", cmd: `env -S '-- sh -c "gh pr merge 1"'`, want: "pr-merge"},
	{name: "env -S starting with -i", cmd: `env -S '-i bash -c "git push origin HEAD:main"'`, want: "protected-push"},
	{name: "env -S starting with a setting", cmd: `env -S 'a-b=1 sh -c "git push origin HEAD:main"'`, want: "protected-push"},
	// printf output with a format directive, and echo output with an
	// escape, is unresolved when a shell runs it: printf puts --help on a
	// line of its own, and zsh's echo stops at \c, so the merge runs either
	// way.
	{name: "printf output piped into sh with --help on its own line", cmd: `printf '%s\n' 'gh pr merge 1' --help | sh`, want: all},
	{name: "echo output piped into sh with \\c before --help", cmd: `echo 'gh pr merge 1\c --help' | sh`, want: all},
	// Text a program rewrites before a shell runs it: vim drops the
	// backslash before # and expands a bare #, and sqlite3 strips quotes
	// and joins the words again. Only text a program hands to sh as it
	// stands keeps the help shortcut.
	{name: "vim -c running shell text with an escaped #", cmd: `vim -es -c '!gh pr merge 1 \# --help' -c q`, want: "pr-merge"},
	{name: "sqlite3 .shell with a quoted #", cmd: `sqlite3 :memory: ".shell gh pr merge 1 '#' --help"`, want: "pr-merge"},
	// fd fills in a placeholder anywhere in a word, so a word holding one
	// is a run-time word (the text sh -c gets isn't known): this row is
	// about run-time placeholders, not the help shortcut.
	{name: "fd -x with a placeholder inside shell text", cmd: `fd -g '1;' -x sh -c 'gh pr merge {/} --help'`, want: all},
	// Routes on the exact list only in part: bash appends the index and
	// the line to mapfile -C's callback, and git substitutes %f in a
	// clean filter, so neither text is what runs.
	{name: "mapfile -C callback given the index and line", cmd: `mapfile -O 42 -c 1 -C 'gh pr merge --help' a <<< --help=false`, want: "pr-merge"},
	{name: "git clean filter with %f", cmd: `touch -- --help=false; git -c filter.x.clean='gh pr merge 1 --help %f' add .`, want: "pr-merge"},
	// A help word counts only when the text writes it: one a variable
	// holds may not be there when the command runs (git resets
	// GIT_PREFIX, su - clears the environment, an alias's own text can
	// assign the name before the word is expanded).
	{name: "git ! alias with a help word from GIT_PREFIX", cmd: `export GIT_PREFIX=--help; git -c 'alias.m=!gh pr merge 1 $GIT_PREFIX' m`, want: "pr-merge"},
	{name: "filter-branch filter with a help word from a variable", cmd: `export force=--help; git filter-branch --env-filter 'gh pr merge 1 $force'`, want: "pr-merge"},
	{name: "alias clearing the variable its help word came from", cmd: `alias m='X=; gh pr merge 1'; X=--help; m $X`, want: "pr-merge"},
	{name: "gh help flag from a variable", cmd: `X=--help; gh pr merge 1 $X`, want: "pr-merge"},
	{name: "git help flag from a variable", cmd: `X=--help; git push $X origin HEAD:main`, want: "protected-push"},
	// su runs its text as another user (su - with a cleared environment):
	// help off. filter-branch evals --setup as it does its filters.
	{name: "su -c with gh help", cmd: `su -c 'gh pr merge 1 --help'`, want: "pr-merge"},
	{name: "filter-branch --setup", cmd: `git filter-branch --setup 'gh pr merge 1'`, want: "pr-merge"},
	// An unknown program may run its words as a command, with or without
	// the help flag.
	{name: "an unknown wrapper running gh with --help", cmd: `somewrapper gh pr merge 1 --help`, want: "?pr-merge"},
	// Routes that hand the text to a shell as written keep the shortcut.
	{name: "sh -c with gh help", cmd: `sh -c 'gh pr merge 1 --help'`, want: ""},
	{name: "eval with gh help", cmd: `eval 'gh pr merge 1 --help'`, want: ""},
	{name: "git ! alias with gh help", cmd: `git -c 'alias.m=!gh pr merge 1 --help' m`, want: ""},
	{name: "git rebase -x with gh help", cmd: `git rebase -x 'gh pr merge 1 --help' main`, want: ""},
	// Routes whose text is approximate: each fails if it goes back to the
	// exact walk.
	{name: "watch running gh with --help", cmd: `watch gh pr merge 1 --help`, want: "pr-merge"},
	{name: "tmux send-keys typing gh with --help", cmd: `tmux send-keys 'gh pr merge 1 --help' Enter`, want: "pr-merge"},
	{name: "git submodule foreach running gh with --help", cmd: `git submodule foreach gh pr merge 1 --help`, want: "pr-merge"},
	// A sub-classifier (ssh's) keeps noHelp from the text that swallowed
	// a run-time word.
	{name: "ssh in an alias with a comment before a run-time word", cmd: `alias m='ssh h gh pr merge 1 --help #'; m "$V"`, want: "?pr-merge"},
	{name: "gh help in an alias with a run-time word and a prefix assignment", cmd: `alias m='gh pr merge 1 --help'; X=1 m $V`, want: "pr-merge"},
	{name: "gh help in an alias with a glob word holding a space", cmd: `alias m='gh pr merge 1 --help'; m 'a b'*`, want: "pr-merge"},
	{name: "gh help in an alias with a glob word holding quoted braces", cmd: `alias m='gh pr merge 1 --help'; m '{a,b}'*`, want: "pr-merge"},
	{name: "gh help over ssh after the run-time name is set", cmd: `niwa_runtime=1; ssh h gh pr merge 1 --help $V`, want: "?pr-merge"},
	{name: "gh help in an alias with a glob word", cmd: `alias m='gh pr merge 1 --help'; m *`, want: "pr-merge"},
	{name: "gh help in an alias with a quoted glob character", cmd: `alias m='gh pr merge 1 --help'; m '*'`, want: ""},
	{name: "gh help through a git alias with a run-time word", cmd: `git -c alias.m='!gh pr merge 1' m $V --help`, want: "pr-merge"},
	{name: "gh help over ssh with a run-time word", cmd: `ssh h gh pr merge 1 --help $V`, want: "?pr-merge"},
	{name: "gh help with words xargs adds", cmd: `echo --help=false | xargs gh pr merge 1 --help`, want: "pr-merge"},
	// git reads a --help past the first word as help only in some
	// subcommands: ls-remote stops options at its first operand, legacy
	// git config takes it as a value pattern. Only the first-word form
	// and a lone -h count.
	{name: "git ls-remote help after an operand", cmd: `git ls-remote --upload-pack='gh pr merge 1;:' . --help`, want: "pr-merge"},
	{name: "git config help as a value pattern", cmd: `git config core.pager 'gh pr merge 1' --help`, want: "pr-merge"},
	{name: "git push help after the remote", cmd: `git push origin main --help`, want: "protected-push"},
	{name: "git rebase help", cmd: `git rebase -x 'gh pr merge 1' --help`, want: "pr-merge"},
	{name: "gh help after --", cmd: `gh pr merge 1 -- --help`, want: "pr-merge"},
	{name: "gh help with a value", cmd: `gh pr merge --help=x 1`, want: "pr-merge"},
	{name: "gh help as a value", cmd: `gh pr merge 1 --body --help`, want: "pr-merge"},
	{name: "gh help as an unknown option's value", cmd: `gh pr merge 1 --zz --help`, want: "pr-merge"},
	{name: "gh extension help", cmd: `gh merge-all --help`, want: ghAll},
	{name: "git help after --", cmd: `git push origin main -- --help`, want: "protected-push"},
	{name: "git help as an option's value", cmd: `git push -o --help origin main`, want: "protected-push"},
	{name: "git short help among arguments", cmd: `git push origin main -h`, want: "protected-push"},
	// bisect run hands --help to the command it runs, here as sh's $0.
	{name: "git bisect run help", cmd: `git bisect run sh -c 'gh pr merge 1' --help`, want: "pr-merge"},
	{name: "git bisect run, inner gh help", cmd: `git bisect run gh pr merge 1 --help`, want: ""},
	{name: "git submodule foreach help", cmd: `git submodule foreach 'gh pr merge 1; echo' --help`, want: "pr-merge"},
	// Controls.
	{name: "gh pr merge", cmd: `gh pr merge 1`, want: "pr-merge"},
	{name: "git push to a branch", cmd: `git push origin feature`, want: ""},
}

func TestHelpRunsNothing(t *testing.T) {
	runCases(t, helpRows)
}

// TestRunTimeVarNeverKnown checks runTimeVar never has a known value:
// lookup doesn't resolve it, and the two places a variable gets a value,
// setVar and a command's prefix assignment, don't store one, while other
// names keep theirs.
func TestRunTimeVarNeverKnown(t *testing.T) {
	sc := newScope("/")
	sc.setVar("other", "1")
	sc.setVar(runTimeVar, "1")
	if _, ok := sc.vars[runTimeVar]; ok {
		t.Errorf("setVar(%s) stored a value", runTimeVar)
	}
	if v, ok := sc.lookup("other"); !ok || v != "1" {
		t.Errorf("setVar(other) = %q, %v, want 1", v, ok)
	}
	sc.vars[runTimeVar] = "1"
	if _, ok := sc.lookup(runTimeVar); ok {
		t.Errorf("lookup(%s) resolved a stored value", runTimeVar)
	}
	// End to end: a prefix assignment of the name still reads as a
	// run-time word in the text bash -c runs, beside an ordinary one that
	// resolves. lookup refusing the name is enough for this to pass, so it
	// shows the rule holds on this route, not that the prefix path stores
	// nothing (walkCall's scope isn't reachable from here).
	r := Classify(`niwa_runtime=1 other=2 bash -c 'probe "$niwa_runtime" "$other"'`, testOpts())
	found := false
	for _, cmd := range r.Commands {
		if len(cmd.Argv) == 3 && cmd.Argv[0] == "probe" {
			found = true
			if cmd.Argv[1] != NonLiteral || cmd.Argv[2] != "2" {
				t.Errorf("argv = %q, want the run-time name unknown and other=2", cmd.Argv)
			}
		}
	}
	if !found {
		t.Errorf("Commands = %v, want the probe command bash -c runs", r.Commands)
	}
}

// knownLimitControls are the ordinary neighbours of knownLimitRows.
var knownLimitControls = []tcase{
	{name: "sed ; in an address regex", cmd: `sed -n '/a;b/p' f`, want: ""},
	{name: "sed ; in a substitution", cmd: `sed -E 's/a;b/c;d/g; s/x/y/' f`, want: ""},
	{name: "sed w file with an e", cmd: `sed 's/x/y/w /tmp/e' f`, want: ""},
	{name: "sed y command", cmd: `sed 'y/abc/xyz/' f`, want: ""},
	{name: "sed long options", cmd: `sed --quiet --regexp-extended --expression='s/x/y/p' f`, want: ""},
	{name: "sed --line-length", cmd: `sed --line-length 80 -n l f`, want: ""},
	{name: "sed abbreviated in-place", cmd: `sed --in-pl 's/x/y/' f`, want: ""},
	{name: "podman exec -l", cmd: `podman exec -l ls`, want: ""},
	{name: "podman exec -it", cmd: `podman exec -it c ls`, want: ""},
	{name: "scalar append", cmd: `x=a; x+=b; echo "$x"`, want: ""},
	{name: "arithmetic on an appended number", cmd: `n=1; n+=0; (( n > 5 )) && echo big`, want: ""},
	{name: "written then read", cmd: `printf x > out.txt; cat out.txt`, want: ""},
	{name: "script not written on the line", cmd: `bash ./scripts/test.sh`, want: ""},
	{name: "git -c user.name", cmd: `git -c user.name=x commit -m y`, want: ""},
	{name: "ssh -o BatchMode", cmd: `ssh -o BatchMode=yes host uptime`, want: ""},
	{name: "written elsewhere, other script run", cmd: `go test ./... > log.txt; bash ./scripts/lint.sh`, want: ""},
	{name: "zsh plain alias", cmd: `alias ll='ls -l'; ll`, want: ""},
	// chmod, chown, rm, mv and ln touch a file without giving it content,
	// and a cp from a file the line didn't write copies content that was
	// already there: the file run afterwards holds nothing the line made.
	{name: "chmod then run", cmd: `chmod +x ./scripts/build.sh && ./scripts/build.sh`, want: ""},
	{name: "cp from an existing file then source", cmd: `cp .env.example .env && source .env`, want: ""},
	{name: "chown then bash", cmd: `chown me s && bash s`, want: ""},
	{name: "mv an existing file then run", cmd: `mv build.sh.in build.sh && ./build.sh`, want: ""},
	{name: "ln an existing file then run", cmd: `ln -sf ../tools/run.sh run.sh && ./run.sh`, want: ""},
	{name: "install an existing file then run", cmd: `install -m 755 tool.sh bin/tool && ./bin/tool`, want: ""},
}

func TestKnownLimitControls(t *testing.T) {
	runCases(t, knownLimitControls)
}

// defaultControls are the modelled neighbours of the rows above: they must
// keep their answer.
var defaultControls = []tcase{
	{name: "builtin echo", cmd: `builtin echo hi`, want: ""},
	{name: "command printf", cmd: `command printf '%s\n' x`, want: ""},
	{name: "noglob echo", cmd: `noglob echo *`, want: ""},
	{name: "plain PS4", cmd: `PS4='+ '; set -x; true`, want: ""},
	{name: "set -euo pipefail", cmd: `set -euo pipefail; go test ./...`, want: ""},
	{name: "set -o errexit", cmd: `set -o errexit -o nounset; make`, want: ""},
	{name: "set positional", cmd: `set -- a b; echo "$1"`, want: ""},
	{name: "PATH prefix", cmd: `PATH=$HOME/go/bin:$PATH go test ./...`, want: ""},
	{name: "user variable", cmd: `path=foo/bar; cat "$path"`, want: ""},
	{name: "upper-case user variable", cmd: `OUT=/tmp/x; go build -o "$OUT" ./cmd/x`, want: ""},
	{name: "git --no-pager", cmd: `git --no-pager log -5`, want: ""},
	{name: "git -C and -c", cmd: `git -C /tmp/r -c color.ui=never status`, want: ""},
	{name: "git --git-dir=", cmd: `git --git-dir=/tmp/r/.git --work-tree=/tmp/r status`, want: ""},
	{name: "ssh known options", cmd: `ssh -p 2222 -i key -o Port=22 -vT user@h uptime`, want: ""},
	{name: "docker debug", cmd: `docker -D ps`, want: ""},
	{name: "docker compose up", cmd: `docker compose -f x.yml up -d`, want: ""},
	{name: "docker compose run", cmd: `docker compose run --rm web go test ./...`, want: ""},
	{name: "kubectl get", cmd: `kubectl -n ns get pods`, want: ""},
	{name: "zsh math function", cmd: `(( x = sqrt(4) ))`, want: ""},
	{name: "zsh subscript flag", cmd: `a=(x y); echo ${a[(i)y]}`, want: ""},
	{name: "stdin closed", cmd: `bash -c true <&-`, want: ""},
	{name: "pushd and popd", cmd: `pushd /tmp && popd`, want: ""},
	{name: "jobs -l", cmd: `jobs -l`, want: ""},
	{name: "CDPATH cleared", cmd: `CDPATH= cd /tmp && ls`, want: ""},
	{name: "unhash -f", cmd: `unhash -f merge_it`, want: ""},
	{name: "zsh (j) flag", cmd: `a=(x y); echo ${(j:,:)a}`, want: ""},
	{name: "podman --remote", cmd: `podman --remote ps`, want: ""},
	{name: "gh --repo before the group", cmd: `gh --repo o/r pr view 1`, want: ""},
	{name: "ssh -- before the host", cmd: `ssh -v -- h uptime`, want: ""},
	// zsh's modules is read-only (assigning it fails and runs nothing) and
	// an ordinary name in bash; the mail and watch variables are read only
	// by an interactive shell.
	{name: "modules as a loop list", cmd: `modules="api web"; for m in $modules; do (cd $m && go test ./...); done`, want: ""},
	{name: "MAILPATH", cmd: `MAILPATH='/tmp/m?$(gh pr merge 1)'`, want: ""},
	{name: "zsh watch", cmd: `watch=(all); WATCHFMT='%n'`, want: ""},
	// Only zsh's fixed hook arrays are special; another *_functions name
	// is ordinary.
	{name: "test_functions", cmd: `test_functions=$(grep -c x f)`, want: ""},
	// zsh's options hash takes option names as keys: a list whose keys
	// aren't option names is an ordinary array.
	{name: "options as an argument list", cmd: `options=(--verbose -x); cmd "${options[@]}"`, want: ""},
	{name: "jobs -l with a job spec", cmd: `jobs -l %1`, want: ""},
	{name: "alias with a run-time word", cmd: `alias ll='ls -la'; ll "$DIR"`, want: ""},
	{name: "ssh with a run-time word", cmd: `ssh host ls "$DIR"`, want: ""},
	{name: "env -S with a run-time word", cmd: `env -S 'ls -la' "$DIR"`, want: ""},
	{name: "git alias with a run-time word", cmd: `git -c alias.l='!ls -la' l "$DIR"`, want: ""},
	{name: "env -S with a quoted #", cmd: `env -S 'echo "a #b"'`, want: ""},
	{name: "env -S with # inside a word", cmd: `env -S 'echo a#b'`, want: ""},
	{name: "env -S with a flag word", cmd: `env -S 'deno run --allow-net' main.ts`, want: ""},
	{name: "env -S with a flag holding =", cmd: `env -S 'node --max-old-space-size=4096' app.js`, want: ""},
	{name: "read -d with a NUL delimiter", cmd: `while IFS= read -r -d $'\0' f; do echo "$f"; done < <(find . -print0)`, want: ""},
	{name: "ssh single-quoting a local variable for the remote side", cmd: `ssh prod "cd '$APP_DIR' && git pull"`, want: ""},
	{name: "ssh running bash -c with a local variable", cmd: `ssh h "sudo -u deploy bash -c 'cd $DIR && make'"`, want: ""},
	{name: "alias with a comment and a run-time word", cmd: `alias ll='ls -la # long'; ll "$d"`, want: ""},
	{name: "git for-each-repo maintenance", cmd: `git for-each-repo --config=maintenance.repo maintenance run`, want: ""},
}

func TestDefaultControls(t *testing.T) {
	runCases(t, defaultControls)
}

// ordinaryCommands are everyday commands: none names a gated operation or
// uses a feature the classifier doesn't model, so each reads as nothing.
var ordinaryCommands = []string{
	// git
	`git status`, `git status -sb`, `git status --porcelain`, `git diff`, `git diff --stat`,
	`git diff HEAD~1`, `git diff --cached`, `git diff main...HEAD`, `git log --oneline -20`,
	`git log -p -1`, `git log --graph --oneline --all`, `git log --format='%H %s' -n 5`,
	`git show HEAD`, `git show --stat HEAD`, `git add -A`, `git add .`, `git add internal/foo.go`,
	`git commit -m 'fix: x'`, `git commit --amend --no-edit`, `git commit -am 'wip'`,
	`git commit -m "$(cat msg.txt)"`, `git push`, `git push origin feature/x`, `git push -u origin HEAD`,
	`git push --set-upstream origin feat`, `git pull`, `git pull --rebase`, `git fetch origin`,
	`git fetch --all --prune`, `git checkout -b feat`, `git checkout main`, `git checkout -- file.go`,
	`git switch -c x`, `git switch main`, `git branch -a`, `git branch -d old`, `git branch --show-current`,
	`git stash`, `git stash pop`, `git stash list`, `git rebase main`, `git rebase --continue`,
	`git merge feat`, `git merge --abort`, `git rev-parse HEAD`, `git rev-parse --abbrev-ref HEAD`,
	`git rev-parse --show-toplevel`, `git remote -v`, `git remote add upstream https://x/y.git`,
	`git tag -l`, `git blame file.go`, `git cherry-pick abc123`, `git reset --hard HEAD`,
	`git reset HEAD~1`, `git restore file.go`, `git restore --staged file.go`, `git clean -fd`,
	`git worktree list`, `git worktree add ../x -b y`, `git -C /tmp/r status`, `git -c color.ui=never log`,
	`git --no-pager log -5`, `git --no-pager diff`, `git -P show`, `git ls-files`, `git grep foo`,
	`git config user.name`, `git config --get remote.origin.url`, `git describe --tags`,
	`git shortlog -sn`, `git submodule update --init`, `git log origin/main..HEAD --oneline`,
	`git merge-base HEAD origin/main`, `git diff --name-only origin/main`, `git --version`,
	`git help push`, `git init`, `git clone https://github.com/o/r.git`, `git apply x.patch`,
	`git format-patch -1`, `git reflog -10`, `git bisect start`, `git notes show`,

	// gh
	`gh pr view 12`, `gh pr view 12 --json state,title`, `gh pr list`, `gh pr list --state open --limit 50`,
	`gh pr create --title x --body y`, `gh pr create --fill`, `gh pr create --draft --base main`,
	`gh pr checks 12`, `gh pr diff 12`, `gh pr status`, `gh pr checkout 12`, `gh pr view 12 --repo o/r`,
	`gh pr view 12 --comments`, `gh issue view 5`, `gh issue list`, `gh issue list --label bug`,
	`gh issue create --title t --body b`, `gh repo view`, `gh repo view o/r --json name`,
	`gh run list`, `gh run view 123 --log`, `gh run view 123 --log-failed`, `gh run watch 123`,
	`gh api repos/o/r/pulls`, `gh api repos/o/r/issues/5 --jq .state`, `gh api user`,
	`gh auth status`, `gh release list`, `gh release view v1`, `gh workflow list`,
	`gh search prs foo`, `gh --version`, `gh --help`, `gh browse`, `gh -R o/r pr list`,
	`gh pr list --json number,title --jq '.[].title'`, `gh label list`, `gh gist list`,

	// Go and builds
	`go test ./...`, `go test -run TestX ./internal/...`, `go test -count=1 -race ./...`,
	`go test -timeout 25m ./internal/...`, `go build ./...`, `go build -o bin/x ./cmd/x`,
	`go vet ./...`, `go mod tidy`, `go mod download`, `go run ./cmd/x`, `gofmt -l .`, `gofmt -w x.go`,
	`go fmt ./...`, `go generate ./...`, `go list ./...`, `go env GOPATH`, `go version`,
	`go doc fmt.Println`, `go install ./cmd/x`, `go clean -testcache`, `go tool cover -func=c.out`,
	`make`, `make test`, `make build`, `make -j4`, `make test-functional`, `make -C sub all`,
	`npm install`, `npm test`, `npm run build`, `npm ci`, `npx tsc --noEmit`, `yarn`, `pnpm install`,
	`cargo build`, `cargo test`, `cargo fmt --check`, `cargo clippy -- -D warnings`,
	`pip install -r requirements.txt`, `golangci-lint run --timeout=5m`,

	// Files and text
	`ls`, `ls -la`, `ls -la /tmp`, `ls internal/shellops`, `cat README.md`, `cat file | grep x`,
	`head -n 20 file`, `tail -n 50 log.txt`, `tail -f log.txt`, `grep -rn foo internal/`, `grep -c x f`,
	`grep -E 'a|b' f`, `rg foo`, `rg -n 'func Classify' internal`, `find . -name '*.go'`,
	`find . -type f -name '*.md' | wc -l`, `sed -n '1,20p' f`, `sed -i 's/a/b/' f`, `sed 's/x/y/g' f`,
	`sort f | uniq -c`, `sort -u f`, `wc -l f`, `cut -d: -f1 /etc/passwd`, `tr a-z A-Z < f`,
	`diff a b`, `diff -u a b`, `jq .x f.json`, `jq -r '.items[].name' f.json`, `echo hi`,
	`echo "$HOME"`, `printf '%s\n' x`, `pwd`, `cd /tmp && ls`, `mkdir -p x/y`, `touch f`, `cp a b`,
	`cp -r a b`, `mv a b`, `rm -f x`, `rm -rf build`, `chmod +x script.sh`, `ln -s a b`,
	`tar czf x.tgz dir`, `tar xzf x.tgz`, `du -sh .`, `df -h`, `stat f`, `file f`, `realpath .`,
	`basename /a/b`, `dirname /a/b`, `xargs -n1 echo < f`, `find . -name '*.tmp' -delete`,
	`ls | head`, `cat a b > c`, `echo x >> log.txt`, `wc -c < f`, `tee out.txt < f`,
	`find . -name '*.go' | xargs grep -l foo`, `less README.md`, `column -t f`, `nl f`,
	`base64 -d < f`, `shasum -a 256 f`, `od -c f`, `seq 1 10`, `yes | head -3`,

	// Shell built-ins and control flow
	`which go`, `type go`, `type -a ls`, `command -v gh`, `env | sort`, `printenv HOME`,
	`export FOO=bar`, `FOO=1 make test`, `PATH=$PATH:/x go test ./...`, `date`, `sleep 1`, `true`,
	`false`, `:`, `test -f x && echo y`, `[[ -n $x ]] && echo set`,
	`for f in *.go; do echo $f; done`, `while read l; do echo $l; done < f`,
	`if test -f x; then cat x; fi`, `x=$(git rev-parse HEAD); echo $x`, `set -e`, `set -euo pipefail`,
	`set -x`, `set -o pipefail`, `set +e`, `set -- a b`, `set +x`, `ulimit -n`, `umask 022`, `kill %1`,
	`kill -9 1234`, `wait`, `jobs`, `jobs -l`, `disown`, `history`, `trap 'rm -f /tmp/x' EXIT`,
	`source venv/bin/activate`, `. ./env.sh`, `export PATH="$HOME/bin:$PATH"`, `unset FOO`,
	`f() { local x=1; echo $x; }; f`, `declare -a arr=(1 2)`, `readonly X=1`, `alias ll='ls -la'`,
	`shift`, `exit 0`, `pushd /tmp && popd`, `dirs`, `hash -r`, `time go test ./...`,
	`timeout 60 go test ./...`, `nohup make > out.log 2>&1 &`, `cd "$(git rev-parse --show-toplevel)"`,
	`case $x in a) echo a;; *) echo b;; esac`, `until false; do break; done`, `(cd sub && make)`,
	`{ echo a; echo b; } > f`, `echo $((1 + 2))`, `let i=i+1`, `((i++))`, `getopts ab opt`,
	`print -l a b`, `whence -p git`, `where git`, `limit`, `times`, `caller`, `logout`, `bye`,
	`rehash`, `unhash -a x`, `unfunction f`, `pushln x`, `echotc cl`, `ttyctl -f`, `log`,
	`suspend`, `help`, `fg`, `bg`, `chdir /tmp`, `noglob ls *`, `builtin cd /tmp`, `command ls`,
	`exec 3>&-`, `exec > out.log`, `bash script.sh`, `bash -c 'go test ./...'`, `sh -c 'echo hi'`,
	`zsh -c 'ls'`, `bash -euo pipefail -c 'make'`,

	// Containers, remotes and the rest
	`docker ps`, `docker ps -a`, `docker build -t x .`, `docker images`, `docker run --rm img`,
	`docker logs c`, `docker compose up -d`, `docker compose logs -f`, `docker compose ps`,
	`kubectl get pods`, `kubectl -n ns get pods`, `kubectl describe pod x`, `kubectl logs pod`,
	`ssh host uptime`, `ssh -p 2222 user@h ls`, `scp a h:b`, `rsync -av a b`, `tmux ls`,
	`koto next issue_1`, `niwa list`, `brew install jq`, `ps aux | grep x`, `open .`,
	`python3 -m pytest`, `node script.js`, `awk '{print $1}' f`,
}

// ordinaryTradeOffs are ordinary lines the classifier knowingly reads as
// an operation, the trade-offs the pull request names: a script the line
// writes and then runs is read as unknown, whatever it holds, and text a
// shell reads on standard input is walked with the help shortcut off, so
// a gated command asked for its help there still counts.
var ordinaryTradeOffs = []tcase{
	{name: "a quoted here-doc piped to sh asking gh for its help", cmd: "cat <<'EOF' | sh\ngh pr merge 1 --help\nEOF", want: "pr-merge"},
	{name: "running a script the line wrote", cmd: "cat > /tmp/x.sh <<'EOF'\necho hi\nEOF\nbash /tmp/x.sh", want: all},
	{name: "sourcing a file the line appended to", cmd: `echo KEY=v >> .env && source .env`, want: all},
	{name: "fd running sh -c with a placeholder", cmd: `fd -e md -x sh -c 'wc -l {}'`, want: all},
}

func TestOrdinaryCommands(t *testing.T) {
	for _, cmd := range ordinaryCommands {
		if got := summary(Classify(cmd, testOpts())); got != "" {
			t.Errorf("Classify(%q) = %q, want \"\"", cmd, got)
		}
	}
}

func TestOrdinaryTradeOffs(t *testing.T) {
	runCases(t, ordinaryTradeOffs)
}

// kotoWaitLoop is the wait loop the gate hook's tests (internal/cli) pin as
// getting no verdict: a loop of sleep, koto, python3 and a case statement.
const kotoWaitLoop = `cd /tmp/wt; for i in $(seq 1 40); do sleep 45; o=$(koto next issue_886 --no-cleanup 2>&1); ` +
	`s=$(printf '%s' "$o" | python3 -I -c 'import json,sys;d=json.load(sys.stdin);b=d.get("blocking_conditions") or [];print(d.get("state"),d.get("action"),(b[0].get("status") if b else ""))' 2>/dev/null); ` +
	`case "$s" in "verification gate_blocked running") ;; *) echo "$s"; printf '%s' "$o" | head -c 3000; exit 0;; esac; done; echo timeout`

func TestKotoWaitLoop(t *testing.T) {
	if got := summary(Classify(kotoWaitLoop, testOpts())); got != "" {
		t.Errorf("Classify(wait loop) = %q, want \"\"", got)
	}
}
