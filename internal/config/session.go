package config

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/tsukumogami/niwa/internal/remoteurl"
)

// The agent-neutral session declaration.
//
// [session] describes what a prepared session is given regardless of which
// agent runs in it. Two tables today: [session.env], the variables a session's
// commands see, and [session.posture], how much the session asks before it
// acts. Each agent's own format is generated from them -- Claude Code's
// settings env block, Codex's shell_environment_policy, Codex's approval_policy
// and sandbox_mode -- so a workspace declares the thing once and each agent
// gets it in the spelling it reads.
//
// It is deliberately not spelled under any agent's namespace. [claude.env]
// stays where it is and keeps its meaning, because it writes into a
// Claude-owned file format and no second agent reads it; what it must not do
// is decide whether another agent's session gets an environment at all. That
// is why the neutral table exists rather than a second consumer being pointed
// at the Claude-named one.

// SessionConfig is the workspace-level [session] table.
//
// It is workspace-scoped, like [mcp]: the environment a session runs with is a
// property of the prepared workspace rather than of one repository inside it,
// and no per-repo override position merges it. A repository that needs its own
// variables has the [env] pipeline, which is per-repo and untouched by this.
type SessionConfig struct {
	Env     SessionEnvConfig     `toml:"env,omitempty"`
	Posture SessionPostureConfig `toml:"posture,omitempty"`

	// DispatchEnv, OnReap, BeforeRemove, Over and Removal are read when
	// niwa launches or removes a session, never at apply. See their types.
	DispatchEnv  SessionDispatchEnvConfig  `toml:"dispatch_env,omitempty"`
	OnReap       SessionOnReapConfig       `toml:"on_reap,omitempty"`
	BeforeRemove SessionBeforeRemoveConfig `toml:"before_remove,omitempty"`
	Over         SessionOverConfig         `toml:"over,omitempty"`
	// Answers is [session.answers.*]: commands the observer asks about a
	// session it would get moving. See SessionAnswersConfig.
	Answers   SessionAnswersConfig   `toml:"answers,omitempty"`
	Removal   SessionRemovalConfig   `toml:"removal,omitempty"`
	Admission SessionAdmissionConfig `toml:"admission,omitempty"`

	// DispatchProfiles is [session.dispatch_profiles.<name>], keyed by the
	// profile name. Like DispatchEnv it is read only when `niwa dispatch`
	// launches a worker with a profile, never at apply. See
	// SessionDispatchProfile.
	DispatchProfiles map[string]SessionDispatchProfile `toml:"dispatch_profiles,omitempty"`

	// DefaultDispatchProfile names the profile a `niwa dispatch` takes when it
	// names none with --profile. It must name a declared profile. It applies
	// to `niwa dispatch` only: `niwa watch`'s launches, `niwa resume` and
	// `niwa retask` never read it. Empty means no default.
	DefaultDispatchProfile string `toml:"default_dispatch_profile,omitempty"`
}

// SessionAdmissionConfig is [session.admission]: what a launch the free-disk
// floor refuses tells the person beyond the reap verdicts. It is read only
// when a launch is refused, never at apply.
//
// WayOut is one line of free text, for example where this workspace's caches
// and session transcripts live. It is printed after the verdicts, with
// control characters stripped, cut to 200 characters and scrubbed.
//
// DiskFloorGiB is this workspace's free-disk floor in GiB. It applies when the
// machine config sets none; the machine's value wins when both are set. 0
// (absent) means unset, and a negative value is refused when the config loads.
// There is no enabled key here: only the machine turns the check off, and an
// enabled key in this table is ignored like any other unknown key.
type SessionAdmissionConfig struct {
	WayOut       string `toml:"way_out,omitempty"`
	DiskFloorGiB int    `toml:"disk_floor_gib,omitempty"`
}

// The two values [session.removal] accepts for ignored_files and job_scratch.
// An empty value means RemovalDisposable.
const (
	RemovalDisposable = "disposable"
	RemovalUnique     = "unique"
)

// SessionRemovalConfig is [session.removal]: how niwa classifies what it finds
// in a unit it is about to remove. It is read only when niwa removes a unit,
// never at apply.
//
// IgnoredFiles decides whether a git-ignored path outside a build tree is
// disposable (the default) or unique. JobScratch decides the same for job
// scratch in a unit that has no handoff brief. Each takes RemovalDisposable,
// RemovalUnique, or empty for the default.
//
// Disposable adds workspace patterns whose matches count as disposable. Each
// entry needs a non-empty review naming the review that added the pattern.
// That field is an audit trail, not a control: niwa checks only that it is
// there.
//
// Unique adds workspace patterns whose matches count as unique work, in the
// same grammar and with the same review requirement. A match keeps the unit
// and wins over every disposable reading of the same path: the git-ignored
// default, shipped and workspace disposable patterns, generated files and
// build trees.
//
// ProofRemotes are URL prefixes, each an https:// or ssh:// URL ending in "/"
// with a host and at least one path segment, under which a repository's
// remote counts as proof that a commit exists elsewhere, beside the clone URL
// the configuration gives it (for people who push to forks). Empty by
// default; a prefix that doesn't parse is a configuration error.
//
// Trim turns the trim of idle build trees in units that stay on (the default,
// when it's left out) or off. TrimAfter is how long a build tree must go
// without a write before the trim may remove it, "24h" when empty; a value
// that doesn't parse or isn't positive is a configuration error.
//
// WaitKeep is how long after a koto wait was recorded the removal keep it
// gives is shown due, for a wait with no time item (a wait with one is due at
// its earliest time), "336h" when empty. Past it the keep still keeps. A value
// that doesn't parse or isn't positive is a configuration error.
//
// KeptSetMaxGiB is the kept set's total size limit in GiB, for the
// workspace's whole store under ~/.niwa/w-<key>/kept-files/. 0 (absent)
// means DefaultKeptSetMaxGiB, and a negative value or one above
// MaxKeptSetGiB is refused when the config loads. There is no unlimited value: the kept set stays bounded in
// size as well as in time.
//
// ConfirmSession, when set, makes niwa cleanup stop for a session whose
// record it can't confirm or that has a second id. ConfirmSessionKoto is the
// only value. It is a pointer so that an empty value is refused as any other
// unknown one is, and only a configuration without the key means off.
type SessionRemovalConfig struct {
	IgnoredFiles  string              `toml:"ignored_files,omitempty"`
	JobScratch    string              `toml:"job_scratch,omitempty"`
	Disposable    []DisposablePattern `toml:"disposable,omitempty"`
	Unique        []UniquePattern     `toml:"unique,omitempty"`
	ProofRemotes  []string            `toml:"proof_remotes,omitempty"`
	Trim          *bool               `toml:"trim,omitempty"`
	TrimAfter     string              `toml:"trim_after,omitempty"`
	WaitKeep      string              `toml:"wait_keep,omitempty"`
	KeptSetMaxGiB int                 `toml:"kept_set_max_gib,omitempty"`

	ConfirmSession *string `toml:"confirm_session,omitempty"`
}

// ConfirmSessionKoto is the value of [session.removal] confirm_session that
// has niwa cleanup ask koto for its record of the session.
const ConfirmSessionKoto = "koto"

// ConfirmsSession reports whether niwa cleanup has to confirm the session it
// removes. The key's presence decides, since loading refuses any value but
// ConfirmSessionKoto.
func (r SessionRemovalConfig) ConfirmsSession() bool { return r.ConfirmSession != nil }

// DefaultKeptSetMaxGiB is the kept set's size limit when [session.removal]
// sets no kept_set_max_gib. A kept file is one a unit named on purpose, a
// note, a log or a report, mostly kilobytes to megabytes, so a month of
// reaps stays far below it, while a stray build output or data set reaches
// it soon. At a third of admission's 15 GiB free-disk floor
// (admission.DefaultDiskFloorGiB), a full kept set alone can't take a host
// below that floor.
const DefaultKeptSetMaxGiB = 5

// MaxKeptSetGiB is the largest kept_set_max_gib the load accepts. The kept
// set holds files a unit named on purpose, so a workspace that needs more
// than this is keeping data sets, not results, and the files belong
// somewhere other than ~/.niwa. A larger value is refused when the config
// loads.
const MaxKeptSetGiB = 100

// KeptSetMaxBytes returns the kept set's size limit in bytes. The load
// refused a negative value, so anything not positive reads as the default.
func (s SessionRemovalConfig) KeptSetMaxBytes() int64 {
	gib := s.KeptSetMaxGiB
	if gib <= 0 {
		gib = DefaultKeptSetMaxGiB
	}
	return int64(gib) << 30
}

// DefaultTrimAfter is how long a build tree must go without a write before
// the trim may remove it, when [session.removal] sets no trim_after.
const DefaultTrimAfter = 24 * time.Hour

// TrimEnabled reports whether the trim runs. It does unless trim = false.
func (s SessionRemovalConfig) TrimEnabled() bool {
	return s.Trim == nil || *s.Trim
}

// TrimAfterDuration returns the idle time a build tree needs before the trim
// may remove it. The load refused a value that doesn't parse or isn't
// positive, so anything else reads as the default.
func (s SessionRemovalConfig) TrimAfterDuration() time.Duration {
	if d, err := time.ParseDuration(strings.TrimSpace(s.TrimAfter)); err == nil && d > 0 {
		return d
	}
	return DefaultTrimAfter
}

// DefaultWaitKeep is how long after a koto wait was recorded its removal
// keep is shown due, for a wait with no time item, when [session.removal]
// sets no wait_keep: the 14 days niwa's own wait record and an interactive
// mode are looked at after.
const DefaultWaitKeep = 336 * time.Hour

// WaitKeepDuration returns how long after a koto wait was recorded its keep
// is shown due. The load refused a value that doesn't parse or isn't
// positive, so anything else reads as the default.
func (s SessionRemovalConfig) WaitKeepDuration() time.Duration {
	if d, err := time.ParseDuration(strings.TrimSpace(s.WaitKeep)); err == nil && d > 0 {
		return d
	}
	return DefaultWaitKeep
}

// DisposablePattern is one [[session.removal.disposable]] entry: a relative,
// slash-separated glob whose segments are each "**" or a path.Match pattern,
// and the review that added it. One trailing "/" is allowed.
type DisposablePattern struct {
	Pattern string `toml:"pattern"`
	Review  string `toml:"review"`
}

// UniquePattern is one [[session.removal.unique]] entry: the same shape and
// glob grammar as DisposablePattern, for paths that count as unique work.
type UniquePattern struct {
	Pattern string `toml:"pattern"`
	Review  string `toml:"review"`
}

// IgnoredUnique reports whether a git-ignored path outside a build tree is
// unique. The default, an empty value, is disposable.
func (s SessionRemovalConfig) IgnoredUnique() bool {
	return s.IgnoredFiles == RemovalUnique
}

// JobScratchUnique reports whether job scratch in a unit with no handoff brief
// is unique. The default, an empty value, is disposable.
func (s SessionRemovalConfig) JobScratchUnique() bool {
	return s.JobScratch == RemovalUnique
}

// SessionDispatchProfile is one [session.dispatch_profiles.<name>] table:
// what a dispatch that selects the profile removes from the launched session,
// and the one setting it may give it.
//
// The keys name what is removed or set, not how an agent spells it. The
// per-agent spelling lives in internal/agentplan, so the workspace file states
// intent and an agent without a spelling refuses the profile instead of
// ignoring it. Nothing here can grant a tool.
//
// DropTools names whole tools, each matching ValidateProfileToolName.
// DropBundledSkills removes the agent's bundled skills. DropAccountConnectors
// stops the account-level connectors from loading. AutoCompactWindow is the
// Claude Code compaction window, written as CLAUDE_CODE_AUTO_COMPACT_WINDOW in
// the launch settings document's env object and nowhere else. A profile must
// declare at least one drop or the window.
type SessionDispatchProfile struct {
	DropTools             []string          `toml:"drop_tools,omitempty"`
	DropBundledSkills     bool              `toml:"drop_bundled_skills,omitempty"`
	DropAccountConnectors bool              `toml:"drop_account_connectors,omitempty"`
	AutoCompactWindow     AutoCompactWindow `toml:"auto_compact_window,omitempty"`
}

// IsEmpty reports whether the profile declares no drop and no setting.
func (p SessionDispatchProfile) IsEmpty() bool {
	return len(p.DropTools) == 0 && !p.DropBundledSkills && !p.DropAccountConnectors && !p.AutoCompactWindow.IsSet()
}

// AutoCompactWindowEnv is the Claude Code setting a profile's
// auto_compact_window is written as.
const AutoCompactWindowEnv = "CLAUDE_CODE_AUTO_COMPACT_WINDOW"

// MinAutoCompactWindow and MaxAutoCompactWindow bound auto_compact_window,
// both included.
const (
	MinAutoCompactWindow = 100_000
	MaxAutoCompactWindow = 1_000_000
)

// AutoCompactWindow is a profile's auto_compact_window. It holds the value
// exactly as the TOML decoder produced it, so a float or a string reaches
// validateDispatchProfiles and is refused there with the profile and the key
// named, rather than by the decoder with neither.
type AutoCompactWindow struct {
	raw any
}

// NewAutoCompactWindow returns a window set to n.
func NewAutoCompactWindow(n int64) AutoCompactWindow {
	return AutoCompactWindow{raw: n}
}

// UnmarshalTOML keeps the decoded value as it is; validation happens at load.
func (w *AutoCompactWindow) UnmarshalTOML(v any) error {
	w.raw = v
	return nil
}

// MarshalTOML writes a valid window as a TOML integer.
func (w AutoCompactWindow) MarshalTOML() ([]byte, error) {
	n, ok := w.Value()
	if !ok {
		return nil, fmt.Errorf("auto_compact_window holds no integer from %d to %d", MinAutoCompactWindow, MaxAutoCompactWindow)
	}
	return []byte(strconv.FormatInt(n, 10)), nil
}

// IsSet reports whether the profile sets the key at all, valid or not.
func (w AutoCompactWindow) IsSet() bool {
	return w.raw != nil
}

// Value returns the window and true when it is an integer inside the bounds,
// or 0 and false otherwise.
func (w AutoCompactWindow) Value() (int64, bool) {
	n, ok := w.raw.(int64)
	if !ok || n < MinAutoCompactWindow || n > MaxAutoCompactWindow {
		return 0, false
	}
	return n, true
}

// check reports why the set value isn't a window. An integer out of bounds is
// quoted; any other value is described by its kind and never printed.
func (w AutoCompactWindow) check() error {
	bounds := fmt.Sprintf("use an integer from %d to %d", MinAutoCompactWindow, MaxAutoCompactWindow)
	switch v := w.raw.(type) {
	case int64:
		if _, ok := w.Value(); !ok {
			return fmt.Errorf("%q is out of range; %s", strconv.FormatInt(v, 10), bounds)
		}
		return nil
	case float64:
		return fmt.Errorf("a float is not a window; %s", bounds)
	case string:
		return fmt.Errorf("a string is not a window; %s", bounds)
	default:
		return fmt.Errorf("not an integer; %s", bounds)
	}
}

// autoCompactWindowPattern is the only text a recorded window may be: a
// decimal integer with no sign and no leading zero.
var autoCompactWindowPattern = regexp.MustCompile(`^[1-9][0-9]{0,15}$`)

// ValidateAutoCompactWindow reports why value, the text a launch record holds
// for CLAUDE_CODE_AUTO_COMPACT_WINDOW, isn't a window, or nil when it is. The
// error never repeats the value, so a caller that prints it quotes it itself.
func ValidateAutoCompactWindow(value string) error {
	if !autoCompactWindowPattern.MatchString(value) {
		return fmt.Errorf("not a decimal integer")
	}
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil || n < MinAutoCompactWindow || n > MaxAutoCompactWindow {
		return fmt.Errorf("outside %d to %d", MinAutoCompactWindow, MaxAutoCompactWindow)
	}
	return nil
}

// profileNamePattern is what a dispatch profile's name must look like.
var profileNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// ValidProfileName reports whether name has the shape a dispatch profile's
// name has. Config load refuses any other name, so a reader of a profile name
// recorded in a file any same-user process can edit, such as a session
// mapping, uses this to tell a value niwa could have written from one it
// couldn't.
func ValidProfileName(name string) bool {
	return profileNamePattern.MatchString(name)
}

// profileToolNamePatterns are the two shapes a dropped tool's name may take: a
// built-in tool, which starts upper-case, and an MCP tool.
var profileToolNamePatterns = []*regexp.Regexp{
	regexp.MustCompile(`^[A-Z][A-Za-z0-9]*$`),
	regexp.MustCompile(`^mcp__[A-Za-z0-9_-]+$`),
}

// ValidateProfileToolName reports why name may not appear in a dispatch
// profile's drop_tools, or nil when it may. It is the one copy of the grammar:
// config load, the dispatch-time deny-list renderer and resume all call it.
//
// The grammar refuses a lowercase name, which the agent treats as an unusable
// entry, and a scoped rule such as `Bash(git *)`: a scoped rule is a
// permission rule, not a removal, and doesn't belong in a profile.
func ValidateProfileToolName(name string) error {
	for _, p := range profileToolNamePatterns {
		if p.MatchString(name) {
			return nil
		}
	}
	return fmt.Errorf("not a whole-tool name: use a tool name such as \"Artifact\" or \"mcp__server_tool\", with no lowercase start and no scoped rule")
}

// ProfileEnvNames are the environment names a dispatch profile may set in a
// launched worker's environment. A workspace may not declare any of them in
// [session.dispatch_env], as a passthrough or an unset name: the profile owns
// the slot, and a passthrough would both fight the profile for it and let a
// resume accept the value on a record that names no profile.
//
// AutoCompactWindowEnv is among them, though [session.dispatch_env] refuses it
// first as a reserved CLAUDE_ name.
//
// internal/agentplan can't import this package, so a test in internal/cli
// holds this list equal to agentplan.AllProfileEnvNames().
var ProfileEnvNames = []string{AutoCompactWindowEnv, "ENABLE_CLAUDEAI_MCP_SERVERS"}

// SessionPostureConfig is [session.posture]: how much a prepared session asks
// before it acts, and how much of the machine it may touch when it does.
//
// The two keys are separate fields carrying separate declarations because they
// are separate decisions, and the separation is the safety property rather than
// a tidiness preference. Codex's most complete approval suppression --
// approval_policy = "never" paired with sandbox_mode = "danger-full-access" --
// collapses approvals and both the filesystem and network sandboxes into one
// setting, an asymmetry Claude Code's bypassPermissions does not have. A
// generator that read "this workspace wants fewer prompts" out of Approvals and
// inferred a Sandbox from it would therefore switch sandboxing off on the
// strength of a declaration that never mentioned it. Neither field is ever
// derived from the other: each is written only where its own key was set, and a
// workspace that leaves one empty gets no key for it at all.
//
// Both are empty by default and both are opt-in. A workspace that declares
// nothing here has niwa write nothing, and the agent's own defaults -- the ones
// the developer chose for themselves -- apply unchanged. niwa is never the
// reason a session runs with weaker guardrails than that.
//
// The values are niwa's own vocabulary rather than any agent's, and each agent
// maps them into its own spelling; internal/agentplan holds the mapping and the
// accepted set. Approvals: "on-untrusted", "on-failure", "on-request", "never".
// Sandbox: "read-only", "workspace-write", "full-access".
//
// Claude Code's approval posture keeps coming from [claude.settings]
// permissions, which is unchanged by this table. Pointing that agent at the
// neutral declaration too is a separate change; what this table must not do,
// and does not, is let one agent's key decide another agent's posture.
type SessionPostureConfig struct {
	Approvals string `toml:"approvals,omitempty"`
	Sandbox   string `toml:"sandbox,omitempty"`
}

// IsEmpty reports whether the table declares nothing.
func (s SessionPostureConfig) IsEmpty() bool {
	return s.Approvals == "" && s.Sandbox == ""
}

// SessionEnvConfig is [session.env]: the variables every prepared session gets.
//
// Promote lists keys to pull from the resolved [env] pipeline, exactly as
// [claude.env].promote does. Vars is the inline key-value map, and its values
// are MaybeSecret, so a vault:// reference resolves through the same pipeline
// every other secret slot uses. There is no separate secrets sub-table: a
// neutral declaration has one destination shape per agent, so a second
// sensitivity-coded sibling would deliver identically to the first, and the
// vault reference in Vars is already how a secret is declared here.
//
// What lands in a generated file is always the resolved literal. Neither
// generated format performs variable expansion -- Codex measurably performs
// none anywhere -- so a value that still carries interpolation syntax after
// resolution is an authoring bug the generators refuse rather than pass on.
type SessionEnvConfig struct {
	Promote []string     `toml:"promote,omitempty"`
	Vars    EnvVarsTable `toml:"vars,omitempty"`
}

// IsEmpty reports whether the table declares nothing. The dispatch-time
// [session.dispatch_env] lists are a different table and never count here.
func (s SessionEnvConfig) IsEmpty() bool {
	return len(s.Promote) == 0 && s.Vars.IsEmpty()
}

// SessionDispatchEnvConfig is [session.dispatch_env]: variables niwa moves
// between its own environment and a worker's when it launches one.
//
// It is dispatch-time, unlike [session.env], which is written at apply. That
// table is resolved and written into generated files when the workspace is
// applied, so every session started in an instance sees it. This one is read
// when niwa launches a worker, from niwa's own environment at that moment,
// and reaches only that worker. Nothing that runs at apply reads it, and it
// counts toward neither SessionEnvConfig.IsEmpty nor any env block apply
// writes.
//
// Passthrough names variables copied from niwa's environment into a launched
// worker's environment: its settings document's env object, for an agent that
// takes one, and its process environment. A name that isn't set when the
// launch runs is skipped without a word. Unset names variables removed from
// the worker's process environment, so a value the launching shell carries
// never reaches a worker that has nothing to replace it with.
//
// The settings document rides the worker's command line, where other users of
// the host can read it in a process listing, so the load refuses names that
// look like credentials (see ValidateSessionEnvName). The heuristic can't
// catch every secret; what keeps credentials out is that a workspace declares
// exact names, and only the ones it needs.
type SessionDispatchEnvConfig struct {
	Passthrough []string `toml:"passthrough,omitempty"`
	Unset       []string `toml:"unset,omitempty"`
}

// IsEmpty reports whether the table declares nothing.
func (s SessionDispatchEnvConfig) IsEmpty() bool {
	return len(s.Passthrough) == 0 && len(s.Unset) == 0
}

// DefaultOnReapTimeout bounds one on-reap run when [session.on_reap] sets no
// timeout.
const DefaultOnReapTimeout = 10 * time.Second

// SessionOnReapConfig is [session.on_reap]: a command niwa runs once for each
// session it removes.
//
// Command runs under sh -c from the workspace root with a fixed environment:
// PATH, HOME, NIWA_REAP_KEY, NIWA_SESSION_ID, NIWA_INSTANCE_PATH, the names in
// Env, and each name in Secrets that resolves. Env is the command's own list of
// settings. They come all from what the workspace's configuration gives a session
// or all from niwa's environment, and the command isn't started when niwa can't
// tell which (removalpass's chooseSettings). It reaches only the command's
// process environment, never a command line, so a name may appear here and in
// [session.dispatch_env] too; it gets the same load-time refusals all the
// same.
//
// Secrets names workspace secrets the command receives (see
// ValidateHookSecrets for what a name must be). Each is resolved when the
// command first runs, the way apply resolves it for an instance, and set only
// in the command's process environment.
//
// Timeout bounds one run, "10s" when empty. The command has the trust level of
// a hook the workspace configuration installs.
type SessionOnReapConfig struct {
	Command string   `toml:"command,omitempty"`
	Timeout string   `toml:"timeout,omitempty"`
	Env     []string `toml:"env,omitempty"`
	Secrets []string `toml:"secrets,omitempty"`
	// OptionalSecrets names further secrets. The command runs without any of
	// either list that has no value. Two things differ for this list: the
	// warning's wording, and that a name gets no value when this machine's
	// config.toml lists it in [env] unset or can't be read.
	OptionalSecrets []string `toml:"optional_secrets,omitempty"`
}

// TimeoutDuration returns the per-run timeout. The load refused a value that
// doesn't parse or isn't positive, so anything else reads as the default.
func (s SessionOnReapConfig) TimeoutDuration() time.Duration {
	if d, err := time.ParseDuration(strings.TrimSpace(s.Timeout)); err == nil && d > 0 {
		return d
	}
	return DefaultOnReapTimeout
}

// DefaultBeforeRemoveTimeout bounds one pre-removal run when
// [session.before_remove] sets no timeout.
const DefaultBeforeRemoveTimeout = 10 * time.Second

// SessionBeforeRemoveConfig is [session.before_remove]: a command niwa runs
// immediately before it removes a path a session may still need, and whose
// answer decides whether the removal happens.
//
// It is the opposite of [session.on_reap] in the one way that matters. That
// command runs after a removal, is retried when it fails and is eventually
// given up on. This one runs before, and exit 0 is the only answer that lets
// the removal go ahead: any other exit, a timeout or a failure to start keeps
// the path, so a broken command can keep directories but never remove one niwa
// would have kept without it. The two are separate tables so neither meaning
// can be declared by mistake for the other.
//
// Command runs under sh -c from the workspace root with stdin empty and a
// fixed environment: PATH, HOME, NIWA_REMOVE_PATH, NIWA_REMOVE_STEP,
// NIWA_SESSION_IDS, NIWA_VERSION (niwa's own version),
// NIWA_REMOVE_SESSIONS_ENDED, the names in Env and each name in Secrets, both
// as for [session.on_reap]. Unlike that command, this one is not started when a
// name in Secrets has no value: it couldn't answer without it, and its failure
// would read as a decision, so the path is kept as could-not-check instead.
// NIWA_REMOVE_SESSIONS_ENDED is "1" only when a reap
// found every session mapped to the path gone, or a retire, cleanup, destroy
// or reset found each one stopped or gone with no process left there, and empty
// otherwise; Env can't list it. Timeout bounds one run, "10s" when empty. The command has
// the trust level of a hook the workspace configuration installs.
type SessionBeforeRemoveConfig struct {
	Command string   `toml:"command,omitempty"`
	Timeout string   `toml:"timeout,omitempty"`
	Env     []string `toml:"env,omitempty"`
	Secrets []string `toml:"secrets,omitempty"`
	// OptionalSecrets names further secrets, resolved the same way, that the
	// command can do without on a machine that gives them no value. One whose
	// value niwa couldn't get keeps the path, as one in Secrets does.
	OptionalSecrets []string `toml:"optional_secrets,omitempty"`
}

// BeforeRemoveSessionsEndedEnv is the variable niwa's removal rule sets for
// the before_remove command. Only niwa sets it; [session.before_remove].env
// can't list it, as it can't list any name starting NIWA_.
const BeforeRemoveSessionsEndedEnv = "NIWA_REMOVE_SESSIONS_ENDED"

// TimeoutDuration returns the per-run timeout. The load refused a value that
// doesn't parse or isn't positive, so anything else reads as the default.
func (s SessionBeforeRemoveConfig) TimeoutDuration() time.Duration {
	if d, err := time.ParseDuration(strings.TrimSpace(s.Timeout)); err == nil && d > 0 {
		return d
	}
	return DefaultBeforeRemoveTimeout
}

// DefaultOverTimeout bounds one over-command run when [session.over] sets no
// timeout.
const DefaultOverTimeout = 20 * time.Second

// SessionOverConfig is [session.over]: a command the removal pass asks
// whether a stopped unit's work is over. Exit 0 means over, and niwa writes
// the unit's retire mark; exit 1 means not over, with the reason on the last
// line of standard output; anything else, a timeout or a failure to start is
// unknown. No answer removes anything on its own: a marked unit still goes
// through the removal rule.
//
// Command runs under sh -c from the workspace root with stdin empty and a
// fixed environment: PATH, HOME, NIWA_REMOVE_PATH, NIWA_SESSION_IDS,
// NIWA_VERSION (niwa's own version), and each name in Env that is set in
// niwa's environment. Timeout bounds one run,
// "20s" when empty. Leaving the table out turns marking off.
type SessionOverConfig struct {
	Command string   `toml:"command,omitempty"`
	Timeout string   `toml:"timeout,omitempty"`
	Env     []string `toml:"env,omitempty"`
}

// Configured reports whether a command is declared.
func (s SessionOverConfig) Configured() bool {
	return strings.TrimSpace(s.Command) != ""
}

// TimeoutDuration returns the per-run timeout. The load refused a value that
// doesn't parse or isn't positive, so anything else reads as the default.
func (s SessionOverConfig) TimeoutDuration() time.Duration {
	if d, err := time.ParseDuration(strings.TrimSpace(s.Timeout)); err == nil && d > 0 {
		return d
	}
	return DefaultOverTimeout
}

// DefaultAnswerTimeout bounds one answering run when its table sets no
// timeout, and MaxAnswerTimeout is the most a table may set.
const (
	DefaultAnswerTimeout = 5 * time.Second
	MaxAnswerTimeout     = 20 * time.Second
)

// DefaultAnswerPath is the PATH an answering command runs with when its table
// sets none.
const DefaultAnswerPath = "/usr/local/bin:/usr/bin:/bin"

// SessionAnswersConfig is [session.answers]: one table per question the
// observer asks about a session standing on a dialog that nothing else holds
// back. Each is optional, and a question with no table is answered by niwa
// alone. A table key is the question's name with _ for -.
//
// A command can only hold a session back, or drop a reason it gave itself; it
// never gets a session moving that niwa would leave. The observer reads these
// tables per pass, from this file only.
type SessionAnswersConfig struct {
	Mode          SessionAnswerCommand `toml:"mode,omitempty"`
	LeaveStanding SessionAnswerCommand `toml:"leave_standing,omitempty"`
	ReasonGone    SessionAnswerCommand `toml:"reason_gone,omitempty"`
	// QuestionOwner is asked about an idle dispatched worker whose parent
	// session is gone for good: whether its open questions are owned by
	// anyone now. It isn't one of the dialog questions, so Any doesn't count
	// it.
	QuestionOwner SessionAnswerCommand `toml:"question_owner,omitempty"`
	// Needs is the needs read: a command that lists a session's open needs,
	// each with whether it is blocking and the tag a dialog asking it
	// carries. Where it is configured, its list decides which dialogs stand
	// in place of niwa's own wait record. Its answer is a list, not an
	// answer word, so Any doesn't count it.
	Needs SessionAnswerCommand `toml:"needs,omitempty"`
	// Waits is the waits read: a command that prints a session's koto wait,
	// koto's wait show v1 document, asked about the session's running id.
	// The wake pass reads koto through it alone; with no waits table the
	// pass has nothing to act on. Its answer is a document, not an answer
	// word, so Any doesn't count it.
	Waits SessionAnswerCommand `toml:"waits,omitempty"`
}

// SessionAnswerCommand is one question's command. Command runs under sh -c
// from the workspace root with the request on stdin and a fixed environment:
// PATH (Path, or DefaultAnswerPath), HOME from the user database, each name
// in Env that is set in niwa's environment, NIWA_ANSWER_CONTRACT,
// NIWA_QUESTION, NIWA_SESSION_ID and NIWA_DISPATCH_ID. Timeout bounds one
// run: DefaultAnswerTimeout when empty, at most MaxAnswerTimeout.
//
// Secrets names workspace secrets the command receives, as for
// [session.on_reap] (see ValidateHookSecrets): each is resolved once per
// pass or act, out of its budget, and set only in the command's process
// environment, and its value is redacted from what niwa keeps of the
// command's output and from any reason it gives.
type SessionAnswerCommand struct {
	Command string   `toml:"command,omitempty"`
	Timeout string   `toml:"timeout,omitempty"`
	Path    string   `toml:"path,omitempty"`
	Env     []string `toml:"env,omitempty"`
	Secrets []string `toml:"secrets,omitempty"`
	// FinalSay, on the mode table only, makes the mode command's answer the
	// session's mode for dialogs in both directions, asked before niwa's
	// own mode row. Without it the answer can only hold a dialog back.
	FinalSay bool `toml:"final_say,omitempty"`
}

// Configured reports whether the table names a command.
func (c SessionAnswerCommand) Configured() bool {
	return strings.TrimSpace(c.Command) != ""
}

// TimeoutDuration returns the per-run timeout. The load refused a value that
// doesn't parse, isn't positive or is over the maximum, so anything else reads
// as the default.
func (c SessionAnswerCommand) TimeoutDuration() time.Duration {
	if d, err := time.ParseDuration(strings.TrimSpace(c.Timeout)); err == nil && d > 0 && d <= MaxAnswerTimeout {
		return d
	}
	return DefaultAnswerTimeout
}

// PathValue is the PATH the command runs with.
func (c SessionAnswerCommand) PathValue() string {
	if p := strings.TrimSpace(c.Path); p != "" {
		return p
	}
	return DefaultAnswerPath
}

// Any reports whether any dialog question (mode, leave_standing,
// reason_gone) names a command.
func (a SessionAnswersConfig) Any() bool {
	return a.Mode.Configured() || a.LeaveStanding.Configured() || a.ReasonGone.Configured()
}

// ReapKeyEnv is the variable niwa sets to a session's reap key: the dispatch
// id for a session niwa launched, the session id for one a SessionStart hook
// provisioned an instance for.
const ReapKeyEnv = "NIWA_REAP_KEY"

// StagedSessionEnv is the staged-session marker niwa watch sets on a document
// session it stages: the koto session name the session's workflow addresses
// its acceptance question to. A process carrying it is a staged session.
const StagedSessionEnv = "NIWA_STAGED_SESSION"

// KotoHomeEnv is koto's own variable naming its home. niwa watch sets it on a
// staged document session to the handle's koto store.
const KotoHomeEnv = "KOTO_HOME"

// DispatchIDEnv and WorkspaceEnv carry a launched session's identity: the
// dispatch id and the workspace name. `niwa dispatch` sets them, and so does a
// launch the library's ComposeLaunch works out for a program; every other
// launch removes an inherited value.
const (
	DispatchIDEnv = "NIWA_DISPATCH_ID"
	WorkspaceEnv  = "NIWA_WORKSPACE"
)

// CallerKeyEnv carries a launched session's caller key: a random value
// `niwa dispatch` mints for each worker, and PrepareInstance for the session of
// a program, whose sha256 the session's mapping records. A dispatch from that
// session at the workspace root is identified by the mapping its key matches,
// never by the agent's own session variables, which the caller sets. Only
// dispatch and the library's ComposeLaunch give a session one. `niwa resume`
// and `niwa retask` bring it back with the settings the session was launched
// with. Every launch removes an inherited value, so a child never carries its
// dispatcher's key.
const CallerKeyEnv = "NIWA_CALLER_KEY"

// DispatchProfileEnv marks a launch made with a dispatch profile: `niwa
// dispatch --profile <name>` sets it to the profile's name. A launch that
// inherits it removes it, along with every environment name a profile can
// set, so a worker dispatched without a profile from inside a profiled one
// doesn't inherit the profile.
const DispatchProfileEnv = "NIWA_DISPATCH_PROFILE"

// DispatchModeEnv says how a worker was dispatched: DispatchModeInteractive
// when `niwa dispatch --interactive` marked it as a session a person will
// talk to, DispatchModeAuto for every other dispatch. Every dispatch sets it,
// in the launch settings env and the process environment, and every launch
// removes an inherited value, so it only ever holds what the launching
// dispatch decided. A launch the library's ComposeLaunch works out for a
// program has DispatchModeAuto. It is a contract other tools read (a question
// guard lets a session's opening turn ask only when it is exactly
// "interactive"), so the name and both values are fixed. It names the mode the
// session was dispatched in, not a mode it may be switched to later.
const DispatchModeEnv = "NIWA_DISPATCH_MODE"

// The two values DispatchModeEnv takes.
const (
	DispatchModeInteractive = "interactive"
	DispatchModeAuto        = "auto"
)

// ValidDispatchMode reports whether mode is one of the two values
// DispatchModeEnv takes.
func ValidDispatchMode(mode string) bool {
	return mode == DispatchModeInteractive || mode == DispatchModeAuto
}

// DispatchPurposeEnv carries what a dispatch is for, delivery or evaluation,
// when it has a purpose: the --purpose value, or the one inherited from its
// parent dispatch. A dispatch with no purpose doesn't set it. Like the
// dispatch id, every launch removes an inherited value, so it only ever holds
// what the launching dispatch recorded in its lineage entry.
const DispatchPurposeEnv = "NIWA_DISPATCH_PURPOSE"

// KotoDispatcherAnchorEnv and KotoDispatcherPrefixEnv name the session that
// dispatched a worker, in koto's spelling: the dispatcher's koto anchor and
// that anchor's workspace prefix in koto's shared store. koto's start hook
// reads them when it opens the worker's anchor, so the anchor records its
// dispatcher and leaves a pointer under it. Dispatch sets both from the
// dispatching session, and resume and retask restore them from the launch
// record, so a caller's own values never reach a relaunched worker.
//
// They are not in LaunchSettingsEnvNames: a workspace that already passes
// KOTO_DISPATCHER_ANCHOR through [session.dispatch_env] keeps loading, and
// the declaration simply has no effect on a dispatch.
const (
	KotoDispatcherAnchorEnv = "KOTO_DISPATCHER_ANCHOR"
	KotoDispatcherPrefixEnv = "KOTO_DISPATCHER_PREFIX"
)

// KotoWakeWatcherEnv and KotoWakeWatcherOnEnv tell koto which program wakes
// a session stopped on a wait, and where that program's on switch lives.
// koto's start hook records both on the session's root anchor, so a `time`
// or `checks` item with no signal of its own is recorded as ended by that
// program, and arms the stop only while the switch file is a non-empty
// regular file. niwa sets KOTO_WAKE_WATCHER to KotoWakeWatcherNiwa and
// KOTO_WAKE_WATCHER_ON to the absolute path of ~/.niwa/wake/on on every
// launch, whether or not the switch is on, and drops any inherited value of
// either. A launch the library's ComposeLaunch works out has neither, because
// niwa can't wake a session a program holds. A koto that doesn't know the names
// ignores them.
//
// Like the koto dispatcher names they are not in LaunchSettingsEnvNames: a
// workspace that passes one through [session.dispatch_env] keeps loading, and
// the declaration has no effect on a launch.
const (
	KotoWakeWatcherEnv   = "KOTO_WAKE_WATCHER"
	KotoWakeWatcherOnEnv = "KOTO_WAKE_WATCHER_ON"
	KotoWakeWatcherNiwa  = "niwa"
)

// maxWakeWatcherOnLen is the longest switch path koto records, in bytes.
const maxWakeWatcherOnLen = 1024

// ValidWakeWatcherOn reports whether path may be set as KOTO_WAKE_WATCHER_ON:
// an absolute, clean path of at most 1024 bytes with no control character,
// the shape koto records.
func ValidWakeWatcherOn(p string) bool {
	if p == "" || len(p) > maxWakeWatcherOnLen || !filepath.IsAbs(p) || filepath.Clean(p) != p {
		return false
	}
	for _, r := range p {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// maxKotoSessionNameLen is the longest session name koto accepts, in bytes.
const maxKotoSessionNameLen = 256

// ValidKotoSessionName reports whether name passes koto's session-name rule:
// a letter, then letters, digits, '.', '_', '-' or '~', at most 256 bytes.
func ValidKotoSessionName(name string) bool {
	if name == "" || len(name) > maxKotoSessionNameLen {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		letter := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		if i == 0 {
			if !letter {
				return false
			}
			continue
		}
		if !letter && !(c >= '0' && c <= '9') && c != '.' && c != '_' && c != '-' && c != '~' {
			return false
		}
	}
	return true
}

// ValidKotoWorkspacePrefix reports whether prefix has the shape of a koto
// workspace prefix: 16 lowercase hex digits.
func ValidKotoWorkspacePrefix(prefix string) bool {
	if len(prefix) != 16 {
		return false
	}
	for i := 0; i < len(prefix); i++ {
		c := prefix[i]
		if !(c >= '0' && c <= '9') && !(c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// LaunchSettingsEnvNames are the names niwa itself writes into a launched
// worker's settings env object. A declared name equal to one of them would
// fight niwa for the slot. The NIWA_ prefix already covers the reap key and
// the identity names; they are listed so this stays the one place that says
// what niwa sets.
var LaunchSettingsEnvNames = []string{"OTEL_RESOURCE_ATTRIBUTES", ReapKeyEnv, DispatchIDEnv, WorkspaceEnv, DispatchProfileEnv, DispatchModeEnv, DispatchPurposeEnv, SessionStateDirEnv}

// SessionStateDirEnv is the absolute path of the workspace's session-state
// directory, set on every session niwa dispatch launches, niwa resume
// relaunches or a program starts with the library's ComposeLaunch. A program
// inside the session finds its own state file as
// $NIWA_SESSION_STATE_DIR/<its session id>.json: the session's mode and the
// ledger of prompts niwa put into its transcript. Every launch removes an
// inherited value, so it only ever names the launching workspace's
// directory. It is a contract other programs read, so the name is fixed.
const SessionStateDirEnv = "NIWA_SESSION_STATE_DIR"

// ResumedFromEnv is the session id a session niwa resume relaunched with a
// prompt was resumed from: the id the resume's ledger entry was written under
// before the launch. Claude Code picks the resumed session's id at launch, so
// until niwa resume moves the state file to that id, a reader that finds no
// file under its own id reads the file this names. Only niwa resume sets it,
// in the process environment of that one launch; every launch removes an
// inherited value, so it never reaches a session from its dispatcher. It is a
// contract other programs read, so the name is fixed.
const ResumedFromEnv = "NIWA_RESUMED_FROM"

// StartIDEnv names one start of a session a program launched with ComposeLaunch.
// Only that launch sets it, in the process environment and in no file; every launch
// removes an inherited value, so a session never has another one's.
const StartIDEnv = "NIWA_START_ID"

// credentialSuffixes and credentialPrefixes are the shapes of a variable name
// that usually holds a credential, matched against the upper-cased name.
var (
	credentialSuffixes = []string{"_KEY", "_APIKEY", "_SECRET", "_TOKEN", "_PAT", "_PASSWORD", "_PASSWD", "_CREDENTIALS"}
	credentialPrefixes = []string{"AWS_"}
)

// envNamePattern is what a declared variable name must look like at all.
var envNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// ValidateSessionEnvName reports why name may not be declared in
// [session.dispatch_env] or [session.on_reap] env, or nil when it may. Letter
// case never rescues a name: every refusal compares the upper-cased form.
//
// The credential refusal exists for the pass-through list, whose values ride
// a worker's command line. [session.on_reap] env takes the same refusals even
// though its values reach only the command's environment: one rule for every
// list a workspace declares names in, so a name that is fine in one is never
// a surprise in the other, and the close command, which runs unattended on
// every reap, is not where a credential should be handed out either.
func ValidateSessionEnvName(name string) error {
	if !envNamePattern.MatchString(name) {
		return fmt.Errorf("not a variable name: use letters, digits and '_', not starting with a digit")
	}
	upper := strings.ToUpper(name)
	for _, p := range []string{"NIWA_", "CLAUDE_"} {
		if strings.HasPrefix(upper, p) {
			return fmt.Errorf("names starting %s are reserved", p)
		}
	}
	for _, n := range LaunchSettingsEnvNames {
		if upper == n {
			return fmt.Errorf("niwa sets %s itself", n)
		}
	}
	if shape := credentialShape(name); shape != "" {
		return fmt.Errorf("it looks like a credential (%s); these lists never carry credentials", shape)
	}
	return nil
}

// credentialShape returns which credential shape name has, as "ends _TOKEN"
// or "starts AWS_", or "" when it has none. The upper-cased name is compared,
// so letter case never rescues a name.
func credentialShape(name string) string {
	upper := strings.ToUpper(name)
	for _, s := range credentialSuffixes {
		if strings.HasSuffix(upper, s) {
			return "ends " + s
		}
	}
	for _, p := range credentialPrefixes {
		if strings.HasPrefix(upper, p) {
			return "starts " + p
		}
	}
	return ""
}

// CredentialShapedName reports whether name has the shape of a variable that
// usually holds a credential: it ends _KEY, _APIKEY, _SECRET, _TOKEN, _PAT,
// _PASSWORD, _PASSWD or _CREDENTIALS, or starts AWS_, in any letter case.
func CredentialShapedName(name string) bool {
	return credentialShape(name) != ""
}

// ModelCredentialEnvNames are the variables Claude Code reads to reach the
// model. A niwa watch review session keeps them: without one it has no model
// to run on.
var ModelCredentialEnvNames = []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN"}

// ReviewWithheldEnvName reports whether name is kept out of a niwa watch
// review session's environment: a credential-shaped name that isn't one of
// ModelCredentialEnvNames. A review reads untrusted pull request content and
// only drafts, so it gets no credential but the model's.
func ReviewWithheldEnvName(name string) bool {
	return CredentialShapedName(name) && !slices.Contains(ModelCredentialEnvNames, name)
}

// ReviewInstanceEnvAllowlist names the only resolved workspace env a niwa watch
// review instance gets: nothing from [env], [claude.env], [session.env] or a
// host layer reaches its files unless it is named here. It is an allowlist so
// that a key with an unexpected name fails closed. Each entry, and why:
//
//   - ANTHROPIC_API_KEY, ANTHROPIC_AUTH_TOKEN, CLAUDE_CODE_OAUTH_TOKEN: the
//     model credentials (ModelCredentialEnvNames). A workspace that supplies
//     the model key through its settings env would otherwise leave the review
//     session with no model to run on.
//
// Nothing else is on it: a review reads the pull request clone and drafts, and
// no step of it needs a workspace variable.
var ReviewInstanceEnvAllowlist = ModelCredentialEnvNames

// ReviewInstanceEnvAllowed reports whether name is on ReviewInstanceEnvAllowlist.
func ReviewInstanceEnvAllowed(name string) bool {
	return slices.Contains(ReviewInstanceEnvAllowlist, name)
}

// HookSecretsFields are the keys that name secrets a workspace's removal
// commands receive, in the order the load checks them.
var HookSecretsFields = []string{
	"session.on_reap.secrets", "session.on_reap.optional_secrets",
	"session.before_remove.secrets", "session.before_remove.optional_secrets",
}

// DeclaredSecretNames is every name the workspace config declares as a
// secret: the keys of [env.secrets] and [claude.env.secrets], with or without
// a value, including each one's required, recommended and optional tables.
// Per-repo and per-instance tables don't count, since a removal command runs
// for the workspace rather than for one repo.
func DeclaredSecretNames(cfg *WorkspaceConfig) map[string]bool {
	names := map[string]bool{}
	for _, t := range []EnvVarsTable{cfg.Env.Secrets, cfg.Claude.Env.Secrets} {
		for n := range t.Values {
			names[n] = true
		}
		for _, m := range []map[string]string{t.Required, t.Recommended, t.Optional} {
			for n := range m {
				names[n] = true
			}
		}
	}
	return names
}

// ValidateHookSecrets applies the load-time refusals for the secrets lists of
// [session.on_reap] and [session.before_remove], their optional_secrets lists
// included, and of each [session.answers] table.
//
// These lists are the one way a credential reaches a removal command. Their
// values are never on a command line or in a file niwa writes, so the
// credential-shape refusal the env lists carry doesn't apply. What keeps them
// narrow instead is that a name must already be declared as a secret in this
// file's [env.secrets] or [claude.env.secrets] (a declaration with no value,
// in an optional table, is enough), so the list can't pull an arbitrary
// variable out of a host. A name can't also appear in the same table's env
// list, or in both of its secrets lists, and the names niwa reserves stay
// reserved.
func ValidateHookSecrets(cfg *WorkspaceConfig) error {
	declared := DeclaredSecretNames(cfg)
	for _, list := range []struct {
		field   string
		secrets []string
		env     []string
		// required is the table's secrets list, for its optional_secrets.
		required []string
	}{
		{HookSecretsFields[0], cfg.Session.OnReap.Secrets, cfg.Session.OnReap.Env, nil},
		{HookSecretsFields[1], cfg.Session.OnReap.OptionalSecrets, cfg.Session.OnReap.Env, cfg.Session.OnReap.Secrets},
		{HookSecretsFields[2], cfg.Session.BeforeRemove.Secrets, cfg.Session.BeforeRemove.Env, nil},
		{HookSecretsFields[3], cfg.Session.BeforeRemove.OptionalSecrets, cfg.Session.BeforeRemove.Env, cfg.Session.BeforeRemove.Secrets},
		{"session.answers.mode.secrets", cfg.Session.Answers.Mode.Secrets, cfg.Session.Answers.Mode.Env, nil},
		{"session.answers.leave_standing.secrets", cfg.Session.Answers.LeaveStanding.Secrets, cfg.Session.Answers.LeaveStanding.Env, nil},
		{"session.answers.reason_gone.secrets", cfg.Session.Answers.ReasonGone.Secrets, cfg.Session.Answers.ReasonGone.Env, nil},
		{"session.answers.question_owner.secrets", cfg.Session.Answers.QuestionOwner.Secrets, cfg.Session.Answers.QuestionOwner.Env, nil},
		{"session.answers.needs.secrets", cfg.Session.Answers.Needs.Secrets, cfg.Session.Answers.Needs.Env, nil},
		{"session.answers.waits.secrets", cfg.Session.Answers.Waits.Secrets, cfg.Session.Answers.Waits.Env, nil},
	} {
		seen := make(map[string]bool, len(list.secrets))
		for i, name := range list.secrets {
			if err := validateHookSecretName(name); err != nil {
				return listEntryError(list.field, i, "%w", err)
			}
			if seen[name] {
				return listEntryError(list.field, i, "this name is listed more than once")
			}
			seen[name] = true
			if slices.Contains(list.env, name) {
				return listEntryError(list.field, i, "this name is also in the table's env list; a secret goes in %s only", list.field[strings.LastIndexByte(list.field, '.')+1:])
			}
			if slices.Contains(list.required, name) {
				return listEntryError(list.field, i, "this name is also in the table's secrets list; list it once, in secrets when the command can't do without it")
			}
			if !declared[name] {
				return listEntryError(list.field, i, "this name is not declared as a secret in this workspace config; declare it in [env.secrets] or [claude.env.secrets] (a key in [env.secrets.optional] with a description is enough) and supply its value the way the workspace supplies other secrets")
			}
		}
	}
	return nil
}

// listEntryError reports the entry at index i of a list of variable names by
// its position. It never quotes the entry, which holds a value when someone
// wrote NAME=value there.
func listEntryError(field string, i int, format string, args ...any) error {
	return fmt.Errorf("%s[%d]: "+format, append([]any{field, i}, args...)...)
}

// validateHookSecretName is ValidateSessionEnvName without the credential
// refusal: the name must be a variable name and not one niwa reserves or sets.
func validateHookSecretName(name string) error {
	if !envNamePattern.MatchString(name) {
		return fmt.Errorf("not a variable name: use letters, digits and '_', not starting with a digit")
	}
	upper := strings.ToUpper(name)
	for _, p := range []string{"NIWA_", "CLAUDE_"} {
		if strings.HasPrefix(upper, p) {
			return fmt.Errorf("names starting %s are reserved", p)
		}
	}
	for _, n := range LaunchSettingsEnvNames {
		if upper == n {
			return fmt.Errorf("niwa sets %s itself", n)
		}
	}
	if upper == "PATH" || upper == "HOME" {
		return fmt.Errorf("niwa sets %s itself", upper)
	}
	return nil
}

// validateSessionDeclaration applies the load-time refusals for the
// dispatch-time and reap-time tables.
func validateSessionDeclaration(s SessionConfig) error {
	declared := sessionEnvDeclaredNames(s.Env)
	checkList := func(field string, names []string) error {
		seen := make(map[string]bool, len(names))
		for i, name := range names {
			if err := ValidateSessionEnvName(name); err != nil {
				return listEntryError(field, i, "%w", err)
			}
			if seen[name] {
				return listEntryError(field, i, "this name is listed more than once")
			}
			seen[name] = true
			if declared[name] {
				return listEntryError(field, i, "this name is also declared in [session.env] vars or promote; declare it in one place")
			}
		}
		return nil
	}

	if err := checkList("session.dispatch_env.passthrough", s.DispatchEnv.Passthrough); err != nil {
		return err
	}
	if err := checkList("session.dispatch_env.unset", s.DispatchEnv.Unset); err != nil {
		return err
	}
	passed := make(map[string]bool, len(s.DispatchEnv.Passthrough))
	for _, name := range s.DispatchEnv.Passthrough {
		passed[name] = true
	}
	for i, name := range s.DispatchEnv.Unset {
		if passed[name] {
			return listEntryError("session.dispatch_env.unset", i, "this name is also listed in passthrough; list it in one of the two")
		}
	}
	for _, list := range []struct {
		field string
		names []string
	}{
		{"session.dispatch_env.passthrough", s.DispatchEnv.Passthrough},
		{"session.dispatch_env.unset", s.DispatchEnv.Unset},
	} {
		for i, name := range list.names {
			upper := strings.ToUpper(name)
			for _, owned := range ProfileEnvNames {
				if upper == owned {
					return listEntryError(list.field, i, "a dispatch profile owns %s; remove the entry and declare the drop in [session.dispatch_profiles.<name>] instead", owned)
				}
			}
		}
	}
	if err := validateDispatchProfiles(s.DispatchProfiles); err != nil {
		return err
	}
	if d := s.DefaultDispatchProfile; d != "" {
		if _, ok := s.DispatchProfiles[d]; !ok {
			return fmt.Errorf("session.default_dispatch_profile: %q names no profile in [session.dispatch_profiles]", d)
		}
	}

	if err := checkList("session.on_reap.env", s.OnReap.Env); err != nil {
		return err
	}
	if err := checkTimeout("session.on_reap.timeout", s.OnReap.Timeout); err != nil {
		return err
	}
	if err := checkList("session.before_remove.env", s.BeforeRemove.Env); err != nil {
		return err
	}
	if err := checkTimeout("session.before_remove.timeout", s.BeforeRemove.Timeout); err != nil {
		return err
	}
	if err := checkList("session.over.env", s.Over.Env); err != nil {
		return err
	}
	if err := checkTimeout("session.over.timeout", s.Over.Timeout); err != nil {
		return err
	}
	for _, q := range []struct {
		key string
		cmd SessionAnswerCommand
	}{
		{"mode", s.Answers.Mode},
		{"leave_standing", s.Answers.LeaveStanding},
		{"reason_gone", s.Answers.ReasonGone},
		{"question_owner", s.Answers.QuestionOwner},
		{"needs", s.Answers.Needs},
		{"waits", s.Answers.Waits},
	} {
		field := "session.answers." + q.key
		if err := checkList(field+".env", q.cmd.Env); err != nil {
			return err
		}
		if err := checkTimeout(field+".timeout", q.cmd.Timeout); err != nil {
			return err
		}
		if d, err := time.ParseDuration(strings.TrimSpace(q.cmd.Timeout)); err == nil && d > MaxAnswerTimeout {
			return fmt.Errorf("%s.timeout: %q is over the %s maximum", field, q.cmd.Timeout, MaxAnswerTimeout)
		}
		if strings.ContainsRune(q.cmd.Path, 0) {
			return fmt.Errorf("%s.path: holds a NUL byte", field)
		}
		if q.cmd.FinalSay && q.key != "mode" {
			return fmt.Errorf("%s.final_say: only the mode table takes it", field)
		}
	}
	if err := validateSessionRemoval(s.Removal); err != nil {
		return &RemovalSettingsError{Err: err}
	}
	if s.Admission.DiskFloorGiB < 0 {
		return &AdmissionSettingsError{Err: fmt.Errorf("[session.admission] disk_floor_gib is %d; use a positive number of GiB, or remove the key to use the default",
			s.Admission.DiskFloorGiB)}
	}
	return nil
}

// AdmissionSettingsError is a refusal of the [session.admission] settings.
// Load adds the file it read to the message.
type AdmissionSettingsError struct {
	Err error
}

func (e *AdmissionSettingsError) Error() string { return e.Err.Error() }

func (e *AdmissionSettingsError) Unwrap() error { return e.Err }

// RemovalSettingsError is a refusal of the settings the removal rule reads,
// [session.removal] or a repository's build_trees. A pass that meets one
// removes nothing, since it can't tell what a unit holds without them.
type RemovalSettingsError struct {
	Err error
}

func (e *RemovalSettingsError) Error() string { return e.Err.Error() }

func (e *RemovalSettingsError) Unwrap() error { return e.Err }

// validateSessionRemoval applies the load-time refusals for [session.removal].
func validateSessionRemoval(r SessionRemovalConfig) error {
	if err := checkRemovalValue("session.removal.ignored_files", r.IgnoredFiles); err != nil {
		return err
	}
	if err := checkRemovalValue("session.removal.job_scratch", r.JobScratch); err != nil {
		return err
	}
	for i, d := range r.Disposable {
		if err := checkRemovalPatternEntry(fmt.Sprintf("session.removal.disposable[%d]", i), d.Pattern, d.Review); err != nil {
			return err
		}
	}
	for i, u := range r.Unique {
		if err := checkRemovalPatternEntry(fmt.Sprintf("session.removal.unique[%d]", i), u.Pattern, u.Review); err != nil {
			return err
		}
	}
	for i, p := range r.ProofRemotes {
		// The reason never repeats the prefix: one carrying userinfo could
		// hold a credential.
		if _, err := remoteurl.ParsePrefix(p); err != nil {
			return fmt.Errorf("session.removal.proof_remotes[%d]: %w", i, err)
		}
	}
	if r.TrimAfter != "" && strings.TrimSpace(r.TrimAfter) == "" {
		return fmt.Errorf("session.removal.trim_after: %q is not a duration (for example \"24h\")", r.TrimAfter)
	}
	if err := checkTimeout("session.removal.trim_after", r.TrimAfter); err != nil {
		return err
	}
	if r.WaitKeep != "" && strings.TrimSpace(r.WaitKeep) == "" {
		return fmt.Errorf("session.removal.wait_keep: %q is not a duration (for example \"336h\")", r.WaitKeep)
	}
	if err := checkTimeout("session.removal.wait_keep", r.WaitKeep); err != nil {
		return err
	}
	if r.KeptSetMaxGiB < 0 {
		return fmt.Errorf("session.removal.kept_set_max_gib: %d is negative; give a size in GiB, or leave it out for the default of %d", r.KeptSetMaxGiB, DefaultKeptSetMaxGiB)
	}
	if r.KeptSetMaxGiB > MaxKeptSetGiB {
		return fmt.Errorf("session.removal.kept_set_max_gib: %d is larger than %d, the most the kept set may hold", r.KeptSetMaxGiB, MaxKeptSetGiB)
	}
	if v := r.ConfirmSession; v != nil && *v != ConfirmSessionKoto {
		return fmt.Errorf("session.removal.confirm_session: %q must be %q; leave the key out to switch it off", *v, ConfirmSessionKoto)
	}
	return nil
}

// checkRemovalPatternEntry applies the refusals shared by the disposable and
// unique tables: a pattern and a review are required, and the pattern must be
// a usable glob.
func checkRemovalPatternEntry(field, pattern, review string) error {
	if strings.TrimSpace(pattern) == "" {
		return fmt.Errorf("%s: pattern is required", field)
	}
	if strings.TrimSpace(review) == "" {
		return fmt.Errorf("%s: review is required", field)
	}
	if err := checkDisposablePattern(pattern); err != nil {
		return fmt.Errorf("%s: pattern %q: %w", field, pattern, err)
	}
	return nil
}

// checkRemovalValue refuses a classification other than empty,
// RemovalDisposable or RemovalUnique.
func checkRemovalValue(field, value string) error {
	switch value {
	case "", RemovalDisposable, RemovalUnique:
		return nil
	}
	return fmt.Errorf("%s: %q must be %q or %q", field, value, RemovalDisposable, RemovalUnique)
}

// checkDisposablePattern reports why pattern is not a usable disposable glob,
// or nil when it is. One trailing "/" is allowed and marks a directory. A
// pattern none of whose segments holds a character other than "*" and "?"
// counts as matching every path and is refused: it would make everything in
// a unit disposable.
func checkDisposablePattern(pattern string) error {
	if strings.Contains(pattern, `\`) {
		return fmt.Errorf("must not contain a backslash; separate segments with \"/\"")
	}
	if strings.HasPrefix(pattern, "/") {
		return fmt.Errorf("must be relative, not start with \"/\"")
	}
	segs := strings.Split(strings.TrimSuffix(pattern, "/"), "/")
	for _, seg := range segs {
		switch seg {
		case "":
			return fmt.Errorf("has an empty segment")
		case ".", "..":
			return fmt.Errorf("has a %q segment", seg)
		case "**":
			continue
		}
		if _, err := path.Match(seg, ""); errors.Is(err, path.ErrBadPattern) {
			return fmt.Errorf("segment %q is not a valid glob", seg)
		}
	}
	for _, seg := range segs {
		if strings.Trim(seg, "*?") != "" {
			return nil
		}
	}
	return errors.New("matches every path")
}

// validateDispatchProfiles applies the load-time refusals for
// [session.dispatch_profiles]. This is the gate that counts: the dispatch-time
// renderer runs after an instance is provisioned, so a bad name has to stop
// here. Profiles are checked in name order so the first refusal is stable.
func validateDispatchProfiles(profiles map[string]SessionDispatchProfile) error {
	names := make([]string, 0, len(profiles))
	for name := range profiles {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		if !ValidProfileName(name) {
			return fmt.Errorf("session.dispatch_profiles: %q is not a profile name: use lowercase letters, digits and '-', starting with a letter or digit", name)
		}
		p := profiles[name]
		field := "session.dispatch_profiles." + name
		if p.IsEmpty() {
			return fmt.Errorf("%s: the profile drops and sets nothing; declare at least one of drop_tools, drop_bundled_skills, drop_account_connectors or auto_compact_window", field)
		}
		if p.AutoCompactWindow.IsSet() {
			if err := p.AutoCompactWindow.check(); err != nil {
				return fmt.Errorf("%s.auto_compact_window: %w", field, err)
			}
		}
		seen := make(map[string]bool, len(p.DropTools))
		for _, tool := range p.DropTools {
			if err := ValidateProfileToolName(tool); err != nil {
				return fmt.Errorf("%s.drop_tools: %q: %w", field, tool, err)
			}
			if seen[tool] {
				return fmt.Errorf("%s.drop_tools: %q is listed more than once", field, tool)
			}
			seen[tool] = true
		}
	}
	return nil
}

// checkTimeout refuses a timeout that is set but doesn't parse as a duration,
// or isn't positive. An empty value means the table's default.
func checkTimeout(field, value string) error {
	t := strings.TrimSpace(value)
	if t == "" {
		return nil
	}
	d, err := time.ParseDuration(t)
	if err != nil {
		return fmt.Errorf("%s: %q is not a duration (for example \"10s\")", field, value)
	}
	if d <= 0 {
		return fmt.Errorf("%s: %q must be positive", field, value)
	}
	return nil
}

// validateAutoCompactWindowNames refuses CLAUDE_CODE_AUTO_COMPACT_WINDOW, in
// any letter case, in every table of this config that renders into Claude
// Code's settings env, once some dispatch profile sets auto_compact_window. A
// profile is then where the window is set, and a value written into the
// instance's settings would reach every session started there, profiled or
// not. A workspace whose profiles set no window keeps whatever it declares.
func validateAutoCompactWindowNames(cfg *WorkspaceConfig) error {
	windowed := false
	for _, p := range cfg.Session.DispatchProfiles {
		if p.AutoCompactWindow.IsSet() {
			windowed = true
			break
		}
	}
	if !windowed {
		return nil
	}
	refuse := func(table string, names []string) error {
		for _, n := range names {
			if strings.EqualFold(n, AutoCompactWindowEnv) {
				return fmt.Errorf("%s: %q: a dispatch profile sets auto_compact_window, so %s is set there and nowhere else; remove the entry", table, n, AutoCompactWindowEnv)
			}
		}
		return nil
	}
	check := func(prefix string, tables []claudeEnvTable) error {
		for _, t := range tables {
			if err := refuse(prefix+t.path, t.names); err != nil {
				return err
			}
		}
		return nil
	}
	if err := check("claude.env", claudeEnvTables(cfg.Claude.Env)); err != nil {
		return err
	}
	if cfg.Instance.Claude != nil {
		if err := check("instance.claude.env", claudeEnvTables(cfg.Instance.Claude.Env)); err != nil {
			return err
		}
	}
	repos := make([]string, 0, len(cfg.Repos))
	for name := range cfg.Repos {
		repos = append(repos, name)
	}
	slices.Sort(repos)
	for _, name := range repos {
		if ov := cfg.Repos[name]; ov.Claude != nil {
			if err := check("repos."+name+".claude.env", claudeEnvTables(ov.Claude.Env)); err != nil {
				return err
			}
		}
	}
	return check("session.env", []claudeEnvTable{
		{".promote", cfg.Session.Env.Promote},
		{".vars", mapKeys(cfg.Session.Env.Vars.Values)},
		{".vars.required", mapKeys(cfg.Session.Env.Vars.Required)},
		{".vars.recommended", mapKeys(cfg.Session.Env.Vars.Recommended)},
		{".vars.optional", mapKeys(cfg.Session.Env.Vars.Optional)},
	})
}

// claudeEnvTable is one table of a Claude env declaration and the names it
// declares; path is relative to the declaration, starting with a dot.
type claudeEnvTable struct {
	path  string
	names []string
}

// claudeEnvTables lists every table of e that declares a name: promote, and
// vars and secrets with their requirement sub-tables.
func claudeEnvTables(e ClaudeEnvConfig) []claudeEnvTable {
	tables := []claudeEnvTable{{".promote", e.Promote}}
	for _, v := range []struct {
		path string
		t    EnvVarsTable
	}{{".vars", e.Vars}, {".secrets", e.Secrets}} {
		tables = append(tables,
			claudeEnvTable{v.path, mapKeys(v.t.Values)},
			claudeEnvTable{v.path + ".required", mapKeys(v.t.Required)},
			claudeEnvTable{v.path + ".recommended", mapKeys(v.t.Recommended)},
			claudeEnvTable{v.path + ".optional", mapKeys(v.t.Optional)},
		)
	}
	return tables
}

// mapKeys returns m's keys, sorted.
func mapKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// sessionEnvDeclaredNames is every name [session.env] declares, through
// promote or any of the vars tables.
func sessionEnvDeclaredNames(e SessionEnvConfig) map[string]bool {
	names := map[string]bool{}
	for _, n := range e.Promote {
		names[n] = true
	}
	for n := range e.Vars.Values {
		names[n] = true
	}
	for _, m := range []map[string]string{e.Vars.Required, e.Vars.Recommended, e.Vars.Optional} {
		for n := range m {
			names[n] = true
		}
	}
	return names
}
