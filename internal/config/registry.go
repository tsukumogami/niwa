package config

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/BurntSushi/toml"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/tomlread"
)

// GlobalConfig is the top-level structure parsed from ~/.config/niwa/config.toml.
type GlobalConfig struct {
	Global       GlobalSettings           `toml:"global"`
	GlobalConfig GlobalConfigSource       `toml:"global_config"`
	Registry     map[string]RegistryEntry `toml:"registry"`

	// Env and Claude are the host-local env layer: per-key values and unsets
	// this machine applies after every other layer, the personal overlay
	// included. See HostEnvLayer. They are declared here, rather than read
	// off the raw file, so a `niwa config set` rewrite keeps them.
	Env    HostEnvTable    `toml:"env,omitempty"`
	Claude HostClaudeTable `toml:"claude,omitempty"`

	// InstanceRoles is [[instance_roles]]: the entries that give the session
	// bound at an instance root role commands. It is hand-edited only (niwa
	// config set and unset refuse it) and kept undecoded, so a malformed
	// table reaches authority.ResolveInstanceRoles as a warning instead of
	// failing the whole file, and every rewrite of this file keeps it.
	InstanceRoles any `toml:"instance_roles,omitempty"`

	// authorityUnknownKeys are the authority_-prefixed keys under [global]
	// this build doesn't know. They're invalid values for the authority
	// policy, since a misspelt narrowing key would leave policy wider.
	authorityUnknownKeys []string
	// gateUnknownKeys are the gate_-prefixed keys under [global] this build
	// doesn't know: invalid values for the gate policy.
	gateUnknownKeys []string
}

// GlobalConfigSource records the registered global config repo. The local clone
// path is derived at runtime from XDG_CONFIG_HOME so it is never stored.
type GlobalConfigSource struct {
	Repo string `toml:"repo,omitempty"`
}

// GlobalSettings holds global niwa settings.
type GlobalSettings struct {
	CloneProtocol      string `toml:"clone_protocol,omitempty"`
	AutoInstallPlugins *bool  `toml:"auto_install_plugins,omitempty"`
	// CloneWorkers is the host-level default for how many repos apply/create/
	// dispatch clone concurrently. Zero (omitted) preserves niwa's built-in
	// default; a positive value caps concurrency. The --parallel flag overrides
	// it for a single run. Useful on consistently slow or flaky networks where
	// the default parallelism saturates the link.
	CloneWorkers int `toml:"clone_workers,omitempty"`
	// RemoteControlOnDispatch, when non-nil and true, makes `niwa dispatch`
	// workers start with Claude Code Remote enabled by default (the worker is
	// launched with `remoteControlAtStartup: true`). It is a host-level default
	// scoped to dispatched workers only; a downstream `[claude.settings]`
	// remoteControlAtStartup value overrides it. nil preserves today's behavior
	// (no remote-control injection).
	RemoteControlOnDispatch *bool `toml:"remote_control_on_dispatch,omitempty"`
	// KeepAliveOnDispatch, when non-nil and true, makes `niwa dispatch` arm a
	// keep-alive self-wake on workers that start with remote control, so their
	// remote session stays reachable across long idle. It is a host-level
	// default scoped to dispatched workers only; the per-dispatch --keep-alive
	// flag overrides it in both directions, and a downstream instance setting
	// outranks it too. nil preserves today's behavior (no keep-alive arming).
	// It mirrors RemoteControlOnDispatch, plus the flag layer RC does not have.
	KeepAliveOnDispatch *bool `toml:"keep_alive_on_dispatch,omitempty"`
	// AcceptSessionMessagesOnDispatch, when non-nil and true, makes `niwa
	// dispatch` start workers that accept inbound messages from other Claude
	// Code sessions without asking (the worker is launched with the
	// crossSessionInbound setting). The senders are any session able to
	// address the worker, including sessions on other machines and in the
	// cloud. It only applies to agents that support the setting; for others it
	// does nothing. It is a host-level default scoped to dispatched workers
	// only; the per-dispatch --accept-session-messages flag overrides it in
	// both directions. Unlike RemoteControlOnDispatch and KeepAliveOnDispatch,
	// which a downstream setting can outrank, no workspace, instance, or
	// repository settings source is read for it at all: whether a worker takes
	// messages from other sessions is meant to be the developer's call, not a
	// cloned repo's. nil means off unless the flag turns it on for one
	// dispatch. Off launches the worker without the setting, which keeps
	// Claude Code's default holds on inbound messages; it does not isolate the
	// worker from other sessions (see CrossSessionInboundKey).
	AcceptSessionMessagesOnDispatch *bool `toml:"accept_session_messages_on_dispatch,omitempty"`
	// DispatchModel is the default model for a `niwa dispatch` worker's main
	// chat loop when the command is run without --model. It accepts the same
	// vocabulary as the flag: a capability category (fast/balanced/powerful) or
	// a versionless vendor name (fable/opus/sonnet/haiku). An explicit --model
	// always overrides it; "" (the default) forwards no model, preserving
	// today's behavior.
	DispatchModel string `toml:"dispatch_model,omitempty"`
	// WatchSandbox is the single `niwa watch --once` containment switch. The
	// dispatched review session always runs under the developer's real HOME,
	// environment, and Claude daemon; this switch only decides whether the OS
	// no-egress sandbox is applied. "required" (the default) applies the OS
	// no-egress sandbox and refuses to dispatch when it cannot be enforced on this
	// host (bubblewrap+socat on Linux, Seatbelt on macOS); "off" dispatches with no
	// sandbox (the trusted path). "" resolves to "required". Written by
	// `niwa config set watch-sandbox` and removed by `niwa config unset
	// watch-sandbox`.
	WatchSandbox string `toml:"watch_sandbox,omitempty"`
	// WatchMaxStaged is the cross-run cap on how many live staged review agents
	// `niwa watch --once` allows at once, composed with the per-run bound. It is a
	// plain int following the decision layer's `<= 0 -> default` convention: 0 (the
	// default) resolves to watch.DefaultMaxStaged, a positive value is honored, and a
	// negative value is a hard error at the use site (resolveMaxStaged). The cap
	// counts records whose instance still has a live job, so a dismissed or dead
	// session frees capacity on the next pass. Written by `niwa config set
	// watch-max-staged` and removed by `niwa config unset watch-max-staged`.
	WatchMaxStaged int `toml:"watch_max_staged,omitempty"`
	// WatchDailyStageLimit caps how many new review sessions `niwa watch
	// --once` stages across every workspace on the host in any rolling 24
	// hours, counted in the per-user staging ledger (~/.niwa/watch-ledger.json).
	// nil means no limit: the ledger isn't read or written. 0 holds every new
	// staging; a negative value is a hard error at the use site
	// (resolveDailyStageLimit). Written by `niwa config set
	// watch-daily-stage-limit` and removed by `niwa config unset
	// watch-daily-stage-limit`.
	WatchDailyStageLimit *int `toml:"watch_daily_stage_limit,omitempty"`
	// DefaultDispatchHarness is the developer's machine-wide default for which
	// coding agent harnesses a niwa-dispatched session, written by
	// `niwa config set default-dispatch-harness` and removed by
	// `niwa config unset default-dispatch-harness`.
	//
	// It is the BROADEST rung of a four-source resolution, in full:
	//
	//	--harness  >  NIWA_DISPATCH_HARNESS  >  [workspace].default_agent  >
	//	[global].default_dispatch_harness  >  claude
	//
	// So a workspace that states its own default_agent keeps launching that
	// agent and this value fills in for every workspace that states none. That
	// polarity matches RemoteControlOnDispatch and KeepAliveOnDispatch above,
	// both of which a downstream value outranks; a key in this file with the
	// opposite polarity would make the file's precedence something a reader
	// looks up per key rather than learns once.
	//
	// The workspace rung keeps the older `default_agent` spelling because it is
	// a shipped key living in committed workspace.toml files; the three rungs
	// niwa owns end-to-end say "dispatch harness".
	//
	// It never changes what `niwa apply` prepares. Every apply prepares the tree
	// for every agent niwa supports whatever this says; the value names a launch
	// target and nothing else, so changing it needs no re-apply and takes
	// nothing away from the other agent.
	//
	// It accepts the same closed set as [workspace].default_agent and goes
	// through the same single validation boundary (agent.ParseAgent), so it is
	// stored raw here rather than as a typed Agent -- a value decoded from a
	// file never looks validated by its type. "" (the default) means no
	// machine-wide preference.
	DefaultDispatchHarness string `toml:"default_dispatch_harness,omitempty"`
	// DispatchPermissionMode is the developer's machine-wide permission mode
	// for Claude workers that `niwa dispatch` launches. For an agent whose
	// permission flag is Claude's --permission-mode, the forwarded mode is the
	// first of:
	//
	//	--permission-mode  >  [global].dispatch_permission_mode  >
	//	bypassPermissions from a `bypass` workspace permissions posture  >  nothing
	//
	// It outranks the workspace posture on purpose, in both directions: a
	// stricter value (auto, default) replaces a bypass posture and a looser one
	// (bypassPermissions) replaces an ask posture or none. That is the opposite
	// polarity to DefaultDispatchHarness above. How much a worker may do
	// without asking is the developer's call about their own machine, not
	// something a cloned workspace config should be able to loosen or keep
	// loose. For other agents (Codex) it forwards nothing.
	//
	// It is stored raw, like DefaultDispatchHarness, and goes through a single
	// validation boundary (ParseDispatchPermissionMode) via the accessor of the
	// same name. "" (the default) means no machine-wide preference.
	DispatchPermissionMode string `toml:"dispatch_permission_mode,omitempty"`
	// AuthorityLevel caps the authority level of every dispatch on this
	// machine; it can never make a resolved level wider. AuthorityCeiling is
	// a list that narrows the workspace grant ceiling to the authorities in
	// both. Both are stored untyped, so a wrong type reaches
	// authority.ValidateConfig (through AuthorityRawLayer, or the
	// AuthorityLevel and AuthorityCeiling accessors) instead of failing the
	// whole config decode. AuthorityCeiling has no omitempty on
	// purpose: `authority_ceiling = []` limits the ceiling to nothing, and it
	// must survive an unrelated `niwa config set` rewriting the file. A nil
	// value (the key absent) is not written.
	AuthorityLevel   any `toml:"authority_level,omitempty"`
	AuthorityCeiling any `toml:"authority_ceiling"`
	// GateExemptInstances lists instance directory names whose merges the
	// gate lifts for sessions niwa didn't dispatch: the one widening gate
	// key, and a machine key only, since it names the coordinator that
	// merges on this host. Stored untyped and validated by GatePolicy, so a
	// wrong type is an invalid value instead of failing the decode.
	GateExemptInstances any `toml:"gate_exempt_instances,omitempty"`
	// UnattendedPersonCommands names the commands a caller with no
	// controlling terminal, and nothing else marking it as an agent, may run
	// as a person: cron, a launchd job, a systemd unit, a desktop app. niwa
	// destroy, reset and watch decide read it only from the account
	// home's .config/niwa/config.toml, never through a HOME or
	// XDG_CONFIG_HOME that names elsewhere, and no workspace or overlay key
	// supplies it. Stored untyped and validated by UnattendedPersonCommand,
	// so a wrong type is an error naming the key instead of failing the
	// decode.
	UnattendedPersonCommands any `toml:"unattended_person_commands,omitempty"`
	// OnGatePolicyFailure is what a workspace policy that can't load leaves a
	// session: "reads" (the default) lets exact read-only forms through,
	// "closed" fails every command that could be gated. A machine key only,
	// since the workspace config is the thing that failed to load. Stored
	// untyped and validated by GatePolicy. Its name starts with neither
	// gate_ nor authority_: an older niwa refuses an unknown key with
	// either prefix, failing every policy on the host, and ignores this one.
	OnGatePolicyFailure any `toml:"on_gate_policy_failure,omitempty"`
	// Principal names the person dispatches on this machine act for, as the
	// lineage entry records it when no parent passes one down. It is opt-in
	// and read from here only: no workspace or overlay key, OS account or
	// credential supplies it. It is stored raw and validated by the
	// Principal accessor, so dispatch can refuse a bad value with the key
	// and the file named.
	Principal string `toml:"principal,omitempty"`
	// Admission holds the machine's launch admission settings, read by
	// `niwa dispatch` before it creates anything. Nil means none are set.
	Admission *AdmissionSettings `toml:"admission,omitempty"`
}

// AdmissionSettings is [global.admission] in the machine config.
type AdmissionSettings struct {
	// DiskFloorGiB is this machine's free-disk floor in GiB. 0 (absent) means
	// unset, so the built-in default applies.
	DiskFloorGiB int `toml:"disk_floor_gib,omitempty"`
	// Enabled switches the admission check on this machine. Absent or true
	// leaves it on; false turns it off. Only the machine config carries it: a
	// workspace can't turn the check off.
	Enabled *bool `toml:"enabled,omitempty"`
}

// AdmissionDiskFloorGiB returns the machine's disk floor in GiB, 0 when none
// is set. A nil receiver is unset.
func (g *GlobalConfig) AdmissionDiskFloorGiB() int {
	if g == nil || g.Global.Admission == nil || g.Global.Admission.DiskFloorGiB < 0 {
		return 0
	}
	return g.Global.Admission.DiskFloorGiB
}

// AdmissionEnabled reports whether the admission check is on for this machine.
// It is on unless [global.admission] enabled is false. A nil receiver is on.
func (g *GlobalConfig) AdmissionEnabled() bool {
	if g == nil || g.Global.Admission == nil || g.Global.Admission.Enabled == nil {
		return true
	}
	return *g.Global.Admission.Enabled
}

// validateAdmission refuses a negative [global.admission] disk_floor_gib,
// naming the key. The caller adds the file.
func (g *GlobalConfig) validateAdmission() error {
	if g.Global.Admission != nil && g.Global.Admission.DiskFloorGiB < 0 {
		return fmt.Errorf("[global.admission] disk_floor_gib is %d; use a positive number of GiB, or remove the key to use the default",
			g.Global.Admission.DiskFloorGiB)
	}
	return nil
}

// UnattendedPersonKey is the key UnattendedPersonCommand reads, as its
// errors and the commands' messages name it.
const UnattendedPersonKey = "[global] unattended_person_commands"

// unattendedPersonNames is the closed set of commands the key may name.
// Nothing reads dispatch any more, since a dispatch with no agent detected is
// the person's with no setting; it stays so a config that lists it still
// names the others.
var unattendedPersonNames = []string{"destroy", "reset", "dispatch", "watch decide"}

// UnattendedPersonCommand reports whether [global]
// unattended_person_commands names command. The key is a list of command
// names from a closed set; any other value is an error naming the key, and
// the caller treats it as naming nothing. A nil receiver or an absent key
// names nothing.
func (g *GlobalConfig) UnattendedPersonCommand(command string) (bool, error) {
	if g == nil || g.Global.UnattendedPersonCommands == nil {
		return false, nil
	}
	list, ok := g.Global.UnattendedPersonCommands.([]any)
	if !ok {
		return false, fmt.Errorf("invalid %s: it is a list of command names, such as [\"destroy\"]", UnattendedPersonKey)
	}
	found := false
	for _, v := range list {
		name, ok := v.(string)
		if !ok || !slices.Contains(unattendedPersonNames, name) {
			return false, fmt.Errorf("invalid %s: %v is not a command it can name; it names only %s",
				UnattendedPersonKey, v, strings.Join(unattendedPersonNames, ", "))
		}
		if name == command {
			found = true
		}
	}
	return found, nil
}

// Principal returns the declared principal, "" when none is declared. A
// value that isn't 1 to 128 letters, digits, '.', '_', '-', '@' or '+' is an
// error naming the key.
func (g *GlobalConfig) Principal() (string, error) {
	if g == nil || g.Global.Principal == "" {
		return "", nil
	}
	if !lineage.ValidPrincipal(g.Global.Principal) {
		return "", fmt.Errorf("invalid [global] principal %q; a principal is 1 to 128 letters, digits, '.', '_', '-', '@' or '+'", g.Global.Principal)
	}
	return g.Global.Principal, nil
}

// DispatchPermissionModes is the closed set of values
// [global].dispatch_permission_mode accepts -- exactly Claude Code's permission
// modes -- in the order error messages and help text list them.
var DispatchPermissionModes = []string{
	"default", "acceptEdits", "plan", "auto", "dontAsk", "bypassPermissions",
}

// ParseDispatchPermissionMode is the one validation boundary for
// [global].dispatch_permission_mode. It trims surrounding whitespace and
// returns "" for an empty or whitespace-only value (no machine setting), the
// trimmed value when it matches one of DispatchPermissionModes exactly (case
// included), and otherwise an error naming the key, the offending value, and
// every accepted value.
func ParseDispatchPermissionMode(raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", nil
	}
	for _, m := range DispatchPermissionModes {
		if v == m {
			return v, nil
		}
	}
	return "", fmt.Errorf("invalid [global] dispatch_permission_mode %q; accepted values are %s",
		v, strings.Join(DispatchPermissionModes, ", "))
}

// DispatchPermissionMode returns the validated machine-wide dispatch
// permission mode from ~/.config/niwa/config.toml, or "" when the file, the
// section, or the key is absent or blank. A value outside
// DispatchPermissionModes is an error, so callers can fail closed. A nil
// receiver is unset.
func (g *GlobalConfig) DispatchPermissionMode() (string, error) {
	if g == nil {
		return "", nil
	}
	return ParseDispatchPermissionMode(g.Global.DispatchPermissionMode)
}

// DefaultDispatchHarness returns the machine-wide default dispatch harness
// from ~/.config/niwa/config.toml, or "" when the file, the section, or the key
// is absent. The value comes back raw and unvalidated on purpose: the
// closed-set check belongs to agent.ParseAgent, the one boundary every source
// is forced through.
func (g *GlobalConfig) DefaultDispatchHarness() string {
	if g == nil {
		return ""
	}
	return g.Global.DefaultDispatchHarness
}

// SkipPluginInstall reports whether the user has explicitly opted
// out of niwa's auto-install of bundled Claude Code plugins by
// setting `auto_install_plugins = false` in ~/.config/niwa/config.toml.
// Returns false when the field is unset (default behavior is to
// install) or set to true.
func (g *GlobalConfig) SkipPluginInstall() bool {
	if g == nil || g.Global.AutoInstallPlugins == nil {
		return false
	}
	return !*g.Global.AutoInstallPlugins
}

// RegistryEntry records a workspace's source config file and root directory.
//
// The parsed-mirror fields (SourceHost, SourceOwner, SourceRepo,
// SourceSubpath, SourceRef) carry the canonical source-tuple
// representation per PRD R2. SourceURL remains the authoritative
// opaque slug; the mirror fields are populated from it on read when
// missing (PRD R23 lazy upgrade) and are reconciled to match
// SourceURL on write when they disagree (PRD R22).
type RegistryEntry struct {
	Source        string `toml:"source"`
	Root          string `toml:"root"`
	SourceURL     string `toml:"source_url,omitempty"`
	SourceHost    string `toml:"source_host,omitempty"`
	SourceOwner   string `toml:"source_owner,omitempty"`
	SourceRepo    string `toml:"source_repo,omitempty"`
	SourceSubpath string `toml:"source_subpath,omitempty"`
	SourceRef     string `toml:"source_ref,omitempty"`
}

// CloneProtocol returns the configured clone protocol, defaulting to "ssh".
// SSH is the default because it handles both public and private repos without
// requiring a credential helper.
func (g *GlobalConfig) CloneProtocol() string {
	if g.Global.CloneProtocol != "" {
		return g.Global.CloneProtocol
	}
	return "ssh"
}

// CloneWorkers returns the configured maximum number of repos cloned
// concurrently during apply/create/dispatch. Zero (the default) means "unset":
// callers fall back to niwa's built-in default. Lowering it on a slow or
// unreliable network reduces the chance that many parallel git transports
// saturate the link and one clone times out.
func (g *GlobalConfig) CloneWorkers() int {
	return g.Global.CloneWorkers
}

// RegisteredNames returns a sorted, sanitized list of workspace names from
// g.Registry. Names containing ASCII controls or Unicode Cf/Zl/Zp codepoints
// are filtered out for the same reason filesystem-derived names are (see
// workspace.ValidName). Registry entries are validated at registration time,
// so in practice no entries should be filtered; the guard is defense in
// depth.
func (g *GlobalConfig) RegisteredNames() []string {
	if g == nil || len(g.Registry) == 0 {
		return []string{}
	}
	names := make([]string, 0, len(g.Registry))
	for name := range g.Registry {
		if !validRegistryName(name) {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// ListRegisteredWorkspaces loads the global config and returns
// RegisteredNames on it. Returns (nil, err) on config load error. Returns
// ([]string{}, nil) when the config file is absent, when the registry
// section is empty, or when no entries pass the sanitization filter.
func ListRegisteredWorkspaces() ([]string, error) {
	cfg, err := LoadGlobalConfig()
	if err != nil {
		return nil, err
	}
	return cfg.RegisteredNames(), nil
}

// validRegistryName mirrors workspace.ValidName but is duplicated here to
// avoid a config -> workspace import edge. Kept internal because the
// registration path already validates names at write time.
func validRegistryName(name string) bool {
	for _, r := range name {
		if unicode.IsControl(r) {
			return false
		}
		if unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) {
			return false
		}
	}
	return true
}

// LookupWorkspace returns the registry entry for the given workspace name.
// It returns nil if the name is not registered.
func (g *GlobalConfig) LookupWorkspace(name string) *RegistryEntry {
	if g.Registry == nil {
		return nil
	}
	entry, ok := g.Registry[name]
	if !ok {
		return nil
	}
	return &entry
}

// SetRegistryEntry adds or updates a workspace entry in the registry.
func (g *GlobalConfig) SetRegistryEntry(name string, entry RegistryEntry) {
	if g.Registry == nil {
		g.Registry = make(map[string]RegistryEntry)
	}
	g.Registry[name] = entry
}

// GlobalConfigPath returns the path to the global config file, respecting
// XDG_CONFIG_HOME. Falls back to ~/.config/niwa/config.toml.
func GlobalConfigPath() (string, error) {
	configHome := os.Getenv("XDG_CONFIG_HOME")
	if configHome == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("determining home directory: %w", err)
		}
		configHome = filepath.Join(home, ".config")
	}
	return filepath.Join(configHome, "niwa", "config.toml"), nil
}

// LoadGlobalConfig reads and parses the global config file. If the file does
// not exist, it returns an empty config with defaults (not an error).
func LoadGlobalConfig() (*GlobalConfig, error) {
	path, err := GlobalConfigPath()
	if err != nil {
		return nil, err
	}
	return LoadGlobalConfigFrom(path)
}

// LoadGlobalConfigFrom reads and parses a global config from the given path.
// If the file does not exist, it returns an empty config with defaults.
func LoadGlobalConfigFrom(path string) (*GlobalConfig, error) {
	data, err := tomlread.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &GlobalConfig{}, nil
		}
		return nil, fmt.Errorf("reading global config: %w", err)
	}
	cfg, err := decodeGlobalConfig(path, data)
	if err != nil {
		return nil, err
	}
	if err := cfg.validateAdmission(); err != nil {
		return nil, fmt.Errorf("parsing global config %s: %w", path, err)
	}
	return cfg, nil
}

// ParseGlobalConfig decodes TOML bytes into a GlobalConfig and refuses a
// negative [global.admission] disk_floor_gib. Loading from a file names the
// file in that refusal too.
func ParseGlobalConfig(data []byte) (*GlobalConfig, error) {
	cfg, err := decodeGlobalConfig("the machine config", data)
	if err != nil {
		return nil, err
	}
	if err := cfg.validateAdmission(); err != nil {
		return nil, fmt.Errorf("parsing global config: %w", err)
	}
	return cfg, nil
}

// decodeGlobalConfig decodes the TOML bytes of the file at source without the
// admission check.
func decodeGlobalConfig(source string, data []byte) (*GlobalConfig, error) {
	// The metadata is kept so the undecoded authority_ keys are visible to the
	// authority policy.
	var cfg GlobalConfig
	md, err := tomlread.Decode(source, data, &cfg)
	if err != nil {
		return nil, fmt.Errorf("parsing global config: %w", err)
	}
	cfg.authorityUnknownKeys = globalAuthorityKeys(md.Undecoded())
	cfg.gateUnknownKeys = globalGateKeys(md.Undecoded())
	return &cfg, nil
}

// SaveGlobalConfigTo writes the global config to the given path, creating
// parent directories as needed. The file is created with 0o600 permissions
// because config.toml may contain sensitive values like repo URLs.
//
// It takes no lock. A caller that read the config, changed it and saves it
// here can lose a change another niwa command wrote in between; such a caller
// goes through UpdateGlobalConfigAt, which holds the user config lock from
// the read to the write and calls this under it (globalconfiglock.go).
//
// KNOWN LOSS, deliberately not fixed here: this re-encodes the parsed struct,
// and toml.Unmarshal keeps only the keys the struct declares. So every write
// drops the file's comments and any key this build does not know about --
// a key written by a newer niwa, or one of the [global] settings that has no
// setter at all (dispatch_model, remote_control_on_dispatch,
// keep_alive_on_dispatch, accept_session_messages_on_dispatch), whose
// documented way to use them is to hand-edit this file. A developer who
// hand-edits with a comment explaining why loses it to an unrelated
// `niwa config set`.
//
// It predates any one caller and affects all of them, and fixing it means
// editing the TOML tree in place rather than round-tripping a struct -- a
// different encoder and a change to every writer. It is recorded here rather
// than in a planning document because this is where the next person to touch
// this function will be standing, and planning documents for this work are
// deleted when it merges.
func SaveGlobalConfigTo(path string, cfg *GlobalConfig) error {
	return writeGlobalConfigFile(path, func(w io.Writer) error {
		return toml.NewEncoder(w).Encode(cfg)
	})
}

// writeGlobalConfigFile replaces path with whatever encode writes, atomically:
// the bytes go to a temporary file in the same directory and only become the
// config once a rename swaps them in. Same directory matters -- rename is
// atomic within a filesystem and not across one, so a temp file in the system
// temp directory would degrade to a copy and reopen the window this closes.
//
// The window is worth closing because this one file is the whole workspace
// registry rather than a handful of settings. Truncating it in place means any
// interruption between the truncate and the last byte -- a crash, a full disk,
// a SIGINT during a long `niwa apply` -- leaves a config that has lost every
// instance the workspace knew about, and a concurrent reader can observe the
// half-written state even when the writer goes on to finish. With the rename,
// a reader sees either the whole previous config or the whole new one.
//
// This is deliberately not a lock. Atomic replacement fixes torn writes and
// torn reads; it does not fix a lost update, where two processes each load the
// config, change different parts, and the second save overwrites the first.
// That needs a lock held across load-change-save, which the callers take:
// see LockGlobalConfig and UpdateGlobalConfigAt.
//
// encode is a parameter so a test can fail the encode partway and assert what
// the target path holds afterwards, which is the case this exists for.
func writeGlobalConfigFile(path string, encode func(io.Writer) error) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("creating config directory: %w", err)
	}

	tmp, err := os.CreateTemp(dir, ".config-*.toml")
	if err != nil {
		return fmt.Errorf("creating global config file: %w", err)
	}
	tmpPath := tmp.Name()
	// Runs on every path. After a successful rename the temp name no longer
	// exists, so both calls are harmless no-ops; on every failure below they
	// are what keeps a partial write from being left on disk.
	defer func() {
		tmp.Close()
		os.Remove(tmpPath)
	}()

	// CreateTemp already opens at 0o600, but the mode is part of this file's
	// contract rather than an accident of the helper, so it is set explicitly.
	if err := tmp.Chmod(0o600); err != nil {
		return fmt.Errorf("setting global config file permissions: %w", err)
	}

	if err := encode(tmp); err != nil {
		return fmt.Errorf("encoding global config: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("flushing global config file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("closing global config file: %w", err)
	}

	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("replacing global config file: %w", err)
	}
	return nil
}

// GlobalConfigDir returns the path to the global config clone directory,
// respecting XDG_CONFIG_HOME. Falls back to ~/.config/niwa/global.
func GlobalConfigDir() (string, error) {
	configHome := os.Getenv("XDG_CONFIG_HOME")
	if configHome == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("determining home directory: %w", err)
		}
		configHome = filepath.Join(home, ".config")
	}
	return filepath.Join(configHome, "niwa", "global"), nil
}
