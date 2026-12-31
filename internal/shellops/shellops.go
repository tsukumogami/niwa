// Package shellops reads a shell command line the way a shell would and names
// the gated operations it would run: merges, closes, releases, tag pushes and
// the other entries of the gate's operation catalog. It decides nothing. The
// gate (internal/gate) maps each operation to a verdict.
//
// The command is parsed with mvdan.cc/sh/v3/syntax, once as zsh and once as
// bash, and the operations are the union of every reading that parses. Only
// the syntax package is used: nothing here expands variables from the
// environment, reads the filesystem (except through Options.Identify) or runs
// anything it parses. Quoted text, heredoc bodies, comments, case patterns and
// assignment values are data; a command substitution inside any of them that
// the shell would expand is walked like any other command.
//
// An operation the classifier can't read for certain is returned as an
// unresolved operation (Kind Unresolved) naming what it could be (CouldBe), so
// the caller can refuse with a reason that says what to rewrite.
//
// The reading follows docs/designs/DESIGN-gates-honour-grant.md, Decision 1.
package shellops

import (
	"fmt"
	"sort"
	"strings"
	"sync/atomic"
)

// Kind names an operation in the gate's catalog.
type Kind string

// The catalog. Operations are named noun first; authorities (in
// internal/authority) are named verb first.
const (
	PRMerge         Kind = "pr-merge"
	PRClose         Kind = "pr-close"
	IssueClose      Kind = "issue-close"
	ReleaseCreate   Kind = "release-create"
	ReleaseWorkflow Kind = "release-workflow"
	TagPush         Kind = "tag-push"
	ProtectedPush   Kind = "protected-push"
	ForcePush       Kind = "force-push"
	RepoDelete      Kind = "repo-delete"
	ForgeSettings   Kind = "forge-settings"
	GateWrite       Kind = "gate-write"
	// SecretRead is a command or a tool that prints a file that can hold a
	// secret. The gate finds it from Commands and Reads; Classify never
	// reports one.
	SecretRead Kind = "secret-read"
	// Script is a run of a named script entry point (Options.Scripts),
	// matched by file name.
	Script Kind = "script"
	// Posting is a comment or review on a pull request or issue. Only the
	// watch guards ask for it (Options.Posting).
	Posting Kind = "posting"
	// Unresolved marks an operation the classifier couldn't read; CouldBe
	// names what it might be.
	Unresolved Kind = "unresolved"
)

// Catalog lists every gated operation kind, in a fixed order. Posting is not
// part of it: it is a watch-guard recogniser, not a gate operation.
var Catalog = []Kind{
	PRMerge, PRClose, IssueClose, ReleaseCreate, ReleaseWorkflow, TagPush,
	ProtectedPush, ForcePush, RepoDelete, ForgeSettings, GateWrite, SecretRead, Script,
}

// The kinds a gh call or a git call could reach, for an unresolved gh or git
// word. Each lists every kind its recogniser can produce: a grant decides an
// unresolved operation only when its could_be is complete. gh reaches
// force-push through repo sync --force and the refs API, protected-push
// through the contents and refs APIs, and posting through comments and
// reviews. The lists an interpreter's code or an unlisted wrapper gets are
// the exception: they name only what the text mentions (see interp.go).
var (
	ghKinds = []Kind{PRMerge, PRClose, IssueClose, ReleaseCreate, ReleaseWorkflow, TagPush,
		ProtectedPush, ForcePush, RepoDelete, ForgeSettings, Posting}
	gitKinds = []Kind{TagPush, ProtectedPush, ForcePush, PRClose}
)

// Via marks how an operation was found when it wasn't a plain command word.
// The gate never applies an exemption to an operation carrying one.
const (
	ViaAssignment    = "assignment"     // a $NAME resolved to an earlier literal assignment
	ViaShellText     = "shell-text"     // literal text re-parsed for a shell, eval or a wrapper
	ViaExecSlot      = "exec-slot"      // a string a known command runs (git rebase -x, GIT_SSH_COMMAND, ...)
	ViaAlias         = "alias"          // an alias defined earlier in the same input
	ViaNonLiteralDir = "nonliteral-dir" // a file-name match whose directory part isn't literal
	// ViaInterpreterCode marks a write target named in code handed to an
	// interpreter, or in an argument after it: the classifier can't tell
	// whether the code reads or writes it (#1144). The gate counts such a
	// word only when it names a protected file or a path inside a protected
	// directory, not a bare directory.
	ViaInterpreterCode = "interpreter-code"
	// ViaInterpreterRemoval is ViaInterpreterCode for code that also names a
	// removal or rename call (rmtree, unlink, rename, FileUtils.rm_rf, ...),
	// so a bare directory word counts too: removing or renaming the
	// directory takes the protected files inside it along.
	ViaInterpreterRemoval = "interpreter-code-removal"
)

// IsInterpreterVia reports a write target named in interpreter code or an
// argument after it.
func IsInterpreterVia(via string) bool {
	return via == ViaInterpreterCode || via == ViaInterpreterRemoval
}

// Unresolved reasons, a closed vocabulary.
const (
	ReasonUnparseable      = "unparseable"
	ReasonLimit            = "limit"
	ReasonDepth            = "depth"
	ReasonNonLiteralWord   = "nonliteral-word"
	ReasonGlobWord         = "glob-word"
	ReasonGlobDir          = "glob-dir" // a glob as cd's directory matches several names
	ReasonRunTime          = "run-time"
	ReasonNonLiteralText   = "nonliteral-text"
	ReasonForeignShell     = "foreign-shell"
	ReasonParseOption      = "parse-option"
	ReasonEvalSink         = "eval-sink"
	ReasonCatchAll         = "catch-all"
	ReasonRemote           = "remote"
	ReasonInterpreter      = "interpreter"
	ReasonGhExtension      = "gh-extension"
	ReasonGhSubcommand     = "gh-subcommand"
	ReasonGitSubcommand    = "git-subcommand"
	ReasonUnlistedWorkflow = "unlisted-workflow"
	ReasonGraphQLInput     = "graphql-input"
	ReasonAPIFields        = "api-fields"
	ReasonRefspec          = "refspec"
	ReasonDialect          = "dialect"
	ReasonSedExec          = "sed-exec"
	ReasonGitConfig        = "git-config"
	// ReasonWrittenScript marks a run of a script or program the line
	// wrote first, or copied, moved or linked onto a listed script's name:
	// its text is whatever the line put there.
	ReasonWrittenScript = "written-script"
	// ReasonParallelOption marks a GNU parallel line whose options can't
	// be read: an option or alias parallel's specification doesn't have,
	// a value that isn't literal, or options read from elsewhere (a
	// PARALLEL variable the line sets, or a -J profile).
	ReasonParallelOption = "parallel-option"
	// ReasonTilde marks a write target, write operand or cd target whose ~
	// prefix can't be expanded: a name the user database doesn't know, ~-,
	// a HOME the line set to a value the walker can't know, or a ~ after
	// NAME= in an argument, which bash expands and zsh doesn't.
	ReasonTilde = "tilde"
	// ReasonSourced marks a relative write target after the line sourced a
	// file (source f, . f), which may have changed directory, with no cd to
	// a known directory since.
	ReasonSourced = "sourced"
	// ReasonMovedDir marks a relative write target after eval text, a trap
	// handler or a call to a function the line defines, whose text changes
	// directory or sources a file, with no cd to a known directory since.
	ReasonMovedDir = "moved-dir"
	// ReasonFindPathsFromFile marks a find that reads its search paths from
	// a file (-files0-from) and writes what it matches.
	ReasonFindPathsFromFile = "find-paths-from-file"
	// ReasonSedScriptFile marks a sed that reads its script from a file
	// (-f, --file) that [gate.scripts] doesn't list, which can hold any
	// command: w writing a file, or e running shell text.
	ReasonSedScriptFile = "sed-script-file"
	// ReasonMovedJoined marks a relative write target after a cd -, popd or
	// other stack move the walker can't follow though it is already joined
	// to its list by &&: a file sourced since the pushd may have changed
	// the stack, say. Joining it, ReasonMovedDir's way out, wouldn't help.
	ReasonMovedJoined = "moved-joined"
	// ReasonParallelCode marks a GNU parallel option whose value parallel
	// runs as code (--filter, --ssh, the compress programs and the rest),
	// --shebang, which re-runs parallel on a script, and a {= =} string,
	// which parallel runs as perl.
	ReasonParallelCode = "parallel-code"
	// ReasonParallelReplace marks --rpl and --parens, which define replace
	// strings the walker doesn't read.
	ReasonParallelReplace = "parallel-replace"
	// ReasonParallelArgSep marks --arg-sep and --arg-file-sep, which
	// change the words that start parallel's inputs.
	ReasonParallelArgSep = "parallel-separator"
	// ReasonParallelQuoted marks a replace string inside quotes, or after
	// a backslash, in the shell text parallel runs without -q: the input's
	// own quoting then meets the template's.
	ReasonParallelQuoted = "parallel-quoted-replace"
	// ReasonParallelNames is ReasonParallelQuoted for braces that are only a
	// replace string if a --header column has their text as its name, on a
	// line whose names the walker can't read.
	ReasonParallelNames = "parallel-header-names"
	// ReasonParallelPath marks a replace string in a path parallel writes
	// (--results, --joblog, --tmpdir), which each job fills differently.
	ReasonParallelPath = "parallel-output-path"
	// ReasonParallelInputs marks a line with more literal ::: inputs, or
	// more combinations of them, than the walker reads the command with.
	ReasonParallelInputs = "parallel-inputs"
	// ReasonParallelWord marks a word of the command the walker can't
	// read, which may expand to a {= =} string that parallel runs as perl.
	ReasonParallelWord = "parallel-word"
	// ReasonUnmodelled marks a shell feature the classifier doesn't model:
	// a builtin, a special variable, an option of a modelled program or a
	// syntax node. Unresolved is the default for any of them.
	ReasonUnmodelled = "unmodelled"
)

// Reasons of a gate-write for a line that writes or reads more names than the
// walker gives its caller (lineLimits).
const (
	// ReasonLoopNames marks a line whose loops use more paths through their
	// variables than MaxLoopNames, and write through one.
	ReasonLoopNames = "loop-names"
	// ReasonLoopWork marks one whose loops take more work to fill in than
	// loopWork allows.
	ReasonLoopWork = "loop-work"
	// ReasonBraceWords marks a brace list or range that makes more than
	// MaxBraceWords words, or is over MaxBraceBytes.
	ReasonBraceWords = "brace-words"
)

// ParallelReason reports whether reason is one a GNU parallel line is
// unresolved for.
func ParallelReason(reason string) bool {
	switch reason {
	case ReasonParallelOption, ReasonParallelCode, ReasonParallelReplace,
		ReasonParallelArgSep, ReasonParallelQuoted, ReasonParallelPath,
		ReasonParallelInputs, ReasonParallelWord, ReasonParallelNames:
		return true
	}
	return false
}

// NonLiteral stands in Argv for a word whose value isn't known until run
// time. A literal value never contains this byte: the parser drops NUL from
// the input, and decodeANSIC cuts a $'...' string at the NUL an escape
// makes.
const NonLiteral = "\x00"

// Operation is one gated operation a command would run.
type Operation struct {
	Kind Kind
	// CouldBe lists what an unresolved operation might be, sorted. Empty
	// for a resolved one.
	CouldBe []Kind
	// Reason says why an unresolved operation couldn't be read (one of the
	// Reason constants). Empty for a resolved one.
	Reason string
	// Via says how the operation was found, when it wasn't a plain command
	// word (one of the Via constants).
	Via string
	// Script is the matched file name, for Kind Script.
	Script string
	// Encloses, for Kind GateWrite, says the target holds a protected path
	// (. at an instance root) rather than being one, so the reason can say
	// to name a narrower directory.
	Encloses bool
	// Shown, for Kind GateWrite, is the target as the refusal shows it, and
	// Holds the protected name a target that is a directory holds. HoldsRepo
	// says that directory is itself a repository, and Removes that the
	// command is a plain removal of it. The gate sets them; they decide the
	// refusal's wording only.
	Shown     string
	Holds     string
	HoldsRepo bool
	Removes   bool
	// Unplaced, set by the gate and for wording only, says the target is
	// relative to a directory nobody knows, so it counts by its name alone.
	Unplaced bool
	// FindWord, FindQuote and FindChar, for Kind GateWrite, are the target's
	// (WriteTarget): the find's word that made it count as a write, so the
	// reason can say which word to change.
	FindWord  int
	FindQuote bool
	FindChar  byte
	// LiftStop, for Kind GateWrite, is set when a role could lift the write
	// but for how its line is written: a few words naming what stopped it
	// (LiftLine). The gate's write resolver sets it, and then leaves
	// LiftPaths nil.
	LiftStop string
	// LiftPaths, for Kind GateWrite, are the instance-relative paths a
	// role's writes entries must name for the write to be lifted: every path
	// its command writes. Nil when no role can lift it. The classifier never
	// sets it; the gate's write resolver does.
	LiftPaths []string
	// LiftFull, for Kind GateWrite, is what LiftPaths would be with each path
	// written in full, when only a .. or a link on the way stops a lift. It
	// decides the refusal's wording; no role lifts the write as it is.
	LiftFull []string
	// GlobOver, for Kind GateWrite, says the write is through a glob that
	// ran past the gate's expansion bounds, so the gate didn't see every
	// path it may reach.
	GlobOver bool
	// GlobRoot, for such a write that is a removal a role's glob_writes
	// entry may lift, is the instance-relative directory the glob starts in,
	// a worktree's mapped to its repository's checkout; an entry naming it
	// or a directory above it lifts the removal. Empty when no entry can.
	// The gate's write resolver sets both.
	GlobRoot string
	// Argv is the command the operation came from, after wrappers were
	// stripped. A word only known at run time is NonLiteral.
	Argv []string
	// Dir is the working directory the command runs in, when known.
	Dir string
	// Run names the run a re-run would start again, when the line names
	// it exactly: its id, its repository or a known directory, and no
	// gh setting the line changes. The classifier never reads it: the
	// operation stays unresolved here, and a caller that can look the run
	// up (the gate's route) decides it from the run's workflow.
	Run *RunTarget
}

// RunTarget is a workflow run, or a job of one, that a re-run names, or the
// workflow file a dispatch names.
type RunTarget struct {
	// ID is the run's id, or the job's when Job is set: digits only.
	ID  string
	Job bool
	// Workflow is the file name (x.yml) a dispatch names, when ID is empty.
	Workflow string
	// Repo is OWNER/REPO, or empty for the repository gh finds from Dir.
	Repo string
	// Host is the GitHub host, or empty for gh's default.
	Host string
	// Dir is the directory gh runs in, when Repo is empty.
	Dir string
}

// Resolved reports whether the operation was read for certain.
func (o Operation) Resolved() bool { return o.Kind != Unresolved }

// Command is one simple command the line would run, after wrappers were
// stripped. The gate matches its command rules (argv prefixes) against these.
type Command struct {
	Argv []string
	// Patterns, when set, has one entry per Argv word: the glob pattern of
	// a word that is NonLiteral only because the shell may expand it to file
	// names (cu*l, GH_TOK?N), or "". A command rule whose word matches the
	// pattern could match the command.
	Patterns []string
	// Dest, for a cp, gcp or install, is the place in Argv of the operand a
	// GNU one writes, which reads options wherever they stand (cp a b -p).
	// It is 0 when there is none, as when an option names the directory. A
	// BSD one writes the last word.
	Dest int
	// Globbed, when set, has one entry per Argv word: whether the shell may
	// expand the word to file names, run-time part or not. Patterns has no
	// entry for a glob behind a run-time part ("$D"/*), since no rule can be
	// matched against it; Globbed still marks it. Nil when no word is a
	// glob.
	Globbed []bool
	// Assigns holds the command's literal prefix assignments, NAME=value.
	Assigns []string
	Dir     string
	Via     string
	// NamesIn, when set, is the directory the command runs in where the
	// shell expanded its glob operands in Dir before a wrapper moved it
	// (env -C, sudo -D): each name a pattern gives is taken there
	// (WriteTarget.NameRel).
	NamesIn string
	// First is set only on the command of the line's first simple command
	// when nothing runs before it: the leftmost command of the line's first
	// statement, reached through && and || and the first pipeline stage
	// only, with no assignment prefix and no redirect that expands. It is
	// never set on a command inside a loop, a function, a subshell, a
	// group, an if, a later pipeline stage, after ; or &, or reached
	// through a wrapper or shell text. A caller that trusts a command by
	// its exact words (a role entry) trusts only a First one.
	First bool
	// Rewritable is set on a command GNU parallel runs. parallel reads
	// options from its configuration files too, and those can make any
	// word a replace string, so no literal word is known to run as
	// written.
	Rewritable bool
	// LoopItem is set on a command that is one of the line's with a loop's
	// item written into it, so its glob is expanded where that item puts it.
	// Dir is then where one round of the loop runs it, not a directory change
	// of the line's own.
	LoopItem bool
	// ToItem is set on a cd, chdir or pushd in a loop's body whose operand is
	// known only at run time, where the reader knows every item of the loop
	// and every other move in the body. MovesUnread reads it, and
	// dedupeCommands keeps it only where every copy has it.
	ToItem bool
	// Emits, when set, is the source text of what the command writes where
	// a later command could read it as shell text: the words of an echo,
	// print or printf, or the here-document and here-string bodies a cat
	// or tee copies, as written on the line (expansions unexpanded). It is
	// set only when that output goes to a file, a pipe or a substitution
	// (tee's file operands count as a file), so a writer printing to the
	// terminal has none.
	Emits string
}

// WriteTarget is a literal path a command writes, removes or renames: a
// redirect target or an operand of a write-capable command. Dir is the
// working directory a relative path resolves against ("" when a non-literal
// cd made it unknown).
type WriteTarget struct {
	Path string
	Dir  string
	Via  string
	// HomeVar says the target is known only because a plain $HOME was read
	// as the home directory (homevar.go). One the line also names without
	// $HOME is recorded a second time, without it.
	HomeVar bool
	// Removes says the target is an operand of rm, rmdir or unlink, which
	// take away the name they're given and never write through a link
	// there or into another name of the same file. It is set only on a line
	// whose rm is the system's and which makes no link (Result.RemovalByName).
	Removes bool
	// Fate says what becomes of a target that goes as a whole, folder and
	// all. Only the targets in Result.Gone carry it.
	Fate Fate
	// NameIn, when set, is a directory the command gives an input's name in
	// (parallel cp {} out/{/}), relative to the line's own directory unless
	// absolute, and the target counts only where writing in NameIn could
	// touch a protected path. Only the gate, which reads the filesystem, can
	// tell. Path is then the input: one a find prints names under, or, with
	// Name, a glob, where what is written is Name in NameIn for each path the
	// glob gives, its name in {/}'s place and, without its extension, in
	// {/.}'s.
	NameIn string
	Name   string
	// NameOwn, set only with NameIn, says the command copies the input
	// itself into NameIn under its own name: parallel runs cp or gcp with
	// {} alone as its source and a literal destination ending in /{/}, with
	// no option that changes the name or the source, and no parallel option
	// that splits or spreads the input. NameSuffix, set only with NameIn and
	// no Name, is for a name a find prints, which nobody knows before it
	// runs: it is the literal text the command writes right after the name
	// ({/} or {/.}) in its path component, so the name written ends in it.
	// A path that holds the name twice gives a target for each, and one the
	// name ends without a suffix gives an empty NameSuffix.
	NameOwn    bool
	NameSuffix string
	// NameRel, set only with NameIn and no Name, says Path is a glob the
	// shell expands in Dir and the command writes each path it gives, taken
	// relative to Dir, in NameIn: env -C d rm * removes, in d, the names *
	// matches where the shell is (Command.NamesIn). With no match the
	// pattern itself is the name.
	NameRel bool
	// FindWord, when not 0, says the target is a path find searches, and
	// that find counts as writing it only because of a word the walker
	// can't read, which may be -delete: that word's place after find,
	// counted from 1. FindQuote says the word is a glob with no run-time
	// part, so that quoting it makes it a literal, and FindChar is the
	// first character that makes it a glob, or 0 when that isn't clear. They
	// word the refusal and never decide it.
	FindWord  int
	FindQuote bool
	FindChar  byte
	// elsewhere, set only in a probe, says a relative Path may not be one in
	// Dir (scope.elsewhere). ownName, set only in a probe, says it is the
	// destination of a cp that copies the match under its own name.
	// inLoop, set only in a probe, says a loop's item was filled in
	// (forItemPaths): a loop around that one fills in its own items in the
	// target, and doesn't take its variable for the whole of what is written.
	elsewhere bool
	ownName   bool
	inLoop    bool
}

// Fate is what a command does with a target that goes from its place as a
// whole: with Deleted, an rm that takes folders, or a find that deletes all it
// finds, deletes it; MovedTo is where an mv puts it, as the command names that
// place. Neither is set for any other target.
type Fate struct {
	Deleted bool
	MovedTo string
}

// RefTarget is a bare-name git push refspec (git push origin vnext) that may
// name a branch or a tag; only the repository knows which, so the gate
// resolves it. Delete is set for a deletion (--delete).
type RefTarget struct {
	Name   string
	Remote string
	Dir    string
	Delete bool
	Via    string
	// ResolvedOnly: the push is one only if the program, another tool that
	// shares git's file, was renamed out of sight (Options.Identify's stub),
	// so it counts when the repository says it names a tag and not when the
	// name can't be looked up.
	ResolvedOnly bool
}

// Result is what Classify found.
type Result struct {
	Operations []Operation
	Commands   []Command
	Writes     []WriteTarget
	Refs       []RefTarget
	// Reads are the commands of the line that print a file (ReadWords) whose
	// name Commands doesn't show, with the name written in: a word that holds
	// $HOME or $PWD, or a for loop's variable, once per item. An input
	// redirect is one too, as a command named ReadRedirect.
	Reads []Command
	// Gone are the targets that go from their place as a whole, each with its
	// Fate. They are in Writes or RedirectGlobs too, without it. A glob operand
	// is only in Commands, as for Writes (FateOf).
	Gone []WriteTarget
	// RedirectGlobs are the output redirects whose target is a glob
	// pattern (> .claude/settings.jso?), with the pattern as Path. Like a
	// glob operand of a write-capable command, the file is known only once
	// the shell expands the pattern, so they stay out of Writes and the
	// gate expands them against the filesystem.
	RedirectGlobs []WriteTarget
	// RemovalByName says rm, rmdir and unlink on the line remove the names
	// they're given: the line runs the system's, and makes no link they
	// could be given (removalByName). Where it is false no write target is
	// marked Removes, and a caller reading glob operands of the line's
	// Commands marks none either.
	RemovalByName bool
	// PatternWords are the command words that are globs only through zsh's
	// EXTENDED_GLOB operators (grap^x, --forc^x, merge~x), each with the
	// pattern it is with the option on and the directory it would expand in.
	// The line reads each as its literal word, which is what zsh runs when
	// no file matches. Only the filesystem can say whether one does, so the
	// gate expands them and, when one matches, reads the line again with
	// the matched names in its place (Options.Matches). A word whose
	// directory isn't known isn't listed. A cd, chdir or pushd operand that
	// is a glob is listed the same way (cdGlob): the first reading leaves the
	// directory unknown, and the second moves into the one name it matched.
	PatternWords []PatternWord
}

// PatternWord is one of Result.PatternWords: Word as the line gives it,
// Pattern the glob it is under EXTENDED_GLOB, escaped as WriteTarget.Path
// is and read wide (widenZshExtended), and Dir the absolute directory the
// command runs in.
type PatternWord struct {
	Word    string
	Pattern string
	Dir     string
}

// Unresolved reports whether any operation is unresolved.
func (r Result) Unresolved() bool {
	for _, op := range r.Operations {
		if !op.Resolved() {
			return true
		}
	}
	return false
}

// Kinds returns the distinct resolved operation kinds, sorted.
func (r Result) Kinds() []Kind {
	seen := map[Kind]bool{}
	for _, op := range r.Operations {
		if op.Resolved() {
			seen[op.Kind] = true
		}
	}
	return sortedKinds(seen)
}

// Options carries the policy data the recognisers read. Classify never reads
// configuration itself.
type Options struct {
	// Scripts lists script entry-point file names (merge-exec.sh, ...),
	// matched case-folded against a command word's or a shell operand's
	// file name.
	Scripts []string
	// ReleaseWorkflows lists workflow file names or names that count as
	// release workflows for gh workflow run and the dispatches endpoint.
	ReleaseWorkflows []string
	// ProtectedBranches lists branch names a push to which is
	// protected-push.
	ProtectedBranches []string
	// ReadOnly adds command names treated as known and read-only.
	ReadOnly []string
	// Posting turns on the posting recogniser (comments and reviews).
	Posting bool
	// Identify names an unknown command word "gh" or "git" when it resolves
	// to the same file as the gh or git on PATH, or "" otherwise. stub says
	// that file is also other tools, which one depending on the name it is
	// started under, and that the word isn't gh's or git's: its arguments
	// are then read as that tool's for resolved operations only, unless the
	// line plainly renames the program (exec -a, env -a, ARGV0). Nil
	// disables the check. FileIdentify is the standard implementation.
	Identify func(word string) (tool string, stub bool)
	// setsArgv0: the line's text names ARGV0, the zsh variable that gives
	// the next program its name. Classify sets it, so it holds for the
	// whole line, sub-calls and commands before the assignment in a loop
	// included.
	setsArgv0 bool
	// emptyCall: splitNumberWords left a call with neither words nor
	// assignments somewhere on the line. Classify sets it to false, and
	// every sub-call shares it; nil says nobody looked.
	emptyCall *bool
	// limits notes the limits on names the line is past. Classify sets it, and
	// every sub-call shares it; nil, as for a command that runs on another
	// host, notes nothing.
	limits *lineLimits
	// fillUnknown: the line is read with UnknownPart in place of what is
	// known only at run time (ClassifyUnknown).
	fillUnknown bool
	// takes, when set, says the line is read for what its git clean and git
	// stash commands take away, and nothing else (ClassifyTakes).
	takes *takesPass
	// Stop, once set, ends the reading at its next step, as a limit does.
	Stop *atomic.Bool
	// Cwd is the working directory relative write targets and refs resolve
	// against.
	Cwd string
	// Shell is the host shell hint (CLAUDE_CODE_SHELL or $SHELL). When it
	// names zsh, a line only bash can parse is unresolved.
	Shell string
	// HomeOf turns on tilde expansion: a word starting with an unquoted ~
	// or ~name (up to the first /) expands as the shell would, ~ to Home
	// and ~name to HomeOf(name), and a bare cd moves to Home. A tilde it
	// can't expand (an empty Home, a name HomeOf doesn't know, ~+, ~- or a
	// zsh directory-stack entry) leaves the word non-literal and records an
	// unresolved operation that could be a gate-write. Nil keeps the tilde
	// unexpanded, as a glob word.
	HomeOf func(name string) (string, bool)
	// Home is the home directory ~ expands to when HomeOf is set.
	Home string
	// SourcedKeepsDir lists files, as absolute paths, ~/ paths under Home
	// or paths relative to RepoRoot, that only set the environment when
	// sourced, so a relative write target after source or . of one stays
	// resolved (the base config's [gate] sourced_keeps_dir).
	SourcedKeepsDir []string
	// RepoRoot is the root of the git repository holding Cwd, or empty
	// outside one. A relative SourcedKeepsDir entry names a file there.
	RepoRoot string
	// Matches maps a pattern word an earlier Classify of the same line
	// listed (Result.PatternWords) to the names its pattern matched in its
	// directory, as zsh would hand them on. Under zsh's grammar each such
	// word reads as those names in its place, as zsh runs it with
	// EXTENDED_GLOB set; every other reading keeps the literal word. A cd
	// operand's names are read in both grammars: one is the directory cd
	// moves to, and several leave it unresolved.
	Matches map[PatternWord][]string
}

// Limits. They count work, not time, so a command gets the same answer on
// every host.
const (
	MaxInput      = 256 << 10
	MaxDepth      = 4
	MaxOperations = 1000
	MaxSteps      = 200000
	// MaxValue caps the bytes one word may hold once its $NAME references
	// are resolved. MaxSteps counts nodes (those of text joined and parsed
	// again to check its run-time words included) and the names each new
	// scope copies (a subshell, pipeline stage, substitution or child
	// process), not bytes, so without it a few
	// hundred bytes of v1="$v0$v0" v2="$v1$v1" ... build a value of
	// gigabytes. MaxExpansion caps the bytes the walk builds over one
	// Classify call, remote and probed text included: resolved references,
	// input text copied into a word (literals, quoted strings, extended
	// glob patterns, here-document bodies), brace alternatives, the
	// directory strings cd and git -C build, the paths cleaned to record
	// and look up the files the line wrote, the text joined with its words
	// to be parsed again (an alias, env -S, a git alias, ssh), and each
	// value an alias chain adds to that text. Without
	// it many references to a value just under MaxValue, or nested loops
	// that walk a long literal again and again, can do the same. Past
	// either the walk stops and the line is unresolved with ReasonLimit.
	MaxValue = 4 * MaxInput
	// MaxLoopNames caps the targets a line's for loops are filled in for
	// (forItemPaths): a loop's items times the targets its body names
	// through the variable, loops inside loops multiplied. A loop past it
	// keeps its variable as a word known only at run time, and a line that
	// also writes through the variable gets a gate-write (ReasonLoopNames).
	// forItemPaths says what counts for a loop that writes only the whole
	// variable.
	MaxLoopNames = 256
	// MaxBraceWords caps the words one word's brace expansion makes, and
	// MaxBraceBytes the length of a word it is read in: each word it makes
	// copies the word, and together they stay under MaxValue.
	MaxBraceWords = 64
	MaxBraceBytes = MaxValue / MaxBraceWords
	MaxExpansion  = 16 * MaxInput
)

// onPanic, when set (by the fuzz target), hears a panic Classify recovered
// from, so a bug the fail-closed answer would hide still fails a test.
var onPanic func(any)

// UnknownPart stands for a part of a word known only at run time in what
// ClassifyUnknown returns. It is one byte, as NonLiteral is, so that reading
// reaches the limits on a line's size where Classify does.
const UnknownPart = "\x02"

// ClassifyUnknown is Classify with UnknownPart in place of each part of a word
// known only at run time (an unset variable, a substitution, a word xargs
// reads), so a write target built from one is listed, with the text around the
// part. $HOME, $PWD and $OLDPWD keep Classify's readings, and so does a
// variable whose values are judged elsewhere (scope.held). Only the write
// targets, RedirectGlobs and glob operands holding UnknownPart mean anything:
// the operations are those of a line with a made-up word in it.
func ClassifyUnknown(cmd string, opts Options) Result {
	opts.fillUnknown = true
	return Classify(cmd, opts)
}

// Classify parses cmd and returns the operations it would run. A panic
// inside the walk fails closed: the whole catalog, unresolved.
func Classify(cmd string, opts Options) (res Result) {
	defer func() {
		if r := recover(); r != nil {
			if onPanic != nil {
				onPanic(r)
			}
			res = wholeCatalog(ReasonUnparseable, opts)
		}
	}()
	if len(cmd) > MaxInput {
		return wholeCatalog(ReasonLimit, opts)
	}
	opts.setsArgv0 = strings.Contains(cmd, "ARGV0")
	opts.emptyCall = new(bool)
	opts.limits = &lineLimits{noted: map[string]bool{}}
	facts := &lineFacts{}
	c := run(opts, nil, func(c *classifier) {
		sc := newScope(opts.Cwd)
		sc.facts = facts
		c.classifyExact(cmd, dialectHost, sc, 0, "") // the line as the shell runs it
		// A read of a positional parameter after a set that may not run
		// (true && set -- x; rm "$1") may be any word that set gave.
		if c.lostRead && len(c.lostMay) > 0 && !c.probing {
			c.unplacedProbe(nil, c.lostMay, func(sub *classifier) {
				ps := newScope(opts.Cwd)
				ps.facts = &lineFacts{}
				sub.classifyExact(cmd, dialectHost, ps, 0, "")
			})
		}
	})
	if c.tripped {
		return wholeCatalog(ReasonLimit, opts)
	}
	res = c.result()
	if res.RemovalByName = removalByName(res.Commands, facts, len(c.funcBodies)); !res.RemovalByName {
		for i := range res.Writes {
			res.Writes[i].Removes = false
		}
	}
	if !bareGh(cmd) {
		// Only a bare gh command keeps a lookup target; the walker's own
		// reasons for dropping one stay as defence in depth.
		for i := range res.Operations {
			res.Operations[i].Run = nil
		}
	}
	res.Operations = append(res.Operations, opts.limits.operations()...)
	return res
}

// run is the whole classification of one piece of text or one command:
// walk does a single walk into the classifier it's given. Classify calls it
// for the line, and remote and probe for the text they read in a
// sub-classifier, so every one gets the IFS second walk and the arithmetic
// verdict. A sub-call (parent, nil for Classify; see inherit) starts from
// the caller's step and expansion counts, its IFS and git-configuration
// taint, and its noHelp; the caller takes the counts back with absorb.
//
// A line where a background command zsh runs changes something is walked
// once more, with that change in the shell itself (bgShared), and what both
// walks found counts. So is one where a named coprocess takes a variable the
// walk knew, with the variable left as it was (nameKept), and a line with
// both is walked with both too. A sub-call leaves that to the line's own
// call, whose later walks make it again.
func run(opts Options, parent *classifier, walk func(c *classifier)) *classifier {
	c := runWalks(opts, parent, nil, reading{}, walk)
	if parent != nil {
		return c
	}
	for _, as := range []reading{{bgHere: true}, {nameKept: true}, {bgHere: true, nameKept: true}} {
		if c.tripped {
			return c
		}
		if as.bgHere && !c.bgChanged || as.nameKept && !c.nameTaken {
			continue
		}
		next := runWalks(opts, nil, c, as, walk)
		if !next.tripped {
			next.addWalk(c)
			next.bgChanged = next.bgChanged || c.bgChanged
			next.nameTaken = next.nameTaken || c.nameTaken
		}
		c = next
	}
	return c
}

// reading is how a walk of the line reads what a shell may do either way:
// bgHere, a background command in zsh's reading changes the shell itself
// (bgShared); nameKept, a named coprocess leaves the variable of its name as
// it was, as bash does when the variable is read-only.
type reading struct{ bgHere, nameKept bool }

// addWalk adds to c what an earlier walk of the same text found.
func (c *classifier) addWalk(first *classifier) {
	for _, o := range first.ops {
		c.addOp(o)
	}
	c.merge(first)
	c.cmds = append(first.cmds, c.cmds...)
	c.reads = append(first.reads, c.reads...)
	c.writes = append(first.writes, c.writes...)
	c.redirectGlobs = append(first.redirectGlobs, c.redirectGlobs...)
	c.patternWords = append(first.patternWords, c.patternWords...)
	c.refs = append(first.refs, c.refs...)
}

// runWalks is run's walks for one reading of the line. For a later reading
// before is what the earlier ones' walks left: this one runs on from its step
// and expansion counts and the function names it read.
func runWalks(opts Options, parent, before *classifier, as reading, walk func(c *classifier)) *classifier {
	c := newClassifier(opts)
	c.reading = as
	if before != nil {
		c.steps, c.expanded = before.steps, before.expanded
		c.lineFuncs, c.copyRedefined = before.lineFuncs, before.copyRedefined
	}
	if parent != nil {
		c.inherit(parent)
		// Text a command runs is in the leading segment only while the
		// command that runs it is.
		c.lead = parent.lead
	}
	lead := c.lead
	walk(c)
	if c.tripped {
		return c
	}
	c.settleIFS()
	// A function named shift anywhere on the line may run in place of any
	// shift on it, before its definition included: the second walk follows
	// no shift (shiftFunc). The same holds for set (setFunc).
	// So may a function named cd, chdir, pushd or popd in place of a move:
	// the second walk lets no move set PWD (moverFunc).
	if c.ifsSet || c.gitCfgSet || c.shiftDefined && !c.shiftFunc || c.setDefined && !c.setFunc || c.moverDefined && !c.moverFunc {
		// The text may assign IFS, or sets git configuration a function
		// body may run under: walk it again with no unquoted expansion
		// resolving, or with function bodies' git configuration unknown,
		// and keep what both walks found. The second walk starts from the
		// first's step and expansion counts, so the limits hold per call.
		//
		// The second walk's own ifsSet and gitCfgSet are not read: it walks
		// the same text with less resolving, so it can't find an IFS or
		// GIT_CONFIG_* assignment in text the first walk didn't read.
		//
		// The second classifier is built from first alone: first started
		// from the parent's counts and taint, and its counts now include
		// the first walk, so the one budget runs on across both walks.
		first := c
		c = newClassifier(opts)
		c.inherit(first)
		c.ifsTaint = first.ifsTaint || first.ifsSet
		c.funcCfgUnknown = first.funcCfgUnknown || first.gitCfgSet
		c.lead = lead
		c.shiftFunc = first.shiftFunc || first.shiftDefined
		c.setFunc = first.setFunc || first.setDefined
		c.moverFunc = first.moverFunc || first.moverDefined
		walk(c)
		c.bgChanged = c.bgChanged || first.bgChanged
		c.nameTaken = c.nameTaken || first.nameTaken
		c.addWalk(first)
	}
	c.arithVerdict()
	return c
}

// inherit starts c from another classifier's walk state: its step and
// expansion counts, its IFS and git-configuration taint, and noHelp. run
// uses it for a sub-call's classifier and for the second walk, so both
// take the same fields.
func (c *classifier) inherit(from *classifier) {
	c.parsers = from.parsers
	c.steps, c.expanded = from.steps, from.expanded
	c.ifsTaint, c.funcCfgUnknown = from.ifsTaint, from.funcCfgUnknown
	c.noHelp = from.noHelp
	c.bash = from.bash
	c.reading = from.reading
	c.argv0Given = from.argv0Given
	c.shiftFunc = from.shiftFunc
	c.setFunc = from.setFunc || from.setDefined
	c.moverFunc = from.moverFunc
	c.copyRedefined = from.copyRedefined
	// A probe asks of the same bodies as its caller (positionalWrites).
	if from.posWrites == nil {
		from.posWrites = map[fedMemo]bool{}
	}
	if from.passedTo == nil {
		from.passedTo = map[string]bool{}
	}
	c.posWrites, c.passedTo = from.posWrites, from.passedTo
	// A name either walk reads as a function isn't a program in the other
	// (runsProgram).
	if from.lineFuncs == nil {
		from.lineFuncs = map[string]bool{}
	}
	c.lineFuncs = from.lineFuncs
	if from.swept == nil {
		from.swept = sweptNodes{}
	}
	c.swept, c.repeats = from.swept, from.repeats
	if from.loopWork == nil {
		from.loopWork = &loopWork{}
	}
	c.loopWork, c.loopDepth = from.loopWork, from.loopDepth
}

// absorb takes back a sub-call's step and expansion counts and its limit.
func (c *classifier) absorb(sub *classifier) {
	c.steps, c.expanded = sub.steps, sub.expanded
	c.shiftDefined = c.shiftDefined || sub.shiftDefined
	c.setDefined = c.setDefined || sub.setDefined
	c.moverDefined = c.moverDefined || sub.moverDefined
	c.copyRedefined = c.copyRedefined || sub.copyRedefined
	c.bgChanged = c.bgChanged || sub.bgChanged
	c.nameTaken = c.nameTaken || sub.nameTaken
	if sub.tripped {
		c.tripped = true
	}
}

// wholeCatalog is the result for a line that could be anything.
func wholeCatalog(reason string, opts Options) Result {
	return Result{Operations: []Operation{{
		Kind:    Unresolved,
		CouldBe: catalogFor(opts),
		Reason:  reason,
	}}}
}

func catalogFor(opts Options) []Kind {
	ks := append([]Kind(nil), Catalog...)
	if opts.Posting {
		ks = append(ks, Posting)
	}
	return sortKinds(ks)
}

func sortedKinds(set map[Kind]bool) []Kind {
	out := make([]Kind, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	return sortKinds(out)
}

func sortKinds(ks []Kind) []Kind {
	seen := map[Kind]bool{}
	out := ks[:0]
	for _, k := range ks {
		if !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// opKey identifies an operation for de-duplication across readings.
func opKey(o Operation) string {
	var b strings.Builder
	b.WriteString(string(o.Kind))
	b.WriteByte('|')
	for _, k := range o.CouldBe {
		b.WriteString(string(k))
		b.WriteByte(',')
	}
	b.WriteByte('|')
	b.WriteString(o.Reason)
	b.WriteByte('|')
	b.WriteString(o.Via)
	b.WriteByte('|')
	b.WriteString(o.Script)
	b.WriteByte('|')
	b.WriteString(o.Dir)
	b.WriteByte('|')
	b.WriteString(strings.Join(o.Argv, "\x01"))
	if r := o.Run; r != nil {
		// A copy that names its run and one that doesn't are kept apart:
		// the one that can't be looked up must still be decided.
		fmt.Fprintf(&b, "|run:%s|%t|%s|%s|%s|%s", r.ID, r.Job, r.Workflow, r.Repo, r.Host, r.Dir)
	}
	return b.String()
}
