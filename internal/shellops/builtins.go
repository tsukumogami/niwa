package shellops

import (
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// The shells' builtins. A builtin runs inside the shell, so what it does
// depends on the shell, not on a program the tables name: one the classifier
// doesn't model could run text (fc, sched, zpty), load code (zmodload,
// autoload) or rebind a name (disable, zle -N), and none of that reads as
// an operation. Every builtin is therefore either modelled (read by a
// handler, or provably inert) or unresolved with the whole catalog.

// bashBuiltins is bash 5's builtin list (enable -a with no loadables).
var bashBuiltins = []string{
	".", ":", "[", "alias", "bg", "bind", "break", "builtin", "caller", "cd", "command", "compgen",
	"complete", "compopt", "continue", "declare", "dirs", "disown", "echo", "enable", "eval", "exec",
	"exit", "export", "false", "fc", "fg", "getopts", "hash", "help", "history", "jobs", "kill", "let",
	"local", "logout", "mapfile", "popd", "printf", "pushd", "pwd", "read", "readarray", "readonly",
	"return", "set", "shift", "shopt", "source", "suspend", "test", "times", "trap", "true", "type",
	"typeset", "ulimit", "umask", "unalias", "unset", "wait",
}

// zshBuiltins is zsh 5's builtin list: ${(k)builtins} under zsh -f, which
// includes the module builtins zsh autoloads on first use (bindkey, zle,
// zstyle, sched, limit, the completion builtins). A module that isn't
// autoloaded (zsh/zpty, zsh/system, zsh/files, zsh/stat, zsh/net/tcp and the
// rest) adds its builtins only after zmodload, which is itself unresolved,
// so its names stay ordinary command words. The precommand modifiers - and
// nocorrect are reserved words, read as wrappers.
var zshBuiltins = []string{
	".", ":", "[", "alias", "autoload", "bg", "bindkey", "break", "builtin", "bye", "cd", "chdir",
	"command", "compadd", "comparguments", "compcall", "compctl", "compdescribe", "compfiles",
	"compgroups", "compquote", "compset", "comptags", "comptry", "compvalues", "continue", "declare",
	"dirs", "disable", "disown", "echo", "echotc", "echoti", "emulate", "enable", "eval", "exec", "exit",
	"export", "false", "fc", "fg", "float", "functions", "getln", "getopts", "hash", "history",
	"integer", "jobs", "kill", "let", "limit", "local", "log", "logout", "noglob", "popd", "print",
	"printf", "private", "pushd", "pushln", "pwd", "r", "read", "readonly", "rehash", "return", "sched",
	"set", "setopt", "shift", "source", "suspend", "test", "times", "trap", "true", "ttyctl", "type",
	"typeset", "ulimit", "umask", "unalias", "unfunction", "unhash", "unlimit", "unset", "unsetopt",
	"vared", "wait", "whence", "where", "which", "zcompile", "zformat", "zle", "zmodload", "zparseopts",
	"zregexparse", "zstyle",
}

// modelledBuiltins are the builtins the classifier reads: by a handler, or
// because they can only print, wait, signal or end the shell.
var modelledBuiltins = opts(
	// Read by a handler in dispatch, walkCall or walkDecl.
	".", "source", "eval", "exec", "command", "builtin", "noglob", "trap", "hash", "mapfile",
	"readarray", "alias", "unalias", "unhash", "cd", "chdir", "pushd", "popd", "set", "jobs", "read", "printf",
	"print", "declare", "typeset", "local", "export", "readonly", "integer", "float", "let", "unset",
	"getopts", "wait", "test", "[",
	// Unresolved by their own dispatch case (they change how the shell
	// parses or which builtins exist).
	"setopt", "unsetopt", "emulate", "enable", "shopt",
	// Inert: they print, look a name up, wait, signal, set a limit or end
	// the shell. history and log only list; dirs, pushln and the job
	// builtins act on state the line itself made.
	":", "true", "false", "echo", "pwd", "type", "whence", "where", "which", "exit", "return", "break",
	"continue", "shift", "logout", "bye", "times", "ulimit", "umask", "limit", "unlimit", "kill", "bg",
	"fg", "disown", "suspend", "dirs", "history", "help", "caller", "log", "rehash", "unfunction",
	"pushln", "echotc", "echoti", "ttyctl",
)

// unmodelledBuiltins are unresolved with the whole catalog wherever they
// run, on any use: the option that runs or loads code can't be ruled out
// cheaply, so none of their forms is read as harmless. It isn't the full
// list of unresolved builtins: setopt, unsetopt, emulate, enable and shopt
// are in modelledBuiltins and unresolved through their own dispatch case.
var unmodelledBuiltins = opts(
	// Run text: fc -e and r re-run history, sched runs a command later,
	// bind -x and bindkey -s bind text to keys, complete, compgen and
	// compctl run -C and -F/-K commands, zstyle -e evaluates its value.
	"fc", "r", "sched", "bind", "bindkey", "complete", "compgen", "compopt", "compctl", "zstyle",
	// Load or define code: autoload reads a function's body from fpath,
	// zmodload loads modules (zpty, zsystem, files, ...), zcompile writes
	// the .zwc files autoload prefers, functions defines functions (-M,
	// -c) and zle binds widgets (-N); any use of either is unresolved.
	"autoload", "zmodload", "zcompile", "functions", "zle",
	// Rebind names: disable turns off builtins, reserved words and
	// aliases, so a name the walker reads as a builtin runs a program.
	"disable",
	// Write variables the walker doesn't track: vared and getln read into
	// one, zformat and zparseopts write the arrays their specs name,
	// zregexparse its match parameters, private declares one.
	"vared", "getln", "zformat", "zparseopts", "zregexparse", "private",
	// The completion system's builtins, which run only inside it.
	"compadd", "comparguments", "compcall", "compdescribe", "compfiles", "compgroups", "compquote",
	"compset", "comptags", "comptry", "compvalues",
)

// moduleBuiltins are the builtins of zsh modules that aren't loaded by
// default and may write a variable (one an operand names, or REPLY, reply
// and the module's own). They read as ordinary command words, as loading a
// module is unresolved, but one may have been loaded before the line, so
// they don't count as programs (runsProgram). zsh/stat's stat is left out:
// it is far more often the program, so its words decide (statAssigns).
// zsh/files' names (chmod, rm, sync, ...) are programs' too, but none of
// those builtins writes a variable.
var moduleBuiltins = opts(
	"strftime", "zstat", "sysopen", "sysread", "syswrite", "syserror", "zsystem", "zselect", "pcre_match",
	"ztcp", "zsocket", "zpty", "zcurses", "zgetattr", "zlistattr", "ztie", "zuntie", "zgdbmpath", "zftp",
)

// statAssigns reports words after stat under which zsh/stat's builtin
// writes a variable: -A array or -H hash among its options, or an option
// whose text isn't all known before run time. The options are read as the
// builtin reads them: a word starting with - is letters, f and F take the
// rest of the word or the next one (f a descriptor's number, see
// maybeNumber), a word starting with + names an element, and any other
// word, or one starting with --, ends them. A letter the builtin doesn't
// have, as in stat -c %s, is an error that writes nothing. Only a word that
// is all literal ends the options or is that error: in zsh most others may
// expand to no word, and the options after it are read then. This doesn't
// tell which ("src/$f" is always one word).
func statAssigns(words []arg) bool {
next:
	for i := 0; i < len(words); i++ {
		v, literal := words[i].val, words[i].literal
		// What starts with any other text isn't an option, whatever follows.
		if !literal && (v == "" || strings.Contains(`+*?[{(<^\`+NonLiteral, v[:1])) {
			return true
		}
		if v != "" && v[0] == '+' {
			continue
		}
		if len(v) < 2 || v[0] != '-' || v[1] == '-' || v[1] == '+' {
			if literal {
				return false
			}
			continue
		}
		for j := 1; j < len(v); j++ {
			switch v[j] {
			case 'A', 'H':
				return true
			case 'f', 'F':
				value := arg{val: v[j+1:], literal: literal}
				if value.val == "" {
					i++
					if i == len(words) {
						return false
					}
					value = words[i]
				}
				if !value.literal {
					return true
				}
				if v[j] == 'f' && !maybeNumber(value.val) {
					return false
				}
				continue next
			case 'g', 'n', 'N', 'o', 'l', 'L', 't', 'T', 'r', 's':
			default:
				// A letter here is an error; a glob's character, or an
				// expansion, may be any letter.
				if literal {
					return false
				}
				if ch := v[j] | 0x20; ch < 'a' || ch > 'z' {
					return true
				}
				continue next
			}
		}
	}
	return false
}

// maybeNumber reports text zsh's stat may take as -f's number: blanks, signs
// and digits. It may hold no digit, or nothing, which reads as 0.
func maybeNumber(s string) bool {
	return strings.Trim(s, "+-0123456789 \t\n\v\f\r") == ""
}

// textArgs gives a call's words from its text alone: one holding anything
// but literal text is known only at run time, after what literal text it
// starts with.
func textArgs(words []*syntax.Word) []arg {
	args := make([]arg, 0, len(words))
	for _, w := range words {
		v, ok := formatWord(w)
		if !ok {
			v = NonLiteral
			if len(w.Parts) > 0 {
				if l, lit := w.Parts[0].(*syntax.Lit); lit {
					v = l.Value + NonLiteral
				}
			}
		}
		args = append(args, arg{val: v, literal: ok})
	}
	return args
}

// knownBuiltin reports a name that is a bash or zsh builtin.
func knownBuiltin(name string) bool {
	return modelledBuiltins[name] || unmodelledBuiltins[name]
}

// setSafeLetters are the single-letter set options that mean something
// harmless in both bash and zsh (zsh maps every letter to an option of its
// own: set -k is bash's keyword but zsh's interactive_comments, and set -P
// bash's physical but zsh's rc_expand_param). An option that can only make
// the shell run less, or that the walker already reads more strictly (a
// noglob shell runs * as a literal word), counts as harmless.
const setSafeLetters = "abBCeEfhmnpuvx"

// setSafeNames are the set -o names that are harmless in both shells, in
// zsh's form: lower case without underscores.
var setSafeNames = opts(
	"errexit", "nounset", "xtrace", "verbose", "pipefail", "noclobber", "clobber", "noglob", "glob",
	"notify", "monitor", "allexport", "hashall", "errtrace", "noexec", "exec", "braceexpand",
	"ignoreeof", "emacs", "vi", "unset", "physical", "privileged",
)

// setBuiltin reads set's options. The positional words after them only set
// $1..., which never resolve. An option that changes how the shell reads
// later text (bash's -k and posix, zsh's options through letters or -o, and
// zsh's set -A that assigns any array) is unresolved.
func (c *classifier) setBuiltin(rest []arg, argvW []string, sc *scope, via string) {
	unres := func() { c.unresolved(ReasonUnmodelled, c.catalog(), argvW, sc, via) }
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if !a.literal {
			if strings.HasPrefix(a.val, "-") || strings.HasPrefix(a.val, "+") || strings.HasPrefix(a.val, NonLiteral) {
				unres() // it may be an option
			}
			return
		}
		v := a.val
		if v == "--" || v == "-" || len(v) < 2 || v[0] != '-' && v[0] != '+' {
			return
		}
		for k := 1; k < len(v); k++ {
			if v[k] != 'o' {
				if strings.IndexByte(setSafeLetters, v[k]) < 0 {
					unres()
					return
				}
				continue
			}
			// -o NAME: the name is the rest of the cluster or the next
			// word; with none, set lists the options.
			name := v[k+1:]
			if name == "" {
				if i+1 >= len(rest) {
					return
				}
				i++
				if !rest[i].literal {
					unres()
					return
				}
				name = rest[i].val
			}
			if !setSafeName(name) {
				unres()
				return
			}
			break
		}
	}
}

// setSafeName reads an option name the way zsh does (case and underscores
// ignored, a leading no inverting it) and reports a harmless one.
func setSafeName(name string) bool {
	n := strings.ToLower(strings.NewReplacer("_", "", "-", "").Replace(name))
	if setSafeNames[n] {
		return true
	}
	if rest, ok := strings.CutPrefix(n, "no"); ok {
		return setSafeNames[rest]
	}
	return false
}

// specialVars are shell-special variables (and the ones git and gh read as
// a place to find code) the walker doesn't model: assigning one is
// unresolved with the whole catalog. IFS, PS4, CDPATH and cdpath, the exec
// and startup-directory variables and the GIT_CONFIG_* pairs are modelled
// where they are assigned (assign, execVar); BASH_*, ZSH_*, HIST*, dis_*
// and zsh's hook arrays (zshHookArrays) are matched by unmodelledVar.
//
// Left out on purpose: MAILPATH, mailpath, watch, WATCH and WATCHFMT are
// read only by an interactive shell (before a prompt), which a command line
// doesn't start, as the prompt variables are; zsh's modules and parameters are read-only, so assigning
// one fails and runs nothing, and in bash they are ordinary names.
var specialVars = opts(
	// bash: options a child shell reads from its environment and command
	// lookup.
	"BASHOPTS", "SHELLOPTS", "POSIXLY_CORRECT", "EXECIGNORE",
	// zsh: where autoload and zmodload find code, the commands run for a
	// redirection with no command word, and the writable zsh/parameter and
	// zsh/mapfile arrays (named directories, the directory stack, file
	// contents).
	"fpath", "FPATH", "module_path", "MODULE_PATH", "NULLCMD", "READNULLCMD", "nameddirs", "dirstack",
	"mapfile",
	// zsh: its third character starts a comment in any shell (HISTCHARS,
	// matched by unmodelledVar, is the same variable).
	"histchars",
	// git and gh: where git finds its subcommands and the hooks a new
	// repository gets, configuration files the walker can't read, the
	// transports git allows (ext:: runs a command), and gh's configuration
	// (aliases, pager, editor).
	"GIT_EXEC_PATH", "GIT_TEMPLATE_DIR", "GIT_CONFIG_GLOBAL", "GIT_CONFIG_SYSTEM", "GIT_CONFIG",
	"GIT_ALLOW_PROTOCOL", "GH_CONFIG_DIR",
)

// zshHookArrays are zsh's hook function arrays: each names functions the
// shell calls at its hook point (a directory change, before a command, on
// exit, ...). Another name ending in _functions is ordinary.
var zshHookArrays = opts(
	"chpwd_functions", "periodic_functions", "precmd_functions", "preexec_functions",
	"zshaddhistory_functions", "zshexit_functions",
)

// zshOptions are zsh 5.9's option names, lower case without underscores:
// ${(k)options} under zsh -f, which lists the alias names (dotglob,
// hashall, ...) too.
var zshOptions = opts(
	"aliases", "aliasfuncdef", "allexport", "alwayslastprompt", "alwaystoend", "appendcreate",
	"appendhistory", "autocd", "autocontinue", "autolist", "automenu", "autonamedirs", "autoparamkeys",
	"autoparamslash", "autopushd", "autoremoveslash", "autoresume", "badpattern", "banghist",
	"bareglobqual", "bashautolist", "bashrematch", "beep", "bgnice", "braceccl", "braceexpand",
	"bsdecho", "caseglob", "casematch", "casepaths", "cbases", "cdablevars", "cdsilent", "chasedots",
	"chaselinks", "checkjobs", "checkrunningjobs", "clobber", "clobberempty", "combiningchars",
	"completealiases", "completeinword", "continueonerror", "correct", "correctall", "cprecedences",
	"cshjunkiehistory", "cshjunkieloops", "cshjunkiequotes", "cshnullcmd", "cshnullglob",
	"debugbeforecmd", "dotglob", "dvorak", "emacs", "equals", "errexit", "errreturn", "evallineno",
	"exec", "extendedglob", "extendedhistory", "flowcontrol", "forcefloat", "functionargzero", "glob",
	"globalexport", "globalrcs", "globassign", "globcomplete", "globdots", "globstarshort", "globsubst",
	"hashall", "hashcmds", "hashdirs", "hashexecutablesonly", "hashlistall", "histallowclobber",
	"histappend", "histbeep", "histexpand", "histexpiredupsfirst", "histfcntllock", "histfindnodups",
	"histignorealldups", "histignoredups", "histignorespace", "histlexwords", "histnofunctions",
	"histnostore", "histreduceblanks", "histsavebycopy", "histsavenodups", "histsubstpattern",
	"histverify", "hup", "ignorebraces", "ignoreclosebraces", "ignoreeof", "incappendhistory",
	"incappendhistorytime", "interactive", "interactivecomments", "ksharrays", "kshautoload", "kshglob",
	"kshoptionprint", "kshtypeset", "kshzerosubscript", "listambiguous", "listbeep", "listpacked",
	"listrowsfirst", "listtypes", "localloops", "localoptions", "localpatterns", "localtraps", "log",
	"login", "longlistjobs", "magicequalsubst", "mailwarn", "mailwarning", "markdirs", "menucomplete",
	"monitor", "multibyte", "multifuncdef", "multios", "nomatch", "notify", "nullglob",
	"numericglobsort", "octalzeroes", "onecmd", "overstrike", "pathdirs", "pathscript", "physical",
	"pipefail", "posixaliases", "posixargzero", "posixbuiltins", "posixcd", "posixidentifiers",
	"posixjobs", "posixstrings", "posixtraps", "printeightbit", "printexitvalue", "privileged",
	"promptbang", "promptcr", "promptpercent", "promptsp", "promptsubst", "promptvars",
	"pushdignoredups", "pushdminus", "pushdsilent", "pushdtohome", "rcexpandparam", "rcquotes", "rcs",
	"recexact", "rematchpcre", "restricted", "rmstarsilent", "rmstarwait", "sharehistory",
	"shfileexpansion", "shglob", "shinstdin", "shnullcmd", "shoptionletters", "shortloops",
	"shortrepeat", "shwordsplit", "singlecommand", "singlelinezle", "sourcetrace", "stdin",
	"sunkeyboardhack", "trackall", "transientrprompt", "trapsasync", "typesetsilent", "typesettounset",
	"unset", "verbose", "vi", "warncreateglobal", "warnnestedvar", "xtrace", "zle",
)

// zshPairedHashes are zsh's lookup hashes whose values are text the shell
// runs or expands (an alias's text, a function's body, an option's state): a
// plain list assigned to one sets its keys in pairs. commands is left out:
// a list assigned to it is read as an ordinary array.
var zshPairedHashes = opts(
	"aliases", "dis_aliases", "galiases", "dis_galiases", "saliases", "dis_saliases",
	"functions", "dis_functions", "functions_source", "builtins", "dis_builtins", "options",
)

// gitConfigVar reports a GIT_CONFIG_* variable execVar records for git.
func gitConfigVar(name string) bool {
	return strings.HasPrefix(name, "GIT_CONFIG_KEY_") || strings.HasPrefix(name, "GIT_CONFIG_VALUE_") ||
		name == "GIT_CONFIG_COUNT" || name == "GIT_CONFIG_PARAMETERS"
}

// modelledVar reports a variable whose assignment the walker reads: IFS,
// the variables a program runs or expands as code, ZDOTDIR and the
// GIT_CONFIG_* pairs.
func modelledVar(name string) bool {
	return name == "IFS" || name == "PS4" || execVars[name] || startupDirVars[name] || gitConfigVar(name)
}

// unmodelledVar reports a shell-special variable the walker doesn't model.
// Ordinary names (lower case, or upper case with no special meaning) are
// not.
func unmodelledVar(name string) bool {
	switch {
	case modelledVar(name), bashLookupArrays[name], zshLookupArrays[name]:
		// The lookup arrays are read by lookupName: a write that can
		// rebind a command name taints lookup, and a plain list assigned
		// to zsh's commands is an ordinary array (one assigned to the
		// other paired hashes sets keys: see zshPairedHashes).
		return false
	case specialVars[name], zshHookArrays[name]:
		return true
	case strings.HasPrefix(name, "BASH_"), strings.HasPrefix(name, "ZSH_"), strings.HasPrefix(name, "HIST"),
		strings.HasPrefix(name, "dis_"):
		return true
	}
	// The prompt variables other than PS4 (PS1, PROMPT, RPROMPT, SPROMPT,
	// PROMPT_EOL_MARK, ...) are read only by an interactive shell, which a
	// command line doesn't start: they stay ordinary.
	return false
}

// specialAssign makes an assignment to a special variable the walker
// doesn't model unresolved.
func (c *classifier) specialAssign(name string, sc *scope, via string) {
	sc.noteWrite(name)
	if unmodelledVar(name) {
		c.unresolved(ReasonUnmodelled, c.catalog(), nil, sc, via)
	}
}

// slotAssign reads a name a builtin writes with a value the walker doesn't
// hold (read NAME, printf -v NAME, getopts ... NAME): a special variable,
// modelled or not, is unresolved, since the value it gets is unknown. IFS is
// left to noteIFS and the lookup arrays to lookupWrites.
func (c *classifier) slotAssign(name string, sc *scope, via string) {
	sc.noteWrite(name)
	if name == "IFS" || bashLookupArrays[name] || zshLookupArrays[name] {
		return
	}
	if modelledVar(name) || unmodelledVar(name) || name == "CDPATH" || name == "cdpath" {
		c.unresolved(ReasonUnmodelled, c.catalog(), nil, sc, via)
	}
}

// mathFuncs are the functions zsh/mathfunc provides; any other name in a
// zsh arithmetic call is a shell function defined with functions -M.
var mathFuncs = opts(
	"abs", "acos", "acosh", "asin", "asinh", "atan", "atanh", "cbrt", "ceil", "copysign", "cos", "cosh",
	"erf", "erfc", "exp", "expm1", "fabs", "float", "floor", "fmod", "gamma", "hypot", "ilogb", "int",
	"isinf", "isnan", "j0", "j1", "jn", "ldexp", "lgamma", "log", "log10", "log1p", "log2", "logb",
	"nextafter", "rand48", "rint", "scalb", "signgam", "sin", "sinh", "sqrt", "tan", "tanh", "y0", "y1",
	"yn",
)
