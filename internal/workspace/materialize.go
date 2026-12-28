package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/envformat"
	"github.com/tsukumogami/niwa/internal/gitexclude"
	"github.com/tsukumogami/niwa/internal/keyreport"
	"github.com/tsukumogami/niwa/internal/secret/reveal"
	"github.com/tsukumogami/niwa/internal/shownurl"
)

// secretFileMode is the permission bits used for any file that may
// contain resolved secret material. The materializers write every
// file with this mode unconditionally so non-vault configs also get
// the tighter permissions (this fixes a pre-existing 0o644 bug where
// env and settings files were world-readable).
const secretFileMode os.FileMode = 0o600

// maybeSecretString returns the plaintext string of m, revealing
// the secret bytes when m carries a resolved Secret. This is the
// materializer counterpart to MaybeSecret.String (which redacts
// secrets to "***"); it is used inside the write path where the
// plaintext must reach the destination file, and by
// instancePermissionsPosture, which compares the value against fixed
// literals and returns only those.
//
// Callers must not retain the returned string past the short-lived
// operation that needs plaintext: it carries a copy of the underlying
// buffer from reveal.UnsafeReveal.
func maybeSecretString(m config.MaybeSecret) string {
	if m.IsSecret() {
		return string(reveal.UnsafeReveal(m.Secret))
	}
	return m.Plain
}

// injectLocalInfix ensures the given filename contains ".local". If
// the filename already contains ".local" (as a substring of the
// basename), it is returned unchanged; otherwise localRename is used
// to insert ".local" before the extension. This enforces the
// invariant that every materialized file matches the *.local*
// gitignore pattern, even when the user-written destination path did
// not include the infix.
func injectLocalInfix(filename string) string {
	if strings.Contains(filename, ".local") {
		return filename
	}
	return localRename(filename)
}

// DiscoveredEnv holds auto-discovered env file paths at workspace and repo
// levels. These are used as fallbacks when no explicit [env].files are
// configured.
type DiscoveredEnv struct {
	WorkspaceFile string            // auto-discovered workspace.env path (empty if none)
	RepoFiles     map[string]string // repoName -> auto-discovered env file path
}

// MaterializeContext holds the state needed by materializers when installing
// configuration into a repository directory.
type MaterializeContext struct {
	// HookNiwa is the link the written hooks run niwa by and NIWA_BIN names, in
	// an instance a program prepared (HookNiwaLink). Empty in any other: niwa is
	// looked for on the PATH, then at the running executable.
	HookNiwa string

	Config         *config.WorkspaceConfig
	Effective      EffectiveConfig
	RepoName       string
	RepoDir        string
	ConfigDir      string
	InstalledHooks map[string][]InstalledHookEntry // event -> installed hook entries, populated by hooks materializer
	DiscoveredEnv  *DiscoveredEnv                  // auto-discovered env files, may be nil
	RepoIndex      map[string]string               // repo name -> on-disk path, for marketplace resolution

	// ReviewEnv is set when the instance is one niwa watch stages a review in.
	// Env resolution then yields only config.ReviewInstanceEnvAllowlist names
	// (reviewEnvKeep), a promote of any other name is skipped before it is
	// looked up, so it can't trip strict mode, and EnvMaterializer writes no
	// env-output file at all.
	ReviewEnv bool

	// Context is the run's context, which the settings document's release
	// lookup for a github marketplace runs under. It also says whether an
	// error may hold what git printed (childoutput.Apart). nil reads as
	// context.Background().
	Context context.Context

	// AllowPlaintextSecrets, when true, downgrades every .env.example pre-pass
	// fail to warn for this run. Populated from Applier.AllowPlaintextSecrets
	// via apply.go. Each downgrade emits a per-key audit diagnostic.
	AllowPlaintextSecrets bool

	// GlobalEnvExamplePolicy is the resolved personal/global .env.example
	// failure policy for the active workspace (the flattened GlobalOverride
	// EnvExamplePolicy). It is the broadest category rung consulted by
	// EffectiveEnvExamplePolicy in the pre-pass. nil means no global rung is
	// configured (the resolver treats nil as "skip this rung").
	GlobalEnvExamplePolicy *config.EnvExamplePolicy

	// GlobalEnvOutput is the resolved personal/global secret-output target
	// declaration (the flattened GlobalOverride EnvOutput). It is the broadest
	// rung consulted by EffectiveEnvOutput. Empty means no global rung is set.
	GlobalEnvOutput config.OutputTargets

	// EnvOutputs accumulates the ignore patterns (gitexclude.Pattern) of the
	// secret-output targets the EnvMaterializer wrote, so the apply/worktree caller can pass
	// them to gitexclude.EnsureRepoExclude as ignore coverage for any custom
	// target name not matched by the base "*.local*" pattern.
	EnvOutputs []string

	// PrewarmDeclared is set by RootSettingsMaterializer to the plugins and
	// marketplaces of the document it built, from memory rather than from the
	// file it wrote, so an apply can tell what its plugin pre-warm writes
	// without trusting anything in the instance (see prewarmDeclarations).
	PrewarmDeclared map[string]any

	// SourceTuples, when non-nil, is populated by materializers with
	// the per-file list of SourceEntry tuples describing which inputs
	// contributed bytes to each written file. apply.go wires a shared
	// map across the materializer loop and consumes it after all
	// materializers run to compute ManagedFile.SourceFingerprint.
	// Materializers must not mutate entries already present for a
	// key; tests relying on map identity pass a nil map explicitly.
	SourceTuples map[string][]SourceEntry

	// EnvExampleVars holds key-value pairs loaded from .env.example during the
	// pre-pass. Nil when the feature is disabled, file is absent, or pre-pass
	// failed. ResolveEnvVars seeds vars from this before other layers so
	// .env.example is the lowest-priority source.
	EnvExampleVars map[string]string
	// EnvExampleSources holds the SourceEntry tuples for the .env.example layer,
	// parallel to EnvExampleVars. Populated when EnvExampleVars is set.
	EnvExampleSources []SourceEntry

	// Stderr, if non-nil, receives diagnostic warnings emitted during
	// materialization. When nil, warnings fall back to os.Stderr.
	// apply.go wires a.Reporter.Writer() so warnings clear the spinner
	// before printing.
	Stderr io.Writer

	// WorktreeDelegation carries the apply-time worktree-integration decision
	// (probe result + niwa absolute path), computed ONCE per apply and threaded
	// to the instance root's RootSettingsMaterializer and every repo's
	// SettingsMaterializer. nil installs neither hook nor deny.
	// See WorktreeDelegation for the supported/unsupported branch contract.
	WorktreeDelegation *WorktreeDelegation

	// InheritedEnv, when non-nil, is the clone's already-materialized env used
	// to resolve [claude.env] promoted keys on the worktree path. The worktree
	// apply does not re-resolve secrets (see ApplyToWorktree); it inherits the
	// instance clone's env output. When this is set, resolveClaudeEnvVars looks
	// promoted keys up here instead of calling ResolveEnvVars, so a promoted key
	// whose value was sourced from vault or the machine-identity sync — and is
	// therefore absent from the static config the worktree path sees — is still
	// found. A non-nil but empty map means "worktree path, no inherited env",
	// which is distinct from nil ("instance path, resolve from config").
	InheritedEnv map[string]string

	// Keys collects the declared keys this repo's materialization could not
	// supply, for the command surface to render once the run returns. A nil
	// collector disables collection, so a call site that was never wired with
	// one needs no guard.
	Keys *keyreport.Collector

	// SessionEnv is the workspace's resolved [session.env] values, the
	// agent-neutral half of what a session runs with. It is resolved once per
	// apply (SessionEnvVars) and threaded here rather than re-resolved per
	// materializer, so every agent's delivery is generated from the same map:
	// two resolutions could disagree, and a workspace where the two agents'
	// sessions carry different values for one declared variable is the exact
	// asymmetry the neutral declaration exists to remove.
	SessionEnv map[string]string

	// SessionEnvSources is the provenance of the inputs SessionEnv was
	// resolved from, rolled into the settings document's fingerprint so a
	// rotation upstream of a neutral variable still invalidates it.
	SessionEnvSources []SourceEntry

	// UnresolvedEnv is the per-repo set of env keys carrying an Unresolved
	// mark, keyed by variable name. ResolveEnvVars populates it from the marks
	// on the effective env tables; the EnvMaterializer writes a record for each
	// entry in place of the assignment it omits, and the promote branch reads it
	// to tell an omitted key from a genuinely misconfigured one.
	UnresolvedEnv map[string]unresolvedEnvKey

	// InheritedUnresolved is the worktree-path counterpart to UnresolvedEnv.
	// That path never re-resolves secrets, so no mark is in memory for it; the
	// set is recovered instead from the records in the clone's
	// already-materialized env file. Records recovered that way are untrusted
	// input — a repository can write its own env file — and are revalidated by
	// envformat.ParseRecord before they land here.
	InheritedUnresolved map[string]unresolvedEnvKey

	// StrictSecrets is the run's resolved strictness. Only the promote branch
	// reads it: promotion is the one enforcement point that runs per-repo,
	// after the applier's post-merge gate has already let the run through.
	// The worktree path never sets it (see repoMaterializeInputs).
	StrictSecrets bool

	// writes logs what this writes at the instance level when a retry is
	// running. It is nil for every other command, and for what is written into
	// a repository, whose directory a failed retry clears instead.
	writes *retryWrites
}

// unresolvedEnvKey is one omitted env key: the record written into the
// generated file, plus the table it was declared in when that is known. Scope
// is empty for a record recovered from a file, which carries no table name.
type unresolvedEnvKey struct {
	Scope  string
	Record envformat.Record
}

// recordSources appends the given SourceEntry slice to the context's
// SourceTuples map keyed by path. It is a no-op when the map is nil
// (tests that exercise a materializer in isolation commonly leave it
// nil because they only care about file contents). Splitting the
// append from the call site keeps each materializer free of nil checks.
func (c *MaterializeContext) recordSources(path string, sources []SourceEntry) {
	if c == nil || c.SourceTuples == nil || len(sources) == 0 {
		return
	}
	// Copy so callers can reuse their slice after calling
	// recordSources; the materializer pipeline holds these values
	// until state is written.
	entries := make([]SourceEntry, len(sources))
	copy(entries, sources)
	c.SourceTuples[path] = append(c.SourceTuples[path], entries...)
}

// InstalledHookEntry holds the installed paths for a single hook entry,
// preserving the optional matcher from the source HookEntry.
type InstalledHookEntry struct {
	Matcher string
	Paths   []string
}

// Materializer is the interface for components that install workspace
// configuration artifacts into a repository directory.
type Materializer interface {
	Name() string
	Materialize(ctx *MaterializeContext) ([]string, error)
}

// HooksMaterializer installs hook scripts from the config directory into a
// repository's .claude/hooks/ directory structure. It reads the merged hooks
// from EffectiveConfig and copies each script file to the target location.
type HooksMaterializer struct{}

// Name returns the materializer identifier.
func (h *HooksMaterializer) Name() string {
	return "hooks"
}

// Materialize copies hook scripts into {repoDir}/.claude/hooks/{event}/ and
// sets them executable. It populates ctx.InstalledHooks with the mapping of
// event names to installed script paths and returns the list of all written
// file paths.
func (h *HooksMaterializer) Materialize(ctx *MaterializeContext) ([]string, error) {
	hooks := ctx.Effective.Claude.Hooks
	if len(hooks) == 0 {
		return nil, nil
	}

	installed := make(map[string][]InstalledHookEntry, len(hooks))
	var written []string

	for event, entries := range hooks {
		for _, entry := range entries {
			var installedPaths []string
			for _, scriptPath := range entry.Scripts {
				var src string
				if filepath.IsAbs(scriptPath) {
					// Absolute paths originate from global config hooks; they are
					// pre-validated by ParseGlobalConfigOverride and resolved in
					// MergeGlobalOverride so no containment check is needed.
					src = scriptPath
				} else {
					src = filepath.Join(ctx.ConfigDir, scriptPath)
					if err := checkContainment(src, ctx.ConfigDir); err != nil {
						return nil, fmt.Errorf("hook script %q: %w", scriptPath, err)
					}
				}

				// The repo's own project .claude, not Claude Code's config
				// directory, so CLAUDE_CONFIG_DIR doesn't apply.
				targetDir := filepath.Join(ctx.RepoDir, ".claude", "hooks", event)
				target := filepath.Join(targetDir, localRename(filepath.Base(scriptPath)))

				if err := os.MkdirAll(targetDir, 0o755); err != nil {
					return nil, fmt.Errorf("creating hooks directory %s: %w", targetDir, err)
				}

				data, err := os.ReadFile(src)
				if err != nil {
					return nil, fmt.Errorf("reading hook script %s: %w", src, err)
				}

				if err := os.WriteFile(target, data, 0o644); err != nil {
					return nil, fmt.Errorf("writing hook script %s: %w", target, err)
				}

				if err := os.Chmod(target, 0o755); err != nil {
					return nil, fmt.Errorf("setting executable permission on %s: %w", target, err)
				}

				// Record the hook-script source bytes so fingerprinting
				// treats an upstream script edit as a rotation rather
				// than local drift.
				sum := sha256.Sum256(data)
				ctx.recordSources(target, []SourceEntry{{
					Kind:         SourceKindPlaintext,
					SourceID:     scriptPath,
					VersionToken: "sha256:" + hex.EncodeToString(sum[:]),
				}})

				installedPaths = append(installedPaths, target)
				written = append(written, target)
			}
			installed[event] = append(installed[event], InstalledHookEntry{
				Matcher: entry.Matcher,
				Paths:   installedPaths,
			})
		}
	}

	ctx.InstalledHooks = installed
	return written, nil
}

// errUnknownPosture reports a permissions value that is neither "bypass" nor
// "ask". It carries no copy of the rejected value on purpose: the caller may
// hold a secret-backed value, and only buildSettingsDoc, which still has the
// MaybeSecret, can tell whether quoting it is safe. buildSettingsDoc splices
// this text into its own message as the list of accepted values, so keep it
// phrased that way.
var errUnknownPosture = errors.New(`want "` + postureBypass + `" or "` + postureAsk + `"`)

// claudeDefaultMode translates a niwa permission posture into the
// permissions.defaultMode value written into a generated Claude Code settings
// document. write reports whether the key is written at all.
//
// "bypass" writes nothing. Claude Code 2.1.257 and later ignores
// bypassPermissions from project scope and falls back to "default", which
// overrides the developer's own mode, so writing it grants nothing and costs
// the developer their setting. The posture still reaches Claude workers that
// niwa dispatch launches: DerivePermissionMode in internal/launchplan reads it from
// the instance state and passes --permission-mode bypassPermissions unless the
// operator gave a mode of their own.
//
// "ask" writes "default", a mode Claude Code honors from project scope. The
// old "askPermissions" was never a valid mode, and Claude Code threw out the
// whole file over it, taking the hooks, deny rules, and plugins with it.
//
// Any other value is an error, and the error never contains the value.
// instancePermissionsPosture relies on this rejection: because an invalid
// value fails the pipeline here, an empty recorded posture means undeclared.
// Both switch on the same postureBypass/postureAsk constants; a new posture
// needs a case in each.
func claudeDefaultMode(posture string) (mode string, write bool, err error) {
	switch posture {
	case postureBypass:
		return "", false, nil
	case postureAsk:
		return "default", true, nil
	default:
		return "", false, errUnknownPosture
	}
}

// settingValueError formats a rejected Claude settings value without leaking
// secret material. A plain value is quoted so a typo is easy to spot. A
// vault-backed value is described by its config key and the secret's origin
// instead: the resolved plaintext must never reach an error string, because
// the pipeline's secret redactor doesn't scrub plain fmt.Errorf text.
//
// The message names the key but not a table. buildSettingsDoc sees the merged
// settings, so it can't tell whether the value came from [claude.settings],
// [instance.claude.settings], a repo's table, or the personal overlay.
func settingValueError(problem, key string, v config.MaybeSecret, want string) error {
	if v.IsSecret() {
		o := v.Secret.Origin()
		return fmt.Errorf("%s for claude settings key %s (secret-backed: provider %q, key %q): %s", problem, key, o.ProviderName, o.Key, want)
	}
	return fmt.Errorf("%s %q for claude settings key %s: %s", problem, v.Plain, key, want)
}

// hookEventMapping translates snake_case hook event names used in niwa config
// to PascalCase event names expected by Claude Code settings.
var hookEventMapping = map[string]string{
	"pre_tool_use":  "PreToolUse",
	"post_tool_use": "PostToolUse",
	"stop":          "Stop",
	"notification":  "Notification",
}

// Worktree-delegation event and tool names used in the per-repo
// settings.local.json. These ride the existing snake->Pascal hook event
// pipeline (the names are already Pascal-cased here, so snakeToPascal is a
// no-op for them) and the new permissions.deny capability.
const (
	// worktreeCreateEvent / worktreeRemoveEvent are the Claude Code hook event
	// names installed when the harness supports per-repo worktree hooks. Both
	// run an absolute-path "niwa worktree from-hook" command directly (no shim).
	worktreeCreateEvent = "WorktreeCreate"
	worktreeRemoveEvent = "WorktreeRemove"

	// subagentStopEvent runs the same from-hook command when a subagent
	// finishes. SubagentStopTimeoutSeconds bounds its teardown (the
	// worktree's verdict and the branch proof, 30 seconds each at most, then
	// a few git commands and a `git worktree remove`) well under Claude
	// Code's 600-second default; a timed-out hook is a non-blocking error,
	// but one cut off part way leaves the worktree half removed.
	subagentStopEvent          = "SubagentStop"
	SubagentStopTimeoutSeconds = 90

	// worktreeFromHookCommandSuffix is the niwa subcommand the hook invokes.
	// guardedNiwaHookCommand composes the full command from it; see that
	// function for the PATH-first shape.
	worktreeFromHookCommandSuffix = "worktree from-hook"

	// worktreeGuardCommandSuffix, worktreeGuardMatcher and
	// worktreeGuardTimeoutSeconds describe the root-scope PreToolUse guard.
	worktreeGuardCommandSuffix  = "worktree guard"
	worktreeGuardMatcher        = "EnterWorktree|Bash"
	worktreeGuardTimeoutSeconds = 5

	// rootContextCommandSuffix, rootContextMatcher and rootContextTimeoutSeconds
	// describe the instance root's SessionStart context hook. The matcher
	// names every SessionStart source that starts or restarts a session's
	// context.
	rootContextCommandSuffix  = "instance context"
	rootContextMatcher        = "startup|resume|clear|compact"
	rootContextTimeoutSeconds = 10

	// denyEnterWorktree / denyExitWorktree are the Claude Code tool names denied
	// when the harness does NOT support the worktree hooks. Denying these steers
	// agents to `niwa worktree create` instead of a competing bare checkout.
	denyEnterWorktree = "EnterWorktree"
	denyExitWorktree  = "ExitWorktree"
)

// WorktreeDelegation carries the apply-time decision for the worktree
// integration, computed once per apply (not per repo) and written into every
// settings document a session can be launched under: each repo's, the
// instance root's, and (through RootMaterializeOptions) the workspace root's.
// Hook and deny are MUTUALLY EXCLUSIVE: when
// Supported is true the materializer writes the WorktreeCreate/WorktreeRemove
// hook entries; when false it writes permissions.deny instead. The zero value
// (nil pointer on the context) installs neither, leaving settings unchanged.
type WorktreeDelegation struct {
	// Supported is the harness probe result (SupportsWorktreeHooks). true =>
	// write hooks; false => write permissions.deny.
	Supported bool
	// NiwaPath is the absolute path of the running niwa binary
	// (os.Executable()). It is the FALLBACK arm of the emitted hook command,
	// used only when `niwa` is not on the hook subprocess's PATH; see
	// guardedNiwaHookCommand. Required when Supported is true.
	NiwaPath string
	// NamedNiwa is true in an instance a program prepared: NiwaPath is then the
	// link to the niwa the program named, which the hooks run first
	// (namedNiwaHookCommand).
	NamedNiwa bool
}

// niwaBinEnv names the settings variable that carries niwa's own path to
// hooks (BuildSettingsConfig.NiwaBin).
const niwaBinEnv = "NIWA_BIN"

// NiwaBinEnv is niwaBinEnv, for the review settings check in internal/watch,
// which keeps it in a review instance's settings env.
const NiwaBinEnv = niwaBinEnv

// worktreeFromHookCommand returns the hook command string Claude invokes for
// the per-repo WorktreeCreate/WorktreeRemove hooks.
func worktreeFromHookCommand(niwaPath string) string {
	return guardedNiwaHookCommand(niwaPath, worktreeFromHookCommandSuffix)
}

// guardedNiwaHookCommand builds the hook command niwa writes into a settings
// document: resolve `niwa` from PATH, and fall back to the absolute path
// recorded at apply time only when PATH does not carry it.
//
//	command -v niwa >/dev/null 2>&1 && exec niwa <suffix>; exec '<abs>' <suffix>
//
// PATH-first is what makes an installed hook survive a niwa upgrade. Under a
// versioned install layout os.Executable() resolves to a version-pinned path
// (on Linux it reads /proc/self/exe, which the kernel has already resolved past
// every symlink), so an absolute-only command keeps invoking whichever release
// happened to run `niwa apply` until the workspace is applied again. The
// absolute arm is kept because a harness launched from a desktop environment
// rather than a shell inherits the session manager's PATH, which need not carry
// niwa at all; dropping it would turn those working setups into loud failures.
//
// Known limitation: `command -v niwa` proves PRESENCE, not COMPATIBILITY. On a
// machine with more than one niwa installed, the hook runs whichever one PATH
// names first, and if that one predates `worktree from-hook` the hook fails
// rather than falling through to the absolute arm — `exec` has already replaced
// the shell by then. That is a deliberate trade: the failure is loud (the
// harness surfaces the hook's stderr in the tool result), whereas the absolute
// path it replaces went stale silently and permanently. Probing for the
// subcommand instead of the binary would close it at the cost of a second
// subprocess on every hook invocation.
//
// Two details are load-bearing. The arms are separated by `;` rather than `||`:
// a failed `exec` terminates a non-interactive shell before `||` would be
// evaluated, so `||` would read as a fallback it is not. And the absolute path
// is single-quoted, because the command goes through a shell and an install
// path containing a space would otherwise split into separate words.
//
// The path is slash-normalized so the emitted JSON is stable across platforms.
// See DESIGN-niwa-default-worktree.md Decision 7.
func guardedNiwaHookCommand(niwaPath, suffix string) string {
	return GuardedNiwaHookCommand(niwaPath, suffix)
}

// GuardedNiwaHookCommand is guardedNiwaHookCommand, for a hook niwa puts in a
// settings document other than a materialized file: one that, like those,
// outlives the niwa that wrote it.
func GuardedNiwaHookCommand(niwaPath, suffix string) string {
	normalized := filepath.ToSlash(niwaPath)
	return "command -v niwa >/dev/null 2>&1 && exec niwa " + suffix +
		"; exec " + shellSingleQuote(normalized) + " " + suffix
}

// guardedNiwaContextCommand builds the session-context hook command. It
// resolves niwa the same PATH-first way guardedNiwaHookCommand does, but it
// can't exec: SessionStart adds a hook's stdout to the session's context, and
// a niwa too old to have `instance context` prints help text there. So the
// output is captured and printed only when it is the JSON the hook emits
// (it starts with "{"); anything else is dropped and the hook exits 0.
//
//	out=$(if command -v niwa >/dev/null 2>&1; then niwa instance context; else '<abs>' instance context; fi 2>/dev/null); case "$out" in "{"*) printf '%s\n' "$out";; esac
func guardedNiwaContextCommand(niwaPath string) string {
	abs := shellSingleQuote(filepath.ToSlash(niwaPath))
	return "out=$(if command -v niwa >/dev/null 2>&1; then niwa " + rootContextCommandSuffix +
		"; else " + abs + " " + rootContextCommandSuffix + "; fi 2>/dev/null); " +
		`case "$out" in "{"*) printf '%s\n' "$out";; esac`
}

// namedNiwaHookCommand is guardedNiwaHookCommand for an instance a program
// prepared. The program named the niwa its hooks are to run, so that one comes
// first, by the instance's link. Once it's gone, the rest is the ordinary
// command, which looks on the PATH and fails as it always does with no niwa
// anywhere:
//
//	[ -x '<link>' ] && exec '<link>' <suffix>; <guardedNiwaHookCommand>
func namedNiwaHookCommand(link, suffix string) string {
	return NamedNiwaHookCommand(link, suffix)
}

// NamedNiwaHookCommand is namedNiwaHookCommand, for the hook in the settings
// document of a launch that starts in such an instance.
func NamedNiwaHookCommand(link, suffix string) string {
	named := shellSingleQuote(filepath.ToSlash(link))
	return "[ -x " + named + " ] && exec " + named + " " + suffix + "; " + guardedNiwaHookCommand(link, suffix)
}

// namedNiwaContextCommand is guardedNiwaContextCommand with
// namedNiwaHookCommand's order.
func namedNiwaContextCommand(link string) string {
	named := shellSingleQuote(filepath.ToSlash(link))
	return "out=$(if [ -x " + named + " ]; then " + named + " " + rootContextCommandSuffix +
		"; else niwa " + rootContextCommandSuffix + "; fi 2>/dev/null); " +
		`case "$out" in "{"*) printf '%s\n' "$out";; esac`
}

// shellSingleQuote wraps s in single quotes for safe interpolation into a shell
// command. An embedded single quote is escaped the standard way: close the
// quoted run, emit a backslash-escaped quote, reopen the run.
func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// snakeToPascal converts a snake_case string to PascalCase as a fallback when
// the event name is not in hookEventMapping.
func snakeToPascal(s string) string {
	parts := strings.Split(s, "_")
	for i, p := range parts {
		if len(p) > 0 {
			parts[i] = strings.ToUpper(p[:1]) + p[1:]
		}
	}
	return strings.Join(parts, "")
}

// BuildSettingsConfig holds the inputs for buildSettingsDoc, which produces
// the JSON document written to settings.local.json (repos) or settings.json
// (instance root).
type BuildSettingsConfig struct {
	Settings               config.SettingsConfig
	InstalledHooks         map[string][]InstalledHookEntry
	ResolvedEnvVars        map[string]string
	Plugins                []string
	Marketplaces           []config.MarketplaceConfig
	RepoIndex              map[string]string
	BaseDir                string // for computing relative hook paths
	IncludeGitInstructions *bool
	UseAbsolutePaths       bool // use absolute paths for hooks (instance root)
	// Reports, when non-nil, collects human-readable notices produced while
	// building the document — currently release-tracking fallbacks for github
	// marketplaces with no stable release. The caller surfaces these to the
	// user; leaving it nil discards them.
	Reports *[]string

	// Context is the run's context, which the release lookup for a github
	// marketplace runs under. nil reads as context.Background().
	Context context.Context

	// WorktreeDelegation, when non-nil, installs the worktree-delegation
	// integration into this document. Supported => WorktreeCreate/WorktreeRemove
	// hook entries (absolute-path "niwa worktree from-hook" commands).
	// Unsupported => permissions.deny: ["EnterWorktree","ExitWorktree"]. Hook and
	// deny are mutually exclusive; nil installs neither.
	WorktreeDelegation *WorktreeDelegation

	// WorktreeGuard, when true and WorktreeDelegation is non-nil, adds the
	// `niwa worktree guard` PreToolUse entry. Only the instance root's and
	// workspace root's documents set it: a session launched inside a repo
	// already gets working worktrees, and a hand-run `git worktree add` there
	// may be legitimate. An opted-out instance has no delegation, so no guard.
	WorktreeGuard bool

	// RootContextNiwaPath, when non-empty, adds the `niwa instance context`
	// SessionStart entry, which states the instance's layout at session start
	// and after compaction. Only the instance root's document sets it; the
	// value is the absolute niwa path the PATH-first command falls back to.
	RootContextNiwaPath string
	// RootContextNamed is WorktreeDelegation.NamedNiwa for that entry.
	RootContextNamed bool

	// NiwaBin, when non-empty, is written into the env block as NIWA_BIN: the
	// absolute path of the niwa that wrote the document, so a hook can run
	// niwa when the harness's PATH lacks it. A hook tries PATH first and this
	// second, the order niwa's own hook commands use. It is niwa's own name
	// and replaces any value the env tables declare for it. Alone it never
	// makes a document be written.
	NiwaBin string

	// SessionHooks, when non-nil, installs the workspace-root
	// SessionStart/SessionEnd hook entries (the ephemeral-session integration).
	// Each is a single command piping the Claude hook JSON on stdin to an
	// absolute-path "niwa instance from-hook"; both carry a generous timeout so
	// the clone + vault cost of `niwa create` does not trip the harness timeout.
	// nil installs neither entry, leaving the hooks block untouched.
	SessionHooks *SessionHooks

	// WorkSummaryHooks, when non-empty, injects niwa's built-in default
	// work-summary hook registrations (each a pure `command -v shirabe`-guarded
	// pass-through to `shirabe work-summary <mode>`) into the hooks block. The
	// caller (SettingsMaterializer) computes this set: it is empty unless the
	// instance installs the shirabe plugin and the off switch is on, and it
	// already excludes any mode a workspace still declares for itself, so this
	// list is injected as-is with no further dedup.
	WorkSummaryHooks []WorkSummaryHookMode
	// PrBodyHook, when true, injects niwa's built-in default pr-body PreToolUse
	// hook (a Bash-matched `shirabe pr-body-hook` pass-through). The caller
	// already applied the shirabe-plugin gate, the off switch, and dedup against
	// a workspace's own declaration.
	PrBodyHook bool

	// ApprovedMCPServers, when non-empty, is written as Claude Code's
	// enabledMcpjsonServers list (config.EnabledMcpjsonServersKey): the names
	// of the servers niwa generated into the same tree's .mcp.json from
	// [mcp.servers], as agentplan's MCPApprovals returned them. Empty writes
	// no key at all, so a workspace that declares nothing -- or ships its
	// .mcp.json verbatim -- gets the document it got before.
	ApprovedMCPServers []string

	// LeaveUserConfig, when true, leaves enabledPlugins and
	// extraKnownMarketplaces out of the document whatever Plugins and
	// Marketplaces hold: Claude Code installs and registers what those keys
	// name in the developer's own config, which [claude] leave_user_config
	// leaves alone.
	LeaveUserConfig bool
}

// SessionHooks carries the inputs for the workspace-root
// SessionStart/SessionEnd hook entries. Command is the full command string the
// hook runs (an absolute-path "niwa instance from-hook"); TimeoutSeconds is the
// per-command timeout (Claude Code's hook `timeout` field, in seconds) chosen
// large enough to absorb `niwa create`'s clone + vault cost.
type SessionHooks struct {
	Command        string
	TimeoutSeconds int
}

// Session hook event names written into the workspace-root settings.json. These
// are the Claude Code SessionStart/SessionEnd events the ephemeral-session
// integration rides; the names are already Pascal-cased.
const (
	sessionStartEvent = "SessionStart"
	sessionEndEvent   = "SessionEnd"
)

// shirabePluginName is the plugin name (the part before "@marketplace") that
// gates the default-on work-summary hook injection. niwa injects the three
// work-summary hooks only into an instance whose effective [claude] plugins
// install shirabe; the ambient summary travels with shirabe adoption rather
// than with every provisioned instance.
const shirabePluginName = "shirabe"

// WorkSummaryHookMode describes one of the three default work-summary hook
// registrations niwa injects for a shirabe adopter. Event is the snake_case
// niwa hook event (mapped to a Claude Pascal event exactly like the installed
// hooks), Matcher is the optional event matcher, and Mode is the
// `shirabe work-summary <Mode>` verb the injected command execs.
type WorkSummaryHookMode struct {
	Event   string
	Matcher string
	Mode    string
}

// workSummaryHookDefaults is niwa's built-in default set of work-summary hook
// registrations, injected (subject to the shirabe-plugin gate and the off
// switch) into every repo that installs the shirabe plugin. Each is a pure
// pass-through to the on-PATH shirabe binary; see workSummaryHookCommand.
var workSummaryHookDefaults = []WorkSummaryHookMode{
	{Event: "post_tool_use", Matcher: "Bash", Mode: "capture"},
	{Event: "user_prompt_submit", Matcher: "", Mode: "absence"},
	{Event: "session_start", Matcher: "compact", Mode: "compact"},
}

// workSummaryHookCommand returns the inline hook command string for a
// work-summary mode. It is a pure pass-through: the `command -v shirabe` guard
// makes the hook a fail-safe no-op (exit 0, never aborting a turn) wherever the
// shirabe binary is absent from PATH, and otherwise execs
// `shirabe work-summary <mode>`, which owns the ledger, gate, render, and
// hook-JSON emission. No script file is carried; the command mirrors the
// direct-command SessionHooks precedent.
func workSummaryHookCommand(mode string) string {
	return "command -v shirabe >/dev/null 2>&1 || exit 0; exec shirabe work-summary " + mode
}

// installsShirabePlugin reports whether the effective plugin list installs the
// shirabe plugin. Plugin entries take the form "name@marketplace" (or a bare
// "name"); the gate matches on the plugin name, so "shirabe@shirabe" and a bare
// "shirabe" both qualify.
func installsShirabePlugin(plugins []string) bool {
	for _, p := range plugins {
		name := p
		if at := strings.IndexByte(p, '@'); at >= 0 {
			name = p[:at]
		}
		if name == shirabePluginName {
			return true
		}
	}
	return false
}

// workSummaryHooksEnabled resolves the off switch: the default-on injection is
// suppressed only when the workspace explicitly sets [claude] work_summary_hooks
// = false. A nil pointer (the key absent) means on.
func workSummaryHooksEnabled(eff EffectiveConfig) bool {
	if v := eff.Claude.WorkSummaryHooks; v != nil {
		return *v
	}
	return true
}

// workSummaryModeInstalled reports whether an installed hook for the given
// snake_case event already registers `shirabe work-summary <mode>`. It reads the
// materialized hook scripts (populated by the HooksMaterializer, which runs
// before the SettingsMaterializer) and matches the `work-summary <mode>` marker,
// so a workspace that still declares these hooks in its own config is not
// double-registered by the niwa default. A script that cannot be read is treated
// as "not a work-summary hook" (the default is injected), which is safe: the
// guard makes a duplicate harmless, but the read normally succeeds.
func workSummaryModeInstalled(installed map[string][]InstalledHookEntry, event, mode string) bool {
	marker := "work-summary " + mode
	for _, entry := range installed[event] {
		for _, path := range entry.Paths {
			data, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			if strings.Contains(string(data), marker) {
				return true
			}
		}
	}
	return false
}

// resolveWorkSummaryHooks decides which work-summary hook registrations niwa
// should inject by default for a repo. It returns nil (inject nothing) unless
// the effective config installs the shirabe plugin and the off switch is on.
// When it injects, it drops any mode a workspace already declares for itself so
// the default never double-registers (coordinates with the dot-niwa cleanup that
// retires the redundant declaration).
func resolveWorkSummaryHooks(eff EffectiveConfig, installed map[string][]InstalledHookEntry) []WorkSummaryHookMode {
	if !installsShirabePlugin(eff.Plugins) || !workSummaryHooksEnabled(eff) {
		return nil
	}
	var modes []WorkSummaryHookMode
	for _, d := range workSummaryHookDefaults {
		if workSummaryModeInstalled(installed, d.Event, d.Mode) {
			continue
		}
		modes = append(modes, d)
	}
	return modes
}

// prBodyHookCommand returns the inline PreToolUse hook command that gates a
// `gh pr create` / `gh pr edit` against the mechanical PR-body rule before it
// runs. It is a pure pass-through to `shirabe pr-body-hook`, which reads the
// hook JSON on stdin and prints an allow/deny decision.
//
// Unlike the work-summary PostToolUse pass-through it must NOT `exec` and must
// swallow a non-zero exit: a PreToolUse hook that exits non-zero BLOCKS the tool
// call, and this hook matches every Bash command. An outdated shirabe that
// predates the `pr-body-hook` subcommand exits non-zero on the unknown
// subcommand, so the `command -v shirabe` guard plus the trailing `|| exit 0`
// fall back to "allow" against a stale or absent binary. The current binary
// always exits 0, so the guard only ever fires on a stale install.
func prBodyHookCommand() string {
	return "command -v shirabe >/dev/null 2>&1 || exit 0; shirabe pr-body-hook 2>/dev/null || exit 0"
}

// prBodyHookEnabled resolves the off switch: the default-on injection is
// suppressed only when the workspace explicitly sets [claude] pr_body_hook =
// false. A nil pointer (the key absent) means on.
func prBodyHookEnabled(eff EffectiveConfig) bool {
	if v := eff.Claude.PrBodyHook; v != nil {
		return *v
	}
	return true
}

// prBodyHookInstalled reports whether an installed pre_tool_use hook already
// registers `shirabe pr-body-hook`, so a workspace that still declares the hook
// itself is not double-registered by the niwa default. Mirrors
// workSummaryModeInstalled; an unreadable script is treated as "not a pr-body
// hook" (inject the default), which is safe because the guard makes a duplicate
// harmless.
func prBodyHookInstalled(installed map[string][]InstalledHookEntry) bool {
	const marker = "pr-body-hook"
	for _, entry := range installed["pre_tool_use"] {
		for _, path := range entry.Paths {
			data, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			if strings.Contains(string(data), marker) {
				return true
			}
		}
	}
	return false
}

// resolvePrBodyHook decides whether niwa should inject its default pr-body
// PreToolUse hook for a repo. It returns false unless the effective config
// installs the shirabe plugin and the off switch is on, and it drops the default
// when the workspace already declares the hook itself (no double-registration).
func resolvePrBodyHook(eff EffectiveConfig, installed map[string][]InstalledHookEntry) bool {
	if !installsShirabePlugin(eff.Plugins) || !prBodyHookEnabled(eff) {
		return false
	}
	return !prBodyHookInstalled(installed)
}

// runContext returns ctx, or context.Background() when ctx is nil.
func runContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

// buildSettingsDoc produces the map[string]any JSON document for Claude Code
// settings. It handles permissions, hooks, env, enabledPlugins,
// extraKnownMarketplaces, and includeGitInstructions blocks.
func buildSettingsDoc(cfg BuildSettingsConfig) (map[string]any, error) {
	doc := make(map[string]any)

	// Build permissions block from settings. maybeSecretString
	// reveals secret-backed values (rare for permissions, but a
	// user may back any SettingsConfig value via vault://) and
	// returns the literal plaintext otherwise.
	//
	// The permissions block may carry two independent keys: defaultMode (from
	// the declared permissions posture) and deny (from the worktree-delegation
	// fallback). They
	// are emitted into the SAME permissions map so a deny fallback never clobbers
	// a configured defaultMode and vice versa.
	permissions := make(map[string]any)
	if perm, ok := cfg.Settings["permissions"]; ok {
		mode, write, err := claudeDefaultMode(maybeSecretString(perm))
		if err != nil {
			return nil, settingValueError("unknown permissions value", "permissions", perm, err.Error())
		}
		if write {
			permissions["defaultMode"] = mode
		}
	}

	// Worktree delegation: emit EITHER the hook entries OR the permissions.deny
	// entries, never both (they are mutually exclusive — a deny blocks the tool
	// before the hook would run). The hook entries are appended to the hooks
	// block built below; the deny entries are merged into the permissions map
	// here so they coexist with any configured defaultMode.
	if wd := cfg.WorktreeDelegation; wd != nil && !wd.Supported {
		permissions["deny"] = []any{denyEnterWorktree, denyExitWorktree}
	}

	// A bypass posture with no deny fallback leaves the map empty. Leaving the
	// block out then keeps the document identical to an undeclared posture's.
	if len(permissions) > 0 {
		doc["permissions"] = permissions
	}

	// remoteControlAtStartup: a boolean passthrough emitted only when a user
	// explicitly sets it under [claude.settings]. Nothing turns it on by
	// default here -- the host-level "remote-control on dispatch" default is
	// applied at the dispatch launch seam, not via materialization. Carrying
	// the key here lets a downstream value both reach the worker and be read
	// back by the dispatch resolver. SettingsConfig values are strings, so the
	// TOML value is written quoted ("true"/"false") and parsed to a bool.
	if rc, ok := cfg.Settings[config.RemoteControlAtStartupKey]; ok {
		raw := maybeSecretString(rc)
		b, err := strconv.ParseBool(strings.TrimSpace(raw))
		if err != nil {
			return nil, settingValueError("invalid value", config.RemoteControlAtStartupKey, rc, `want "true" or "false"`)
		}
		doc[config.RemoteControlAtStartupKey] = b
	}

	// keepAliveOnDispatch: the same boolean passthrough shape as
	// remoteControlAtStartup, emitted only when a user explicitly sets it under
	// [claude.settings]. The key is niwa-defined (Claude Code ignores it);
	// carrying it in settings.json lets a downstream workspace decide dispatch
	// keep-alive for its own instances, read back by the dispatch resolver the
	// same way the remote-control downstream value is. Nothing turns it on by
	// default here -- the host-level default lives at the dispatch launch seam.
	if ka, ok := cfg.Settings[config.KeepAliveOnDispatchKey]; ok {
		raw := maybeSecretString(ka)
		b, err := strconv.ParseBool(strings.TrimSpace(raw))
		if err != nil {
			return nil, settingValueError("invalid value", config.KeepAliveOnDispatchKey, ka, `want "true" or "false"`)
		}
		doc[config.KeepAliveOnDispatchKey] = b
	}

	// attribution: "false" hides every commit and PR attribution line Claude
	// Code would otherwise ask for. It is written in the object form rather
	// than as a bare boolean because Claude Code versions that predate the
	// boolean form reject it and then ignore the whole settings file. "true"
	// is Claude Code's default and emits nothing.
	if at, ok := cfg.Settings[config.AttributionKey]; ok {
		raw := maybeSecretString(at)
		b, err := strconv.ParseBool(strings.TrimSpace(raw))
		if err != nil {
			return nil, settingValueError("invalid value", config.AttributionKey, at, `want "true" or "false"`)
		}
		if !b {
			doc[config.AttributionKey] = map[string]any{"commit": "", "pr": "", "sessionUrl": false}
		}
	}

	// enabledMcpjsonServers: the servers niwa generated into this tree's
	// .mcp.json, approved by name so a session does not stop to ask about each
	// one. The value is always a sorted, de-duplicated JSON array of strings:
	// Claude Code rejects a settings file whose value here has any other
	// shape, and a rejected file approves nothing at all. The all-servers
	// form (enableAllProjectMcpServers) is never written.
	if names := approvedMCPServerList(cfg.ApprovedMCPServers); len(names) > 0 {
		doc[config.EnabledMcpjsonServersKey] = names
	}

	// Build hooks block from installed hooks.
	hooksDoc := make(map[string]any, len(cfg.InstalledHooks))
	if len(cfg.InstalledHooks) > 0 {
		// Sort event names for deterministic output.
		events := make([]string, 0, len(cfg.InstalledHooks))
		for event := range cfg.InstalledHooks {
			events = append(events, event)
		}
		sort.Strings(events)

		for _, event := range events {
			installedEntries := cfg.InstalledHooks[event]
			pascalEvent, ok := hookEventMapping[event]
			if !ok {
				pascalEvent = snakeToPascal(event)
			}

			var eventEntries []map[string]any
			for _, ie := range installedEntries {
				hookCommands := make([]map[string]string, 0, len(ie.Paths))
				for _, absPath := range ie.Paths {
					var cmdPath string
					if cfg.UseAbsolutePaths {
						cmdPath = filepath.ToSlash(absPath)
					} else {
						rel, err := filepath.Rel(cfg.BaseDir, absPath)
						if err != nil {
							return nil, fmt.Errorf("computing relative path for hook %s: %w", absPath, err)
						}
						cmdPath = filepath.ToSlash(rel)
					}
					hookCommands = append(hookCommands, map[string]string{
						"type":    "command",
						"command": cmdPath,
					})
				}
				entry := map[string]any{
					"hooks": hookCommands,
				}
				if ie.Matcher != "" {
					entry["matcher"] = ie.Matcher
				}
				eventEntries = append(eventEntries, entry)
			}
			hooksDoc[pascalEvent] = eventEntries
		}
	}

	// Worktree delegation (supported branch): append the WorktreeCreate and
	// WorktreeRemove hook entries, each an absolute-path "niwa worktree from-hook"
	// command Claude invokes directly. These ride the same hooks-block shape as
	// the installed-script hooks above; the event names are already Pascal-cased.
	// The deny branch is handled in the permissions block above and is mutually
	// exclusive with this one.
	if wd := cfg.WorktreeDelegation; wd != nil && wd.Supported {
		command := worktreeFromHookCommand(wd.NiwaPath)
		if wd.NamedNiwa {
			command = namedNiwaHookCommand(wd.NiwaPath, worktreeFromHookCommandSuffix)
		}
		worktreeEntry := []map[string]any{
			{
				"hooks": []map[string]string{
					{"type": "command", "command": command},
				},
			},
		}
		hooksDoc[worktreeCreateEvent] = worktreeEntry
		hooksDoc[worktreeRemoveEvent] = worktreeEntry

		// SubagentStop runs the same command, which removes an Agent-tool
		// subagent's unchanged worktree when it finishes: Claude Code sends no
		// WorktreeRemove for a hook-made worktree that is a git checkout.
		// Appended so it composes with a workspace's own SubagentStop hooks.
		entry := map[string]any{
			"hooks": []map[string]any{
				{"type": "command", "command": command, "timeout": SubagentStopTimeoutSeconds},
			},
		}
		if existing, ok := hooksDoc[subagentStopEvent].([]map[string]any); ok {
			hooksDoc[subagentStopEvent] = append(existing, entry)
		} else {
			hooksDoc[subagentStopEvent] = []map[string]any{entry}
		}
	}

	// Worktree guard (root scopes only): refuse EnterWorktree with a path and a
	// hand-run `git worktree add`, which can't work from a root. Appended to
	// PreToolUse so it composes with any installed entries. The matcher names
	// both tools rather than "Bash" alone, so `niwa watch`, which dedupes its
	// own Bash guard by matcher, never mistakes this entry for its own. The
	// short timeout keeps a hung niwa from stalling Bash; an expired hook
	// doesn't block. A deny branch caused by an unresolvable niwa path has no
	// path to fall back to, so it gets no guard.
	if wd := cfg.WorktreeDelegation; cfg.WorktreeGuard && wd != nil && wd.NiwaPath != "" {
		pascalEvent, ok := hookEventMapping["pre_tool_use"]
		if !ok {
			pascalEvent = snakeToPascal("pre_tool_use")
		}
		command := guardedNiwaHookCommand(wd.NiwaPath, worktreeGuardCommandSuffix)
		if wd.NamedNiwa {
			command = namedNiwaHookCommand(wd.NiwaPath, worktreeGuardCommandSuffix)
		}
		entry := map[string]any{
			"matcher": worktreeGuardMatcher,
			"hooks": []map[string]any{
				{
					"type":    "command",
					"command": command,
					"timeout": worktreeGuardTimeoutSeconds,
				},
			},
		}
		if existing, ok := hooksDoc[pascalEvent].([]map[string]any); ok {
			hooksDoc[pascalEvent] = append(existing, entry)
		} else {
			hooksDoc[pascalEvent] = []map[string]any{entry}
		}
	}

	// Root session context (instance root only): state the instance's layout
	// on every session start and again after compaction, resume and clear, so
	// the facts survive compaction instead of living in a file read once.
	if cfg.RootContextNiwaPath != "" {
		command := guardedNiwaContextCommand(cfg.RootContextNiwaPath)
		if cfg.RootContextNamed {
			command = namedNiwaContextCommand(cfg.RootContextNiwaPath)
		}
		pascalEvent, ok := hookEventMapping["session_start"]
		if !ok {
			pascalEvent = snakeToPascal("session_start")
		}
		entry := map[string]any{
			"matcher": rootContextMatcher,
			"hooks": []map[string]any{
				{
					"type":    "command",
					"command": command,
					"timeout": rootContextTimeoutSeconds,
				},
			},
		}
		if existing, ok := hooksDoc[pascalEvent].([]map[string]any); ok {
			hooksDoc[pascalEvent] = append(existing, entry)
		} else {
			hooksDoc[pascalEvent] = []map[string]any{entry}
		}
	}

	// Work-summary hooks (default-on for shirabe adopters): inject the built-in
	// pass-through registrations the caller resolved. Each is an inline
	// `command -v shirabe`-guarded command (no script file), mirroring the
	// direct-command SessionHooks precedent. The caller already applied the
	// shirabe-plugin gate, the off switch, and dedup against a workspace's own
	// declaration, so the set is injected as-is.
	//
	// These are injected BEFORE the SessionHooks block below so a SessionStart
	// `compact` work-summary entry is present when the ephemeral SessionStart
	// merge runs: that merge appends the ephemeral entry to the existing
	// SessionStart block, preserving the compaction re-injection hook (R10) in
	// ephemeral-session mode.
	for _, m := range cfg.WorkSummaryHooks {
		pascalEvent, ok := hookEventMapping[m.Event]
		if !ok {
			pascalEvent = snakeToPascal(m.Event)
		}
		entry := map[string]any{
			"hooks": []map[string]string{
				{"type": "command", "command": workSummaryHookCommand(m.Mode)},
			},
		}
		if m.Matcher != "" {
			entry["matcher"] = m.Matcher
		}
		if existing, ok := hooksDoc[pascalEvent].([]map[string]any); ok {
			hooksDoc[pascalEvent] = append(existing, entry)
		} else {
			hooksDoc[pascalEvent] = []map[string]any{entry}
		}
	}

	// Pr-body hook (default-on for shirabe adopters): inject the PreToolUse
	// pass-through the caller resolved. Like the work-summary hooks it is an
	// inline `command -v shirabe`-guarded command with no script file, but it
	// must not exec and swallows a non-zero exit (see prBodyHookCommand) because
	// a non-zero PreToolUse exit blocks the tool call. It is appended to the
	// PreToolUse block so it composes with any installed PreToolUse Bash hook
	// (e.g. a gate-online entry) rather than replacing it.
	if cfg.PrBodyHook {
		pascalEvent, ok := hookEventMapping["pre_tool_use"]
		if !ok {
			pascalEvent = snakeToPascal("pre_tool_use")
		}
		entry := map[string]any{
			"matcher": "Bash",
			"hooks": []map[string]string{
				{"type": "command", "command": prBodyHookCommand()},
			},
		}
		if existing, ok := hooksDoc[pascalEvent].([]map[string]any); ok {
			hooksDoc[pascalEvent] = append(existing, entry)
		} else {
			hooksDoc[pascalEvent] = []map[string]any{entry}
		}
	}

	// Session hooks (ephemeral-session integration): emit ONLY the SessionStart
	// entry -- a single command piping stdin to "niwa instance from-hook" with a
	// generous timeout. The timeout absorbs niwa create's clone + vault cost so
	// the harness does not kill the hook mid-provision.
	//
	// No SessionEnd entry is installed: teardown is delete-only and owned by the
	// reaper (DESIGN Decision 6, revised). SessionEnd fires on idle-suspend, not
	// uniquely on delete, so wiring it would reclaim still-resumable instances;
	// the `niwa instance from-hook` SessionEnd branch is a defensive no-op for
	// any pre-existing settings.json that still carries the entry.
	if sh := cfg.SessionHooks; sh != nil && sh.Command != "" {
		sessionEntry := []map[string]any{
			{
				"hooks": []map[string]any{
					{
						"type":    "command",
						"command": sh.Command,
						"timeout": sh.TimeoutSeconds,
					},
				},
			},
		}
		// Merge, do not overwrite: an installed hook registered on the
		// session_start event (e.g. dot-niwa's compaction re-injection hook)
		// already built a SessionStart block above (hooksDoc[pascalEvent], with
		// pascalEvent == "SessionStart" == sessionStartEvent). A plain assignment
		// here would silently drop that installed hook, leaving only the ephemeral
		// entry -- which breaks compaction re-injection (R10) in ephemeral-session
		// mode. Installed entries come FIRST (stable order), ephemeral appended.
		if existing, ok := hooksDoc[sessionStartEvent].([]map[string]any); ok {
			hooksDoc[sessionStartEvent] = append(existing, sessionEntry...)
		} else {
			hooksDoc[sessionStartEvent] = sessionEntry
		}
	}

	if len(hooksDoc) > 0 {
		doc["hooks"] = hooksDoc
	}

	// Build env block from resolved env vars, plus NIWA_BIN.
	if len(cfg.ResolvedEnvVars) > 0 || cfg.NiwaBin != "" {
		envDoc := make(map[string]any, len(cfg.ResolvedEnvVars)+1)
		envKeys := make([]string, 0, len(cfg.ResolvedEnvVars))
		for k := range cfg.ResolvedEnvVars {
			envKeys = append(envKeys, k)
		}
		sort.Strings(envKeys)
		for _, k := range envKeys {
			envDoc[k] = cfg.ResolvedEnvVars[k]
		}
		if cfg.NiwaBin != "" {
			envDoc[niwaBinEnv] = cfg.NiwaBin
		}
		doc["env"] = envDoc
	}

	// includeGitInstructions (optional).
	if cfg.IncludeGitInstructions != nil {
		doc["includeGitInstructions"] = *cfg.IncludeGitInstructions
	}

	// enabledPlugins from plugins list. Claude Code installs what these two
	// keys name into the developer's own config, so leave_user_config writes
	// neither.
	if len(cfg.Plugins) > 0 && !cfg.LeaveUserConfig {
		pluginsDoc := make(map[string]any, len(cfg.Plugins))
		for _, plugin := range cfg.Plugins {
			pluginsDoc[plugin] = true
		}
		doc["enabledPlugins"] = pluginsDoc
	}

	// extraKnownMarketplaces from marketplaces list.
	if len(cfg.Marketplaces) > 0 && !cfg.LeaveUserConfig {
		mkts := make(map[string]any, len(cfg.Marketplaces))
		for _, mc := range cfg.Marketplaces {
			source := mc.Source
			name, entry, report, err := mapMarketplaceSourceWithIndex(runContext(cfg.Context), source, cfg.RepoIndex, mc.AutoUpdate, mc.Track)
			if err != nil {
				return nil, fmt.Errorf("marketplace %q: %w", childoutput.ShownURL(runContext(cfg.Context), shownurl.Marketplace(source)), err)
			}
			if report != "" && cfg.Reports != nil {
				*cfg.Reports = append(*cfg.Reports, report)
			}
			if name != "" {
				mkts[name] = entry
			}
		}
		if len(mkts) > 0 {
			doc["extraKnownMarketplaces"] = mkts
		}
	}

	return doc, nil
}

// approvedMCPServerList normalizes the approved server names into the value
// written under config.EnabledMcpjsonServersKey: sorted, without duplicates or
// empty names. It returns nil when nothing is left, which writes no key.
func approvedMCPServerList(names []string) []string {
	if len(names) == 0 {
		return nil
	}
	out := make([]string, 0, len(names))
	for _, n := range names {
		if n != "" {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	out = slices.Compact(out)
	if len(out) == 0 {
		return nil
	}
	return out
}

// emitReports writes each report line to w (falling back to os.Stderr when w
// is nil). Used to surface marketplace release-tracking notices to the user.
func emitReports(w io.Writer, reports []string) {
	if len(reports) == 0 {
		return
	}
	if w == nil {
		w = os.Stderr
	}
	for _, r := range reports {
		fmt.Fprintln(w, "niwa: "+r)
	}
}

// resolveClaudeEnvVars resolves the claude.env promote + inline vars into a
// single map. Returns nil if there are no env vars to resolve. The
// second return is the ordered list of SourceEntry tuples describing
// the inputs that contributed bytes: forwarded from ResolveEnvVars
// when any keys are promoted, plus inline vars.
func resolveClaudeEnvVars(ctx *MaterializeContext) (map[string]string, []SourceEntry, error) {
	if ctx.ReviewEnv && ctx.InheritedEnv != nil {
		// A worktree in a review instance is made after the stage took the
		// model credential out of the instance, so it gets no name at all.
		return nil, nil, nil
	}
	claudeEnv := ctx.Effective.Claude.Env
	host := hostEnvLayer(ctx)
	promote := claudeEnv.Promote
	if host != nil {
		// A key the host clears is not looked up at all, so a promote of it
		// neither warns nor, under strict mode, refuses.
		promote = slices.DeleteFunc(slices.Clone(promote), host.Claude.Clears)
	}
	vars, sources, err := resolveDeclaredEnvVars(ctx, "claude.env", promote, claudeEnv.Vars)
	if err != nil {
		return nil, nil, err
	}
	merged := mergeSessionEnv(ctx.SessionEnv, vars)
	if host != nil && !host.Claude.IsEmpty() {
		// Copy first: mergeSessionEnv may hand back ctx.SessionEnv itself,
		// which every repo of the apply shares.
		merged = maps.Clone(merged)
		if merged == nil {
			merged = map[string]string{}
		}
		sources = append(sources, applyHostEnvTable(merged, nil, "claude.env", host.Claude)...)
	}
	if ctx.ReviewEnv {
		merged = reviewEnvKeep(merged)
	}
	if len(merged) == 0 {
		return nil, nil, nil
	}
	return merged, append(slices.Clip(ctx.SessionEnvSources), sources...), nil
}

// reviewEnvKeep returns the entries of env whose names are on
// config.ReviewInstanceEnvAllowlist, as a new map, or nil when none are.
func reviewEnvKeep(env map[string]string) map[string]string {
	var kept map[string]string
	for k, v := range env {
		if config.ReviewInstanceEnvAllowed(k) {
			if kept == nil {
				kept = map[string]string{}
			}
			kept[k] = v
		}
	}
	return kept
}

// resolveDeclaredEnvVars resolves one promote list plus one inline table into
// the literal values a session receives. label is the configuration table the
// declaration came from, and it appears in every error and report this
// produces, so a workspace with both [session.env] and [claude.env] is told
// which one it needs to fix.
//
// Returns nil when the declaration is empty. The second return is the ordered
// list of SourceEntry tuples describing the inputs that contributed bytes:
// forwarded from ResolveEnvVars when any keys are promoted, plus inline vars.
func resolveDeclaredEnvVars(ctx *MaterializeContext, label string, promote []string, vars config.EnvVarsTable) (map[string]string, []SourceEntry, error) {
	if ctx.ReviewEnv {
		// A review instance resolves only allowlisted names. Dropping the rest
		// before the lookup keeps a withheld key from warning or tripping
		// strict mode: its absence is by design, not a shortfall.
		promote = slices.DeleteFunc(slices.Clone(promote), func(k string) bool { return !config.ReviewInstanceEnvAllowed(k) })
		kept := config.EnvVarsTable{Values: map[string]config.MaybeSecret{}}
		for k, v := range vars.Values {
			if config.ReviewInstanceEnvAllowed(k) {
				kept.Values[k] = v
			}
		}
		vars = kept
	}
	if len(promote) == 0 && len(vars.Values) == 0 {
		return nil, nil, nil
	}

	envResult := make(map[string]string)
	var sources []SourceEntry

	// Step 1: resolve promoted keys from the env pipeline.
	if len(promote) > 0 {
		var resolvedEnv map[string]string
		var envSources []SourceEntry
		if ctx.InheritedEnv != nil {
			// Worktree path: the config here is unresolved (no vault /
			// machine-identity sync ran), so a promoted key sourced from a
			// secret would be absent from ResolveEnvVars. Inherit the value
			// from the clone's already-materialized env instead, mirroring how
			// the worktree path inherits env output files rather than
			// re-resolving them (see inheritEnvOutputs). No source tuples are
			// recorded: the worktree path does not track SourceFingerprints.
			resolvedEnv = ctx.InheritedEnv
		} else {
			var err error
			resolvedEnv, envSources, err = ResolveEnvVars(ctx)
			if err != nil {
				return nil, nil, fmt.Errorf("resolving env for promote: %w", err)
			}
			if resolvedEnv == nil {
				resolvedEnv = map[string]string{}
			}
		}
		// Promotion is three-way, not two-way. Before omission existed an
		// unresolved key was still present in the resolved map holding an empty
		// string, so promoting it silently produced "". Now it is absent, and
		// absence alone no longer distinguishes "we could not supply this" from
		// "you promoted a key that does not exist". The unresolved set makes
		// that distinction: a key in it is omitted and reported, and a key
		// outside it is skipped with a warning that points at a possible typo.
		unresolved := promoteUnresolvedSet(ctx)
		host := hostEnvLayer(ctx)
		for _, key := range promote {
			val, found := resolvedEnv[key]
			if found {
				envResult[key] = val
				continue
			}
			// The host cleared this key from the env pipeline on purpose, so
			// its absence is neither a shortfall nor a typo.
			if host != nil && host.Env.Clears(key) {
				continue
			}
			if omitted, ok := unresolved[key]; ok {
				// The strict arm of the three-way branch. Omission is what
				// tolerance does with a promoted key that has no value;
				// under strict mode the same key is a refusal instead. It
				// lives here rather than at the post-merge gate because
				// promotion runs later and per-repo, so that gate has
				// already passed by the time this key is looked up.
				if ctx.StrictSecrets {
					return nil, nil, fmt.Errorf("%w: %s promotes %q, which has no value",
						ErrStrictSecrets, label, key)
				}
				reportPromoteOmission(ctx.Keys, key, omitted)
				continue
			}
			// Neither supplied nor known to be unsupplied. This is skipped with
			// a warning rather than refused, because absence is not evidence of
			// a typo: a base config may promote a key that only an overlay or a
			// personal config declares, and a worktree only sees what its
			// clone's env file recorded, which can lag the config. Failing here
			// took down whole runs (niwa#367) over a key that was never going to
			// have a value anyway. Strict mode still refuses it, as it refuses
			// every promoted key without a value.
			if ctx.StrictSecrets {
				return nil, nil, fmt.Errorf("%w: %s promotes %q, which no env table declares and nothing supplied",
					ErrStrictSecrets, label, key)
			}
			warnPromoteUnsupplied(ctx, label, key)
			continue
		}
		// Every env source contributes to the rollup because any
		// plaintext-file rotation upstream can change promoted
		// values. Pruning to only the promoted keys would require
		// re-parsing each source file to know which keys it supplied;
		// keeping the full list is simpler and correct — the
		// fingerprint rolls up inputs, not per-key derivations.
		sources = append(sources, envSources...)
	}

	// Step 2: overlay inline vars (inline wins over promoted). Post-
	// resolver (Issue 4) a MaybeSecret may carry a resolved Secret;
	// String redacts those to "***", which is wrong for a file
	// materializer. maybeSecretString reaches through reveal.
	// UnsafeReveal for secret-bearing entries and returns m.Plain
	// otherwise.
	for _, k := range sortedKeys(vars.Values) {
		v := vars.Values[k]
		sources = append(sources, sourceForMaybeSecret("workspace.toml:"+label+".vars."+k, v))
		// A marked value is omitted here too. The settings document has no
		// record form (it is a Claude Code file, not a niwa one), so the key
		// simply does not appear; the run's report is what accounts for it.
		if v.IsUnresolved() {
			delete(envResult, k)
			continue
		}
		envResult[k] = maybeSecretString(v)
	}

	if len(envResult) == 0 {
		return nil, nil, nil
	}
	return envResult, sources, nil
}

// promoteUnresolvedSet returns the keys this repo could not supply, from
// whichever of the two provenances applies, unioned with the keys that were
// declared in a requirement sub-table and never got a value at all.
//
// The union is what makes the set cover both shapes of unresolved key, the way
// the run's report does. A mark describes a value that was tried and failed; a
// key listed in a required/recommended/optional sub-table with no entry in the
// values map was never visited by the resolver, so no mark exists for it. That
// second shape is the no-provider contributor's exact case, and without it here
// a promoted key of that shape falls through to the hard error meant to catch a
// typo in the promote list. Whether the key is spelled anywhere in the
// declarations is what separates a known shortfall from a possible typo, so a
// key declared nowhere stays absent from this set and gets the louder warning.
//
// The instance path reads the marks that ResolveEnvVars just consumed: the mark
// stays on the value in the effective config, and only the materialized output
// map omits the key, so nothing new has to be threaded to reach it.
//
// The worktree path has no marks at all — it reads an already-materialized file
// rather than re-resolving — so its set was recovered from that file's records
// by the caller. A non-nil InheritedEnv is what identifies that path. Those
// records cover only the marked shape, because they were written from the
// marks; the declaration walk below is what supplies the other shape there, and
// it can run on that path because declarations live in the static config the
// worktree apply reads, not in the resolution it skips.
func promoteUnresolvedSet(ctx *MaterializeContext) map[string]unresolvedEnvKey {
	base := ctx.UnresolvedEnv
	if ctx.InheritedEnv != nil {
		base = ctx.InheritedUnresolved
	}

	set := make(map[string]unresolvedEnvKey, len(base))
	maps.Copy(set, base)

	// Only the tables the promote pipeline actually draws from are walked. A
	// promoted key resolves out of the [env] pipeline and is then overlaid by
	// the inline [claude.env] tables, so a declaration anywhere else describes
	// a key this branch was never going to look up.
	// Fixed order, not a map range: a key declared in more than one of these
	// tables would otherwise be attributed to a different scope run to run.
	tables := []struct {
		scope string
		table config.EnvVarsTable
	}{
		{"env.vars", ctx.Effective.Env.Vars},
		{"env.secrets", ctx.Effective.Env.Secrets},
		{"claude.env.vars", ctx.Effective.Claude.Env.Vars},
		{"claude.env.secrets", ctx.Effective.Claude.Env.Secrets},
	}
	// The neutral session table is workspace-scoped, so it is read off the raw
	// configuration rather than the per-repo effective one.
	if ctx.Config != nil {
		tables = append(tables, struct {
			scope string
			table config.EnvVarsTable
		}{"session.env.vars", ctx.Config.Session.Env.Vars})
	}
	for _, tbl := range tables {
		scope := tbl.scope
		forEachDeclaredWithNoValue(tbl.table, func(key string, level config.RequirementLevel, desc string) {
			// An entry already in the set came from a mark or a record, which
			// carries the true cause of the failure; this walk can only say
			// that nothing was configured. First provenance wins.
			if _, ok := set[key]; ok {
				return
			}
			set[key] = unresolvedEnvKey{
				Scope: scope,
				Record: envformat.Record{
					Level:       string(level),
					Cause:       string(keyreport.CauseNoSource),
					Description: desc,
				},
			}
		})
	}
	return set
}

// warnPromoteUnsupplied tells the user a promoted key was skipped because no
// value for it was found and no declaration explains why. The wording differs
// by path because the remedy does: on the worktree path the clone's env file is
// the only source, so re-applying the instance is what refreshes it; on the
// instance path the promote list itself is what to check.
func warnPromoteUnsupplied(ctx *MaterializeContext, label, key string) {
	w := ctx.Stderr
	if w == nil {
		w = os.Stderr
	}
	if ctx.InheritedEnv != nil {
		fmt.Fprintf(w, "warning: %s: promoted key %q is not in the env niwa materialized for repo %s; skipping it (run niwa apply if it should have a value)\n",
			label, key, ctx.RepoName)
		return
	}
	fmt.Fprintf(w, "warning: %s: promoted key %q has no value and no env table declares it; skipping it (check the promote list for a typo)\n",
		label, key)
}

// reportPromoteOmission records a promoted key that was omitted rather than
// promoted, unless the run already recorded the same key elsewhere.
//
// The dedup matters because the two producers see the same shortfall from
// different angles: the post-merge walk records it under the table it was
// declared in, which is the truer scope, and this records it again under the
// promote list. R6 asks for one consolidated report, so the first one wins. On
// the worktree path, where no post-merge walk runs, this is the only producer.
func reportPromoteOmission(c *keyreport.Collector, key string, omitted unresolvedEnvKey) {
	if c == nil {
		return
	}
	for _, e := range c.Report() {
		if e.Key == key {
			return
		}
	}
	scope := omitted.Scope
	if scope == "" {
		scope = "claude.env.promote"
	}
	c.Add(keyreport.Entry{
		Scope:       scope,
		Key:         key,
		Cause:       config.UnresolvedCause(omitted.Record.Cause),
		Level:       config.RequirementLevel(omitted.Record.Level),
		Description: omitted.Record.Description,
	})
}

// SettingsMaterializer generates the .claude/settings.local.json file from
// effective settings and installed hooks.
type SettingsMaterializer struct{}

// Name returns the materializer identifier.
func (s *SettingsMaterializer) Name() string {
	return "settings"
}

// Materialize builds and writes {repoDir}/.claude/settings.local.json from
// the effective settings and installed hooks. It returns the list of written
// file paths, or nil if there is nothing to write.
func (s *SettingsMaterializer) Materialize(ctx *MaterializeContext) ([]string, error) {
	settings := ctx.Effective.Claude.Settings
	hooks := ctx.InstalledHooks
	plugins := ctx.Effective.Plugins
	marketplaces := ctx.Effective.Claude.Marketplaces
	leave := ctx.Config.LeavesUserConfig()

	// Resolve env vars.
	resolvedEnv, envSources, err := resolveClaudeEnvVars(ctx)
	if err != nil {
		return nil, err
	}

	// Resolve niwa's default-on work-summary hook injection: empty unless this
	// instance installs the shirabe plugin and the off switch is on, already
	// deduped against any work-summary hook the workspace still declares itself.
	workSummaryHooks := resolveWorkSummaryHooks(ctx.Effective, hooks)

	// Resolve niwa's default-on pr-body PreToolUse hook injection: false unless
	// this instance installs the shirabe plugin and the off switch is on, already
	// deduped against a pr-body hook the workspace still declares itself.
	prBodyHook := resolvePrBodyHook(ctx.Effective, hooks)

	approvedMCP, err := repoMCPApprovals(ctx.Config, ctx.RepoName, ctx.ReviewEnv)
	if err != nil {
		return nil, fmt.Errorf("deciding which MCP servers the repository settings approve: %w", err)
	}

	// The worktree-delegation decision (computed once per apply, threaded via the
	// context) is itself enough to require a settings file even when nothing else
	// is configured: it writes either the WorktreeCreate/WorktreeRemove hooks or
	// the permissions.deny fallback. The default work-summary hooks are likewise
	// enough on their own (though in practice a shirabe adopter also carries a
	// non-empty plugin list, so this rarely decides the outcome), and so is an
	// approval list. Under leave_user_config the plugins and marketplaces
	// write nothing, so they don't count.
	declaresPlugins := !leave && (len(plugins) > 0 || len(marketplaces) > 0)
	if len(settings) == 0 && len(hooks) == 0 && len(resolvedEnv) == 0 &&
		!declaresPlugins && ctx.WorktreeDelegation == nil &&
		len(workSummaryHooks) == 0 && !prBodyHook && len(approvedMCP) == 0 {
		return nil, nil
	}

	var reports []string
	doc, err := buildSettingsDoc(BuildSettingsConfig{
		Settings:           settings,
		InstalledHooks:     hooks,
		ResolvedEnvVars:    resolvedEnv,
		NiwaBin:            ctx.niwaBin(),
		Plugins:            plugins,
		Marketplaces:       marketplaces,
		RepoIndex:          ctx.RepoIndex,
		BaseDir:            ctx.RepoDir,
		UseAbsolutePaths:   true,
		Reports:            &reports,
		WorktreeDelegation: ctx.WorktreeDelegation,
		WorkSummaryHooks:   workSummaryHooks,
		PrBodyHook:         prBodyHook,
		ApprovedMCPServers: approvedMCP,
		LeaveUserConfig:    leave,
		Context:            ctx.Context,
	})
	if err != nil {
		return nil, err
	}
	emitReports(ctx.Stderr, reports)

	// The document is declared and written as a plan entry, so the file name,
	// the marshalled bytes, and the file mode are the producer's; this
	// materializer decides what the document says and what fed it.
	plan, err := agentplan.SettingsPlan(agentplan.SettingsInputs{
		Scope: agentplan.SettingsInRepo,
		Dir:   ctx.RepoDir,
		Doc:   doc,
	})
	if err != nil {
		return nil, fmt.Errorf("declaring settings: %w", err)
	}

	secretSetting := false
	for _, v := range settings {
		secretSetting = secretSetting || v.IsSecret()
	}
	if secretSetting || len(resolvedEnv) > 0 {
		for _, e := range plan.Entries {
			if err := coverBeforeWrite(ctx.Context, ctx.RepoDir, e.Path, e.ExcludeAs); err != nil {
				return nil, err
			}
		}
	}
	written, _, err := applyPlan(plan)
	if err != nil {
		return nil, fmt.Errorf("writing settings file: %w", err)
	}

	// Merge settings-key sources with env sources so rotating either
	// input shifts the file's SourceFingerprint. Settings keys are
	// rare vault consumers but R3 allows it, so the fingerprint
	// tracks them consistently.
	sources := envSources
	for _, k := range sortedKeysSettings(settings) {
		v := settings[k]
		sources = append(sources, sourceForMaybeSecret("workspace.toml:claude.settings."+k, v))
	}
	for _, target := range written {
		ctx.recordSources(target, sources)
	}

	return written, nil
}

// sortedKeysSettings is the SettingsConfig counterpart to sortedKeys,
// kept separate because Go generics would force a wider refactor for
// negligible reuse.
func sortedKeysSettings(m config.SettingsConfig) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// EnvMaterializer generates a .local.env file in the repository directory from
// explicit env config, discovered env files, and inline variables.
//
// Stderr, if non-nil, receives diagnostic warnings emitted during the
// .env.example pre-pass (absent file is silent; symlinks, parse errors, and
// undeclared-but-safe keys emit warnings). When nil, warnings go to os.Stderr.
// Tests set this to a bytes.Buffer to capture output.
type EnvMaterializer struct {
	Stderr io.Writer
}

// Name returns the materializer identifier.
func (e *EnvMaterializer) Name() string {
	return "env"
}

// stderr returns the writer to use for diagnostic output, defaulting to
// os.Stderr when no writer has been wired into the struct.
func (e *EnvMaterializer) stderr() io.Writer {
	if e.Stderr != nil {
		return e.Stderr
	}
	return os.Stderr
}

// ResolveEnvVars merges env files, inline vars, and discovered files into a
// single key-value map. This is the canonical env resolution function used by
// both the EnvMaterializer (to write .local.env) and the SettingsMaterializer
// (to look up promoted keys).
//
// Alongside the resolved map, ResolveEnvVars returns the ordered list
// of SourceEntry tuples describing each input that contributed bytes.
// Callers that write a file from this map pass the slice to
// MaterializeContext.recordSources so the apply pipeline can build a
// SourceFingerprint for the written file. Plaintext-file inputs
// contribute a SHA-256 content-hash VersionToken; inline TOML entries
// contribute the redactor-fed plaintext bytes of the resolved
// MaybeSecret; vault-resolved MaybeSecrets contribute the provider-
// opaque VersionToken.Token carried on the MaybeSecret.Token field.
func ResolveEnvVars(ctx *MaterializeContext) (map[string]string, []SourceEntry, error) {
	envCfg := ctx.Effective.Env
	discovered := ctx.DiscoveredEnv

	files := envCfg.Files
	if len(files) == 0 && discovered != nil && discovered.WorkspaceFile != "" {
		files = []string{discovered.WorkspaceFile}
	}

	hasVars := len(envCfg.Vars.Values) > 0 || len(envCfg.Secrets.Values) > 0
	hasRepoFile := discovered != nil && discovered.RepoFiles != nil && discovered.RepoFiles[ctx.RepoName] != ""
	host := hostEnvLayer(ctx)

	if len(files) == 0 && !hasVars && !hasRepoFile && len(ctx.EnvExampleVars) == 0 && (host == nil || len(host.Env.Vars) == 0) {
		return nil, nil, nil
	}

	vars := make(map[string]string)
	var sources []SourceEntry

	// Seed from .env.example pre-pass (lowest-priority layer).
	maps.Copy(vars, ctx.EnvExampleVars)
	sources = append(sources, ctx.EnvExampleSources...)

	for _, f := range files {
		src := filepath.Join(ctx.ConfigDir, f)
		if err := checkContainment(src, ctx.ConfigDir); err != nil {
			return nil, nil, fmt.Errorf("env file %q: %w", f, err)
		}

		parsed, err := parseEnvFile(src)
		if err != nil {
			return nil, nil, fmt.Errorf("reading env file %s: %w", f, err)
		}
		for k, v := range parsed {
			vars[k] = v
		}
		hash, err := HashFile(src)
		if err != nil {
			return nil, nil, fmt.Errorf("hashing env file %s: %w", f, err)
		}
		sources = append(sources, SourceEntry{
			Kind:         SourceKindPlaintext,
			SourceID:     f,
			VersionToken: hash,
		})
	}

	// Post-resolver, MaybeSecret.Secret holds the resolved plaintext
	// wrapped in secret.Value. Its String method redacts to "***" by
	// design; for the env materializer we need the actual bytes to
	// land in the .local.env file, so reach through reveal.
	// UnsafeReveal. Plain values pass through unchanged.
	//
	// Every vars/secrets entry is recorded as a SourceEntry so the
	// fingerprint rolls up the post-resolve state. Vault-resolved
	// MaybeSecrets carry a Token field copied from
	// vault.VersionToken; plaintext entries synthesize a content-hash
	// VersionToken from the materialized string so the rollup can
	// tell inline-plaintext rotations from file-source rotations.
	// A marked value is omitted rather than written as an empty string.
	// Blanking is the more dangerous default: a downstream consumer cannot tell
	// an unconfigured credential from a configured empty one, whereas absence
	// fails closer to the cause. The key's record is carried on the context so
	// the writer can put one in the assignment's place.
	unresolved := make(map[string]unresolvedEnvKey)
	for _, k := range sortedKeys(envCfg.Vars.Values) {
		v := envCfg.Vars.Values[k]
		sources = append(sources, sourceForMaybeSecret("workspace.toml:env.vars."+k, v))
		if u := v.Unresolved; u != nil {
			// Delete rather than skip: a lower-priority layer (a .env.example
			// seed, an env file) may already have put a placeholder here, and
			// shipping that in place of the real secret would be a quieter
			// version of the same confusion omission exists to prevent.
			delete(vars, k)
			unresolved[k] = unresolvedEnvKey{Scope: "env.vars", Record: recordForMark(u)}
			continue
		}
		vars[k] = maybeSecretString(v)
	}
	for _, k := range sortedKeys(envCfg.Secrets.Values) {
		v := envCfg.Secrets.Values[k]
		sources = append(sources, sourceForMaybeSecret("workspace.toml:env.secrets."+k, v))
		if u := v.Unresolved; u != nil {
			delete(vars, k)
			unresolved[k] = unresolvedEnvKey{Scope: "env.secrets", Record: recordForMark(u)}
			continue
		}
		vars[k] = maybeSecretString(v)
	}
	ctx.UnresolvedEnv = unresolved

	if hasRepoFile {
		repoEnvPath := discovered.RepoFiles[ctx.RepoName]
		parsed, err := parseEnvFile(repoEnvPath)
		if err != nil {
			return nil, nil, fmt.Errorf("reading discovered repo env file %s: %w", repoEnvPath, err)
		}
		for k, v := range parsed {
			vars[k] = v
		}
		hash, err := HashFile(repoEnvPath)
		if err != nil {
			return nil, nil, fmt.Errorf("hashing discovered repo env file %s: %w", repoEnvPath, err)
		}
		sources = append(sources, SourceEntry{
			Kind:         SourceKindPlaintext,
			SourceID:     repoEnvPath,
			VersionToken: hash,
		})
	}

	// The host-local layer comes after everything above, the discovered repo
	// env file included: it is the one machine's last word on a key.
	if host != nil {
		sources = append(sources, applyHostEnvTable(vars, unresolved, "env", host.Env)...)
	}

	// A discovered repo env file is the highest-priority config layer, so a key
	// it supplies is resolved after all: drop the record rather than write one
	// beside a real assignment for the same key.
	for k := range unresolved {
		if _, ok := vars[k]; ok {
			delete(unresolved, k)
		}
	}

	// "Nothing to write" now means no assignments AND no records. A repo whose
	// keys are all unresolved reaches here with an empty map and a full record
	// set, and that is the exact case this work exists to serve: it must still
	// produce a file.
	if len(vars) == 0 && len(unresolved) == 0 {
		return nil, nil, nil
	}

	return vars, sources, nil
}

// recordForMark converts a resolver mark into the record shape written into a
// generated file. It drops the provider kind: the record's audience is someone
// reading the file for a specific variable, and the run-scoped report is where
// the provider's identity and its remedy belong.
func recordForMark(u *config.Unresolved) envformat.Record {
	return envformat.Record{
		Level:       string(u.Level),
		Cause:       string(u.Cause),
		Description: u.Description,
	}
}

// sortedKeys returns the keys of a MaybeSecret map in lexical order.
// Used to make sources/provenance lists deterministic regardless of
// Go's map-iteration randomization.
func sortedKeys(m map[string]config.MaybeSecret) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// sourceForMaybeSecret builds a SourceEntry for a MaybeSecret value.
//
// For vault-resolved MaybeSecrets (ms.IsSecret() && ms.Token.Token != ""),
// the SourceEntry uses the vault kind with the provider-opaque
// VersionToken.Token and Provenance. The SourceID is the value's
// secret.Origin ProviderName + "/" + Key (consistent with Issue 5's
// Infisical backend), falling back to the supplied location-based
// fallback when Origin is empty.
//
// For plaintext (or auto-wrapped plaintext in secrets tables), the
// VersionToken is a SHA-256 hex of the resolved plaintext bytes. That
// bytestream is already present in memory via maybeSecretString in
// the caller, but computing the hash here keeps the plaintext local
// to this function — no callers of SourceEntry ever see the bytes.
func sourceForMaybeSecret(fallbackLocation string, ms config.MaybeSecret) SourceEntry {
	if ms.IsSecret() && ms.Token.Token != "" {
		origin := ms.Secret.Origin()
		sourceID := fmt.Sprintf("%s/%s", origin.ProviderName, origin.Key)
		// An unset Origin yields "/", which is useless for the user.
		// Fall back to the caller-supplied location in that case.
		if origin.ProviderName == "" && origin.Key == "" {
			sourceID = fallbackLocation
		}
		return SourceEntry{
			Kind:         SourceKindVault,
			SourceID:     sourceID,
			VersionToken: ms.Token.Token,
			Provenance:   ms.Token.Provenance,
		}
	}
	// Plaintext (literal or auto-wrapped in a *.secrets table). The
	// VersionToken hashes the revealed bytes so two configs with the
	// same plaintext produce the same rollup; this lets status
	// detect plaintext rotation (the hash changes when a user edits
	// the TOML value) without persisting the plaintext itself.
	plain := maybeSecretString(ms)
	sum := sha256.Sum256([]byte(plain))
	return SourceEntry{
		Kind:         SourceKindPlaintext,
		SourceID:     fallbackLocation,
		VersionToken: hex.EncodeToString(sum[:]),
	}
}

// Materialize reads env files and inline vars, merges them with discovered env
// files, and writes the result to each resolved secret-output target for the
// repo (defaulting to {repoDir}/.local.env in dotenv form). Returns the list of
// written file paths, or nil if there is nothing to write.
//
// Ordering is security-load-bearing: for every custom target name (one not
// matched by the managed "*.local*" base pattern) git-ignore coverage is
// recorded BEFORE any secret bytes are written, and a custom target on a
// non-git tree -- where coverage cannot be confirmed -- is a fail-closed
// refusal rather than a silent unprotected write.
func (e *EnvMaterializer) Materialize(ctx *MaterializeContext) ([]string, error) {
	// A review instance gets no env-output file in any format: the session
	// needs none, and every one would hold the repo's whole resolved env.
	if ctx.ReviewEnv {
		return nil, nil
	}
	if err := e.runEnvExamplePrePass(ctx); err != nil {
		return nil, err
	}

	vars, sources, err := ResolveEnvVars(ctx)
	if err != nil {
		return nil, err
	}
	// Records alone are enough to require a file. A repo whose keys are ALL
	// unresolved resolves to no assignments at all, and returning early there
	// would leave the contributor this work serves with no file and no account
	// of why.
	if len(vars) == 0 && len(ctx.UnresolvedEnv) == 0 {
		return nil, nil
	}

	// Build an ordered item slice (sorted keys) shared by every writer so
	// output is deterministic and the default dotenv target stays byte-identical
	// to niwa's historical .local.env. Records are sorted into the same stream
	// as assignments, so a record sits exactly where the assignment it replaces
	// would have been — which is where someone scanning the file for that
	// variable is already looking.
	keys := make([]string, 0, len(vars)+len(ctx.UnresolvedEnv))
	for k := range vars {
		keys = append(keys, k)
	}
	for k := range ctx.UnresolvedEnv {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	items := make([]envformat.Item, 0, len(keys))
	for _, k := range keys {
		if u, ok := ctx.UnresolvedEnv[k]; ok {
			rec := u.Record
			items = append(items, envformat.Item{Key: k, Record: &rec})
			continue
		}
		items = append(items, envformat.Item{Key: k, Value: vars[k]})
	}

	targets := config.EffectiveEnvOutput(ctx.GlobalEnvOutput, ctx.Config, ctx.RepoName)

	// Validate every target path and collect the custom (non-"*.local*") names
	// up front, then establish coverage for the whole set before any write so
	// no secret file lands ahead of its exclude line.
	absTargets := make([]string, len(targets))
	var customPatterns []string
	for i, tgt := range targets {
		abs, err := safeTargetPath(ctx.RepoDir, tgt.Path)
		if err != nil {
			return nil, fmt.Errorf("env output target %q for repo %s: %w", tgt.Path, ctx.RepoName, err)
		}
		absTargets[i] = abs
		if !matchedByBasePattern(tgt.Path) {
			customPatterns = append(customPatterns, gitexclude.Pattern(tgt.Path))
		}
	}
	if len(customPatterns) > 0 {
		if !gitexclude.IsGitRepo(runContext(ctx.Context), ctx.RepoDir) {
			return nil, fmt.Errorf("repo %s: custom secret-output target requires a git repository to guarantee git invisibility, but %s is not a git repository", ctx.RepoName, ctx.RepoDir)
		}
	}
	if len(vars) > 0 {
		if err := coverBeforeWrite(ctx.Context, ctx.RepoDir, envTargetNames(targets), customPatterns...); err != nil {
			return nil, err
		}
	}

	var written []string
	for i, tgt := range targets {
		abs := absTargets[i]
		if err := os.MkdirAll(filepath.Dir(abs), 0o700); err != nil {
			return nil, fmt.Errorf("creating parent dir for env output %q: %w", tgt.Path, err)
		}
		data, err := envformat.MarshalItems(string(tgt.Format), items)
		if err != nil {
			return nil, fmt.Errorf("serializing env output %q for repo %s: %w", tgt.Path, ctx.RepoName, err)
		}
		if err := os.WriteFile(abs, data, secretFileMode); err != nil {
			return nil, fmt.Errorf("writing env output %q: %w", tgt.Path, err)
		}
		ctx.recordSources(abs, sources)
		// Only custom names (not already matched by the base "*.local*"
		// pattern) need an extra exclude entry. Recording the default
		// .local.env here would add a redundant exclude line and change the
		// managed block for repos that configured nothing -- so a repo with no
		// env_output keeps the exact pre-feature exclude coverage.
		if !matchedByBasePattern(tgt.Path) {
			ctx.EnvOutputs = append(ctx.EnvOutputs, gitexclude.Pattern(tgt.Path))
		}
		written = append(written, abs)
	}

	return written, nil
}

// coverBeforeWrite makes sure git ignores what is about to be written into the
// repository at dir. A writer whose file can hold a value calls it before the
// first write and stops on its error, so a run that fails or is killed right
// after leaves nothing `git add` would pick up. names is what the error says
// isn't being written; patterns are the names "*.local*" doesn't match.
// ctx says whether the error may hold what git printed, and its end stops the
// wait for the ignore file's lock.
func coverBeforeWrite(ctx context.Context, dir, names string, patterns ...string) error {
	if err := gitexclude.EnsureRepoExclude(runContext(ctx), dir, patterns...); err != nil {
		return fmt.Errorf("not writing %s in %s, because git can't be told to ignore it: %w", names, dir, childoutput.For(ctx, err))
	}
	return nil
}

// envTargetNames lists the targets' paths for a message.
func envTargetNames(targets []config.ResolvedTarget) string {
	names := make([]string, len(targets))
	for i, t := range targets {
		names[i] = t.Path
	}
	return strings.Join(names, ", ")
}

// matchedByBasePattern reports whether a target path is already covered by the
// managed "*.local*" base exclude pattern (its base name contains ".local").
// Such targets need no extra ignore entry; everything else is a "custom" name.
func matchedByBasePattern(p string) bool {
	return strings.Contains(filepath.Base(p), ".local")
}

// safeTargetPath validates an operator-supplied, repo-relative target path and
// returns its absolute location under repoDir. A workspace config is untrusted
// input, so the guard rejects absolute paths, paths that escape the repo after
// cleaning, and paths that escape via a symlinked parent directory (resolved
// with EvalSymlinks). It fails closed -- callers must not write when it errors.
func safeTargetPath(repoDir, target string) (string, error) {
	if target == "" {
		return "", fmt.Errorf("target path is empty")
	}
	if filepath.IsAbs(target) {
		return "", fmt.Errorf("target path must be relative, got absolute path")
	}
	clean := filepath.Clean(target)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("target path escapes the repository")
	}
	joined := filepath.Join(repoDir, clean)

	rootResolved, err := filepath.EvalSymlinks(repoDir)
	if err != nil {
		return "", fmt.Errorf("resolving repo dir: %w", err)
	}
	// Resolve symlinks on the deepest existing ancestor of the target (the
	// target file itself may not exist yet) and assert it stays within the repo.
	ancestor := joined
	for {
		if _, err := os.Lstat(ancestor); err == nil {
			break
		}
		parent := filepath.Dir(ancestor)
		if parent == ancestor {
			break
		}
		ancestor = parent
	}
	ancestorResolved, err := filepath.EvalSymlinks(ancestor)
	if err != nil {
		return "", fmt.Errorf("resolving target ancestor: %w", err)
	}
	rel, err := filepath.Rel(rootResolved, ancestorResolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("target path escapes the repository via a symlink")
	}
	return joined, nil
}

// parseEnvFile reads a file and parses KEY=VALUE lines. Lines starting with #
// and blank lines are skipped. It is the assignments-only wrapper over
// parseEnvFileWithRecords, kept so the several callers that have no use for
// records are untouched.
func parseEnvFile(path string) (map[string]string, error) {
	vars, _, err := parseEnvFileWithRecords(path)
	return vars, err
}

// parseEnvFileWithRecords reads a dotenv file and returns both its assignments
// and any unresolved-key records it carries.
//
// The comment branch is what makes a record structurally incapable of
// corrupting a neighbour: a '#' line is discarded before strings.Cut ever sees
// it, so no assignment before or after a record can change by a byte, wherever
// in the file the record sits.
//
// Records are recovered only from the dotenv form. The json and shell writers
// emit a record in their own format, but niwa's reader has always been
// dotenv-only and stays that way; a record in those files is for a person, not
// for niwa.
func parseEnvFileWithRecords(path string) (map[string]string, map[string]envformat.Record, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}

	vars := make(map[string]string)
	records := make(map[string]envformat.Record)
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#") {
			// ParseRecord revalidates every field and rejects anything that is
			// not a well-formed record, so an ordinary comment (including one
			// that merely starts with the prefix) contributes nothing.
			if key, rec, ok := envformat.ParseRecord(line); ok {
				records[key] = rec
			}
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		vars[key] = value
	}
	return vars, records, nil
}

// localRename inserts ".local" before the file extension. Files without an
// extension get ".local" appended. This ensures distributed files match the
// *.local* gitignore pattern in target repos.
//
//	"design.md"    -> "design.local.md"
//	"config.json"  -> "config.local.json"
//	"Makefile"     -> "Makefile.local"
//	".eslintrc"    -> ".eslintrc.local"
func localRename(filename string) string {
	ext := filepath.Ext(filename)
	if ext == "" || ext == filename {
		// No extension or dotfile where the whole name is the "extension" (e.g., ".eslintrc").
		return filename + ".local"
	}
	base := strings.TrimSuffix(filename, ext)
	if base == "" {
		// Dotfile like ".eslintrc" where Ext returns the whole name.
		return filename + ".local"
	}
	return base + ".local" + ext
}

// FilesMaterializer copies arbitrary files from the config directory into a
// repository directory. It reads source-to-destination mappings from the
// effective config and applies .local renaming when the destination is a
// directory (ends with /).
//
// Stderr, if non-nil, receives one-line notices when the materializer
// rewrites a user-written destination to include the ".local" infix.
// When nil, notices go to os.Stderr. Tests set this to a bytes.Buffer
// to capture output.
type FilesMaterializer struct {
	Stderr io.Writer

	// noticed tracks destination paths that already emitted a .local
	// injection notice for the current Materialize call, so a repeated
	// [files] entry for the same destination does not re-notify.
	noticed map[string]bool
}

// Name returns the materializer identifier.
func (f *FilesMaterializer) Name() string {
	return "files"
}

// stderr returns the writer to use for diagnostic notices, defaulting
// to os.Stderr when no writer has been wired into the struct.
func (f *FilesMaterializer) stderr() io.Writer {
	if f.Stderr != nil {
		return f.Stderr
	}
	return os.Stderr
}

// noteLocalInfix emits a one-line notice that the user-written
// destination path was rewritten to include ".local". It is a no-op
// when original == rewritten (the path already contained the infix)
// or when the same rewritten destination has already been noticed in
// this Materialize call.
func (f *FilesMaterializer) noteLocalInfix(original, rewritten string) {
	if original == rewritten {
		return
	}
	if f.noticed[rewritten] {
		return
	}
	if f.noticed == nil {
		f.noticed = map[string]bool{}
	}
	f.noticed[rewritten] = true
	fmt.Fprintf(f.stderr(),
		"note: files destination %q rewritten to %q for .local infix (secret-bearing files must match *.local* gitignore pattern)\n",
		original, rewritten)
}

// Materialize copies files from configDir to repoDir based on effective file
// mappings. Returns the list of written file paths.
func (f *FilesMaterializer) Materialize(ctx *MaterializeContext) ([]string, error) {
	files := ctx.Effective.Files
	if len(files) == 0 {
		return nil, nil
	}

	// Reset the per-call notice dedup set so a fresh Materialize
	// run starts from a clean slate; the same struct is reused across
	// repos in Applier.runPipeline.
	f.noticed = map[string]bool{}

	var written []string

	// Sort source keys for deterministic output.
	sources := make([]string, 0, len(files))
	for src := range files {
		sources = append(sources, src)
	}
	sort.Strings(sources)

	// niwa can't tell what a distributed file holds, so each counts as one
	// that can hold a value.
	var dests []string
	for _, src := range sources {
		if files[src] != "" {
			dests = append(dests, files[src])
		}
	}
	if len(dests) > 0 {
		if err := coverBeforeWrite(ctx.Context, ctx.RepoDir, "[files] "+strings.Join(dests, ", ")); err != nil {
			return nil, err
		}
	}

	for _, src := range sources {
		dest := files[src]
		if dest == "" {
			continue // removed by per-repo override
		}

		isDir := strings.HasSuffix(src, "/")

		if isDir {
			w, err := f.materializeDir(ctx, src, dest)
			if err != nil {
				return nil, err
			}
			written = append(written, w...)
		} else {
			w, err := f.materializeFile(ctx, src, dest)
			if err != nil {
				return nil, err
			}
			written = append(written, w...)
		}
	}

	return written, nil
}

// writeManagedFile is the shared copy core for distributed files: it validates
// that targetPath stays within ctx.RepoDir, creates parent directories, writes
// data with the restrictive secretFileMode, and records (sourceID, content
// hash) for drift fingerprinting. The per-level rename strategy (the per-repo
// .local infix vs. verbatim at the non-repo levels) is applied by the caller
// before it computes targetPath; this helper is rename-agnostic so the repo and
// non-repo paths share one implementation of the actual file I/O and tracking.
func (ctx *MaterializeContext) writeManagedFile(targetPath, sourceID string, data []byte) error {
	if err := checkContainment(targetPath, ctx.RepoDir); err != nil {
		return fmt.Errorf("file destination %q: %w", targetPath, err)
	}

	defer ctx.writes.begin(targetPath)()
	targetDir := filepath.Dir(targetPath)
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return fmt.Errorf("creating directory %s: %w", targetDir, err)
	}

	if err := os.WriteFile(targetPath, data, secretFileMode); err != nil {
		return fmt.Errorf("writing file %s: %w", targetPath, err)
	}

	// Record the source (path + content-hash) for fingerprinting.
	// Hashing the already-loaded bytes avoids a second file read.
	sum := sha256.Sum256(data)
	ctx.recordSources(targetPath, []SourceEntry{{
		Kind:         SourceKindPlaintext,
		SourceID:     sourceID,
		VersionToken: "sha256:" + hex.EncodeToString(sum[:]),
	}})
	return nil
}

// materializeFile copies a single file from the config directory to the repo,
// applying the per-repo .local rename strategy.
func (f *FilesMaterializer) materializeFile(ctx *MaterializeContext, src, dest string) ([]string, error) {
	srcPath := filepath.Join(ctx.ConfigDir, src)
	if err := checkContainment(srcPath, ctx.ConfigDir); err != nil {
		return nil, fmt.Errorf("file source %q: %w", src, err)
	}

	data, err := os.ReadFile(srcPath)
	if err != nil {
		return nil, fmt.Errorf("reading file %s: %w", src, err)
	}

	var targetPath string
	if strings.HasSuffix(dest, "/") {
		// Directory destination: auto-rename with .local.
		targetDir := filepath.Join(ctx.RepoDir, dest)
		targetPath = filepath.Join(targetDir, localRename(filepath.Base(src)))
	} else {
		// Explicit filename: inject .local before the extension if
		// the user-written path doesn't already contain it. An
		// injected .local takes precedence over the user's literal
		// basename so every materialized file matches the *.local*
		// gitignore pattern maintained by `niwa create`.
		destDir, destBase := filepath.Split(dest)
		rewritten := injectLocalInfix(destBase)
		if rewritten != destBase {
			f.noteLocalInfix(dest, filepath.Join(destDir, rewritten))
		}
		targetPath = filepath.Join(ctx.RepoDir, destDir, rewritten)
	}

	if err := ctx.writeManagedFile(targetPath, src, data); err != nil {
		return nil, err
	}
	return []string{targetPath}, nil
}

// materializeVerbatimFiles copies the given source-to-destination mappings into
// ctx.RepoDir VERBATIM: the destination name the author wrote is used as-is, with
// no .local infix inserted. It is the non-repo (workspace-root and instance-root)
// counterpart to FilesMaterializer's per-repo .local copy, sharing the same
// containment, write, and source-recording core (writeManagedFile). Source and
// destination containment are enforced exactly as the repo path enforces them.
// Empty-string destinations are skipped (removal semantics). Returns the written
// paths so the caller can track them as managed files.
func materializeVerbatimFiles(ctx *MaterializeContext, files map[string]string) ([]string, error) {
	if len(files) == 0 {
		return nil, nil
	}

	// Sort source keys for deterministic output.
	sources := make([]string, 0, len(files))
	for src := range files {
		sources = append(sources, src)
	}
	sort.Strings(sources)

	var written []string
	for _, src := range sources {
		dest := files[src]
		if dest == "" {
			continue // removed via empty-string override
		}
		var (
			w   []string
			err error
		)
		if strings.HasSuffix(src, "/") {
			w, err = materializeVerbatimDir(ctx, src, dest)
		} else {
			w, err = materializeVerbatimFile(ctx, src, dest)
		}
		if err != nil {
			return nil, err
		}
		written = append(written, w...)
	}
	return written, nil
}

// materializeVerbatimFile copies a single file verbatim (no .local rename).
func materializeVerbatimFile(ctx *MaterializeContext, src, dest string) ([]string, error) {
	srcPath := filepath.Join(ctx.ConfigDir, src)
	if err := checkContainment(srcPath, ctx.ConfigDir); err != nil {
		return nil, fmt.Errorf("file source %q: %w", src, err)
	}

	data, err := os.ReadFile(srcPath)
	if err != nil {
		return nil, fmt.Errorf("reading file %s: %w", src, err)
	}

	// Verbatim: a directory destination (trailing /) places the file under its
	// own basename unchanged; an explicit destination is used as written.
	var targetPath string
	if strings.HasSuffix(dest, "/") {
		targetPath = filepath.Join(ctx.RepoDir, dest, filepath.Base(src))
	} else {
		targetPath = filepath.Join(ctx.RepoDir, dest)
	}

	if err := ctx.writeManagedFile(targetPath, src, data); err != nil {
		return nil, err
	}
	return []string{targetPath}, nil
}

// materializeVerbatimDir walks a source directory and copies each file verbatim
// (no .local rename), preserving directory structure under dest.
func materializeVerbatimDir(ctx *MaterializeContext, src, dest string) ([]string, error) {
	srcDir := filepath.Join(ctx.ConfigDir, strings.TrimSuffix(src, "/"))
	if err := checkContainment(srcDir, ctx.ConfigDir); err != nil {
		return nil, fmt.Errorf("directory source %q: %w", src, err)
	}

	var written []string
	walkErr := filepath.Walk(srcDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return fmt.Errorf("computing relative path: %w", err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("reading %s: %w", path, err)
		}
		targetPath := filepath.Join(ctx.RepoDir, strings.TrimSuffix(dest, "/"), rel)
		sourceID := filepath.Join(strings.TrimSuffix(src, "/"), rel)
		if err := ctx.writeManagedFile(targetPath, sourceID, data); err != nil {
			return err
		}
		written = append(written, targetPath)
		return nil
	})
	if walkErr != nil {
		return nil, fmt.Errorf("walking directory %s: %w", src, walkErr)
	}
	return written, nil
}

// materializeDir walks a source directory and copies each file to the
// destination, preserving directory structure and applying .local renaming.
func (f *FilesMaterializer) materializeDir(ctx *MaterializeContext, src, dest string) ([]string, error) {
	srcDir := filepath.Join(ctx.ConfigDir, strings.TrimSuffix(src, "/"))
	if err := checkContainment(srcDir, ctx.ConfigDir); err != nil {
		return nil, fmt.Errorf("directory source %q: %w", src, err)
	}

	var written []string

	err := filepath.Walk(srcDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}

		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return fmt.Errorf("computing relative path: %w", err)
		}

		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("reading %s: %w", path, err)
		}

		// Apply .local renaming to every file so the output matches
		// the *.local* gitignore pattern regardless of how the user
		// wrote the destination. injectLocalInfix is a no-op when
		// the basename already contains ".local".
		dir := filepath.Dir(rel)
		baseName := filepath.Base(rel)
		renamed := injectLocalInfix(baseName)
		if renamed != baseName {
			var originalRel, rewrittenRel string
			if dir == "." {
				originalRel = filepath.Join(dest, baseName)
				rewrittenRel = filepath.Join(dest, renamed)
			} else {
				originalRel = filepath.Join(dest, dir, baseName)
				rewrittenRel = filepath.Join(dest, dir, renamed)
			}
			f.noteLocalInfix(originalRel, rewrittenRel)
		}
		var targetPath string
		if strings.HasSuffix(dest, "/") {
			if dir == "." {
				targetPath = filepath.Join(ctx.RepoDir, dest, renamed)
			} else {
				targetPath = filepath.Join(ctx.RepoDir, dest, dir, renamed)
			}
		} else {
			if dir == "." {
				targetPath = filepath.Join(ctx.RepoDir, dest, renamed)
			} else {
				targetPath = filepath.Join(ctx.RepoDir, dest, dir, renamed)
			}
		}

		// Record the source relative to srcDir so the SourceID is stable
		// across platforms and independent of ctx.ConfigDir.
		relFromConfig := filepath.Join(strings.TrimSuffix(src, "/"), rel)
		if err := ctx.writeManagedFile(targetPath, relFromConfig, data); err != nil {
			return err
		}

		written = append(written, targetPath)
		return nil
	})

	if err != nil {
		return nil, fmt.Errorf("walking directory %s: %w", src, err)
	}

	return written, nil
}
