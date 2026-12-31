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
	// file, whose workflow the gate tried to read from GitHub and couldn't.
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
	// ReasonLineTime marks a line LineDirWrites had no time to judge to the
	// end.
	ReasonLineTime = "line-time"
	// ReasonLineFailed marks a line LineDirWrites, UnknownNameWrites or
	// TakeWrites panicked on before it had judged what the line writes or
	// removes.
	ReasonLineFailed = "line-failed"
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
	// ReasonTakes marks the gate-write of a git clean or git stash that would
	// remove a protected path with the ignored files (TakeWrites),
	// ReasonTakesUnread one whose folder the gate couldn't look through, and
	// ReasonTakesMany a line that runs them on too many files or folders to check.
	ReasonTakes       = "takes"
	ReasonTakesUnread = "takes-unread"
	ReasonTakesMany   = "takes-many"
	// ReasonTree marks the gate-write of a removal or a move of a folder that
	// holds a protected name further down (TreeWrites). The others say what
	// else is in the folder: a repository, one tied to a place outside, an
	// instance or a mount; or why the look didn't end: a part that can't be
	// read, too many entries, or no time left.
	ReasonTree         = "tree"
	ReasonTreeRepo     = "tree-repo"
	ReasonTreeTied     = "tree-tied"
	ReasonTreeInstance = "tree-instance"
	ReasonTreeMount    = "tree-mount"
	ReasonTreeUnread   = "tree-unread"
	ReasonTreeMany     = "tree-many"
	ReasonTreeTime     = "tree-time"
	// ReasonLinkUnread marks a gate-write whose target has another name, where
	// there are too many launch record copies to tell whether it is one of
	// theirs, or a folder of settings files that can't be listed
	// (LinkUnread), so its reason doesn't say it is protected.
	ReasonLinkUnread = "link-unread"
	// ReasonLinkMany marks one whose target has another name, where the
	// protected folders hold more files than the gate compares it with.
	ReasonLinkMany = "link-many"
	// ReasonSettingsUnread marks a gate-write that counts only for its
	// settings file's name, while a .claude folder can't be listed
	// (anchors.settingsUnread).
	ReasonSettingsUnread = "settings-unread"
	// ReasonSessionEnv marks a gate-write whose target is in Claude Code's
	// session-env directory, so its reason names those scripts.
	ReasonSessionEnv = "session-env"
	// ReasonSessionRecords marks a gate-write whose target is in Claude
	// Code's sessions directory, so its reason names those records.
	ReasonSessionRecords = "session-records"
	// ReasonSettingsFile marks a gate-write whose target is one of Claude
	// Code's settings files or niwa's launch settings (SecretFileWrite), so its
	// reason names a read that leaves env out.
	ReasonSettingsFile = "settings-file"
	// ReasonSecretsFile marks a gate-write whose target is another protected
	// file that can hold a secret (SecretFileWrite), so its reason says not
	// to print it whole.
	ReasonSecretsFile = "secrets-file"
	// ReasonServersFile marks a gate-write whose target is an .mcp.json, so its
	// reason names the reads that print names only.
	ReasonServersFile = "servers-file"
)

// Fixed reasons.
const (
	reasonGateWrite = "gate-write: {path} is a file or folder the gate protects, and no role lifts a write to it; to read it, use cat or jq in a command of its own; to change it, ask a person to do it from a terminal"
	// reasonSettingsWrite is reasonGateWrite for one of Claude Code's settings
	// files, or niwa's launch settings. niwa writes the values a session gets,
	// secrets among them, into env there, so the read it names lists the keys
	// and prints one. Only a plain key passes (plainKey), so a read of $schema
	// is refused. The quotes keep the filter one literal word, whatever key
	// stands in it.
	reasonSettingsWrite = "gate-write: {path} is a file or folder the gate protects, and no role lifts that; to read it, use jq keys <file>, then jq '.<key>' <file>, but not env (secrets); plain keys only; to change it, ask a person to do it from a terminal"
	// reasonSecretsWrite is reasonGateWrite for the other protected files that
	// can hold a secret. They have no one form, so it names no command.
	reasonSecretsWrite = "gate-write: {path} is a file or folder the gate protects, and no role lifts a write to it; it can hold secrets, so don't print it whole: read only the key you need; to change it, ask a person to do it from a terminal"
	// reasonServersWrite is reasonGateWrite for an .mcp.json, with the reads
	// reasonServersRead names.
	reasonServersWrite = "gate-write: {path} is a file or folder the gate protects, and no role lifts a write to it; it can hold secrets; for the names in it, use jq keys <file> or jq '.mcpServers | keys' <file>; to change it, ask a person"
	// reasonSettingsRead and reasonServersRead are for a read of a file that can
	// hold a secret (SecretReads). They name the forms let through for it, and
	// each is a whole command once <file> is filled in.
	reasonSettingsRead = "secret-read: {path} can hold secrets, so the gate refuses a command or tool that prints it, in every session; use jq keys <file>, jq '.env | keys' <file>, or jq '.<key>' <file> for one plain key but env"
	reasonServersRead  = "secret-read: {path} can hold secrets, so the gate refuses a command or tool that prints it, in every session; for the names in it, use jq keys <file> or jq '.mcpServers | keys' <file>"
	reasonWakeWrite    = "gate-write: {path} is one of the wake pass's files (its switch, a wake record or the needed stamp); only niwa writes them, and no role lifts that; to see their state, run niwa wake status"
	// reasonSessionEnvWrite and reasonSessionRecordWrite are for a target in
	// Claude Code's session-env or sessions directory, under home's .claude,
	// the account home's or CLAUDE_CONFIG_DIR. Neither is the gate's own,
	// and nothing lifts either.
	reasonSessionEnvWrite    = "gate-write: {path} is in Claude Code's session-env folder, whose scripts run before each Bash command; only Claude Code writes there, and no role lifts that; write your file in another folder"
	reasonSessionRecordWrite = "gate-write: {path} is in Claude Code's sessions folder, whose records tell niwa which session is calling; only Claude Code writes there, and no role lifts that; write your file in another folder"
	// reasonParallelConfig covers a target that is parallel's configuration
	// and one that holds it. A relative path the gate can't place is matched
	// by name, so the full path is what lets an unrelated file through.
	reasonParallelConfig = "gate-write: {path} is or is above the place of GNU parallel's configuration, which shapes later parallel runs; nothing lifts that for a session; if it's another file, write its full path; if not, ask a person to change it"
	// reasonParallelUnplaced is that reason for a relative path in a folder
	// nobody knows, which counts by its name alone.
	reasonParallelUnplaced = "gate-write: {path} may be GNU parallel's configuration, which shapes later parallel runs: the gate can't tell its folder; nothing lifts that for a session; if it's another file, write its full path; if not, ask a person to change it"
	// reasonLinkUnread is for a file with another name (ReasonLinkUnread).
	reasonLinkUnread = "gate-write: {path} has another name (a hard link), and niwa can't tell whether it is one of the launch record copies or a settings file; no role lifts that; write to a new file instead"
	// reasonLinkMany is for one with too many files to compare it with
	// (ReasonLinkMany).
	reasonLinkMany = "gate-write: {path} has another name (a hard link) and may be one of the files the gate protects, too many to compare; no role lifts that; cp it to a new file, rm it (no .. in the path), mv the copy back, run this again, each alone"
	// reasonLoopNames, reasonLoopWork and reasonBraceWords are for a line that
	// holds more names than the gate checks (limitReasons).
	// TestLimitsInWords holds their numbers to the limits.
	reasonLoopNames  = "gate-write: the loops on this line use more than 256 paths through their variables, more than the gate checks; no role lifts that; split it into smaller loops, each as its own command, with at most 64 words in a brace list or range, or name the files"
	reasonLoopWork   = "gate-write: the loops on this line are too much work together for the gate to check; no role lifts that; run it as several commands, each with fewer names per loop or fewer loops inside loops"
	reasonBraceWords = "gate-write: this line uses a brace list or range that makes more than 64 words or is over 16 KB, more than the gate checks; no role lifts that; split it into lists of up to 64 words, or name the files"
	// reasonSettingsUnread is for a file with a settings file's name
	// (ReasonSettingsUnread).
	reasonSettingsUnread = "gate-write: {path} has the name of a settings file, and niwa can't list a .claude folder to see whether a link there leads to it; no role lifts that; ask a person to make that folder readable"
	// reasonTakes, reasonTakesUnread and reasonTakesMany are for git clean with
	// -x or -X and git stash with --all.
	reasonTakes       = "gate-write: this git command removes ignored files too, and {path}, which the gate protects, is in what it covers; no role lifts that; for git clean, name only files or folders without it; for git stash, use -u, or commit"
	reasonTakesUnread = "gate-write: this git command removes ignored files too, and {path} is too large to check, or part of it can't be read; no role lifts that; for git clean, name the files or folders to remove; for git stash, use -u, or commit"
	reasonTakesMany   = "gate-write: this line runs git clean -x or git stash --all on more files or folders than the gate can check, and one may be or hold a path it protects; no role lifts that; name fewer in each command"
	// The reasonTree texts are for a folder removed or moved as a whole. For a
	// repository none says to name what is inside, which would take it apart
	// piece by piece. The last two are for the git commands too.
	reasonTree         = "gate-write: {path}, which the gate protects, is in a folder this command removes or moves, and no role lifts that; name the other files or folders there, each in full; only a person removes or moves the protected ones, from a terminal"
	reasonTreeRepo     = "gate-write: {path} is a repository in a folder this command removes or moves, and no role lifts that; leave the folder as it is and name it in your report; put test clones at /tmp/<dir>/<name>: rm -r /tmp/<dir> works"
	reasonTreeTied     = "gate-write: {path} is in a folder this command removes or moves, and is tied to a repository or worktree outside it; no role lifts that; leave the folder as it is and name it in your report"
	reasonTreeInstance = "gate-write: {path} holds the record of a niwa instance and is in a folder this command removes or moves; no role lifts that; leave the folder as it is and name it in your report"
	reasonTreeMount    = "gate-write: {path} is a mount in a folder this command removes or moves; no role lifts that; leave the folder as it is and name it in your report"
	reasonTreeUnread   = "gate-write: the gate can't read all of {path}, or the list of mounts, so it can't tell what this command removes or moves; no role lifts that; leave the folder as it is and name it in your report"
	reasonTreeMany     = "gate-write: {path} is too large to check, and no role lifts that; remove the folders in it one by one"
	reasonTreeTime     = "gate-write: the gate ran out of time looking through {path}; this says nothing about the folder, so trying again may help; no role lifts that"
	// reasonParallelName is for a name parallel writes in a directory that
	// counts as its input, since it may be one of the gate's own names.
	reasonParallelName = "gate-write: parallel writes a name from its input in {path}, and it may be a protected one (.git, .claude, .mcp.json); no role lifts that; end the name in a suffix such as {/}.bak, or make cp {} <dir>/{/} the whole command"
	// reasonLineDir is for a relative path in a function body, or after a
	// function call or a directory change the gate can't read.
	reasonLineDir = "gate-write: the gate can't tell which folder {path} is in, and in one it may be, it reaches a protected file; no role lifts that; if it's another file, drop the cd and write its folder in front, or in place of a . (gofmt -w \"$root\")"
	// reasonLineBounds is for one that reached no protected path the gate read.
	reasonLineBounds = "gate-write: the gate can't tell which folder {path} is in, and there are too many to check; no role lifts that; drop the cd and write the full path, name a smaller folder in a pattern, or split the line"
	// reasonLineTime and reasonLineFailed are for a line, with a loop or without.
	reasonLineTime   = "gate-write: refused, because the gate ran out of time checking which folders this line writes in; that says nothing about the files themselves; no role lifts that; run it again; if it's refused again, split it into several commands or write full paths"
	reasonLineFailed = "gate-write: refused, because the gate failed while checking what this line writes or removes; that says nothing about the files themselves; no role lifts that; run it again; if it's refused again, split it into several commands or write full paths"
	// reasonUnknownName is for a name in a variable, a substitution or a
	// program's input, which the gate can't read.
	reasonUnknownName = "gate-write: {path} may be a file the gate protects: the part shown as $... is known only when the line runs, and no role lifts that; write each file name in full, with no variable, substitution or pattern"
	// reasonNamesUnread is for a line that may write nothing there.
	reasonNamesUnread = "gate-write: the check of this line couldn't be finished, and the line names a .niwa or .claude folder or runs in one; no role lifts that: name each file in full, or run the part that touches this folder as a command of its own"
	// reasonGateWriteEncloses is for a target that holds the gate's files
	// rather than being one. No role lifts it, so the reason is all a
	// session gets: it names the narrower target to use.
	reasonGateWriteEncloses = "gate-write: {path} is above a place the gate protects, and no role lifts that; name the other files or folders in it, each in full; only a person changes the protected ones, from a terminal"
	// reasonGateWriteStopped follows what stopped a role's lift of a write
	// it could lift another way. With "gate-write: " and the longest stop it
	// must fit MaxReason.
	reasonGateWriteStopped = " stops the lift; use the Write or Edit tool, or one Bash write as its own call (tee, cp, mv, rm, mkdir, or > from echo or cat), in the role's entries"
	// reasonGateWriteInterpreter is for a protected path named in code
	// handed to an interpreter or in an argument after it. The gate can't
	// tell a read from a write there, and nothing lifts it, so it names the
	// forms it can see.
	reasonGateWriteInterpreter = "gate-write: interpreter code or an argument names {path}, which the gate protects, and it can't tell a read from a write there; nothing lifts that; read it with cat, jq or git config; to change it, ask a person"
	// reasonSettingsInterpreter is that reason for one of Claude Code's
	// settings files, with reasonSettingsWrite's read.
	reasonSettingsInterpreter = "gate-write: interpreter code or an argument names {path}, which the gate protects; it can't tell reads from writes; nothing lifts that; use jq keys <file>, then jq '.<key>' <file>, but not env (plain keys); to edit it, ask a person"
	// reasonServersInterpreter is that reason for an .mcp.json.
	reasonServersInterpreter = "gate-write: interpreter code or an argument names {path}, which the gate protects, and it can't tell a read from a write there; nothing lifts that; use jq keys <file> or jq '.mcpServers | keys' <file>; to change it, ask a person"
	// reasonSecretsInterpreter is that reason for the other protected files
	// that can hold a secret.
	reasonSecretsInterpreter = "gate-write: interpreter code or an argument names {path}, which the gate protects, and it can't tell a read from a write there; nothing lifts that; it can hold secrets, so read only the key you need; to change it, ask a person"
	// reasonGateWriteInterpreterRole is reasonGateWriteInterpreter for a file a role's
	// writes entry could let the edit tools write.
	reasonGateWriteInterpreterRole = "gate-write: interpreter code or an argument names {path}, which the gate protects, and it can't tell a read from a write there; nothing lifts that; read it with cat, jq or git config; a role may let the edit tools write it"
	// reasonGateWriteInterpreterRemoval is for code making a qualified
	// removal or rename call that names a path which is or holds the gate's
	// own files.
	reasonGateWriteInterpreterRemoval = "gate-write: interpreter code removes or renames something and names {path}, a protected place or one above it; nothing lifts that; for another file, use rm or mv in a Bash command of its own; to check a folder, use test -d or ls"
	// reasonGateWriteTilde is for an edit tool's path whose ~ prefix the
	// gate can't expand.
	reasonGateWriteTilde = "gate-write: niwa can't expand the ~ in {path}, so it may name a protected file, and no role lifts that; write the path out in full, or, for ~/, set HOME in the session's launch environment"
	// reasonGateWriteSpace is for an edit tool's path with space around it
	// that a role could lift without it.
	reasonGateWriteSpace = "gate-write: {path} starts or ends with a space, which a tool may trim, and no role lifts that; remove the space around it"
	// reasonGateWriteFullPath is for a file an entry names, reached by a path
	// or from a directory with a .. in it or a link on the way.
	reasonGateWriteFullPath = "gate-write: there is a .. or a symbolic link on the way to {path}, or to the folder it starts from, and no role lifts that; write the file's full path without them, and drop any cd with a .. in it"
	// reasonGateWriteNiwa starts the reason of a gate-write a role's writes
	// entry could lift: one protected only by a .niwa directory in a
	// repository's checkout or its niwa worktree.
	reasonGateWriteNiwa = "gate-write: {path} is under a repository's .niwa folder"
	// reasonGateWriteLiftable is that reason when no declared entry names
	// the target: it names the key that would.
	reasonGateWriteLiftable = reasonGateWriteNiwa + "; a writes entry naming it in a base [authority.roles.<name>] writes list lifts it for a session holding that role"
	// reasonGlobOver is for a write through a glob past the expansion bounds
	// that no role lifts: anything but a removal, or a removal that starts
	// somewhere protected, that could name a protected path, or whose read
	// part shows one.
	reasonGlobOver = "gate-write: {path} matches more than the gate can check (1,000 matches or 10,000 entries), so it may reach a protected file, and no role lifts that; name the folders, or write the depth out"
	// reasonGlobOverRemoval starts the reason of a removal through such a
	// glob that a role's glob_writes entry could lift.
	reasonGlobOverRemoval = "gate-write: {path} removes more than the gate can check"
	// reasonGlobOverLiftable is that reason when no declared entry names the
	// directory: it names the key that would.
	reasonGlobOverLiftable = reasonGlobOverRemoval + "; a glob_writes entry naming the folder it starts in, in a base [authority.roles.<name>] glob_writes list, lifts it for a session holding that role"
	// reasonParallelHome starts the reason of a write to GNU parallel's
	// configuration under the hook's home that a role's ~/ entry could lift.
	// reasonParallelConfig is the reason where nothing could.
	reasonParallelHome = "gate-write: {path} is GNU parallel's configuration in the home folder"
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
	shellops.ReasonUnlistedWorkflow:  "name the workflow file, or the run or one --job by its id, and a literal --repo; give --job and --repo once, and only flags the command has",
	shellops.ReasonGhFlags:           "write the subcommand first, each flag once as gh's manual names it, its value literal; give one endpoint; write a repository or {branch} out",
	shellops.ReasonGhMethodHeader:    "give the method with -X, and write each header's name out",
	shellops.ReasonGraphQLInput:      "put the query inline in -f query=, once",
	shellops.ReasonAPIFields:         "pass gh api fields as literal values, each named once: text with -f, a true or false in full with -F",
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
	ReasonRunLookup:                  "retry once gh can read the workflow from GitHub",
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
// text, since the verdict log keeps reasons and never holds the command's
// (pathMark keeps the path out of it).
func findWordReason(op shellops.Operation) string {
	word := "gate-write: word " + strconv.Itoa(op.FindWord) + " after find "
	const path = ", and find searches " + pathMark + ", a protected place or one above it; "
	if op.FindQuote {
		holds := "is unquoted"
		if name := globCharNames[op.FindChar]; name != "" {
			holds = "holds an unquoted " + name
		}
		return word + holds + ", so it may become -delete" + path + `quote or escape it (\( and \) around a group), or write it out`
	}
	return word + "is known only when the line runs, so it may be -delete" + path + "write it out (quoting doesn't lift this), or search a narrower folder"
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

// limitReasons are the texts of the reasons the classifier gives a line that
// holds more names than the gate checks.
var limitReasons = map[string]string{
	shellops.ReasonLoopNames:  reasonLoopNames,
	shellops.ReasonLoopWork:   reasonLoopWork,
	shellops.ReasonBraceWords: reasonBraceWords,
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
