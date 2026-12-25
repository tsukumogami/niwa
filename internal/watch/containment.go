package watch

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Matcher strings for the PreToolUse hooks. A review hook's identity is its
// matcher AND its exact command, under the PreToolUse event, with a handler that
// holds only "type" and "command" (see preToolUseHasHook). ApplyReviewSettings
// dedupes on that identity and VerifyReviewSettings requires it, so an entry that
// keeps niwa's matcher but runs something else, carries an extra handler key, or
// sits under another event never stands in for niwa's hook. Two hooks may share a
// matcher (the post-guard and the session-command deny both match Bash); their
// commands tell them apart.
//
// How Claude Code compares a matcher (read from the 2.1.267 and 2.1.268
// bundles): a matcher made only of letters, digits, underscores, and "|" is split
// on "|" into an exact list of tool names, with aliases resolved. For PreToolUse
// it also accepts commas, spaces, and hyphens there, splitting on "|" or "," and
// trimming each token. A matcher with any other character, such as ".", "*", or
// "(", is treated as a regular expression. Every matcher below except
// toolListMatcher and mcpDenyMatcher is in the exact-list form, so each token
// names exactly one tool, never a prefix or a substring. mcpDenyMatcher is the
// one regular expression: it has to cover a prefix. "*" on its own matches
// every tool.
const (
	// toolListMatcher matches every tool call, so the tool list is checked
	// against a name nobody listed anywhere (see GuardToolsDecision).
	toolListMatcher = "*"
	// skillGuardMatcher matches the Skill tool, which only a document session
	// may call (see GuardSkillDecision).
	skillGuardMatcher = "Skill"
	// mcpDenyMatcher matches every MCP tool. Claude Code names MCP tools
	// mcp__<server>__<tool>, and the "^" makes it compare the matcher as a regular
	// expression, so this covers every server's tools rather than only a tool
	// literally named mcp__. MCP tools run in the MCP server's own process, outside
	// the OS sandbox and the filesystem guard, so mcpDenyHook refuses them in every
	// mode, sandbox on or off.
	mcpDenyMatcher = "^mcp__"
	// mcpResourceDenyMatcher matches Claude Code's two built-in tools that talk to
	// MCP servers: ListMcpResourcesTool and ReadMcpResourceTool. Their names don't
	// start with mcp__, so mcpDenyMatcher doesn't cover them, yet a resource read is
	// a request to the server's own process, outside the OS sandbox and the
	// filesystem guard. The matcher uses only letters and "|", so Claude Code
	// compares it as an exact list of tool names.
	mcpResourceDenyMatcher = "ListMcpResourcesTool|ReadMcpResourceTool"
	// egressDenyMatcher matches the out-of-sandbox egress channels WebFetch and
	// WebSearch. These make network calls OUTSIDE the OS sandbox (which cages only
	// Bash subprocesses), so in sandbox mode they must be denied by a hook, which
	// fires under every permission mode. MCP tools aren't listed here: the MCP
	// deny (mcpDenyMatcher) and the MCP resource deny (mcpResourceDenyMatcher)
	// refuse them in every mode.
	egressDenyMatcher = "WebFetch|WebSearch"
	// fsGuardMatcher matches the built-in file-writing tools. Like the egress
	// channels these run OUTSIDE the OS sandbox, so in every mode a hook decides
	// which writes pass (see fsGuardCommand). This is the filesystem-escape
	// counterpart to egressDenyMatcher. MultiEdit must be listed
	// alongside Edit: under exact-list comparison "Edit" does not cover "MultiEdit".
	fsGuardMatcher = "Write|Edit|MultiEdit|NotebookEdit"
	// readGuardMatcher matches the built-in reading tools. They run outside the
	// OS sandbox, whose read lists cover Bash only, so in every mode the read
	// guard holds them to the session's read places (see GuardReadDecision).
	readGuardMatcher = "Read|Glob|Grep"
	// postGuardMatcher matches Bash so the post-guard can inspect gh commands and
	// refuse a review/comment post. Applied in every mode (accident prevention).
	postGuardMatcher = "Bash"
	// autoAllowMatcher matches Bash. ReviewPermissionMode refuses a call that
	// needs approval, so in a sandboxed session it needs an explicit allow
	// decision. Bash stays caged by the OS sandbox, and a refusal from any other
	// hook overrides this allow. Without the sandbox Bash is off the tool list.
	// Read, Glob and Grep get their allow from the read guard alone.
	// It shares the Bash channel with the post-guard as a distinct matcher entry.
	autoAllowMatcher = "Bash"
	// sessionReachDenyMatcher matches the Claude Code tools that reach other
	// sessions: SendMessage (messages to another session), SendFile (files onto
	// another session's filesystem), RemoteTrigger (remote routines, whose
	// deliveries count as cross-session inbound), and ListAgents (session
	// discovery). The list comes from Claude Code 2.1.267's tool list. The matcher
	// uses only letters and "|", so Claude Code compares it as an exact list of
	// tool names, aliases included (ListPeers resolves to ListAgents), rather than
	// as a substring or a regex. Keep it to letters and "|": a character such as
	// ".", "*", or "(" would make Claude Code treat it as a regular expression
	// instead (see the comparison rule above).
	//
	// sessionReachDenyHook is applied and required in every containment mode, and
	// its identity is this matcher AND its command, so a workspace or overlay hook
	// that reuses the matcher with a different command can't stand in for niwa's.
	// The hook has limits:
	//
	//   - With watch_sandbox = off, no sandbox holds the Bash commands that run
	//     without approval, so for them the hook is accident prevention
	//     only, like the post-guard.
	//   - In sandbox mode it relies on noEgressSandboxStanza keeping unix sockets
	//     disallowed, which is what keeps Bash off Claude Code's local
	//     cross-session inbox.
	//   - Hooks load when a session starts, so it applies only after watch
	//     re-stages or resumes a review; a review staged before the hook existed
	//     runs without it until then.
	//   - A disableAllHooks setting turns it off, along with every other review
	//     hook. ApplyReviewSettings refuses one in the instance's settings.json or
	//     settings.local.json; one in a settings source outside the instance (the
	//     user's own, say) isn't checked.
	sessionReachDenyMatcher = "SendMessage|SendFile|RemoteTrigger|ListAgents"
	// sessionCommandDenyMatcher matches Bash so the session-command deny can refuse
	// a review Bash command that runs niwa's or Claude Code's session commands
	// (see sessionCommandDenyHook). It shares the matcher with the post-guard as a
	// distinct entry; the two are told apart by their commands.
	sessionCommandDenyMatcher = "Bash"
)

// sessionReachDenyMessage is the refusal line the session-reach deny hook writes
// to stderr, which Claude Code shows the session when the hook blocks a tool call.
// Keep it stable: tests and docs quote it verbatim.
const sessionReachDenyMessage = "niwa watch: review sessions don't reach other sessions"

// mcpDenyMessage is the refusal line the MCP deny hook writes to stderr when a
// review session calls an MCP tool. Keep it stable: tests quote it verbatim.
const mcpDenyMessage = "niwa watch: review sessions don't call MCP tools"

// sessionCommandDenyMessage is the refusal line the session-command deny writes to
// stderr when a review Bash command names niwa's or Claude Code's session commands
// (niwa retask, resume or dispatch; claude --resume, -r, attach, stop or rm).
// Keep it stable: tests and docs quote it verbatim.
//
// The deny behind it is a string match on the command text. A script, a variable
// or quoting tricks get around it, so it is a second line that catches the plain
// cases, never a boundary. What keeps a sandboxed review's Bash off the Claude Code
// daemon is the OS sandbox denying all network, unix sockets included (see
// noEgressSandboxStanza).
const sessionCommandDenyMessage = "niwa watch: review sessions don't run session commands"

// guardBinPath returns the absolute path to the niwa binary the filesystem-guard
// and session-command deny hooks invoke (as `<niwa> watch guard-fs` and `<niwa>
// watch guard-bash`). In production it is the running executable; tests override
// it to point at a built binary. If the executable path cannot be determined it
// falls back to "niwa" (resolved on PATH) -- and the hook wrapper fails closed
// (deny) if even that is not found, so a bad path can never silently allow a call.
var guardBinPath = func() string {
	if p, err := os.Executable(); err == nil {
		return p
	}
	return "niwa"
}

// SetGuardBinPath points the guard hooks at p until the returned restore runs.
// It is for tests only: tests in other packages that write review settings
// need the hook commands to name a built niwa binary (or a fixed path) rather
// than the test executable. Production code never calls it.
func SetGuardBinPath(p string) (restore func()) {
	prev := guardBinPath
	guardBinPath = func() string { return p }
	return func() { guardBinPath = prev }
}

// shellQuote single-quotes s for safe embedding in the hook command string.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// WebFetchDenyRule is the permissions.deny entry a sandboxed review's instance
// settings carry: WebFetch refused for every domain. It sits beside the
// egress-deny hook (which keeps working under bypassPermissions, where a
// permission rule may not) as a second layer.
const WebFetchDenyRule = "WebFetch(domain:*)"

// noEgressSandboxStanza is the no-egress OS sandbox profile merged into a
// dispatched instance's .claude/settings.json when sandbox mode is on. An EMPTY
// allowedDomains is the deny-all posture (the live adversarial test proves the
// harness honors it as deny-all, not allow-all). failIfUnavailable makes the
// harness REFUSE to run rather than silently disabling the sandbox, and
// allowUnsandboxedCommands=false removes the unsandboxed escape hatch; together
// they close the harness fail-open so a silent degradation cannot quietly drop
// the sandbox once niwa has decided to enforce it.
//
// The network block must keep unix sockets disallowed: it grants no unix-socket
// allowance of any kind. That is what keeps Bash in a sandboxed review off Claude
// Code's local cross-session inbox, the route to other sessions that
// sessionReachDenyHook does not cover.
func noEgressSandboxStanza() map[string]any {
	return map[string]any{
		"enabled": true,
		"network": map[string]any{
			"allowedDomains": []any{}, // deny-all; no unix-socket allowance
		},
		"failIfUnavailable":        true,  // refuse rather than run uncontained
		"allowUnsandboxedCommands": false, // no unsandboxed escape hatch
	}
}

// egressDenyHook returns the PreToolUse hook that denies the out-of-sandbox
// egress channels WebFetch and WebSearch (see egressDenyMatcher). Its refusal
// text still names MCP; it is left unchanged, since the text is part of the
// hook's identity. It is applied in sandbox mode only. The hook fires even under
// bypassPermissions -- unlike permissions.ask/deny -- which is why it, not a
// permission rule, is the closure for these channels. Exit 2 blocks the tool call.
//
// A review staged while the matcher still carried a dead "mcp__" token holds
// that older entry. The re-apply before a continuation adds this one beside it,
// and the older entry stays, harmless, since it refuses too.
func egressDenyHook() map[string]any {
	return map[string]any{
		"matcher": egressDenyMatcher,
		"hooks": []any{
			map[string]any{
				"type":    "command",
				"command": "echo 'niwa watch: no-egress sandbox -- WebFetch/WebSearch/MCP are disabled' >&2; exit 2",
			},
		},
	}
}

// sessionReachDenyCommand returns the shell command of the session-reach deny
// hook: it writes sessionReachDenyMessage and a newline to stderr, nothing to
// stdout, and exits 2 (block) whatever stdin holds. shellQuote keeps the
// apostrophe in the message intact.
//
// The command reads stdin to the end before refusing. A hook that exits without
// reading leaves Claude Code writing the payload into a closed pipe once the
// payload outgrows the pipe buffer, and its hook runner reports that write error
// as a non-blocking result, so a large enough tool_input would let the call
// through. Draining keeps the exit-2 block. Draining is safe because Claude Code closes
// the hook's stdin after writing the payload, which the post-guard's grep already
// relies on; if stdin were ever held open, the hook would wait until its timeout
// rather than block.
//
// The command is part of the hook's identity (see preToolUseHasHook), so changing
// it leaves the old entry beside the new one in an instance staged before the
// change. That is harmless while both refuse.
func sessionReachDenyCommand() string {
	return `cat >/dev/null 2>&1; printf '%s\n' ` + shellQuote(sessionReachDenyMessage) + ` >&2; exit 2`
}

// sessionReachDenyHook returns the PreToolUse hook that refuses the tools able to
// reach other sessions (see sessionReachDenyMatcher). It is applied in every
// containment mode. Like the post-guard, egress-deny, and filesystem-guard hooks it
// blocks by exiting 2, which holds under every permission mode, including
// bypassPermissions.
func sessionReachDenyHook() map[string]any {
	return map[string]any{
		"matcher": sessionReachDenyMatcher,
		"hooks": []any{
			map[string]any{
				"type":    "command",
				"command": sessionReachDenyCommand(),
			},
		},
	}
}

// mcpDenyCommand returns the shell command of the MCP deny hook. It has the
// session-reach deny's shape: it reads stdin to the end (see
// sessionReachDenyCommand for why), writes mcpDenyMessage and a newline to stderr,
// nothing to stdout, and exits 2 whatever stdin holds. The command is part of the
// hook's identity (see preToolUseHasHook).
func mcpDenyCommand() string {
	return `cat >/dev/null 2>&1; printf '%s\n' ` + shellQuote(mcpDenyMessage) + ` >&2; exit 2`
}

// mcpDenyHook returns the PreToolUse hook that refuses every MCP tool call (see
// mcpDenyMatcher). It is applied and required in every containment mode, for
// fresh stages and continuations alike. With watch_sandbox = off a review session
// loads whatever MCP servers the user, project or instance configuration declares,
// and neither the egress-deny hook nor --strict-mcp-config is there, so this hook
// is what keeps the session from calling them. Like the other review hooks it
// blocks by exiting 2, which holds under every permission mode, including
// bypassPermissions, and a disableAllHooks setting turns it off (which
// ApplyReviewSettings refuses in the instance's own settings).
func mcpDenyHook() map[string]any {
	return map[string]any{
		"matcher": mcpDenyMatcher,
		"hooks": []any{
			map[string]any{
				"type":    "command",
				"command": mcpDenyCommand(),
			},
		},
	}
}

// mcpResourceDenyHook returns the PreToolUse hook that refuses the built-in MCP
// resource tools (see mcpResourceDenyMatcher). It runs the MCP deny's command and
// is applied and required beside it in every containment mode. The two are
// separate entries because mcpDenyMatcher is a regular expression and this
// matcher is an exact list; their matchers tell them apart.
func mcpResourceDenyHook() map[string]any {
	return map[string]any{
		"matcher": mcpResourceDenyMatcher,
		"hooks": []any{
			map[string]any{
				"type":    "command",
				"command": mcpDenyCommand(),
			},
		},
	}
}

// fsGuardHook returns the PreToolUse hook that guards the built-in
// Write/Edit/MultiEdit/NotebookEdit tools, which run outside the OS sandbox. It
// is applied in every mode and delegates the decision to `niwa watch guard-fs
// --root <instancePath>`. Baking the instance path into the hook, rather than
// letting the guard infer it, makes the containment root niwa's own record.
//
// A write outside the instance is a hard deny, as are writes to the instance's
// own .claude/ tree, .mcp.json and .niwa/, through a symlink that can't be
// resolved, or to a file with more than one hard link. What the guard approves
// depends on the sandbox: every other in-instance write with it, and only the
// two draft files without it (see GuardFSApprove). storeLive is the koto store
// directory a document session may also write, or "" for a review.
//
// The guard runs under failClosedWrapper, which maps any non-zero exit, a
// missing binary included, to exit 2 (block).
func fsGuardHook(instancePath string, sandbox bool, storeLive string) map[string]any {
	return hookEntry(fsGuardMatcher, fsGuardCommand(instancePath, sandbox, storeLive))
}

// fsGuardCommand returns the filesystem guard's hook command. It is the hook's
// identity, so VerifyReviewSettings rebuilds it: an entry whose --root or
// --store names another directory, or that approves something else, is not
// niwa's guard.
func fsGuardCommand(instancePath string, sandbox bool, storeLive string) string {
	guard := fmt.Sprintf(`%s watch guard-fs --root %s`, shellQuote(guardBinPath()), shellQuote(instancePath))
	if storeLive != "" {
		guard += " --store " + shellQuote(storeLive)
	}
	approve := ApproveDraft
	if sandbox {
		approve = ApproveInside
	}
	return guard + " --approve " + approve + failClosedWrapper
}

// hookEntry returns a PreToolUse entry running one command.
func hookEntry(matcher, command string) map[string]any {
	return map[string]any{
		"matcher": matcher,
		"hooks":   []any{map[string]any{"type": "command", "command": command}},
	}
}

// toolListCommand returns the tool list's hook command (see
// GuardToolsDecision).
func toolListCommand(document, sandbox bool) string {
	guard := shellQuote(guardBinPath()) + " watch guard-tools"
	if !sandbox {
		guard += " --no-bash"
	}
	if document {
		guard += " --document"
	}
	return guard + failClosedWrapper
}

// skillGuardCommand returns a document session's skill guard command (see
// GuardSkillDecision).
func skillGuardCommand(instancePath, plugin string) string {
	return fmt.Sprintf(`%s watch guard-skill --root %s --plugin %s`,
		shellQuote(guardBinPath()), shellQuote(instancePath), shellQuote(plugin)) + failClosedWrapper
}

// skillGuardPlugin returns the plugin the settings' skill guard names, or ""
// when no skill guard niwa would have written for this instance is there. A
// staged record doesn't keep the plugin, so the check reads it back from the
// hook and holds the rest of the command to its one form.
func skillGuardPlugin(merged map[string]any, instancePath string) string {
	for _, entry := range preToolUseEntries(merged) {
		m, ok := entry.(map[string]any)
		if !ok || m["matcher"] != skillGuardMatcher {
			continue
		}
		_, rest, ok := strings.Cut(hookCommand(m), " --plugin ")
		if !ok {
			continue
		}
		plugin := strings.Trim(strings.TrimSuffix(rest, failClosedWrapper), "'")
		if config.DocumentPluginPattern.MatchString(plugin) && hasPreToolUseHook(merged, skillGuardMatcher, skillGuardCommand(instancePath, plugin)) {
			return plugin
		}
	}
	return ""
}

// readGuardCommand returns the read guard's hook command: `<niwa> watch
// guard-read` with the session's read places, under the fail-closed wrapper.
// The places are part of the hook's identity.
func readGuardCommand(places *ReadPlaces) string {
	return shellQuote(guardBinPath()) + " watch guard-read" + places.guardArgs() + failClosedWrapper
}

// failClosedWrapper follows a guard invocation in a hook command. It passes exit 0
// through and turns any other exit into 2, the one code Claude Code treats as a
// block: a guard that denies, crashes, or isn't found (exit 127) all block. On the
// non-zero path it drains stdin first, because a guard that never ran left the
// payload unread, and an unread payload larger than a pipe buffer makes Claude
// Code's write fail, which its hook runner reports as a non-blocking result.
const failClosedWrapper = `; ec=$?; if [ "$ec" = "0" ]; then exit 0; else cat >/dev/null 2>&1; exit 2; fi`

// sessionCommandDenyCommand returns the session-command deny's hook command: it
// runs `<niwa> watch guard-bash` on the payload, under the fail-closed wrapper.
func sessionCommandDenyCommand() string {
	return shellQuote(guardBinPath()) + " watch guard-bash" + failClosedWrapper
}

// sessionCommandDenyHook returns the PreToolUse hook that refuses a review Bash
// command naming niwa's or Claude Code's session commands: niwa retask, niwa
// resume, niwa dispatch, claude --resume (or -r), claude attach, claude stop and
// claude rm. It is applied and required in every containment mode, for fresh
// stages and continuations alike. The decision is GuardBashDecision's, which
// exits 2 with sessionCommandDenyMessage on stderr; unreadable or unparseable
// input and a missing niwa binary block too.
//
// It is a string match on the command text, not a boundary: a script, a variable
// or quoting tricks get around it. It supplements the OS sandbox, whose denial of
// all network, unix sockets included, is what keeps a sandboxed review's Bash off
// the Claude Code daemon those commands talk to. With watch_sandbox = off it is
// accident prevention only, like the post-guard.
func sessionCommandDenyHook() map[string]any {
	return map[string]any{
		"matcher": sessionCommandDenyMatcher,
		"hooks": []any{
			map[string]any{
				"type":    "command",
				"command": sessionCommandDenyCommand(),
			},
		},
	}
}

// autoAllowHook returns the PreToolUse hook that approves Bash in a sandboxed session, since ReviewPermissionMode refuses a call
// that needs approval. A refusal from another hook wins over it.
func autoAllowHook() map[string]any {
	const decision = `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"allow","permissionDecisionReason":"niwa watch review: in-instance tool auto-approved"}}`
	return map[string]any{
		"matcher": autoAllowMatcher,
		"hooks": []any{
			map[string]any{
				"type":    "command",
				"command": "printf '%s' " + shellQuote(decision),
			},
		},
	}
}

// postGuardHook returns the PreToolUse hook that refuses an accidental review or
// comment post, merge or close. It inspects the Bash tool's command payload and
// blocks the action whatever command spells it:
//
//   - `gh pr review`, `gh pr comment`, `gh pr merge`, `gh pr close` and
//     `gh issue close`, with flags such as `-R owner/repo` before or after the
//     subcommand;
//   - `gh api` calls that do the same: a `state=closed` field, a PUT to
//     `pulls/<n>/merge`, or a GraphQL `closeIssue`, `closePullRequest`,
//     `mergePullRequest`, `enablePullRequestAutoMerge` or
//     `updateIssue`/`updatePullRequest` with `CLOSED`.
//
// Applied in BOTH modes: the session runs with the developer's real
// credentials, so this is accident prevention (posting, merging and closing are
// always human acts), NOT a security boundary. The prompt already tells the
// agent not to post; this catches a stray prompt-following.
func postGuardHook() map[string]any {
	return map[string]any{
		"matcher": postGuardMatcher,
		"hooks": []any{
			map[string]any{
				"type":    "command",
				"command": postGuardCommand,
			},
		},
	}
}

// postGuardCommand is the shell command postGuardHook runs: one grep -E over
// the JSON payload with two alternatives.
//
// The first matches `gh [flags] pr [flags] review|comment|merge|close` and
// `gh [flags] issue [flags] close`. Its flag spans, [^"'&;|\\]*, stop at a
// quote, a backslash (a JSON escape such as \" or \n) or a shell separator,
// so a word inside a quoted title (`gh pr create --title 'close it'`), a later
// JSON field or a later command on the line doesn't count as the subcommand.
//
// The second matches `gh [flags] api` followed, before a separator, by a close
// or merge: a state=closed field, one of the GraphQL close or merge mutations,
// or the pulls/<n>/merge endpoint. Its span allows quotes, since GraphQL
// queries are quoted. state= must follow a space, quote, backslash or = (as
// in -f state=closed, -f 'state=closed', --raw-field=state=closed), so a
// read-only list query (`gh api 'repos/o/r/issues?state=closed'`) passes.
// "closed" may itself be quoted: \" through the JSON escape, '"'"' through
// the shell's single quotes. A GET on pulls/<n>/merge, which only reads
// whether a pull request merged, is blocked too; that's accepted.
const postGuardCommand = `grep -qE '"command":.*gh[[:space:]]+([^"'"'"'&;|\\]*[[:space:]])?(pr[[:space:]]+([^"'"'"'&;|\\]*[[:space:]])?(review|comment|merge|close)|issue[[:space:]]+([^"'"'"'&;|\\]*[[:space:]])?close)([^A-Za-z0-9_-]|$)|"command":.*gh[[:space:]]+([^"'"'"'&;|\\]*[[:space:]])?api[[:space:]][^&;|]*([[:space:]'"'"'\\=]state=(\\"|'"'"')?closed|closeIssue|closePullRequest|mergePullRequest|enablePullRequestAutoMerge|update(Issue|PullRequest)[^&;|]*CLOSED|pulls/[^/[:space:]]+/merge([^A-Za-z0-9_-]|$))' && { echo 'niwa watch: posting, merging and closing are human steps -- draft the review and stop' >&2; exit 2; } || exit 0`

// ApplyReviewSettings merges the review-session settings into a provisioned
// instance's .claude/settings.json and re-verifies they survived the merge,
// preserving any existing hooks and other keys. These PreToolUse hooks are among
// those added in every mode: the post-guard, the session-reach deny (which refuses SendMessage,
// SendFile, RemoteTrigger and ListAgents), the session-command deny (which
// refuses review Bash commands that run niwa's or Claude Code's session commands),
// the MCP deny (which refuses every mcp__ tool) and the MCP resource deny (which
// refuses ListMcpResourcesTool and ReadMcpResourceTool).
// When sandbox is true the no-egress sandbox stanza is written (fully owned, so no
// pre-existing sandbox config can relax the posture), WebFetchDenyRule is merged
// into permissions.deny, and the egress-deny PreToolUse hook is added.
//
// Every hook is deduped by its identity, matcher AND exact command under PreToolUse
// with a handler holding only "type" and "command" (see preToolUseHasHook): an
// existing entry with niwa's matcher but a different command, or an extra handler
// key, is kept, and niwa's hook is added beside it. Re-applying to an unchanged
// instance leaves settings.json byte-identical, so the function can run before
// every wake of an existing review.
//
// A disableAllHooks set to anything but false, in either the instance's
// .claude/settings.json or its .claude/settings.local.json, turns every review hook
// off. ApplyReviewSettings refuses it before writing anything and leaves the key
// where it is: the review must not launch, and removing the key would hide what
// set it.
//
// In every mode the settings also name ReviewPermissionMode as
// permissions.defaultMode and set disableAllHooks to false, which keeps a true
// in the user's own settings from turning the hooks off. The tool list's hook
// and the filesystem guard are added in every mode, and the Bash/Read/Glob/Grep
// auto-allow in sandbox mode.
//
// The re-verification is the per-instance check that runs before launch; a dropped or
// relaxed stanza or hook means the PR must not be launched.
//
// Right after the write, the file is recorded in the instance's state as a managed
// file with the hash of the bytes written, when what it merged from was niwa's own
// (see workspace.RecordManagedFile), so the removal rule doesn't keep the instance on a
// file only niwa has written.
func ApplyReviewSettings(instancePath string, sandbox bool, places *ReadPlaces) error {
	return applyContainedSettings(instancePath, sandbox, nil, places, "", "")
}

// ReapplyReviewSettings is ApplyReviewSettings before a wake. recorded is the
// path the staged record says the review's guard hooks name niwa by, "" when it
// holds none; hooks naming that path are replaced by this niwa's (see
// dropGuardHooks).
func ReapplyReviewSettings(instancePath string, sandbox bool, places *ReadPlaces, recorded string) error {
	return applyContainedSettings(instancePath, sandbox, nil, places, "", recorded)
}

// KeepReviewSettings reads the review's .claude/settings.json as it stands
// before a re-apply and returns a function that puts those bytes back. A wake
// that stops after the re-apply calls it: the staged record still holds the
// digest of the file as it was, so the re-applied one would read as an edit
// and refuse every later wake. The instance's record of the file as niwa's own
// goes back with it, as far as the re-apply moved it.
//
// recorded is the staged record's settings digest, and only the file it
// covers is put back. Anything else was changed since, perhaps by the review's
// session: putting that back would restore an edit the re-apply undid, and
// record it as niwa's own. The bytes read here are the ones hashed, so the
// check is about exactly what would be put back.
func KeepReviewSettings(instancePath, recorded string) func() error {
	settingsPath := filepath.Join(instancePath, ".claude", "settings.json")
	fi, err := os.Lstat(settingsPath)
	if err != nil || !fi.Mode().IsRegular() {
		return func() error { return nil }
	}
	before, err := os.ReadFile(settingsPath)
	if err != nil {
		return func() error { return nil }
	}
	manifest, err := parseSettingsManifest(recorded)
	sum := sha256.Sum256(before)
	if err != nil || manifest.F[".claude/settings.json"] != "f:"+hex.EncodeToString(sum[:]) {
		return func() error { return nil }
	}
	return func() error {
		now, err := os.ReadFile(settingsPath)
		if err != nil {
			return err
		}
		if bytes.Equal(now, before) {
			return nil
		}
		if err := writeFileAtomic(settingsPath, before); err != nil {
			return err
		}
		if err := os.Chmod(settingsPath, fi.Mode().Perm()); err != nil {
			return err
		}
		return workspace.RecordManagedFile(instancePath, settingsPath, now, true, before)
	}
}

// ApplyDocumentSettings writes a staged document session's settings: the
// review settings under the OS sandbox, always, with one write path outside
// the instance, the handle's koto store (see KotoStore). The sandbox stanza
// carries the store's filesystem block, and the filesystem guard hook is
// given the same live/ directory and the same denied names, so Write and Edit
// match what the sandbox allows Bash. The read guard hook on Read, Glob and
// Grep refuses the paths the sandbox read-denies for Bash. A document session
// is never staged without the sandbox, so there is no sandbox flag. plugin is
// the plugin the session is launched with, the only one whose skills it may
// run (see GuardSkillDecision).
func ApplyDocumentSettings(instancePath string, store KotoStore, places *ReadPlaces, plugin string) error {
	if err := store.validate(); err != nil {
		return fmt.Errorf("apply document settings: %w", err)
	}
	if !config.DocumentPluginPattern.MatchString(plugin) {
		return fmt.Errorf("apply document settings: plugin %q must match %s", plugin, config.DocumentPluginPattern)
	}
	return applyContainedSettings(instancePath, true, &store, places, plugin, "")
}

func applyContainedSettings(instancePath string, sandbox bool, store *KotoStore, places *ReadPlaces, plugin, recordedGuard string) error {
	if !places.usable(sandbox) {
		return errNoReadPlaces
	}
	// The instance's project .claude, not Claude Code's config directory, so
	// CLAUDE_CONFIG_DIR doesn't apply.
	claudeDir := filepath.Join(instancePath, ".claude")
	settingsPath := filepath.Join(claudeDir, "settings.json")
	settings := map[string]any{}
	// prior is what the file held before this write (priorExists false when
	// there was none), so the write can be recorded as niwa's own only when
	// what it merged from was niwa's own too (workspace.RecordManagedFile).
	var prior []byte
	priorExists := false
	if data, err := os.ReadFile(settingsPath); err == nil {
		prior, priorExists = data, true
		if err := json.Unmarshal(data, &settings); err != nil {
			return fmt.Errorf("apply review settings: parsing %s: %w", settingsPath, err)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("apply review settings: reading %s: %w", settingsPath, err)
	}
	if err := refuseDisableAllHooks(settings); err != nil {
		return fmt.Errorf("apply review settings: %s: %w", settingsPath, err)
	}
	if err := checkLocalSettingsSource(claudeDir); err != nil {
		return fmt.Errorf("apply review settings: %w", err)
	}

	// The session loads this file's env from the instance root, so it keeps
	// nothing off the review allowlist (WithholdReviewSecrets removed the rest
	// at stage; this keeps a re-apply from writing one back).
	removeSettingsEnv(settings, withheldSettingsEnvNames(settings))

	if sandbox {
		// The sandbox stanza is fully owned -- overwrite it so no pre-existing
		// sandbox config can relax the no-egress posture.
		settings["sandbox"] = places.sandboxStanza(instancePath, store)
	}

	// The mode is niwa's in every session, over whatever the workspace set.
	// Other permissions keys are kept.
	perms, _ := settings["permissions"].(map[string]any)
	if perms == nil {
		if _, present := settings["permissions"]; present {
			return fmt.Errorf("apply review settings: %s: permissions isn't an object", settingsPath)
		}
		perms = map[string]any{}
	}
	perms["defaultMode"] = ReviewPermissionMode
	settings["permissions"] = perms
	settings["disableAllHooks"] = false

	// A sandboxed review denies WebFetch to every domain, a second layer
	// beside the launch's strictAllowlist: the fetch is refused by the
	// permission rule before the sandbox is asked anything. Other deny
	// entries and other permissions keys are kept, and the entry is added
	// once, so a re-apply is byte-identical.
	if sandbox {
		deny, ok := perms["deny"].([]any)
		if _, present := perms["deny"]; present && !ok {
			return fmt.Errorf("apply review settings: %s: permissions.deny isn't an array", settingsPath)
		}
		if !slices.Contains(deny, any(WebFetchDenyRule)) {
			deny = append(deny, WebFetchDenyRule)
		}
		perms["deny"] = deny
	}

	// Ensure hooks.PreToolUse is an array, preserving any existing entries and
	// other hook events.
	hooks, _ := settings["hooks"].(map[string]any)
	if hooks == nil {
		hooks = map[string]any{}
	}
	preToolUse, _ := hooks["PreToolUse"].([]any)
	if recordedGuard != "" && recordedGuard != guardBinPath() {
		preToolUse = dropGuardHooks(preToolUse, recordedGuard)
	}

	// Add each review hook this mode needs, deduped by matcher AND command so a
	// same-matcher entry running something else can't stand in for it.
	for _, h := range containedHooks(instancePath, sandbox, store, places, plugin) {
		if !preToolUseHasHook(preToolUse, h.matcher, h.command) {
			preToolUse = append(preToolUse, h.build())
		}
	}
	hooks["PreToolUse"] = preToolUse
	settings["hooks"] = hooks

	out, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return fmt.Errorf("apply review settings: encoding settings: %w", err)
	}
	if err := os.MkdirAll(claudeDir, 0o755); err != nil {
		return fmt.Errorf("apply review settings: creating .claude dir: %w", err)
	}
	if err := os.WriteFile(settingsPath, out, 0o644); err != nil {
		return fmt.Errorf("apply review settings: writing settings: %w", err)
	}
	if err := workspace.RecordManagedFile(instancePath, settingsPath, prior, priorExists, out); err != nil {
		return fmt.Errorf("apply review settings: recording %s as niwa's own: %w", settingsPath, err)
	}

	// Re-read from disk and re-verify the settings survived the write/merge.
	data, err := os.ReadFile(settingsPath)
	if err != nil {
		return fmt.Errorf("apply review settings: re-reading settings: %w", err)
	}
	var merged map[string]any
	if err := json.Unmarshal(data, &merged); err != nil {
		return fmt.Errorf("apply review settings: re-parsing settings: %w", err)
	}
	return verifyContainedSettings(merged, instancePath, sandbox, store, places)
}

// reviewSettingsEnvKept reports whether a settings env entry named name may
// stay in a review instance: one on config.ReviewInstanceEnvAllowlist, or
// NIWA_BIN, the path of the niwa that wrote the document, which niwa's own
// hooks fall back to when PATH has no niwa. NIWA_BIN is niwa's, never a
// workspace value: apply replaces whatever an env table declares for it.
func reviewSettingsEnvKept(name string) bool {
	return config.ReviewInstanceEnvAllowed(name) || name == workspace.NiwaBinEnv
}

// removeSettingsEnv removes the named entries of settings' env object, and an
// env they leave empty. With no names the document is left as it is.
func removeSettingsEnv(settings map[string]any, names []string) {
	if len(names) == 0 {
		return
	}
	env := settings["env"].(map[string]any)
	for _, name := range names {
		delete(env, name)
	}
	if len(env) == 0 {
		delete(settings, "env")
	}
}

// withheldSettingsEnvNames lists, sorted, the entries of settings' env object
// that reviewSettingsEnvKept doesn't keep, without changing anything.
func withheldSettingsEnvNames(settings map[string]any) []string {
	env, _ := settings["env"].(map[string]any)
	var names []string
	for name := range env {
		if !reviewSettingsEnvKept(name) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// reviewSettingsFileNames are the Claude Code settings files whose env object
// a review instance can carry: niwa apply writes settings.json at the
// instance root and settings.local.json in each repository.
var reviewSettingsFileNames = []string{"settings.json", "settings.local.json"}

// isReviewSettingsName reports whether name is one of reviewSettingsFileNames
// in any case, since a file system can ignore case.
func isReviewSettingsName(name string) bool {
	return slices.ContainsFunc(reviewSettingsFileNames, func(n string) bool { return strings.EqualFold(n, name) })
}

// reviewSettingsFiles lists every regular file named in
// reviewSettingsFileNames inside a .claude directory anywhere under the
// instance, in walk order, both names in any case. It skips .git and node_modules directories, which
// hold no settings niwa writes, and the PR clone, whose content is the PR
// author's rather than this host's. A .claude directory or a settings file
// that is a link is listed by the link's own path when it leads to a place in
// the instance outside the clone, and is an error naming it when it doesn't.
func reviewSettingsFiles(instancePath string) ([]string, error) {
	clone := filepath.Join(instancePath, DefaultCloneRelDir)
	inst, err := filepath.EvalSymlinks(instancePath)
	if err != nil {
		return nil, err
	}
	checkLink := func(path string) error {
		real, err := filepath.EvalSymlinks(path)
		if err != nil || !withinDir(real, inst) || withinFold(real, filepath.Join(inst, DefaultCloneRelDir)) {
			return fmt.Errorf("%s is a link that doesn't lead to a place in the instance outside the pull request's clone, so niwa can't tell what the session could read there", instanceRel(instancePath, path))
		}
		return nil
	}
	var files []string
	err = filepath.WalkDir(instancePath, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path == clone || d.Name() == ".git" || d.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		link := d.Type()&fs.ModeSymlink != 0
		if link && strings.EqualFold(d.Name(), ".claude") {
			if err := checkLink(path); err != nil {
				return err
			}
			entries, err := os.ReadDir(path)
			if err != nil {
				return fmt.Errorf("%s is a link to something that can't be listed as a folder", instanceRel(instancePath, path))
			}
			for _, e := range entries {
				if !isReviewSettingsName(e.Name()) {
					continue
				}
				file := filepath.Join(path, e.Name())
				if err := checkLink(file); err != nil {
					return err
				}
				files = append(files, file)
			}
			return nil
		}
		if (link || d.Type().IsRegular()) && strings.EqualFold(filepath.Base(filepath.Dir(path)), ".claude") && isReviewSettingsName(d.Name()) {
			if link {
				if err := checkLink(path); err != nil {
					return err
				}
			}
			files = append(files, path)
		}
		return nil
	})
	return files, err
}

// rootSettingsPath is the settings file at the instance root, the one a
// contained session loads. The session itself can't read it (see ReadPlaces),
// so it alone may hold the model credential.
func rootSettingsPath(instancePath string) string {
	return filepath.Join(instancePath, ".claude", "settings.json")
}

// readContainedSettings reads one settings file of a contained instance and
// names the env entries that may not stay in it. In the instance root's own
// those are the ones off the review allowlist (withheldSettingsEnvNames). In
// every other file, which the session can read, it is each entry but NIWA_BIN.
// A file committed in its repository is the repository's content: it has none,
// and nothing of it is parsed. Neither has a file of no bytes, which Claude
// Code's sandbox can keep in place while a command runs. An error names the
// file, never what it holds.
func readContainedSettings(instancePath, path string) (data []byte, settings map[string]any, names []string, err error) {
	rel := instanceRel(instancePath, path)
	if data, err = os.ReadFile(path); err != nil {
		return nil, nil, nil, fmt.Errorf("reading %s: %w", rel, err)
	}
	root := path == rootSettingsPath(instancePath)
	if !root && (len(data) == 0 || committedAsIs(instancePath, path, data)) {
		return data, nil, nil, nil
	}
	if json.Unmarshal(data, &settings) != nil {
		return nil, nil, nil, fmt.Errorf("%s doesn't parse as settings", rel)
	}
	if root {
		return data, settings, withheldSettingsEnvNames(settings), nil
	}
	names, ok := settingsEnvNames(settings)
	if !ok {
		return nil, nil, nil, fmt.Errorf("the env in %s isn't an object", rel)
	}
	return data, settings, names, nil
}

// instanceRel is path relative to the instance, for a message.
func instanceRel(instancePath, path string) string {
	rel, err := filepath.Rel(instancePath, path)
	if err != nil {
		return path
	}
	return filepath.ToSlash(rel)
}

// settingsEnvNames lists, sorted, the entries of settings' env object but
// NIWA_BIN. It reports false when the env is there and isn't an object.
func settingsEnvNames(settings map[string]any) ([]string, bool) {
	if settings["env"] == nil {
		return nil, true
	}
	env, ok := settings["env"].(map[string]any)
	names := slices.Sorted(maps.Keys(env))
	return slices.DeleteFunc(names, func(n string) bool { return n == workspace.NiwaBinEnv }), ok
}

// committedAsIs reports whether the commit checked out in path's repository
// holds the file with exactly these bytes. git reads the object alone, so no
// filter, hook or other program the repository's configuration names runs. Any
// failure is a no, which leaves the file to the stricter rule. A link is
// asked about by the file it leads to: git holds a link as its target's name.
func committedAsIs(instancePath, path string, data []byte) bool {
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	args := append(slices.Clone(gitHardeningConfig), "cat-file", "blob", "HEAD:./"+filepath.Base(path))
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = filepath.Dir(path)
	// No repository at or above the instance is asked, and nothing is fetched.
	cmd.Env = append(hardenedGitEnv(os.DevNull, ""), "GIT_CEILING_DIRECTORIES="+instancePath, "GIT_NO_LAZY_FETCH=1")
	out, err := cmd.Output()
	return err == nil && bytes.Equal(out, data)
}

// WithholdReviewSecrets removes the env entries that may not stay
// (readContainedSettings) from each settings file in the review instance
// (reviewSettingsFiles). The instance is provisioned on the review allowlist
// already (config.ReviewInstanceEnvAllowlist), so for the instance root's
// file, which the session loads into its environment, this is the backstop.
// The other files a session can read, and none keeps the model credential.
//
// It runs at stage, before ApplyReviewSettings. In a repository it changes only
// a file that holds niwa's own bytes; another one with such an entry is an
// error that says what to do. A file it rewrites keeps its
// permissions and, when its bytes were niwa's own, its managed-file record
// moves to the new hash (workspace.RecordManagedFile), so the removal rule doesn't
// keep the instance on a file only niwa changed. It returns the removed names
// the session goes without, sorted and once each, never a value. A settings
// file that can't be read, parsed or written is an error: the stage fails
// rather than launch a session that might load or read what it couldn't check.
func WithholdReviewSecrets(instancePath string) ([]string, error) {
	files, err := reviewSettingsFiles(instancePath)
	if err != nil {
		return nil, fmt.Errorf("withholding review secrets: listing settings files: %w", err)
	}
	var all []string
	for _, path := range files {
		prior, settings, removed, err := readContainedSettings(instancePath, path)
		if err != nil {
			return nil, fmt.Errorf("withholding review secrets: %w", err)
		}
		if len(removed) == 0 {
			continue
		}
		if path != rootSettingsPath(instancePath) {
			own, err := workspace.HoldsManagedBytes(instancePath, path, prior)
			if err != nil {
				return nil, fmt.Errorf("withholding review secrets: finding out who wrote %s: %w", instanceRel(instancePath, path), err)
			}
			if !own {
				return nil, fmt.Errorf("%s has env entries the session could read (%s), and niwa didn't write the file as it is, so it won't change it. Take them out of that file, or out of the setup script that writes it, then stage again", instanceRel(instancePath, path), strings.Join(removed, ", "))
			}
		}
		removeSettingsEnv(settings, removed)
		info, err := os.Stat(path)
		if err != nil {
			return nil, fmt.Errorf("withholding review secrets: %w", err)
		}
		out, err := json.MarshalIndent(settings, "", "  ")
		if err != nil {
			return nil, fmt.Errorf("withholding review secrets: encoding %s: %w", path, err)
		}
		if err := os.WriteFile(path, out, info.Mode().Perm()); err != nil {
			return nil, fmt.Errorf("withholding review secrets: writing %s: %w", path, err)
		}
		if err := workspace.RecordManagedFile(instancePath, path, prior, true, out); err != nil {
			return nil, fmt.Errorf("withholding review secrets: recording %s: %w", path, err)
		}
		for _, n := range removed {
			if !reviewSettingsEnvKept(n) && !slices.Contains(all, n) {
				all = append(all, n)
			}
		}
	}
	sort.Strings(all)
	return all, nil
}

// CheckReviewSecrets refuses a review instance in which any settings file
// (reviewSettingsFiles) holds an env entry that may not be there
// (readContainedSettings), naming the files
// relative to the instance and the variables, never a value. A wake and an open
// run it, so an entry put back after the stage refuses them rather than reach
// the session.
func CheckReviewSecrets(instancePath string) error {
	files, err := reviewSettingsFiles(instancePath)
	if err != nil {
		return fmt.Errorf("listing the review instance's settings files: %w", err)
	}
	var found []string
	for _, path := range files {
		_, _, names, err := readContainedSettings(instancePath, path)
		if err != nil {
			return fmt.Errorf("checking the review instance's settings files: %w", err)
		}
		if len(names) > 0 {
			found = append(found, fmt.Sprintf("%s (%s)", instanceRel(instancePath, path), strings.Join(names, ", ")))
		}
	}
	if len(found) > 0 {
		return fmt.Errorf("settings env entries the review session may not have or read: %s", strings.Join(found, "; "))
	}
	return nil
}

// reviewHook is one PreToolUse hook a review session needs: its name (for error
// messages), its identity (matcher and exact command) and the entry that installs it.
type reviewHook struct {
	name             string
	matcher, command string
	build            func() map[string]any
}

// reviewHooks lists the PreToolUse hooks a review in this mode needs, in the order
// ApplyReviewSettings adds them. The tool list, the post-guard, the session-reach
// deny, the session-command deny, the MCP deny, the MCP resource deny and the
// filesystem guard apply in every mode; the egress deny and the auto-allow in
// sandbox mode.
func reviewHooks(instancePath string, sandbox bool, places *ReadPlaces) []reviewHook {
	return containedHooks(instancePath, sandbox, nil, places, "")
}

// containedHooks is reviewHooks for a session that may also hold a koto store
// (a staged document session); its filesystem guard names the store's live/
// directory, its tool list has Skill on it, and it adds the skill guard for
// plugin. store is nil and plugin "" for
// a review. The tool list refuses what the session-reach, MCP and egress denies
// refuse too; those stay beside it, so that a mistake in one doesn't open the
// other.
func containedHooks(instancePath string, sandbox bool, store *KotoStore, places *ReadPlaces, plugin string) []reviewHook {
	storeLive := ""
	if store != nil {
		storeLive = store.Live
	}
	cmdHook := func(name, matcher, command string) reviewHook {
		return reviewHook{name, matcher, command, func() map[string]any { return hookEntry(matcher, command) }}
	}
	hooks := []reviewHook{
		cmdHook("tool-list", toolListMatcher, toolListCommand(store != nil, sandbox)),
		{"post-guard", postGuardMatcher, hookCommand(postGuardHook()), postGuardHook},
		{"session-reach deny", sessionReachDenyMatcher, sessionReachDenyCommand(), sessionReachDenyHook},
		{"session-command deny", sessionCommandDenyMatcher, sessionCommandDenyCommand(), sessionCommandDenyHook},
		{"MCP deny", mcpDenyMatcher, mcpDenyCommand(), mcpDenyHook},
		{"MCP resource deny", mcpResourceDenyMatcher, mcpDenyCommand(), mcpResourceDenyHook},
	}
	if sandbox {
		hooks = append(hooks,
			reviewHook{"egress-deny", egressDenyMatcher, hookCommand(egressDenyHook()), egressDenyHook},
			reviewHook{"auto-allow", autoAllowMatcher, hookCommand(autoAllowHook()), autoAllowHook})
	}
	fs := func() map[string]any { return fsGuardHook(instancePath, sandbox, storeLive) }
	hooks = append(hooks, reviewHook{"filesystem-guard", fsGuardMatcher, fsGuardCommand(instancePath, sandbox, storeLive), fs})
	hooks = append(hooks, cmdHook("read-guard", readGuardMatcher, readGuardCommand(places)))
	if store != nil {
		hooks = append(hooks, cmdHook("skill-guard", skillGuardMatcher, skillGuardCommand(instancePath, plugin)))
	}
	return hooks
}

// hookCommand returns the command of the single handler in a hook entry niwa builds.
func hookCommand(entry map[string]any) string {
	inner, _ := entry["hooks"].([]any)
	if len(inner) != 1 {
		return ""
	}
	h, _ := inner[0].(map[string]any)
	cmd, _ := h["command"].(string)
	return cmd
}

// refuseDisableAllHooks returns an error naming disableAllHooks when a settings
// document sets it to anything other than JSON false. Claude Code's
// disableAllHooks turns every hook off, the review's guards included.
func refuseDisableAllHooks(doc map[string]any) error {
	v, ok := doc["disableAllHooks"]
	if !ok {
		return nil
	}
	if b, isBool := v.(bool); isBool && !b {
		return nil
	}
	return fmt.Errorf("review settings check: disableAllHooks is set (%v); it turns off every review hook, so the review must not launch", v)
}

// checkLocalSettingsSource refuses the .claude/settings.local.json in
// claudeDir when it doesn't parse, sets disableAllHooks or names another
// permission mode. A missing file passes.
func checkLocalSettingsSource(claudeDir string) error {
	localPath := filepath.Join(claudeDir, "settings.local.json")
	data, err := os.ReadFile(localPath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("reading %s: %w", localPath, err)
	}
	local := map[string]any{}
	if err := json.Unmarshal(data, &local); err != nil {
		return fmt.Errorf("parsing %s: %w", localPath, err)
	}
	if err := refuseDisableAllHooks(local); err != nil {
		return fmt.Errorf("%s: %w", localPath, err)
	}
	// This file's mode would win over the one niwa writes in settings.json.
	if v, ok := local["permissions"]; ok {
		perms, isObject := v.(map[string]any)
		if !isObject {
			return fmt.Errorf("%s: permissions isn't an object", localPath)
		}
		if mode, ok := perms["defaultMode"]; ok && mode != ReviewPermissionMode {
			return fmt.Errorf("%s: permissions.defaultMode names a mode other than %s", localPath, ReviewPermissionMode)
		}
	}
	return nil
}

// CheckReviewSettingsSources runs the refusals ApplyReviewSettings makes
// before it writes anything, and writes nothing itself: the instance's
// .claude/settings.json and .claude/settings.local.json each parse, when
// present, neither sets disableAllHooks, and settings.local.json names no
// permission mode but ReviewPermissionMode. A continuation runs it before
// it stops the review session, so a re-apply that would refuse never costs
// the session its process.
func CheckReviewSettingsSources(instancePath string) error {
	// The instance's project .claude, as in applyContainedSettings.
	claudeDir := filepath.Join(instancePath, ".claude")
	settingsPath := filepath.Join(claudeDir, "settings.json")
	if data, err := os.ReadFile(settingsPath); err == nil {
		settings := map[string]any{}
		if err := json.Unmarshal(data, &settings); err != nil {
			return fmt.Errorf("review settings sources: parsing %s: %w", settingsPath, err)
		}
		if err := refuseDisableAllHooks(settings); err != nil {
			return fmt.Errorf("review settings sources: %s: %w", settingsPath, err)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("review settings sources: reading %s: %w", settingsPath, err)
	}
	if err := checkLocalSettingsSource(claudeDir); err != nil {
		return fmt.Errorf("review settings sources: %w", err)
	}
	return nil
}

// VerifyReviewSettings checks a merged settings document for everything a review
// in this mode needs. Every review hook ApplyReviewSettings installs must be
// present under PreToolUse by its identity, matcher AND exact command with a
// handler holding only "type" and "command" (see preToolUseHasHook): the
// post-guard, the session-reach deny, the session-command deny, the MCP deny and
// the MCP resource deny, the tool list and the filesystem guard in every mode,
// and in sandbox mode the egress deny and the auto-allow. A
// permissions.defaultMode other than ReviewPermissionMode fails, as does a
// disableAllHooks that isn't false, or a missing one, which would leave it to
// another settings file. In sandbox mode so does a relaxed no-egress stanza
// (enabled, empty allowedDomains, failIfUnavailable, no unsandboxed escape
// hatch) or a permissions.deny without WebFetchDenyRule.
func VerifyReviewSettings(merged map[string]any, instancePath string, sandbox bool, places *ReadPlaces) error {
	return verifyContainedSettings(merged, instancePath, sandbox, nil, places)
}

// VerifyDocumentSettings is VerifyReviewSettings for a staged document
// session: the sandbox is required, its filesystem block must hold the one
// store's write lists, and the skill guard must be present.
func VerifyDocumentSettings(merged map[string]any, instancePath string, store KotoStore, places *ReadPlaces) error {
	return verifyContainedSettings(merged, instancePath, true, &store, places)
}

func verifyContainedSettings(merged map[string]any, instancePath string, sandbox bool, store *KotoStore, places *ReadPlaces) error {
	if !places.usable(sandbox) {
		return errNoReadPlaces
	}
	if err := refuseDisableAllHooks(merged); err != nil {
		return err
	}
	if _, ok := merged["disableAllHooks"]; !ok {
		return fmt.Errorf("review settings check: disableAllHooks must be set to false")
	}
	perms, ok := merged["permissions"].(map[string]any)
	if !ok {
		return fmt.Errorf("review settings check: permissions block missing")
	}
	if mode, _ := perms["defaultMode"].(string); mode != ReviewPermissionMode {
		return fmt.Errorf("review settings check: permissions.defaultMode must be %q, got %q", ReviewPermissionMode, mode)
	}
	if names := withheldSettingsEnvNames(merged); len(names) > 0 {
		return fmt.Errorf("review settings check: the settings env holds variables off the review allowlist: %s", strings.Join(names, ", "))
	}
	if sandbox {
		sb, ok := merged["sandbox"].(map[string]any)
		if !ok {
			return fmt.Errorf("review settings check: sandbox stanza missing from merged settings")
		}
		enabled, _ := sb["enabled"].(bool)
		if !enabled {
			return fmt.Errorf("review settings check: sandbox.enabled is not true")
		}
		network, ok := sb["network"].(map[string]any)
		if !ok {
			return fmt.Errorf("review settings check: sandbox.network missing")
		}
		domains, ok := network["allowedDomains"].([]any)
		if !ok {
			return fmt.Errorf("review settings check: sandbox.network.allowedDomains missing")
		}
		if len(domains) != 0 {
			return fmt.Errorf("review settings check: allowedDomains must be empty (deny-all), got %d entries", len(domains))
		}
		// Fail-open closure: the harness must refuse rather than silently disable
		// the sandbox, and must not permit an unsandboxed escape hatch.
		if fail, _ := sb["failIfUnavailable"].(bool); !fail {
			return fmt.Errorf("review settings check: sandbox.failIfUnavailable must be true")
		}
		if allow, ok := sb["allowUnsandboxedCommands"].(bool); !ok || allow {
			return fmt.Errorf("review settings check: sandbox.allowUnsandboxedCommands must be false")
		}
		// Exactly niwa's block and nothing beside it, so no key that opens the
		// sandbox (excludedCommands, enableWeakerNestedSandbox) can stand in it.
		for key, want := range places.sandboxStanza(instancePath, store) {
			if !sameJSON(sb[key], want) {
				return fmt.Errorf("review settings check: sandbox.%s isn't the one the session was staged with", key)
			}
		}
		for key := range sb {
			if _, ok := noEgressSandboxStanza()[key]; !ok && key != "filesystem" && key != "credentials" {
				return fmt.Errorf("review settings check: sandbox.%s must not be set", key)
			}
		}
		deny, _ := perms["deny"].([]any)
		if !slices.Contains(deny, any(WebFetchDenyRule)) {
			return fmt.Errorf("review settings check: permissions.deny lacks %s", WebFetchDenyRule)
		}
	}
	plugin := ""
	if store != nil {
		if plugin = skillGuardPlugin(merged, instancePath); plugin == "" {
			return fmt.Errorf("review settings check: skill-guard PreToolUse hook (matcher %q) missing", skillGuardMatcher)
		}
	}
	for _, h := range containedHooks(instancePath, sandbox, store, places, plugin) {
		if !hasPreToolUseHook(merged, h.matcher, h.command) {
			return fmt.Errorf("review settings check: %s PreToolUse hook (matcher %q) missing", h.name, h.matcher)
		}
	}
	return nil
}

// preToolUseEntries returns merged["hooks"]["PreToolUse"] as a []any, or nil when
// the hooks block or the PreToolUse array is missing or has the wrong shape.
func preToolUseEntries(merged map[string]any) []any {
	hooks, ok := merged["hooks"].(map[string]any)
	if !ok {
		return nil
	}
	preToolUse, _ := hooks["PreToolUse"].([]any)
	return preToolUse
}

// hasPreToolUseHook walks merged["hooks"]["PreToolUse"] and reports whether some
// entry has the given matcher and a command hook running exactly the given command.
func hasPreToolUseHook(merged map[string]any, matcher, command string) bool {
	return preToolUseHasHook(preToolUseEntries(merged), matcher, command)
}

// preToolUseHasHook reports whether any entry in a PreToolUse array has the given
// matcher and, among its hooks, one holding exactly the keys "type" (equal to
// "command") and "command" (equal to the given string). It is the identity of every
// review hook: the matcher alone isn't enough, since an entry can keep niwa's matcher
// and run something else. Any extra handler key is refused because Claude Code
// honors fields such as async, once, if, and timeout that can keep a hook with the
// right command from blocking. Shared by the apply-time dedupe and the verify-time
// check.
func preToolUseHasHook(preToolUse []any, matcher, command string) bool {
	for _, entry := range preToolUse {
		m, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		if s, _ := m["matcher"].(string); s != matcher {
			continue
		}
		inner, _ := m["hooks"].([]any)
		for _, h := range inner {
			hm, ok := h.(map[string]any)
			if !ok || len(hm) != 2 {
				continue
			}
			typ, _ := hm["type"].(string)
			cmd, _ := hm["command"].(string)
			if typ == "command" && cmd == command {
				return true
			}
		}
	}
	return false
}

// settingsDigestVersion is the manifest format ReviewSettingsDigest writes. A
// recorded digest of any other version is refused rather than compared.
const settingsDigestVersion = 1

// settingsDigestRoots are the instance-relative paths whose content Claude Code
// loads into a session started at the instance root: the .claude tree
// (settings files, skills, agents, commands) and the two instruction files.
// The PR clone (DefaultCloneRelDir) is not among them, so a push alone never
// changes the digest.
var settingsDigestRoots = []string{".claude", "CLAUDE.md", "CLAUDE.local.md"}

// ccWritesDir is the directory under .claude that ReviewSettingsDigest leaves
// out while it is empty.
const ccWritesDir = ".cc-writes"

// digestMaxEntries and digestMaxBytes bound ReviewSettingsDigest's walk, so a
// tree an agent filled with files can't stall a watch pass. Going over either
// is an error, which a continuation treats as a refusal. They are variables
// only so tests can lower them.
var (
	digestMaxEntries       = 20000
	digestMaxBytes   int64 = 256 << 20
)

// settingsManifest is the decoded form of a settings digest: one entry per
// instance-relative path (forward slashes).
type settingsManifest struct {
	V int               `json:"v"`
	F map[string]string `json:"f"`
}

// ReviewSettingsDigest returns a digest of everything under the review
// instance's root that Claude Code loads into the session: the .claude tree,
// CLAUDE.md and CLAUDE.local.md. A root that is absent gets no entry.
//
// The digest is a manifest rather than a single hash, serialized as compact
// JSON {"v":1,"f":{"<rel>":"<entry>"}}, so a continuation that finds a change
// can name the paths that changed (ReviewSettingsDigestChanges). It carries
// paths and hashes only, never content. The entries are:
//
//   - a directory: "d";
//   - a regular file: "f:" + sha256 of its content, read through a no-follow,
//     non-blocking open and checked to be regular after opening;
//   - a symlink: "l:" + sha256 of its link text, plus "+f:" + sha256 of the
//     target's content when the link resolves to a regular file inside the
//     instance. A link is never descended or read outside the instance, so a
//     link pointing elsewhere changes the digest only when its text changes. A
//     link to a directory is recorded by its text alone;
//   - anything else (a FIFO, a socket, a device): "o:" + its type. It is never
//     opened, so a FIFO can't hang the walk.
//
// A .claude that is itself a symlink gets a link entry and isn't descended.
//
// One path is left out while it is an empty directory: .claude/.cc-writes,
// which Claude Code (seen on 2.1.346) creates, mode 0700 and empty, the first
// time a sandboxed Bash command runs in the session. An empty directory holds
// nothing Claude Code can load, and counting it would refuse every
// continuation after the first wake that ran a command. Anything inside it,
// or the path as a file or a link, is digested as usual.
func ReviewSettingsDigest(instancePath string) (string, error) {
	realRoot, err := filepath.EvalSymlinks(instancePath)
	if err != nil {
		return "", fmt.Errorf("settings digest: resolving the instance: %w", err)
	}
	d := &digestWalk{inst: instancePath, realRoot: realRoot, entries: map[string]string{}}
	for _, name := range settingsDigestRoots {
		p := filepath.Join(instancePath, name)
		fi, err := os.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("settings digest: %w", err)
		}
		if name == ".claude" && fi.IsDir() {
			// WalkDir reports symlinks as links and never follows them.
			err = filepath.WalkDir(p, func(path string, de fs.DirEntry, werr error) error {
				if werr != nil {
					return werr
				}
				if de.IsDir() && path == filepath.Join(p, ccWritesDir) {
					if ents, err := os.ReadDir(path); err == nil && len(ents) == 0 {
						return filepath.SkipDir
					}
				}
				return d.add(path, de.Type())
			})
		} else {
			err = d.add(p, fi.Mode().Type())
		}
		if err != nil {
			return "", fmt.Errorf("settings digest: %w", err)
		}
	}
	out, err := json.Marshal(settingsManifest{V: settingsDigestVersion, F: d.entries})
	if err != nil {
		return "", fmt.Errorf("settings digest: encoding: %w", err)
	}
	return string(out), nil
}

// digestWalk accumulates ReviewSettingsDigest's entries and its bounds.
type digestWalk struct {
	inst, realRoot string
	entries        map[string]string
	hashed         int64
}

func (d *digestWalk) add(path string, typ fs.FileMode) error {
	if len(d.entries) >= digestMaxEntries {
		return fmt.Errorf("the review instance holds more than %d entries to digest", digestMaxEntries)
	}
	rel, err := filepath.Rel(d.inst, path)
	if err != nil {
		return err
	}
	var entry string
	switch {
	case typ.IsDir():
		entry = "d"
	case typ.IsRegular():
		sum, err := d.hashFile(path)
		if err != nil {
			return err
		}
		entry = "f:" + sum
	case typ&fs.ModeSymlink != 0:
		entry, err = d.linkEntry(path)
		if err != nil {
			return err
		}
	default:
		entry = "o:" + typ.String()
	}
	d.entries[filepath.ToSlash(rel)] = entry
	return nil
}

// hashFile hashes a regular file's content. The open neither follows a
// symlink nor blocks (a FIFO swapped in after the walk's Lstat opens without
// waiting for a writer), and the fstat after it refuses anything that isn't a
// regular file by then.
func (d *digestWalk) hashFile(path string) (string, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", path)
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, digestMaxBytes-d.hashed+1))
	d.hashed += n
	if err != nil {
		return "", err
	}
	if d.hashed > digestMaxBytes {
		return "", fmt.Errorf("the review instance holds more than %d bytes to digest", digestMaxBytes)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// linkEntry records a symlink by its link text and, when it resolves to a
// regular file inside the instance, by that file's content too: an edit to a
// file a skill links to changes what the session loads.
func (d *digestWalk) linkEntry(path string) (string, error) {
	target, err := os.Readlink(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(target))
	entry := "l:" + hex.EncodeToString(sum[:])
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		// A dangling or looping link loads nothing, so its text is all there is.
		return entry, nil
	}
	// withinDir compares at a separator, so /inst-other is not inside /inst.
	if !withinDir(resolved, d.realRoot) {
		return entry, nil
	}
	fi, err := os.Lstat(resolved)
	if err != nil || !fi.Mode().IsRegular() {
		return entry, nil
	}
	content, err := d.hashFile(resolved)
	if err != nil {
		return "", err
	}
	return entry + "+f:" + content, nil
}

// ReviewSettingsDigestChanges compares a recorded ReviewSettingsDigest with a
// current one and returns the instance-relative paths that were added,
// removed or changed, sorted. An empty or unreadable recorded digest is an
// error, never "no changes": a review whose digest is missing must not be
// woken as if nothing had changed.
func ReviewSettingsDigestChanges(recorded, current string) ([]string, error) {
	if recorded == "" {
		return nil, errors.New("no settings digest was recorded for the review")
	}
	rec, err := parseSettingsManifest(recorded)
	if err != nil {
		return nil, fmt.Errorf("the recorded settings digest %w", err)
	}
	cur, err := parseSettingsManifest(current)
	if err != nil {
		return nil, fmt.Errorf("the current settings digest %w", err)
	}
	var changed []string
	for p, e := range rec.F {
		if ce, ok := cur.F[p]; !ok || ce != e {
			changed = append(changed, p)
		}
	}
	for p := range cur.F {
		if _, ok := rec.F[p]; !ok {
			changed = append(changed, p)
		}
	}
	sort.Strings(changed)
	return changed, nil
}

// ReviewSettingsDigestKeepsFile reports whether the instance-relative path rel
// (forward slashes) was a regular file when the recorded digest was taken and
// still is the same file, byte for byte, in the current one: both manifests
// hold an "f:" entry for rel and the two entries are equal. A path either
// digest lacks, one recorded as a link, a directory or anything else, and a
// changed hash all report false. An empty or unreadable digest is an error,
// as in ReviewSettingsDigestChanges.
//
// A continuation uses it to tell a .claude/settings.local.json niwa wrote
// while provisioning the review instance (the plugin pre-warm, which runs
// before the stage takes its digest) from one written since.
func ReviewSettingsDigestKeepsFile(recorded, current, rel string) (bool, error) {
	if recorded == "" {
		return false, errors.New("no settings digest was recorded for the review")
	}
	rec, err := parseSettingsManifest(recorded)
	if err != nil {
		return false, fmt.Errorf("the recorded settings digest %w", err)
	}
	cur, err := parseSettingsManifest(current)
	if err != nil {
		return false, fmt.Errorf("the current settings digest %w", err)
	}
	re, ok := rec.F[rel]
	if !ok || !strings.HasPrefix(re, "f:") {
		return false, nil
	}
	return cur.F[rel] == re, nil
}

// ReviewSettingsDigestEditedFiles returns the instance-relative paths (forward
// slashes) that are a regular file in both digests with different content,
// sorted. A path that was added, removed, or turned into or from a link or a
// directory isn't one. An empty or unreadable digest is an error, as in
// ReviewSettingsDigestChanges.
func ReviewSettingsDigestEditedFiles(recorded, current string) ([]string, error) {
	changed, err := ReviewSettingsDigestChanges(recorded, current)
	if err != nil {
		return nil, err
	}
	rec, err := parseSettingsManifest(recorded)
	if err != nil {
		return nil, fmt.Errorf("the recorded settings digest %w", err)
	}
	cur, err := parseSettingsManifest(current)
	if err != nil {
		return nil, fmt.Errorf("the current settings digest %w", err)
	}
	var edited []string
	for _, p := range changed {
		if strings.HasPrefix(rec.F[p], "f:") && strings.HasPrefix(cur.F[p], "f:") {
			edited = append(edited, p)
		}
	}
	return edited, nil
}

// ReviewSettingsDigestNewPaths returns the instance-relative paths (forward
// slashes) the current digest holds that aren't an edit to a regular file the
// recorded one held: a path added since, or one turned into or from a link or
// a directory, sorted. These are what niwa watch discard keeps a review for;
// an edited file and a removed path aren't. An empty or unreadable digest is
// an error, as in ReviewSettingsDigestChanges.
func ReviewSettingsDigestNewPaths(recorded, current string) ([]string, error) {
	changed, err := ReviewSettingsDigestChanges(recorded, current)
	if err != nil {
		return nil, err
	}
	rec, err := parseSettingsManifest(recorded)
	if err != nil {
		return nil, fmt.Errorf("the recorded settings digest %w", err)
	}
	cur, err := parseSettingsManifest(current)
	if err != nil {
		return nil, fmt.Errorf("the current settings digest %w", err)
	}
	var out []string
	for _, p := range changed {
		ce, ok := cur.F[p]
		if !ok {
			continue
		}
		if strings.HasPrefix(rec.F[p], "f:") && strings.HasPrefix(ce, "f:") {
			continue
		}
		out = append(out, p)
	}
	return out, nil
}

func parseSettingsManifest(s string) (settingsManifest, error) {
	var m settingsManifest
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		return m, errors.New("can't be read")
	}
	if m.V != settingsDigestVersion || m.F == nil {
		return m, errors.New("has an unknown format")
	}
	return m, nil
}

// harmlessSavedOptions lists the saved option names a continuation lets
// through unchecked, mapped to whether the option takes a value. A name is
// added here only from a live run's record of what Claude Code saves for a
// review stage, never on a guess: an option on this list is re-applied by
// every wake without anyone looking at it. --strict-mcp-config and --settings
// are not on it; CheckReviewSavedOptions checks them.
//
// --model is the review's main-loop model, which the stage passes when the
// machine's dispatch_model names one. It takes a value, so the value is never
// read as an option name. The record behind it is the one Claude Code keeps
// for a background job launched with --model, which saves the option and its
// value as two elements; a review stage is launched the same way. A recorded
// review-stage launch with --model is still owed (#673). Re-applying it keeps
// a continued review on the model it started with and widens nothing the
// review may do.
var harmlessSavedOptions = map[string]bool{
	"--name":  true,
	"--model": true,
}

// savedOptionNamePattern is the shape of an option name the checker will
// name in a refusal. Anything else is refused without being printed, since it
// could be a value (a stray settings document, say).
var savedOptionNamePattern = regexp.MustCompile(`^--[a-z0-9-]+$`)

// SavedOptionsError is CheckReviewSavedOptions' refusal. Flag names the
// offending option (empty when the element wasn't a well-formed option name);
// Why says what is wrong with it. Neither ever holds an option's value: the
// --settings document carries environment values.
type SavedOptionsError struct {
	Flag string
	Why  string
}

func (e *SavedOptionsError) Error() string {
	if e.Flag == "" {
		return "saved options: " + e.Why
	}
	return "saved option " + e.Flag + ": " + e.Why
}

// CheckReviewSavedOptions checks the option argv Claude Code saved for a
// review session (its job state's respawnFlags), which a flagless wake
// re-applies. Because the wake carries no flags of its own, these saved
// options are the flag layer of the review's containment, and anything the
// stage didn't put there must not ride along.
//
// It accepts the harmless names (harmlessSavedOptions), --strict-mcp-config
// with no value (required when sandbox is true), and one --settings whose
// value is a JSON object holding an "env" object and, with the sandbox, exactly
// ReviewLaunchSettings' block for the instance and its recorded read places. A
// sandboxed review must carry that --settings: without it a wake would lose
// the launch's read lists. Reviews staged before the block existed are refused
// here and stay deferred until dismissed. Both "--x v" and
// "--x=v" are parsed. The options must also set ReviewPermissionMode exactly
// once (CheckSessionPermissionMode), so saved options
// that don't are refused. Everything else is refused: --mcp-config, --setting-sources, --add-dir, --plugin-dir, any
// --dangerously-* name, unknown flags, and positional elements.
func CheckReviewSavedOptions(opts []string, instancePath string, sandbox bool, places *ReadPlaces) error {
	if !places.usable(sandbox) {
		return errNoReadPlaces
	}
	sawStrict, sawSettings := false, false
	for i := 0; i < len(opts); i++ {
		name, value, joined := strings.Cut(opts[i], "=")
		if !savedOptionNamePattern.MatchString(name) {
			return &SavedOptionsError{Why: fmt.Sprintf("element %d is an unrecognized option", i+1)}
		}
		if name == "--strict-mcp-config" {
			if joined {
				return &SavedOptionsError{Flag: name, Why: "takes no value but was saved with one"}
			}
			sawStrict = true
			continue
		}
		takesValue, harmless := harmlessSavedOptions[name]
		if name == permissionModeFlag {
			// CheckSessionPermissionMode judges it below, value and count.
			takesValue, harmless = true, true
		}
		if name == "--settings" {
			if sawSettings {
				return &SavedOptionsError{Flag: name, Why: "was saved more than once"}
			}
			sawSettings, takesValue = true, true
		} else if !harmless {
			return &SavedOptionsError{Flag: name, Why: "isn't an option a review stage saves, and a wake would re-apply it"}
		}
		if !takesValue {
			if joined {
				return &SavedOptionsError{Flag: name, Why: "takes no value but was saved with one"}
			}
			continue
		}
		if !joined {
			if i+1 >= len(opts) {
				return &SavedOptionsError{Flag: name, Why: "was saved without its value"}
			}
			i++
			value = opts[i]
		}
		// A value starting with a dash could be read as an option by Claude
		// Code's own parser, so what this loop skipped as a value might be
		// re-applied as a flag.
		if strings.HasPrefix(value, "-") {
			return &SavedOptionsError{Flag: name, Why: "was saved with a value that starts with a dash"}
		}
		if name == "--settings" {
			if why := checkSavedSettingsDoc(value, sandbox, instancePath, nil, places); why != "" {
				return &SavedOptionsError{Flag: name, Why: why}
			}
		}
	}
	if sandbox && !sawStrict {
		return &SavedOptionsError{Flag: "--strict-mcp-config", Why: "is missing, and a sandboxed review needs it to keep MCP servers from loading"}
	}
	if sandbox && !sawSettings {
		return &SavedOptionsError{Flag: "--settings", Why: "is missing, and a sandboxed review needs it to carry the sandbox block"}
	}
	return CheckSessionPermissionMode(opts)
}

// checkSavedSettingsDoc returns why a saved --settings value is refused, or
// "" when it is a JSON object holding an "env" object and, beside it, nothing
// but the sandbox block the session was staged with (ReviewLaunchSettings).
// The block must be there when required is true; it only narrows, so one is
// accepted without. The reason never quotes the document. Decoding into a map
// keeps key matching exact (a struct would match "ENV" or "Env" too).
func checkSavedSettingsDoc(value string, required bool, instancePath string, store *KotoStore, places *ReadPlaces) string {
	var doc map[string]any
	if err := json.Unmarshal([]byte(value), &doc); err != nil || doc == nil {
		return "its value isn't a JSON object"
	}
	if _, ok := doc["env"].(map[string]any); !ok {
		return "its value must hold env, a JSON object"
	}
	block, has := doc["sandbox"]
	want := ReviewLaunchSettings(instancePath, len(places.Closed) > 0, store, places)
	if required && !has || has && !sameJSON(block, want["sandbox"]) {
		return "its sandbox key isn't the one niwa launches the session with"
	}
	delete(doc, "sandbox")
	if len(doc) != 1 {
		return "its value must hold env and the sandbox key niwa passes and nothing else"
	}
	return ""
}

// ReviewLaunchSettings returns the keys a session's --settings document
// carries beyond env: with the sandbox, its whole block
// (ReadPlaces.sandboxStanza) with network.strictAllowlist set to true, so
// Claude Code refuses a request to a host off the allowlist instead of asking
// about it (a background session has nobody to answer). It returns nil without
// the sandbox. store is a document session's, nil for a review.
func ReviewLaunchSettings(instancePath string, sandbox bool, store *KotoStore, places *ReadPlaces) map[string]any {
	if !sandbox || places == nil {
		return nil
	}
	stanza := places.sandboxStanza(instancePath, store)
	stanza["network"].(map[string]any)["strictAllowlist"] = true
	return map[string]any{"sandbox": stanza}
}

// CheckLaunchSettings checks the --settings document in a sandboxed session's
// options, as a launch passes them or a job saved them: there once, and
// exactly the one ReviewLaunchSettings gives beside env.
func CheckLaunchSettings(opts []string, instancePath string, store *KotoStore, places *ReadPlaces) error {
	if !places.usable(true) {
		return errNoReadPlaces
	}
	seen := 0
	for i := 0; i < len(opts); i++ {
		name, value, joined := strings.Cut(opts[i], "=")
		if name != "--settings" {
			continue
		}
		seen++
		if !joined && i+1 < len(opts) {
			i++
			value = opts[i]
		}
		if why := checkSavedSettingsDoc(value, true, instancePath, store, places); why != "" {
			return &SavedOptionsError{Flag: "--settings", Why: why}
		}
	}
	if seen != 1 {
		return &SavedOptionsError{Flag: "--settings", Why: "must be there exactly once to carry the sandbox block"}
	}
	return nil
}
