package gate

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// MaxReason caps a reason's length in bytes.
const MaxReason = 300

// The rule names a verdict reports. A rule with a prefix carries the
// operation kind, the script file name, the command rule or the tool entry
// after it.
const (
	RuleOperationPrefix = "operation:"
	RuleScriptPrefix    = "script:"
	RuleCommandPrefix   = "command:"
	RuleToolPrefix      = "tool:"
	RuleGateWrite       = "gate-write"
	RuleUnresolved      = "unresolved"
	// RuleMarker is the rule for a not-dispatched answer judged as
	// record-unusable because the session carries a dispatch marker.
	RuleMarker = "marker"
	// RuleFloor is the rule for an authority-mapped operation a session
	// niwa didn't dispatch gets at its built-in undispatched verdict.
	RuleFloor = "floor"
)

// Unresolved reasons the gate adds to shellops' vocabulary.
const (
	// ReasonRef: a bare-name push whose name the repository's refs don't
	// settle as a branch or a tag.
	ReasonRef = "ref"
	// ReasonForgeTool: a tool on a forge server that matches no gated and
	// no read entry.
	ReasonForgeTool = "forge-tool"
	// ReasonRunLookup: a re-run or dispatch that names its run or workflow
	// file, whose workflow the gate couldn't read because gh is missing or
	// failed. runs.go has the reasons for the other causes.
	ReasonRunLookup = "run-lookup"
	// ReasonWakeFiles marks a gate-write whose target is in the wake
	// pass's tree, ~/.niwa/wake, so its reason names those files.
	ReasonWakeFiles = "wake-files"
	// ReasonParallelConfig marks a gate-write whose target is protected
	// only as GNU parallel's configuration, so its reason says that.
	ReasonParallelConfig = "parallel-config"
	// ReasonParallelName marks a gate-write that is a name of its input a
	// parallel command writes in a directory, counted as the input, so its
	// reason says how to write the name instead.
	ReasonParallelName = "parallel-name"
	// ReasonLineDir marks a gate-write through a relative path whose
	// directory the gate can't tell, counted because it reaches a protected
	// path from a directory the line could be in (LineDirWrites), so its
	// reason says to write the folder into the path.
	ReasonLineDir = "line-dir"
	// ReasonLineBounds marks one counted only because judging it from those
	// directories passes one of LineDirWrites' bounds.
	ReasonLineBounds = "line-bounds"
	// ReasonUnknownName marks a gate-write whose target is in a .niwa
	// directory, or may be a settings file of a .claude directory, with a
	// name known only at run time (UnknownNameWrites), so its reason says to
	// write the name out.
	ReasonUnknownName = "unknown-name"
	// ReasonNamesUnread marks the gate-write of a line that names a protected
	// folder and whose unknown names the gate couldn't read to the end, for
	// want of time or past a bound (unreadNames), so its reason says how to
	// make the line shorter.
	ReasonNamesUnread = "names-unread"
	// ReasonPathSpace marks an edit tool's gate-write whose path has space
	// around it that a role could lift without it, so its reason says to
	// remove the space.
	ReasonPathSpace = "path-space"
	// ReasonHomeUnread: a write to a path named like GNU parallel's
	// configuration when neither the hook's home nor the account's home can
	// be read, so the gate can't tell whether it is parallel's own.
	ReasonHomeUnread = "home-unread"
	// ReasonTildeUnexpanded marks an edit tool's gate-write whose path
	// starts with a ~ prefix the gate can't expand (no absolute HOME, an
	// unknown user, ~+ or ~-), so its reason says the path may be
	// protected rather than that it is.
	ReasonTildeUnexpanded = "tilde-unexpanded"
	// ReasonSessionEnv marks a gate-write whose target is in Claude Code's
	// session-env directory, so its reason names those scripts.
	ReasonSessionEnv = "session-env"
	// ReasonSessionRecords marks a gate-write whose target is in Claude
	// Code's sessions directory, so its reason names those records.
	ReasonSessionRecords = "session-records"
)

// Fixed reasons.
const (
	reasonGateWrite = "gate-write: a write to the gate's own files, which no role lifts"
	reasonWakeWrite = "gate-write: a write to the wake pass's files (its switch, a wake record or the needed stamp), which only niwa writes and no role lifts"
	// reasonSessionEnvWrite and reasonSessionRecordWrite are for a target in
	// Claude Code's session-env or sessions directory, under home's .claude,
	// the account home's or CLAUDE_CONFIG_DIR. Neither is the gate's own,
	// and nothing lifts either.
	reasonSessionEnvWrite    = "gate-write: a write to Claude Code's session-env directory, whose scripts Claude Code sources before each Bash command, so a write there would change how a later command runs after the gate decided it; only Claude Code writes there, and no role lifts it"
	reasonSessionRecordWrite = "gate-write: a write to Claude Code's per-process session records (its sessions directory), which niwa reads to place a caller, so a planted record could name another session; only Claude Code writes them, and no role lifts it"
	// reasonParallelConfig covers a target that is parallel's configuration
	// and one that holds it. A relative path the gate can't place is matched
	// by name, so the full path is what lets an unrelated file through.
	reasonParallelConfig = "gate-write: a write to GNU parallel's configuration or a directory holding it; parallel's config shapes later parallel runs, so a person changes it from a terminal, and nothing lifts it for a session; if this isn't parallel's configuration, write the target's full path"
	// reasonParallelName is for a name parallel writes in a directory that
	// counts as its input, since it may be one of the gate's own names.
	reasonParallelName = "gate-write: parallel writes a name its input gives, which may be one of the gate's own (.git, .claude, .mcp.json), so it counts as the input, and no role lifts that; end the name in a suffix such as {/}.bak, or make cp {} <dir>/{/} the whole command, with nothing else in the path"
	// reasonLineDir is for a relative path in a function body, or after a
	// function call or a directory change the gate can't read.
	reasonLineDir = "gate-write: the gate can't tell which directory this relative path is in, and in one it may be, it reaches the gate's own files; no role lifts that: in place of the cd, write the folder in front of the path (/path/repo/src/**/*.o, \"${tmp:?}\"/*) or instead of the . (gofmt -w \"$root\")"
	// reasonLineBounds is for one that reached no protected path the gate read.
	reasonLineBounds = "gate-write: the gate can't tell which directory this relative path is in, and there are too many directories or entries to check; no role lifts that: write a full path in place of the cd (/path/repo/src/*.o), name a smaller folder in a pattern, or split the line"
	// reasonUnknownName is for a name in a variable, a substitution or a
	// program's input, which the gate can't read.
	reasonUnknownName = "gate-write: this writes in a .niwa folder, or to what may be a settings file in .claude, under a name known only when the line runs, and no role lifts that: name each file in full, one by one, with no variable, substitution or pattern in the path"
	// reasonNamesUnread is for a line that may write nothing there.
	reasonNamesUnread = "gate-write: the check of this line couldn't be finished, and the line names a .niwa or .claude folder or runs in one; no role lifts that: name each file in full, or run the part that touches this folder as a command of its own"
	// reasonGateWriteEncloses is for a target that holds the gate's files
	// rather than being one. No role lifts it, so the reason is all a
	// session gets: it names the narrower target to use.
	reasonGateWriteEncloses = "gate-write: this path holds the gate's own files (.niwa, .niwa-lineage or .claude below it), and no role lifts that; name the repository directory instead of . or a directory above it"
	// reasonGateWriteStopped follows what stopped a role's lift of a write
	// it could lift another way. With "gate-write: " and the longest stop it
	// must fit MaxReason.
	reasonGateWriteStopped = " stops the lift; use the Write or Edit tool, or one Bash write as its own call: tee, touch, mkdir, rm, rmdir, chmod, cp, mv, install, ln, or > from echo, printf, cat, jq, head, tail, cut, tr or grep, in the role's entries"
	// reasonGateWriteInterpreter is for a protected path named in code
	// handed to an interpreter or in an argument after it. The gate can't
	// tell a read from a write there, and nothing lifts it, so it names the
	// forms it can see.
	reasonGateWriteInterpreter = "gate-write: interpreter code or an argument after it names the gate's own files, and the gate can't tell a read from a write there; nothing lifts that: read the file with cat, jq or git config, or write it with the edit tools so the gate sees the path"
	// reasonGateWriteInterpreterRemoval is for code making a qualified
	// removal or rename call that names a path which is or holds the gate's
	// own files.
	reasonGateWriteInterpreterRemoval = "gate-write: interpreter code makes a removal or rename call and names a path that is or holds the gate's own files; nothing lifts that: run the removal as its own Bash rm or mv, or check the directory with test -d or ls"
	// reasonGateWriteTilde is for an edit tool's path whose ~ prefix the
	// gate can't expand.
	reasonGateWriteTilde = "gate-write: niwa can't expand this ~ prefix, so the path may name the gate's own files, and no role lifts that; write the path out in full, or, for ~/, set HOME in the session's launch environment"
	// reasonGateWriteSpace is for an edit tool's path with space around it
	// that a role could lift without it.
	reasonGateWriteSpace = "gate-write: the path starts or ends with a space, which a tool may trim, and no role lifts that; remove the space around it"
	// reasonGateWriteFullPath is for a file an entry names, reached by a path
	// or from a directory with a .. in it or a link on the way.
	reasonGateWriteFullPath = "gate-write: there is a .. or a symbolic link on the way to this file, in the path or the directory it starts from, and no role lifts that; write the file's full path, with no .. and no link on the way, and drop any cd with a .. in it"
	// reasonGateWriteNiwa starts the reason of a gate-write a role's writes
	// entry could lift: one protected only by a .niwa directory in a
	// repository's checkout or its niwa worktree.
	reasonGateWriteNiwa = "gate-write: a write under a repository's .niwa directory"
	// reasonGateWriteLiftable is that reason when no declared entry names
	// the target: it names the key that would.
	reasonGateWriteLiftable = reasonGateWriteNiwa + "; a writes entry naming it in a base [authority.roles.<name>] writes list lifts it for a session holding that role"
	// reasonGlobOver is for a write through a glob past the expansion bounds
	// that no role lifts: anything but a removal, or a removal that starts
	// somewhere protected, that could name a protected path, or whose read
	// part shows one.
	reasonGlobOver = "gate-write: a glob past the expansion bounds (1,000 matches or 10,000 directory entries read), so the gate can't see whether it reaches its own files, and no role lifts that; name the directories, or write the depth out"
	// reasonGlobOverRemoval starts the reason of a removal through such a
	// glob that a role's glob_writes entry could lift.
	reasonGlobOverRemoval = "gate-write: a removal through a glob past the expansion bounds, so the gate can't see all it reaches"
	// reasonGlobOverLiftable is that reason when no declared entry names the
	// directory: it names the key that would.
	reasonGlobOverLiftable = reasonGlobOverRemoval + "; a glob_writes entry naming the directory it starts in, in a base [authority.roles.<name>] glob_writes list, lifts it for a session holding that role"
	// reasonParallelHome starts the reason of a write to GNU parallel's
	// configuration under the hook's home that a role's ~/ entry could lift.
	// reasonParallelConfig is the reason where nothing could.
	reasonParallelHome = "gate-write: a write to GNU parallel's configuration under the home directory, which shapes every later parallel run for this user"
	// reasonParallelLiftable is that reason when no declared entry names the
	// target: it names the key that would.
	reasonParallelLiftable = reasonParallelHome + "; a ~/ entry naming it in a base [authority.roles.<name>] writes list lifts it for a session holding that role"
	// reasonParallelStopped follows reasonParallelHome and what stopped a
	// role's lift of it. With the longest stop it must fit MaxReason.
	reasonParallelStopped = " stops a role's lift; use the Write or Edit tool with the full path, or one Bash write as its own call"
	reasonDispatchHarness = "niwa dispatch with a harness other than claude, which runs no gate"
	reasonUnlistedScript  = "a gated script the policy lists under no authority; niwa can't tell which grant it needs"
)

// rewriteHints says what to write instead of an unresolved operation, by its
// reason. Every hint is fixed text.
var rewriteHints = map[string]string{
	shellops.ReasonUnparseable:       "rewrite the line so bash and zsh both parse it",
	shellops.ReasonLimit:             "split the line into shorter commands",
	shellops.ReasonDepth:             "run the inner command directly",
	shellops.ReasonNonLiteralWord:    "write the command name literally",
	shellops.ReasonGlobWord:          "write the command name without glob characters",
	shellops.ReasonGlobDir:           "write the directory out, without glob characters",
	shellops.ReasonRunTime:           "run the listed script by its path",
	shellops.ReasonWrittenScript:     "the line writes this script, so its text isn't known; run the write and the script as separate commands",
	shellops.ReasonNonLiteralText:    "pass the shell literal text, or run the command directly",
	shellops.ReasonForeignShell:      "run the command in bash or zsh",
	shellops.ReasonParseOption:       "drop the shell option change",
	shellops.ReasonEvalSink:          "run the listed script by its path",
	shellops.ReasonCatchAll:          "run gh directly, not through an unlisted wrapper",
	shellops.ReasonRemote:            "run the command locally",
	shellops.ReasonInterpreter:       "run gh or git directly, not from an interpreter",
	shellops.ReasonGhExtension:       "use a built-in gh command",
	shellops.ReasonGhSubcommand:      "use a gh subcommand the gate knows",
	shellops.ReasonGitSubcommand:     "use a built-in git command, not an alias",
	shellops.ReasonUnlistedWorkflow:  hintDispatchForm, // a re-run has its own: see unlistedHint
	shellops.ReasonGraphQLInput:      "put the query inline in -f query=",
	shellops.ReasonAPIFields:         "pass gh api fields as literal -f values",
	shellops.ReasonRefspec:           "write the refspec literally",
	shellops.ReasonDialect:           "use syntax bash and zsh both parse",
	shellops.ReasonSedExec:           "drop sed's e command",
	shellops.ReasonSedScriptFile:     "write the sed script on the line with -e, or list its file in [gate.scripts]",
	shellops.ReasonFindPathsFromFile: "write the search path literally, not in a -files0-from file",
	shellops.ReasonParallelOption:    "write parallel's options in full, with no PARALLEL variable or profile, or run the command without parallel",
	shellops.ReasonTilde:             "niwa can't expand this ~ prefix; write the path out",
	shellops.ReasonSourced:           "a sourced file may change directory; use an absolute path, or list it in [gate] sourced_keeps_dir (a repo path such as .env) and source it first, running what precedes it as a separate Bash call; a separate command starts in the same directory",
	shellops.ReasonMovedDir:          "eval, a trap, a function, an alias, a pipeline's last command, cd +N, or cd - or popd not &&-joined to its moves may change directory; write the target as an absolute path or join them with &&; a separate command starts in the same directory",
	shellops.ReasonMovedJoined:       "a cd -, cd +N, popd or pushd +N niwa can't follow may change directory; write the target as an absolute path, or write it in a separate Bash call; a separate command starts in the same directory",
	shellops.ReasonParallelCode:      "this option runs code; run the command without parallel",
	shellops.ReasonParallelReplace:   "use parallel's built-in replace strings or --plus, not --rpl or --parens",
	shellops.ReasonParallelArgSep:    "start the inputs with ::: or ::::, not a separator set by --arg-sep or --arg-file-sep",
	shellops.ReasonParallelQuoted:    "drop the quotes around {}, and keep it out of backquotes, here-documents and comments: parallel quotes each input itself",
	shellops.ReasonParallelNames:     "drop the quotes around {} or a column's {name}; if the braces are the command's own, as in awk '{print}', leave --header out and write {1}, or name the columns in ::: inputs with no -a, -C, --csv, -d or --trim",
	shellops.ReasonParallelPath:      "name a plain file or directory, such as --results out, with no replace string in it",
	shellops.ReasonParallelInputs:    "split the ::: inputs over several lines, each with 512 or fewer inputs and combinations of them",
	shellops.ReasonParallelWord:      "write out the words of parallel's command: one the gate can't read may hold a {= =} string, which parallel runs as code",
	ReasonRef:                        "push a full refs/heads/ or refs/tags/ refspec",
	ReasonForgeTool:                  "use a tool the gate lists",
	ReasonRunLookup:                  "gh is missing or gave an error; check that the id or file exists, that gh is logged in and that GitHub can be reached, then run the command again",
	ReasonRunTimeLimit:               "the gate's time limit for reading a workflow (1 s at most) passed before GitHub had answered; run the command again",
	ReasonRunAnswer:                  "GitHub's answers don't settle one workflow and its name, or the gate can't read the file; check that the branch holds the file, that it's laid out in plain block style with each top-level key on a line of its own, and that it gives its name on one line, simple text in quotes",
	ReasonRunLimit:                   "reading its workflow takes more gh calls than the gate makes for one command; name one run, job or workflow, and no option gh doesn't have",
	ReasonHomeUnread:                 "neither HOME nor the account's home can be read, so this may be GNU parallel's configuration; set HOME in the session's launch environment",
}

// knownCheckReasons is the closed vocabulary a record-unusable reason is
// printed from.
var knownCheckReasons = map[string]bool{
	authority.ReasonNoMapping:           true,
	authority.ReasonHookMapping:         true,
	authority.ReasonWatchMapping:        true,
	authority.ReasonOtherInstance:       true,
	authority.ReasonRecordMissing:       true,
	authority.ReasonRecordMalformed:     true,
	authority.ReasonRecordOtherDispatch: true,
	authority.ReasonRootCopyMissing:     true,
}

// vocab returns s when ok holds, else "unknown": a value from outside a
// closed vocabulary never reaches a reason.
func vocab(s string, ok bool) string {
	if ok {
		return s
	}
	return "unknown"
}

func levelName(l string) string {
	for _, n := range authority.LevelNames() {
		if l == n {
			return l
		}
	}
	return "unknown"
}

func kindName(k shellops.Kind) string {
	if k == shellops.Unresolved || k == shellops.Posting {
		return string(k)
	}
	for _, c := range shellops.Catalog {
		if k == c {
			return string(k)
		}
	}
	return "unknown"
}

// notHeldReason is the check's not-held answer (authority.NotHeldText)
// followed by the operation kind, so the check and the gate say it in the
// same words.
func notHeldReason(held []authority.Authority, a authority.Authority, what string) string {
	return authority.NotHeldText(held, a) + " (" + what + ")"
}

func settledReason(level string, a authority.Authority, decider string) string {
	return "level " + levelName(level) + "; " + vocab(string(a), a.Known()) + " settled by " + decider
}

func exclusionReason(a authority.Authority) string {
	return "author exclusion on for " + vocab(string(a), a.Known())
}

func noPointReason(level string, a authority.Authority) string {
	return "level " + levelName(level) + "; no answer for " + vocab(string(a), a.Known())
}

func unusableReason(reason string, fromMarker bool) string {
	if fromMarker {
		return "record unusable (dispatch marker)"
	}
	return "record unusable (" + vocab(reason, knownCheckReasons[reason]) + ")"
}

func undispatchedReason(k shellops.Kind, d Decision) string {
	return kindName(k) + " is " + string(d) + " for a session niwa didn't dispatch"
}

// FixedReason is the reason the gate gives for an operation the policy maps
// to the fixed verdict d. niwa authority check prints it for an operation
// the [gate] table maps to deny, so the two say it in the same words.
func FixedReason(k shellops.Kind, d Decision) string {
	return kindName(k) + " is mapped to " + string(d)
}

// findWordReason is for a find that counts as a write only because the gate
// can't read one of its words (Operation.FindWord). It gives the word's
// place and the kind of character that stops it being read, and not its
// text, since the verdict log keeps reasons and never holds the command's.
func findWordReason(op shellops.Operation) string {
	word := "gate-write: word " + strconv.Itoa(op.FindWord) + " after find "
	const path = ", and find searches a path that is or holds the gate's own files; "
	if op.FindQuote {
		holds := "is unquoted"
		if name := globCharNames[op.FindChar]; name != "" {
			holds = "holds an unquoted " + name
		}
		return word + holds + ", so the shell may expand it to -delete" + path + `quote or escape it (\( and \) around a group), or write it out`
	}
	return word + "holds a variable or a command's output, known only at run time, so it may be -delete" + path + "write it out (quoting doesn't lift this), or search a narrower directory"
}

// globCharNames says what a refusal calls each character that makes a word a
// glob (Operation.FindChar).
var globCharNames = map[byte]string{'(': "parenthesis", '{': "brace", '*': "*", '?': "?", '[': "[", '^': "^", '~': "~"}

// commandReason names the matched rule. The rule text is a [gate.commands]
// entry, never the command.
func commandReason(m CommandMatch) string {
	if _, isAuth := m.Decision.Authority(); isAuth {
		if m.Possible {
			return "command could match rule " + m.Rule + " (needs " + string(m.Decision) + ")"
		}
		return "command matches rule " + m.Rule + " (needs " + string(m.Decision) + ")"
	}
	if m.Possible {
		return "command could match " + string(m.Decision) + " rule " + m.Rule
	}
	return "command matches " + string(m.Decision) + " rule " + m.Rule
}

// unresolvedReason names what an unresolved operation could be and, for a
// dispatched session, what to write instead.
func unresolvedReason(op shellops.Operation, hint bool) string {
	why := op.Reason
	h, known := rewriteHints[why]
	switch {
	case why == shellops.ReasonUnlistedWorkflow:
		h = unlistedHint(op.Argv)
	case why == ReasonRunAnswer && unlistedHint(op.Argv) == hintRerunForm:
		h = hintRerunAnswer
	}
	r := "unresolved (" + vocab(why, known) + "); could be " + couldBeText(op.CouldBe)
	if hint {
		if !known {
			h = "run the command directly"
		}
		r += "; " + h
	}
	return r
}

// grantReason is the reason for a possible match a held grant decided:
// what was possible, the grant that decided it and, when the grant's point
// asks or denies, why.
func grantReason(possible string, held []authority.Authority, why string) string {
	names := make([]string, len(held))
	for i, a := range held {
		names[i] = vocab(string(a), a.Known())
	}
	r := possible + "; decided by held " + strings.Join(names, ",")
	if why != "" {
		r += "; " + why
	}
	return r
}

// couldBeText lists the kinds, or says "any gated operation" for the whole
// catalog.
func couldBeText(ks []shellops.Kind) string {
	if len(ks) >= len(shellops.Catalog) {
		return "any gated operation"
	}
	if len(ks) == 0 {
		return "unknown"
	}
	names := make([]string, len(ks))
	for i, k := range ks {
		names[i] = kindName(k)
	}
	return strings.Join(names, ",")
}

// capReason cuts s to MaxReason bytes without splitting a UTF-8 sequence.
func capReason(s string) string {
	if len(s) <= MaxReason {
		return s
	}
	s = s[:MaxReason]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}
