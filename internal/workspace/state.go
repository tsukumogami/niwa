package workspace

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/claudetrust"
	"github.com/tsukumogami/niwa/internal/config"
)

const (
	// StateDir is the directory name where instance state files live.
	// Intentionally shares the value with SnapshotDir: per the
	// 2026-04-23 amendment to DESIGN-workspace-config-sources Decision 2,
	// niwa-local state lives alongside config-source content under
	// .niwa/, and the snapshot writer's preserveInstanceState helper
	// carries the state file across the atomic swap.
	StateDir = ".niwa"

	// SnapshotDir is the directory name where the workspace config
	// snapshot is materialized at the workspace root. Shares the value
	// with StateDir by design (see StateDir docs).
	SnapshotDir = ".niwa"

	// StateFile is the filename for instance state within StateDir.
	StateFile = "instance.json"

	// ProvenanceFile is the filename for the snapshot provenance marker
	// within SnapshotDir. See internal/workspace/provenance.go.
	ProvenanceFile = ".niwa-snapshot.toml"

	// SchemaVersion is the current schema version for instance state files.
	// v2 adds ManagedFile.SourceFingerprint and ManagedFile.Sources.
	// v3 adds InstanceState.ConfigSource (the source-identity tuple
	// recorded at last apply).
	// v4 adds InstanceState.AuthSources, the credential-source audit
	// map persisted at apply time so `niwa status --audit-auth` can
	// render fully offline (machine-identity-vault-sync PRD R11).
	// v1, v2, and v3 files load through migration shims in LoadState
	// and are rewritten on the next SaveState. The v3→v4 migration is
	// a no-op at the JSON level (auth_sources is omitempty), so v3
	// files unmarshal cleanly with AuthSources == nil and a save
	// rewrites them as v4.
	SchemaVersion = 4
)

// SourceKind enumerates the provenance categories recognised by
// Sources[] entries on a ManagedFile.
const (
	// SourceKindPlaintext identifies a source whose version is a
	// content-hash of bytes read from a non-secret config file
	// (env.files entries, workspace.toml plaintext values, etc.).
	SourceKindPlaintext = "plaintext"

	// SourceKindVault identifies a source resolved through a vault
	// provider. VersionToken carries the provider-opaque revision
	// identifier returned by Provider.Resolve.
	SourceKindVault = "vault"

	// SourceKindEnvExample identifies a source whose values were read from a
	// .env.example file in the repository directory during the pre-pass.
	SourceKindEnvExample = "env_example"
)

// InstanceState represents the persisted state of a workspace instance.
//
// Shadows are persisted alongside ManagedFiles as part of schema v2:
// they record the personal-overlay-vs-team key conflicts detected at
// the last apply so offline `niwa status` can surface a summary line
// without re-running the resolver. Empty when the last apply saw no
// shadows.
//
// ConfigSource arrives in schema v3: it carries the source-identity
// tuple recorded at the last apply. Lazy-populated from the registry
// mirror plus the snapshot provenance marker on the first v3-aware
// SaveState; nil for state files written by older binaries until they
// next save.
//
// AuthSources arrives in schema v4: a map keyed by "<kind>/<project>"
// of the credential-source decisions the credential pool recorded at
// the last apply. Read by `niwa status --audit-auth` (offline) per
// machine-identity-vault-sync PRD R11. Both fields on the value are
// categorical strings (never credential bytes) per PRD R18.
type InstanceState struct {
	SchemaVersion  int     `json:"schema_version"`
	ConfigName     *string `json:"config_name"`
	InstanceName   string  `json:"instance_name"`
	InstanceNumber int     `json:"instance_number"`
	Root           string  `json:"root"`
	Detached       bool    `json:"detached,omitempty"`
	// SkipGlobal and NoOverlay record `niwa init --skip-global` and
	// `--no-overlay`. Init writes them at the workspace root, a create copies
	// them into the instance it makes, and an apply reads the instance's own.
	// An instance made before create copied them has neither, whatever its
	// workspace chose, and its applies read both layers.
	SkipGlobal    bool   `json:"skip_global,omitempty"`
	OverlayURL    string `json:"overlay_url,omitempty"`
	NoOverlay     bool   `json:"no_overlay,omitempty"`
	OverlayCommit string `json:"overlay_commit,omitempty"`
	// NoWorktreeDelegation records the `niwa init --no-worktree-delegation`
	// opt-out. When true, the apply pipeline skips the entire
	// worktree-delegation integration (no probe, no hook, no deny). Like
	// SkipGlobal and NoOverlay, init writes it at the workspace root, a create
	// copies it into the instance, and an apply reads the instance's own.
	// omitempty keeps the field invisible to old binaries reading new state
	// files.
	NoWorktreeDelegation bool `json:"no_worktree_delegation,omitempty"`
	// HookNiwa records that the create was given a niwa for the instance's hooks
	// (CreateOptions.NiwaPath), so that they and NIWA_BIN go through the
	// instance's link (HookNiwaLink). It is in the first marker, before the link
	// is made, and every apply and retry carries it. Without it nothing looks for
	// a link, whatever the launch store holds. A reset makes the instance anew
	// without it, as any command does. omitempty keeps it out of every
	// other instance's state file.
	HookNiwa bool `json:"hook_niwa,omitempty"`
	// EphemeralSessionMode records whether the workspace root is opted in to
	// per-session ephemeral instance provisioning (the master switch of the
	// `niwa instance from-hook` SessionStart guard). It is only meaningful on
	// the workspace-root state file. Default false: when absent, the hook is
	// inert, so an ordinary workspace is never touched. Written at init time
	// (a later issue); read on every SessionStart hook invocation via
	// EphemeralSessionMode. Mirrors SkipGlobal / NoOverlay / NoWorktreeDelegation
	// as an additive bool; omitempty keeps it invisible to old binaries.
	EphemeralSessionMode bool `json:"ephemeral_session_mode,omitempty"`
	// ConfigNameOverride records an explicit workspace name supplied to
	// `niwa init <name>` when it differs from (or stands in for) the
	// cloned config's `[workspace] name`. Apply.Create / Apply.Apply
	// resolve the effective name via EffectiveConfigName so downstream
	// readers (status, apply output, registry) all surface the same
	// value. Empty when no override is in play; omitempty keeps the
	// field invisible to old binaries reading new state files.
	ConfigNameOverride string                      `json:"config_name_override,omitempty"`
	Created            time.Time                   `json:"created"`
	LastApplied        time.Time                   `json:"last_applied"`
	ManagedFiles       []ManagedFile               `json:"managed_files"`
	Repos              map[string]RepoState        `json:"repos"`
	Shadows            []Shadow                    `json:"shadows,omitempty"`
	DisclosedNotices   []string                    `json:"disclosed_notices,omitempty"`
	ConfigSource       *ConfigSource               `json:"config_source,omitempty"`
	AuthSources        map[string]AuthSourceRecord `json:"auth_sources,omitempty"`
	// TrustKeys records the per-directory trust entries niwa has written into
	// the developer's own agent configuration -- the one place an apply writes
	// outside its instance. It holds canonical repository paths, never
	// anything an agent's configuration says about them.
	//
	// It is the sole authority for what a later apply may retract: the agent
	// that keeps such a record writes an identically shaped entry when the
	// developer answers its own trust prompt, so without this list niwa could
	// not tell its own entry from the developer's answer. omitempty keeps the
	// field invisible to old binaries reading new state files.
	TrustKeys []string `json:"trust_keys,omitempty"`
	// ClaudeTrust records the trust entry niwa wrote for this instance root
	// into Claude Code's user config: the file, the projects key, whether
	// niwa created the entry or only set its flag, and which feature asked.
	//
	// It is the sole authority for what destroying the instance may withdraw:
	// Claude Code writes an identical entry when the developer answers its own
	// trust prompt, so ownership can't be inferred from the entry. A destroy
	// validates the record against the instance's own path before acting on
	// it. omitempty keeps the field invisible to old binaries reading new
	// state files.
	ClaudeTrust *claudetrust.Grant `json:"claude_trust,omitempty"`
	// ClaudeTrustRepos records the trust entries niwa wrote for the repository
	// directories it cloned into this instance, keyed by the repository's
	// instance-relative path ("<group>/<repo>", slash-separated). Each grant
	// follows ClaudeTrust's rules, and a destroy checks it against the
	// resolved path of <instance>/<group>/<repo>, which must sit inside the
	// instance. ClaudeTrust stays the root's record so older binaries still
	// find it. omitempty keeps the field invisible to old binaries reading
	// new state files, but an older niwa that saves the state drops it: the
	// entries it named then stay in the Claude config with no record, so a
	// later apply takes them for trust someone else granted and destroying
	// the instance leaves them behind.
	ClaudeTrustRepos map[string]*claudetrust.Grant `json:"claude_trust_repos,omitempty"`
	// ReviewInstance marks an instance niwa watch staged a pull-request
	// review in. Set once, before the pull request's head is fetched, and
	// carried forward by every apply. A review instance never gets
	// repository-directory Claude trust: the reviewing agent can check the
	// pull request out in a repository directory, and trust there would let
	// the pull request's committed .claude settings and hooks run without a
	// prompt. An older niwa that saves the state
	// drops the field; a review-sourced ClaudeTrust grant marks the instance
	// too (see isReviewInstance). omitempty keeps the field invisible to old
	// binaries reading new state files.
	ReviewInstance bool `json:"review_instance,omitempty"`
	// LeaveUserConfig records that the last create or apply ran with
	// [claude] leave_user_config on. Every create and apply recomputes it
	// from the config. Destroy and niwa watch read it instead of the config,
	// which they don't load, to leave the developer's Claude Code
	// configuration alone: no plugin-record prune and no trust withdrawal or
	// review trust.
	LeaveUserConfig bool `json:"leave_user_config,omitempty"`
	// ClaudePermissions records the declared permission posture the
	// instance-root settings document resolved from: "bypass", "ask", or
	// empty when nothing is declared. It is niwa's own record of the
	// declaration, not a Claude Code mode string, so it stays meaningful
	// whatever the materializer writes into permissions.defaultMode.
	//
	// The instance pipeline recomputes it on every Create, Apply and
	// `niwa workspace retry`; it is never carried over from an earlier state
	// file. Only `niwa dispatch` reads it, for the instance it just
	// provisioned. niwa init and
	// saveWorkspaceRootDisclosures write a multi-instance workspace root's
	// state file outside the pipeline and never set it; a root that was
	// applied as a single-instance layout before gaining child instances may
	// still carry the value that apply recorded, and nothing reads it there.
	// omitempty keeps the field invisible to old binaries reading new state
	// files.
	ClaudePermissions string `json:"claude_permissions,omitempty"`
	// ApprovedMCPServers records the MCP server names the instance root's
	// settings document approves under enabledMcpjsonServers: sorted, without
	// duplicates, and the same value the settings materializer writes. It is
	// recorded only when niwa wrote the instance root's generated .mcp.json
	// itself; when a file niwa did not generate occupies that name, the names
	// would describe servers niwa never wrote, so nothing is recorded. A
	// review instance records nothing either.
	//
	// The instance pipeline recomputes it on every Create and Apply; it is
	// never carried over from an earlier state file. `niwa dispatch` and the
	// library's PrepareInstance read it to approve servers for a launch, and
	// only for an instance the reading process just provisioned: the state
	// file is as editable as the settings document, and only a fresh provision
	// guarantees the value is the one the pipeline computed. The SessionStart
	// hook only names the servers in a notice. omitempty keeps the field
	// invisible to old binaries reading new state files.
	ApprovedMCPServers []string `json:"approved_mcp_servers,omitempty"`
	// DefaultWorktreeRepo records the workspace config's
	// [workspace].default_worktree_repo, the repo a bare worktree name lands
	// in at a multi-repo instance root. The WorktreeCreate hook loads no
	// config, so it reads the value here, after NIWA_WORKTREE_REPO and before
	// its first-repo fallback. It is recorded here rather than as an env
	// value in the root settings because Claude Code would apply a settings
	// env value over the variable exported in the session's launch shell,
	// which must stay the override.
	//
	// The instance pipeline recomputes it on every Create and Apply; it is
	// never carried over from an earlier state file, so removing the key
	// from the config clears it on the next apply. omitempty keeps the field
	// invisible to old binaries reading new state files.
	DefaultWorktreeRepo string `json:"default_worktree_repo,omitempty"`
	// Lifecycle says how far the instance got: LifecycleProvisioning while a
	// create is building it (or after one was killed), LifecycleReady once
	// the create finished, LifecycleRemoving once a removal has begun. A
	// marker with no value reads as ready, so every instance written before
	// the field existed is unchanged, and an older niwa reading a newer
	// marker ignores the field (schema_version is not raised for it, so the
	// older binary treats a provisioning instance as an ordinary one). The
	// value is never an input to the keep rules.
	Lifecycle string `json:"lifecycle,omitempty"`
}

// The values of InstanceState.Lifecycle.
const (
	LifecycleProvisioning = "provisioning"
	LifecycleReady        = "ready"
	LifecycleRemoving     = "removing"
)

// The states `niwa list` reports for an instance that isn't ready, as the
// state field of its JSON record. A ready instance has none.
const (
	// ListStateHalfMade is a provisioning marker nothing is building: the
	// create that wrote it stopped.
	ListStateHalfMade = "half-made"
	// ListStateBeingMade is a provisioning marker whose instance lock is
	// held: a create is running. The list command sets it; the workspace
	// package can't take the lock.
	ListStateBeingMade = "being-made"
	// ListStateHalfRemoved is a removing marker, or a directory holding only
	// an empty .niwa/ whose lock is free: a removal began and stopped.
	// Running the same removal again finishes it.
	ListStateHalfRemoved = "half-removed"
)

// EffectiveLifecycle is the lifecycle the state records, with the empty value
// read as ready.
func (s *InstanceState) EffectiveLifecycle() string {
	if s == nil || s.Lifecycle == "" {
		return LifecycleReady
	}
	return s.Lifecycle
}

// IsReady reports whether the instance is neither being provisioned nor being
// removed. A lifecycle value this build doesn't know is not ready.
func (s *InstanceState) IsReady() bool {
	return s.EffectiveLifecycle() == LifecycleReady
}

// listStateFor is the list state a lifecycle value maps to before the lock
// is consulted: "" for ready.
func listStateFor(lifecycle string) string {
	switch lifecycle {
	case LifecycleProvisioning:
		return ListStateHalfMade
	case LifecycleRemoving:
		return ListStateHalfRemoved
	}
	return ""
}

// AuthSourceRecord is one row of the credential-source audit map
// persisted in InstanceState.AuthSources at apply time. Both fields
// are categorical strings — never credential bytes (PRD R18).
//
//   - Source: where the credential came from in the last apply.
//     One of "local-file", "vault:personal-overlay" (or
//     "vault:personal-overlay(<name>)" when the credential-sync
//     provider has a name; see PRD AC-39 / renderVaultProvider),
//     "cli-session", or "none".
//   - Fallback: the non-active source that ALSO had an entry, if
//     any. "vault:personal-overlay" (with the same name-disambiguator
//     suffix when applicable) when the local file won and the vault
//     also had an entry; otherwise empty.
//
// `niwa status --audit-auth` reads this map (and only this map) to
// render its four-column table, so the apply-time write is the
// single source of truth for the audit surface.
type AuthSourceRecord struct {
	Source   string `json:"source"`
	Fallback string `json:"fallback,omitempty"`
}

// ConfigSource records the resolved source identity for a workspace's
// config snapshot. Persisted alongside InstanceState in schema v3 per
// PRD R24. Equivalent in shape to the on-disk provenance marker
// (workspace/provenance.go); state retains a copy so `niwa status`
// can render source identity without cracking the snapshot dir.
type ConfigSource struct {
	URL            string    `json:"url"`
	Host           string    `json:"host"`
	Owner          string    `json:"owner"`
	Repo           string    `json:"repo"`
	Subpath        string    `json:"subpath,omitempty"`
	Ref            string    `json:"ref,omitempty"`
	ResolvedCommit string    `json:"resolved_commit"`
	FetchedAt      time.Time `json:"fetched_at"`
}

// ManagedFile tracks a file written by niwa apply.
//
// In state schema v2, every ManagedFile carries a SourceFingerprint
// (a SHA-256 rollup of its Sources[] tuple list) and a Sources slice
// describing each input that contributed bytes to the file. v1 files
// that loaded through the migration shim have empty SourceFingerprint
// and nil Sources; they are rewritten as v2 on the next SaveState.
//
// The JSON tag on ContentHash is kept at "hash" so v1 state files
// unmarshal directly — the field rename is Go-only.
type ManagedFile struct {
	Path              string        `json:"path"`
	ContentHash       string        `json:"hash"`
	SourceFingerprint string        `json:"source_fingerprint,omitempty"`
	Sources           []SourceEntry `json:"sources,omitempty"`
	Generated         time.Time     `json:"generated"`
	// Provisioned marks a file recorded right after the instance was
	// provisioned (RecordProvisionedFiles) or after an apply's plugin
	// pre-warm wrote it (prewarmWatch), not one the apply pipeline
	// produces: an apply carries its record while the file still holds the
	// recorded bytes, and never deletes the file.
	Provisioned bool `json:"provisioned,omitempty"`
	// Stat is the file's size and modification time as they were when its
	// hash was recorded, or nil. The removal rule compares them first and
	// hashes the file only when both still match, so a changed file is
	// told apart without reading it.
	Stat *FileStat `json:"stat,omitempty"`
}

// FileStat is a managed file's size and modification time, in nanoseconds
// since the Unix epoch, as recorded with its hash.
type FileStat struct {
	Size    int64 `json:"size"`
	MtimeNS int64 `json:"mtime_ns"`
}

// SourceEntry describes one input that contributed to a materialized
// file. It lives in internal/agentplan, so plan entries can carry
// provenance without that package and this one importing each other,
// and is aliased here because the persisted state schema, its JSON
// tags, and every reference to the name are unchanged by the move.
type SourceEntry = agentplan.SourceEntry

// ComputeSourceFingerprint reduces a file's inputs to one digest. The
// implementation moved to internal/agentplan with SourceEntry; this
// forwards to it so the state, status, and apply paths keep calling
// the fingerprint by the name they always have.
func ComputeSourceFingerprint(sources []SourceEntry) string {
	return agentplan.ComputeSourceFingerprint(sources)
}

// RepoState tracks clone status for a repo.
type RepoState struct {
	URL    string `json:"url"`
	Cloned bool   `json:"cloned"`
}

// DriftResult describes whether a managed file has drifted from its recorded hash.
type DriftResult struct {
	Path        string
	Expected    string
	Actual      string
	FileRemoved bool
}

// Drifted returns true if the file has changed or been removed.
func (d DriftResult) Drifted() bool {
	return d.FileRemoved || d.Expected != d.Actual
}

// statePath returns the path to instance.json within a directory.
func statePath(dir string) string {
	return filepath.Join(dir, StateDir, StateFile)
}

// LoadState reads an InstanceState from the .niwa/instance.json file in dir.
//
// v1, v2, and v3 state files load via an implicit no-op migration:
// every new field added by a later schema version carries a JSON
// omitempty tag, so older files unmarshal cleanly with the new
// fields zero-valued (nil maps, nil pointers, empty slices). The
// pattern is centralised in the SchemaVersion constant block at
// the top of this file — see that comment for the per-version
// contract. LoadState does NOT bump the schema version on read —
// the caller's next SaveState rewrites the file at the current
// SchemaVersion.
//
// Forward-version state files (schema_version > SchemaVersion) are
// rejected per PRD R25. The on-disk file is byte-identical to its
// pre-load state when this happens; LoadState does not attempt
// down-conversion.
func LoadState(dir string) (*InstanceState, error) {
	data, err := os.ReadFile(statePath(dir))
	return parseState(data, err)
}

// parseState is LoadState once the state file was read, as data and err say.
func parseState(data []byte, err error) (*InstanceState, error) {
	if err != nil {
		return nil, fmt.Errorf("reading instance state: %w", err)
	}

	var state InstanceState
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, fmt.Errorf("parsing instance state: %w", err)
	}

	if state.SchemaVersion > SchemaVersion {
		return nil, fmt.Errorf(
			"state file at schema_version %d is newer than this binary supports (max %d); upgrade niwa to read this state",
			state.SchemaVersion, SchemaVersion)
	}

	return &state, nil
}

// stateTempPrefix starts the name of the temp file SaveState writes before it
// renames it over instance.json. The name is a prefix because each write
// picks its own suffix. niwa's own files: the removal's outside-files check
// counts a temp file left by a kill as generated.
const stateTempPrefix = StateFile + ".tmp-"

// StateTempPrefix is the prefix of the temp files SaveState writes in .niwa/.
const StateTempPrefix = stateTempPrefix

// staleStateTempAge is how old a temp file in .niwa/ must be before SaveState
// removes it as the leftover of a killed write. A live write lasts
// milliseconds, so a minute never reaches one. A variable so a test can
// make a fresh temp stale.
var staleStateTempAge = time.Minute

// saveStateBeforeRename runs after SaveState has written and synced its temp
// file and before it renames it. A seam so a test can stop a write there; a
// real stop is a kill, which leaves the temp file, and a test reproduces that
// by returning errSimulatedKill.
var saveStateBeforeRename = func(tmp string) error { return nil }

// renameStateFile is the rename that makes a write visible. A seam so a test
// can fail it.
var renameStateFile = os.Rename

// errSimulatedKill is what a test seam returns to stand for the process being
// killed at that point: whoever sees it leaves everything as it is, with no
// cleanup, as a kill would. Production code never returns it.
var errSimulatedKill = errors.New("simulated kill")

// acquireSnapshotLock is the lock SaveStateInPlace and the root's notices
// take, with the longest each waits. A variable so a test can shorten the
// wait and see which limit a save asks for.
var acquireSnapshotLock = config.AcquireSnapshotLockWithin

// noticeSaveWait is the longest a save that only records which one-time
// notices were shown waits for a refresh. It is far shorter than the wait of
// a save the command needs, because giving up only means that a notice shows
// again, and a command may save notices twice while something with a time
// limit of its own, such as a session's start, waits for it.
const noticeSaveWait = time.Second

// SaveState writes an InstanceState to .niwa/instance.json in dir, making
// .niwa/ when it isn't there. It is for an instance, and for a new directory.
// The state of a workspace root, whose .niwa/ a refresh replaces, goes through
// SaveStateInPlace.
//
// The write is atomic: the state goes to a temp file in .niwa/ (created with
// O_EXCL, so a link planted at a guessed name is never followed), is synced,
// and is renamed over instance.json, which keeps its mode. A reader sees the
// old file or the new one, never a partial one, and a failed write leaves the
// old file intact. A kill between the temp file and the rename leaves the temp
// file; a later write removes temp files older than staleStateTempAge, and
// the removal check counts them as niwa's own.
func SaveState(dir string, state *InstanceState) error {
	stateDir := filepath.Join(dir, StateDir)
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return fmt.Errorf("creating state directory: %w", err)
	}
	return writeState(dir, state)
}

// SaveStateInPlace is SaveState for a directory that may be a workspace root.
// It never makes .niwa/: where that is missing the save fails. At a workspace
// root it holds the config snapshot lock while it writes, so the save and a
// refresh of the folder take turns (see lockRootState). A lock that can't be
// had within its bound is an error, and nothing is written.
//
// The caller must not hold the snapshot lock (see config's leaf rule); it may
// hold an instance lock.
func SaveStateInPlace(dir string, state *InstanceState) error {
	release, err := lockRootState(dir, config.SnapshotLockTimeout)
	if err != nil {
		return fmt.Errorf("writing instance state: %w", err)
	}
	defer release()
	return writeState(dir, state)
}

// lockRootState takes the config snapshot lock for a save of dir's state,
// waiting at most limit, and returns the release. dir needs the lock when it
// is a workspace root: its .niwa/ holds a workspace.toml, or the lock's file
// is beside .niwa/. An instance has neither, so there it takes nothing and
// makes no lock file.
//
// The workspace.toml is looked for first. A refresh makes the lock's file
// before it moves .niwa/, so one that has moved the workspace.toml out of
// sight has left the file for the second look.
//
// In a root where the lock's file isn't there and can't be made, no refresh
// can run either, and the save goes on without the lock.
func lockRootState(dir string, limit time.Duration) (func(), error) {
	configDir := filepath.Join(dir, StateDir)
	lock := config.SnapshotLockPath(configDir)
	if !workspaceRootHoldsState(dir) && !pathExists(lock) {
		return func() {}, nil
	}
	release, err := acquireSnapshotLock(configDir, limit)
	if err != nil && !pathExists(lock) {
		return func() {}, nil
	}
	return release, err
}

// writeState writes the state into dir's .niwa/, which must be there.
func writeState(dir string, state *InstanceState) error {
	stateDir := filepath.Join(dir, StateDir)

	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling instance state: %w", err)
	}

	mode := os.FileMode(0o644)
	if info, statErr := os.Lstat(statePath(dir)); statErr == nil && info.Mode().IsRegular() {
		mode = info.Mode().Perm()
	}

	// Stale temp files go before this write adds its own.
	sweepStaleStateTemps(stateDir)

	f, err := os.CreateTemp(stateDir, stateTempPrefix+"*")
	if err != nil {
		return fmt.Errorf("writing instance state: %w", err)
	}
	tmp := f.Name()
	discard := func() { _ = os.Remove(tmp) }
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		discard()
		return fmt.Errorf("writing instance state: %w", err)
	}
	if err := f.Chmod(mode); err != nil {
		_ = f.Close()
		discard()
		return fmt.Errorf("writing instance state: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		discard()
		return fmt.Errorf("writing instance state: %w", err)
	}
	if err := f.Close(); err != nil {
		discard()
		return fmt.Errorf("writing instance state: %w", err)
	}
	if err := saveStateBeforeRename(tmp); err != nil {
		if !errors.Is(err, errSimulatedKill) {
			discard()
		}
		return fmt.Errorf("writing instance state: %w", err)
	}
	if err := renameStateFile(tmp, statePath(dir)); err != nil {
		discard()
		return fmt.Errorf("writing instance state: %w", err)
	}

	return nil
}

// SweepStateTempsLocked removes every temp file of a marker write in dir's
// .niwa/, whatever its age. The caller holds the instance lock, which every
// marker writer holds too, so a temp file found under it belongs to a write
// that was killed.
func SweepStateTempsLocked(dir string) {
	stateDir := filepath.Join(dir, StateDir)
	entries, err := os.ReadDir(stateDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), stateTempPrefix) && e.Type().IsRegular() {
			_ = os.Remove(filepath.Join(stateDir, e.Name()))
		}
	}
}

// sweepStaleStateTemps removes the temp files an earlier killed write left in
// stateDir. Only regular files with the temp prefix and older than
// staleStateTempAge go; every failure is ignored, since the files are
// harmless and a later write tries again.
func sweepStaleStateTemps(stateDir string) {
	entries, err := os.ReadDir(stateDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), stateTempPrefix) || !e.Type().IsRegular() {
			continue
		}
		info, err := e.Info()
		if err != nil || time.Since(info.ModTime()) < staleStateTempAge {
			continue
		}
		_ = os.Remove(filepath.Join(stateDir, e.Name()))
	}
}

// MarkProvisioning writes the marker of an instance whose create has begun:
// lifecycle provisioning, the instance name (the directory's base name) and
// the creation time, through the atomic SaveState. The create writes the
// finished state, with lifecycle ready, over it as its last step. Until then
// the directory is listed, as half-made when nothing holds the create's
// instance lock. hookNiwa is InstanceState.HookNiwa.
func MarkProvisioning(dir string, created time.Time, hookNiwa bool) error {
	root, err := filepath.Abs(dir)
	if err != nil {
		root = dir
	}
	return SaveState(dir, &InstanceState{
		SchemaVersion: SchemaVersion,
		InstanceName:  filepath.Base(dir),
		Root:          root,
		HookNiwa:      hookNiwa,
		Created:       created,
		LastApplied:   created,
		ManagedFiles:  []ManagedFile{},
		Repos:         map[string]RepoState{},
		Lifecycle:     LifecycleProvisioning,
	})
}

// MarkRemoving writes lifecycle removing into the marker of the instance at
// dir through the atomic SaveState, and returns the lifecycle the marker held
// before, so a caller that backs out before anything is deleted can put it
// back with RestoreLifecycle. A marker already reading removing is left
// alone. The marker must be readable: a directory whose marker can't be read
// can't be flipped.
func MarkRemoving(dir string) (prev string, err error) {
	st, err := LoadState(dir)
	if err != nil {
		return "", err
	}
	prev = st.Lifecycle
	if st.Lifecycle == LifecycleRemoving {
		return prev, nil
	}
	st.Lifecycle = LifecycleRemoving
	if err := SaveState(dir, st); err != nil {
		return prev, err
	}
	return prev, nil
}

// RestoreLifecycle writes lifecycle back into the marker, undoing MarkRemoving
// before anything was deleted.
func RestoreLifecycle(dir, lifecycle string) error {
	st, err := LoadState(dir)
	if err != nil {
		return err
	}
	if st.Lifecycle == lifecycle {
		return nil
	}
	st.Lifecycle = lifecycle
	return SaveState(dir, st)
}

// IsWorkspaceRoot reports whether dir is a workspace root, i.e. it carries
// .niwa/workspace.toml. A workspace root is never an instance: instances live
// *under* a root and carry .niwa/instance.json without a workspace.toml. The
// root may legitimately hold its own instance.json (init writes one to persist
// the config-name override and ephemeral-session flags), so the presence of
// workspace.toml is the authoritative signal that distinguishes the two.
func IsWorkspaceRoot(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, StateDir, WorkspaceConfigFile))
	return err == nil
}

// DiscoverInstance walks up from startPath to find the nearest directory
// containing .niwa/instance.json. It returns the directory containing the
// instance state, or an error if none is found.
//
// Inside an instance directly under a workspace root, that instance is the
// answer: an instance marker a repository checkout within it carries never
// shadows it (see config.EnclosingInstance).
func DiscoverInstance(startPath string) (string, error) {
	absPath, err := filepath.Abs(startPath)
	if err != nil {
		return "", fmt.Errorf("resolving path: %w", err)
	}
	if err := config.LinkedInstanceError(absPath); err != nil {
		return "", err
	}
	if inst := config.EnclosingInstance(absPath); inst != "" {
		return inst, nil
	}

	dir := absPath
	for {
		if _, err := os.Stat(statePath(dir)); err == nil {
			return dir, nil
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("no instance found walking up from %s", startPath)
		}
		dir = parent
	}
}

// EnumerateInstances scans immediate subdirectories of workspaceRoot for
// .niwa/instance.json markers and returns the directories that contain them.
// Entries with names containing ASCII controls or Unicode Cf/Zl/Zp codepoints
// are filtered out; see ValidName for the full rationale.
//
// .niwa and every name starting with ".niwa-" are niwa's own and never an
// instance. A tombstone (.niwa-tombstone-<instance>-<hex>) still holds
// .niwa/instance.json, and without the skip it would be listed, and judged
// or acted on, as an instance.
//
// The lifecycle of the marker doesn't filter anything: an instance whose
// marker says provisioning (a create is building it, or one was killed, so
// Repos may be empty or short) or removing is listed like any other, so a
// leftover is never hidden. What each caller does with one:
//
//   - list: shows it with a state label (half-made, being-made).
//   - apply and workspace retry: the command takes the instance lock and
//     refuses a marker that isn't ready; a cascade apply skips it with a
//     warning.
//   - resolve by name (destroy, cleanup), the picker and completion, go,
//     status, authority show and the watch and worktree commands: they see it
//     and act as on any instance; a half-made directory is found by `niwa
//     destroy <name>`, and the keep rules judge it like any other. The commands
//     that take the instance lock (resume, retask, release, watch, destroy)
//     are kept out of a running create by that lock.
//   - IsSingleInstanceLayout: a root with a provisioning child is a root with
//     children, not a single-instance layout, so it answers false.
//   - the reap pass and the unit enumeration: judge it by the keep rules under
//     its instance lock like any other; a create still running holds the lock
//     and is spared.
//   - sessions: HasInstance reads the directory, which exists, so no change.
func EnumerateInstances(workspaceRoot string) ([]string, error) {
	entries, err := os.ReadDir(workspaceRoot)
	if err != nil {
		return nil, fmt.Errorf("reading workspace root: %w", err)
	}

	var instances []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if name := entry.Name(); name == StateDir || strings.HasPrefix(name, StateDir+"-") {
			continue
		}
		if !ValidName(entry.Name()) {
			continue
		}
		dir := filepath.Join(workspaceRoot, entry.Name())
		if _, err := os.Stat(statePath(dir)); err == nil {
			instances = append(instances, dir)
		}
	}

	return instances, nil
}

// IsSingleInstanceLayout reports whether workspaceRoot is itself the instance,
// rather than a root whose instances are children. In that layout
// instance.json lives at workspaceRoot/.niwa/ and EnumerateInstances returns
// nothing, because it only scans children.
//
// The presence of instance.json is not enough on its own. Every registered
// `niwa init` writes root state with no instance_name, so a freshly
// initialized multi-instance root — and one whose instances have all been
// reaped — would otherwise look single-instance and invite worktree commands
// to operate inside the rotated config directory. Requiring a named instance
// distinguishes "the root is the instance" from "the root has no instances
// yet".
func IsSingleInstanceLayout(workspaceRoot string) bool {
	instances, err := EnumerateInstances(workspaceRoot)
	if err != nil || len(instances) > 0 {
		return false
	}
	state, err := LoadState(workspaceRoot)
	if err != nil {
		return false
	}
	return state.InstanceName != ""
}

// InstanceRecord is a machine-readable summary of one instance under a
// workspace root, emitted by `niwa list --json`. Name is the instance
// directory's base name; Path is its absolute directory; Ephemeral is true
// when the instance is backed by an ephemeral session mapping (see the
// session mapping store).
type InstanceRecord struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	Ephemeral bool   `json:"ephemeral"`
	// KeepAlive marks an instance whose backing session was dispatched with
	// keep-alive armed AND is still live. EnumerateInstanceRecords leaves it
	// false: the liveness half of the join (the Claude Code job-entry signal)
	// lives at the CLI layer, so the list command fills this in. omitempty
	// keeps the --json shape unchanged for every non-participating instance.
	KeepAlive bool `json:"keep_alive,omitempty"`
	// AcceptsSessionMessages marks an instance whose dispatched session was
	// launched accepting messages from other sessions without an approval
	// prompt, whether or not that session is still running.
	// EnumerateInstanceRecords leaves it false; the list command fills it in
	// from the session mappings. It has no omitempty, so every record carries
	// the key and a consumer never has to treat a missing key as false.
	AcceptsSessionMessages bool `json:"accepts_session_messages"`
	// Protected says whether the workspace's list of protected instances keeps
	// this one. It's nil, null in the JSON, when niwa can't tell, which isn't
	// "no": niwa removes nothing it can't tell about. The list command fills it
	// in, and every record carries the key.
	Protected *bool `json:"protected"`
	// DispatchID and ParentSessionID are the dispatch identity and the caller
	// session id recorded on the newest session mapping for the instance.
	// EnumerateInstanceRecords leaves them empty; the list command fills them
	// in, only when each value has the shape niwa writes. omitempty keeps
	// instances that weren't dispatched, or predate these fields, unchanged.
	DispatchID      string `json:"dispatch_id,omitempty"`
	ParentSessionID string `json:"parent_session_id,omitempty"`
	// DispatchProfile is the dispatch profile recorded on the same newest
	// mapping, filled in by the list command only when it has a profile
	// name's shape. omitempty keeps unprofiled instances unchanged.
	DispatchProfile string `json:"dispatch_profile,omitempty"`
	// Purpose is the dispatch purpose, delivery or evaluation, recorded on
	// the same newest mapping, filled in by the list command only when it is
	// one of the two. omitempty keeps instances with no purpose unchanged.
	Purpose string `json:"purpose,omitempty"`
	// SessionName is the display name the instance's dispatch forwarded to
	// the agent and recorded on its session mapping. Like KeepAlive,
	// EnumerateInstanceRecords leaves it empty and the list command fills it
	// in at the CLI layer, from the newest mapping for the instance and only
	// when the recorded value has the forwarded-name shape. It is empty when
	// no name was recorded (an unnamed dispatch, an agent with no display-name
	// flag, or a mapping written before names were recorded), and also when the
	// newest mapping recorded none or a malformed one, even if an older mapping
	// for the same instance recorded a valid name. omitempty keeps the --json
	// shape unchanged for those instances.
	SessionName string `json:"session_name,omitempty"`
	// Authority is the instance's dispatch authority as `niwa authority show
	// --json` prints it, or an object holding only an "error" naming why its
	// record can't be used. EnumerateInstanceRecords leaves it empty and the
	// list command fills it in; omitempty keeps the key off an instance with
	// no record.
	Authority json.RawMessage `json:"authority,omitempty"`
	// Unit is the unit object read from the unit record the last removal
	// pass left in the instance, or one holding only why the record is
	// unreadable. EnumerateInstanceRecords leaves it empty and the list
	// command fills it in; omitempty keeps the key off an instance no pass
	// has recorded.
	Unit json.RawMessage `json:"unit,omitempty"`
	// State is where a create or a removal stopped: ListStateHalfMade for a
	// provisioning marker. EnumerateInstanceRecords sets it from the marker; the list
	// command turns a half-made record whose instance lock is held into
	// ListStateBeingMade. omitempty keeps the key off a ready instance, so
	// its record is the one it was before the field existed.
	State string `json:"state,omitempty"`
}

// EnumerateInstanceRecords enumerates the instances under workspaceRoot as
// machine-readable records, sorted by name. The Ephemeral flag is resolved
// from the workspace-root session mapping store: an instance is ephemeral
// when some session mapping points at its directory. Workspaces with no
// mapping store (the common case) yield Ephemeral:false for every instance.
//
// A store that can't be read gives Ephemeral:false too, since `niwa list` must
// stay usable. A caller that decides on the flag reads the store itself and
// uses EnumerateInstanceRecordsWith.
func EnumerateInstanceRecords(workspaceRoot string) ([]InstanceRecord, error) {
	mappings, err := ListSessionMappings(workspaceRoot)
	if err != nil {
		mappings = nil
	}
	return EnumerateInstanceRecordsWith(workspaceRoot, mappings)
}

// EnumerateInstanceRecordsWith is EnumerateInstanceRecords with the Ephemeral
// flag resolved from mappings, the workspace's session mappings as the caller
// read them.
func EnumerateInstanceRecordsWith(workspaceRoot string, mappings []SessionMapping) ([]InstanceRecord, error) {
	dirs, err := EnumerateInstances(workspaceRoot)
	if err != nil {
		return nil, err
	}

	ephemeralPaths := ephemeralInstancePaths(mappings)

	records := make([]InstanceRecord, 0, len(dirs))
	for _, dir := range dirs {
		rec := InstanceRecord{
			Name:      filepath.Base(dir),
			Path:      dir,
			Ephemeral: ephemeralPaths[dir],
		}
		// A marker that can't be read lists as before, with no state.
		if st, err := LoadState(dir); err == nil {
			rec.State = listStateFor(st.EffectiveLifecycle())
		}
		records = append(records, rec)
	}
	// A directory holding only an empty .niwa/ has no marker: a removal that
	// stopped at its last steps. It is listed too, so it can be found and
	// finished.
	if left, err := EnumerateLeftovers(workspaceRoot); err == nil {
		for _, dir := range left {
			records = append(records, InstanceRecord{
				Name:  filepath.Base(dir),
				Path:  dir,
				State: ListStateHalfRemoved,
			})
		}
	}
	sort.Slice(records, func(i, j int) bool {
		return records[i].Name < records[j].Name
	})
	return records, nil
}

// ephemeralInstancePaths returns the set of instance directories (absolute
// paths under the workspace root as given) backed by an ephemeral session
// mapping. mappings come from ListSessionMappings, so a mapping's path is
// matched as every other reader matches it.
func ephemeralInstancePaths(mappings []SessionMapping) map[string]bool {
	out := make(map[string]bool)
	for _, m := range mappings {
		if m.Ephemeral && m.InstancePath != "" {
			out[m.InstancePath] = true
		}
	}
	return out
}

// EnumerateRepos scans instanceRoot for repo directories and returns a sorted,
// deduped list of repo names (names only, no paths). The scan walks two
// levels: each immediate child of instanceRoot is treated as a group
// directory, and each subdirectory inside a group is treated as a repo.
//
// Entries are skipped when:
//   - The top-level entry is one of the reserved control directories
//     (".niwa", ".claude") or starts with "."
//   - The second-level entry fails isRepoDirName: it starts with "." and is
//     not a repo the instance state declares
//   - Either name fails ValidName (see ValidName for details)
//
// When the same repo name appears under multiple groups, it is returned
// once. Callers that need group-level disambiguation should walk the
// filesystem directly.
//
// Returns ([]string{}, nil) when the instance root is empty or has no
// matching entries. Returns (nil, err) when os.ReadDir(instanceRoot) itself
// fails. Unreadable group directories are skipped rather than failing the
// whole walk.
func EnumerateRepos(instanceRoot string) ([]string, error) {
	entries, err := os.ReadDir(instanceRoot)
	if err != nil {
		return nil, fmt.Errorf("reading instance root: %w", err)
	}

	declared := declaredRepoNames(instanceRoot)
	seen := make(map[string]struct{})
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() {
			continue
		}
		if name == StateDir || name == ".claude" {
			continue
		}
		if len(name) > 0 && name[0] == '.' {
			continue
		}
		if !ValidName(name) {
			continue
		}

		groupDir := filepath.Join(instanceRoot, name)
		repos, err := os.ReadDir(groupDir)
		if err != nil {
			// Skip unreadable groups rather than failing the whole walk.
			continue
		}
		for _, r := range repos {
			rname := r.Name()
			if !r.IsDir() {
				continue
			}
			if !isRepoDirName(rname, declared) {
				continue
			}
			if !ValidName(rname) {
				continue
			}
			seen[rname] = struct{}{}
		}
	}

	if len(seen) == 0 {
		return []string{}, nil
	}
	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	sort.Strings(out)
	return out, nil
}

// declaredRepoNames returns the repo names the instance state lists: the
// configured set as of the last apply. A missing or unreadable state declares
// none.
func declaredRepoNames(instanceRoot string) map[string]bool {
	state, err := LoadState(instanceRoot)
	if err != nil {
		return nil
	}
	names := make(map[string]bool, len(state.Repos))
	for name := range state.Repos {
		names[name] = true
	}
	return names
}

// isRepoDirName reports whether a directory named name inside a group
// directory can be a repo for the repo walks. The walks skip dot-named
// directories so a hidden one never passes for a repo, but a repo the
// workspace declares under such a name, like an org's .github repo, counts
// when declared lists it. niwa's state dir, .claude and .git never count.
func isRepoDirName(name string, declared map[string]bool) bool {
	if len(name) == 0 || name[0] != '.' {
		return true
	}
	if name == StateDir || name == ".claude" || name == ".git" {
		return false
	}
	return declared[name]
}

// ValidName reports whether a filesystem-derived name is safe to emit through
// cobra's __complete line/TAB protocol. It rejects any character matching
// unicode.IsControl (ASCII controls plus Unicode Cc) as well as Unicode
// format, line separator, and paragraph separator categories (Cf/Zl/Zp).
// Those codepoints could corrupt cobra's line-oriented output, confuse the
// completion test parser, or visually spoof legitimate names via bidi
// overrides.
func ValidName(name string) bool {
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

// NextInstanceNumber finds the lowest unused instance number by scanning
// subdirectories of workspaceRoot. It fills gaps left by deleted instances
// (e.g., if instances 2, 4, 5 exist, it returns 3). Returns 1 if no
// instances exist.
func NextInstanceNumber(workspaceRoot string) (int, error) {
	instances, err := EnumerateInstances(workspaceRoot)
	if err != nil {
		return 0, err
	}

	used := make(map[int]bool)
	for _, dir := range instances {
		state, err := LoadState(dir)
		if err != nil {
			continue
		}
		used[state.InstanceNumber] = true
	}

	// Find the first unused number starting from 1.
	for n := 1; ; n++ {
		if !used[n] {
			return n, nil
		}
	}
}

// noticeDisclosed reports whether notice has been recorded in s.DisclosedNotices.
func noticeDisclosed(s *InstanceState, notice string) bool {
	if s == nil {
		return false
	}
	for _, n := range s.DisclosedNotices {
		if n == notice {
			return true
		}
	}
	return false
}

// mergeDisclosedNotices returns the union of existing and added, preserving
// order and omitting duplicates. Returns existing unchanged when added is empty.
func mergeDisclosedNotices(existing, added []string) []string {
	if len(added) == 0 {
		return existing
	}
	seen := make(map[string]struct{}, len(existing)+len(added))
	merged := make([]string, 0, len(existing)+len(added))
	for _, n := range existing {
		if _, ok := seen[n]; !ok {
			seen[n] = struct{}{}
			merged = append(merged, n)
		}
	}
	for _, n := range added {
		if _, ok := seen[n]; !ok {
			seen[n] = struct{}{}
			merged = append(merged, n)
		}
	}
	return merged
}

// HashFile computes the SHA-256 hash of a file and returns it with a "sha256:"
// prefix.
func HashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("opening file for hashing: %w", err)
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("hashing file: %w", err)
	}

	return contentHash(h.Sum(nil)), nil
}

// HashBytes is HashFile's hash of b, for a caller that holds the exact bytes
// it wrote: the SHA-256 of b with the same "sha256:" prefix, so it compares
// equal to HashFile of a file holding those bytes.
func HashBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return contentHash(sum[:])
}

// contentHash formats a SHA-256 digest as a managed file's recorded hash.
func contentHash(sum []byte) string {
	return "sha256:" + hex.EncodeToString(sum)
}

// RecordManagedFile records the file at filePath as one of the instance's
// managed files, with the hash of written, the exact bytes niwa wrote or
// read there. The removal rule then counts the file as niwa's own for as
// long as it holds those bytes; a byte changed afterwards makes its hash
// differ, and the rule keeps the instance on it.
//
// With priorExists it records only when the file held niwa's own bytes
// before the write: every managed entry for this exact path holds the hash
// of prior. A file something else wrote or changed (no entry, or an entry
// its bytes don't match) keeps its entries, or its lack of one, as they
// were, so a re-apply that merges over such a change never makes the file
// niwa's. Without priorExists every entry for the path is moved to the new
// hash, or one is added. An instance with no state records nothing, and a
// record that already holds the hash is left alone.
func RecordManagedFile(instancePath, filePath string, prior []byte, priorExists bool, written []byte) error {
	path, err := filepath.Abs(filePath)
	if err != nil {
		return err
	}
	state, err := LoadState(instancePath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var at []int
	for i, mf := range state.ManagedFiles {
		if filepath.Clean(mf.Path) == path {
			at = append(at, i)
		}
	}
	if priorExists {
		if len(at) == 0 {
			return nil
		}
		priorHash := HashBytes(prior)
		for _, i := range at {
			if state.ManagedFiles[i].ContentHash != priorHash {
				return nil
			}
		}
	}
	hash := HashBytes(written)
	now := time.Now()
	changed := false
	for _, i := range at {
		if state.ManagedFiles[i].ContentHash != hash {
			state.ManagedFiles[i].ContentHash = hash
			state.ManagedFiles[i].Generated = now
			changed = true
		}
	}
	if len(at) == 0 {
		state.ManagedFiles = append(state.ManagedFiles, ManagedFile{Path: path, ContentHash: hash, Generated: now})
		changed = true
	}
	if !changed {
		return nil
	}
	return SaveState(instancePath, state)
}

// HoldsManagedBytes reports whether data, read from the file at filePath, is
// what niwa wrote there: the instance's state records the path, and every
// entry for it holds data's hash. An entry for a file that was only found
// after provisioning (Provisioned), such as one a setup script wrote, doesn't
// count. An instance with no state records nothing.
func HoldsManagedBytes(instancePath, filePath string, data []byte) (bool, error) {
	path, err := filepath.Abs(filePath)
	if err != nil {
		return false, err
	}
	state, err := LoadState(instancePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	own, hash := false, HashBytes(data)
	for _, mf := range state.ManagedFiles {
		if filepath.Clean(mf.Path) == path {
			if mf.ContentHash != hash || mf.Provisioned {
				return false, nil
			}
			own = true
		}
	}
	return own, nil
}

// CheckDrift compares the current hash of a managed file against its recorded
// hash in the state. Returns a DriftResult indicating whether the file has changed.
func CheckDrift(mf ManagedFile) (DriftResult, error) {
	result := DriftResult{
		Path:     mf.Path,
		Expected: mf.ContentHash,
	}

	currentHash, err := HashFile(mf.Path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			result.FileRemoved = true
			return result, nil
		}
		return result, fmt.Errorf("checking drift for %s: %w", mf.Path, err)
	}

	result.Actual = currentHash
	return result, nil
}
