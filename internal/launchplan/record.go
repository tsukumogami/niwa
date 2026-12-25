package launchplan

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The bounds a record's values are checked against.
const (
	MaxRecordTokenLen    = 128
	maxRecordEnvValueLen = 16 << 10
)

// recordTokenRe is the plain-token shape a recorded session name must have: a
// letter or digit first, then letters, digits, '.', '_' and '-'.
var recordTokenRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// RecordModelRe is the shape a recorded model must have. Dispatch forwards an
// unrecognized model as given, so a full model id with a context suffix
// ("[1m]"), a provider prefix or a path ("vendor/model:tag", "a@b") has to
// resume too. The first character is still a letter or digit, and the value
// rides one "--model=" element, so it can't be read as a flag.
var RecordModelRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@+\[\]-]*$`)

// ValidRecordModel reports whether CheckRecord takes model as a record's.
func ValidRecordModel(model string) bool {
	return len(model) <= MaxRecordTokenLen && RecordModelRe.MatchString(model)
}

// RecordFieldError is a launch record check that failed on Field. Its
// text is the check's own, which may quote the recorded value; Field names
// what failed without quoting it.
type RecordFieldError struct {
	Field string
	err   error
}

func (e *RecordFieldError) Error() string { return e.err.Error() }

func (e *RecordFieldError) Unwrap() error { return e.err }

// recordFieldError is err, from the check of a launch record's field.
func recordFieldError(field string, err error) error {
	return &RecordFieldError{Field: field, err: err}
}

// RecordProfile resolves the dispatch profile rec names against the
// workspace's current config, the zero profile when it names none. A profile
// the config no longer declares, or one that no longer applies to the agent,
// refuses naming the profile: the recorded settings and env were made for it,
// and nothing current says what they should be.
func RecordProfile(rec workspace.LaunchRecord, wsConfig *config.WorkspaceConfig, ag agent.Agent) (Profile, error) {
	if rec.DispatchProfile == "" {
		return Profile{}, nil
	}
	if !config.ValidProfileName(rec.DispatchProfile) {
		return Profile{}, fmt.Errorf("dispatch profile %q is not a profile name", rec.DispatchProfile)
	}
	profile, err := ResolveProfile(rec.DispatchProfile, wsConfig, ag)
	if err != nil {
		return Profile{}, fmt.Errorf("the recorded dispatch profile %q doesn't resolve in the current config: %w", rec.DispatchProfile, err)
	}
	// The compaction window is the one profile key a relaunch takes from the
	// record rather than the current config: a worker keeps the window it
	// launched with when the profile's auto_compact_window is added, changed
	// or removed since. It leaves the comparison here, and CheckRecordedEnv
	// checks the recorded value on its own.
	for _, n := range agentplan.SettingsOnlyProfileEnvNames() {
		delete(profile.Env, n)
	}
	return profile, nil
}

// CheckRecord checks every field of rec a resume acts on, against
// the agent's declaration, the workspace's current passthrough list, and the
// record's dispatch profile as it resolves now (the zero profile when the
// record names none). self is the running niwa's own base name, which a
// recorded hook may fall back to besides "niwa"; a program passes "", since
// its own name is no niwa's. link is the instance's link to its niwa for a
// session a program holds, "" for every other: only with it may the record
// hold HeldHook, for that link. An error it returns is a *RecordFieldError
// naming the field that failed.
func CheckRecord(rec workspace.LaunchRecord, spec agentplan.LaunchSpec, passthrough []string, profile Profile, self, link string) error {
	if profile.Name != rec.DispatchProfile {
		return recordFieldError("dispatch profile", fmt.Errorf("internal: the resolved dispatch profile %q is not the recorded %q", profile.Name, rec.DispatchProfile))
	}
	if !workspace.ValidSessionID(rec.SessionID) {
		return recordFieldError("session id", fmt.Errorf("session id %q is not a session id", rec.SessionID))
	}
	if !enginebase.ValidInstanceName(rec.InstanceName) || !removalpass.IsDispatchInstanceName(rec.InstanceName) {
		return recordFieldError("instance name", fmt.Errorf("instance name %q is not a dispatch instance's name", rec.InstanceName))
	}
	if rec.PermissionMode != "" && !slices.Contains(spec.PermissionModes, rec.PermissionMode) {
		return recordFieldError("permission mode", fmt.Errorf("permission mode %q is not one resume can order (%s)", rec.PermissionMode, strings.Join(spec.PermissionModes, ", ")))
	}
	for _, f := range []struct {
		name, value string
		re          *regexp.Regexp
		chars       string
	}{
		{"model", rec.Model, RecordModelRe, "'.', '_', ':', '/', '@', '+', '[', ']' and '-'"},
		{"session name", rec.SessionName, recordTokenRe, "'.', '_' and '-'"},
	} {
		if f.value == "" {
			continue
		}
		if len(f.value) > MaxRecordTokenLen || !f.re.MatchString(f.value) {
			return recordFieldError(f.name, fmt.Errorf("%s %q must start with a letter or digit and hold only letters, digits, %s (at most %d)", f.name, f.value, f.chars, MaxRecordTokenLen))
		}
	}
	if err := checkRecordedEnvironment(rec.Environment); err != nil {
		return recordFieldError("launch environment", err)
	}
	if rec.DispatchMode != "" && !config.ValidDispatchMode(rec.DispatchMode) {
		return recordFieldError("dispatch mode", fmt.Errorf("dispatch mode %q is neither %q nor %q", rec.DispatchMode, config.DispatchModeInteractive, config.DispatchModeAuto))
	}
	launchPath := recordedPath(rec)
	allowed := func(name string) bool {
		return slices.Contains(config.LaunchSettingsEnvNames, name) || slices.Contains(passthrough, name)
	}
	if err := CheckRecordedEnv(rec.Env, allowed, profile, rec.DispatchMode, launchPath, false); err != nil {
		return recordFieldError("environment", err)
	}
	if rec.Settings != "" {
		if err := checkRecordedSettings(rec.Settings, allowed, profile, rec.DispatchMode, launchPath, self, link); err != nil {
			return recordFieldError("settings document", fmt.Errorf("settings: %w", err))
		}
	} else if profile.Name != "" {
		return recordFieldError("settings document", fmt.Errorf("the record names dispatch profile %q but holds no settings document", profile.Name))
	}
	return nil
}

// CheckRecordedCopies runs dispatch's check on a declared plugin's
// copy (DeclaredCopyCheck) over each recorded plugin directory that is one:
// a path under the instance, or under the workspace root's managed copies of
// marketplaces, as written. The record keeps the path apply listed, so the
// check resolves it as it stands now, the way the launch will. names are the
// plugin names the directories' manifests give, in the same order. A
// caller's own plugin directory lies elsewhere and gets only the checks
// CheckEnvironmentDirs made. Every refusal is an *UnusableError
// naming the plugin.
func CheckRecordedCopies(instancePath string, pluginDirs, names []string) error {
	managedRoot := workspace.InstanceManagedMarketplacesRoot(filepath.Clean(instancePath))
	var instanceRepos map[string]bool
	if state, err := workspace.LoadState(instancePath); err == nil {
		instanceRepos = make(map[string]bool, len(state.Repos))
		for repo := range state.Repos {
			instanceRepos[repo] = true
		}
	}
	for i, dir := range pluginDirs {
		if !UnderInstance(instancePath, dir) && (managedRoot == "" || !WithinDir(managedRoot, dir)) {
			continue
		}
		if _, err := CheckPluginCopy(DeclaredCopyCheck(names[i], dir, instancePath, instanceRepos)); err != nil {
			return DeclaredPluginsUnusable("plugin %s: %v", QuoteEntry(names[i]), err)
		}
	}
	return nil
}

// checkRecordedEnvironment refuses a recorded launch environment whose
// directories a dispatch would have refused by shape: every one must be a
// non-empty absolute path with no ':' and no control character, and none may
// repeat within its list. A record without one passes.
func checkRecordedEnvironment(env *workspace.LaunchEnvironment) error {
	if env == nil {
		return nil
	}
	for _, list := range []struct {
		field string
		dirs  []string
	}{
		{"path_dirs", env.PathDirs},
		{"plugin_dirs", env.PluginDirs},
	} {
		seen := make(map[string]bool, len(list.dirs))
		for _, dir := range list.dirs {
			if err := CheckEnvironmentEntry(list.field, dir); err != nil {
				return err
			}
			if seen[dir] {
				return fmt.Errorf("%s entry %s is listed more than once", list.field, QuoteEntry(dir))
			}
			seen[dir] = true
		}
	}
	return nil
}

// recordedPath is the PATH a record's launch environment admits: its
// directories joined by ":", then ":", then its base PATH. A record with no
// PATH directories admits none, and its PATH is checked as it always was.
func recordedPath(rec workspace.LaunchRecord) string {
	if rec.Environment == nil || len(rec.Environment.PathDirs) == 0 {
		return ""
	}
	return ComposePath(rec.Environment.PathDirs, rec.Environment.BasePath)
}

// RecordedPluginDirs is the plugin directories a record's launch environment
// holds, nil for none.
func RecordedPluginDirs(rec workspace.LaunchRecord) []string {
	if rec.Environment == nil {
		return nil
	}
	return rec.Environment.PluginDirs
}

// CheckRecordedEnv refuses an environment holding a name allowed refuses, or a
// value that is too long or holds a control character. The allowlist is the
// names niwa sets itself and the ones the workspace's current
// [session.dispatch_env] still passes, so a name the workspace stopped
// passing, or one planted in the record, never reaches the worker.
//
// The profile marker and the names a profile sets are admitted only as
// profile resolves now: the marker equal to its name, each profile name equal
// to its value, and every one of them present. With the zero profile none of
// them is admitted, so a record that names no profile can't carry a profile's
// switch to a resumed worker.
//
// The compaction window is checked apart from the profile, since a relaunch
// keeps the recorded one whatever the profile sets now (RecordProfile
// leaves it out of profile). It is admitted only in the settings document's
// env object (inSettings), only on a record that names a profile, and only as
// a decimal integer config.ValidateAutoCompactWindow accepts.
//
// PATH, when the record holds launch-environment PATH directories, is
// admitted only as launchPath exactly: those directories, ":", and the
// recorded base PATH. Nothing else stands in for it, neither an added tail
// nor a passthrough declaration. With launchPath empty PATH is checked like
// any other name.
//
// The dispatch mode is admitted only as the record's mode says: equal to it,
// and present, when the record has one; refused whatever its value when the
// record has none, which is a record written before dispatch set the mode. A
// planted or edited mark never reaches a resumed worker.
func CheckRecordedEnv(env map[string]string, allowed func(string) bool, profile Profile, mode, launchPath string, inSettings bool) error {
	names := make([]string, 0, len(env))
	for n := range env {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		v := env[n]
		switch {
		case n == "PATH" && launchPath != "":
			if v != launchPath {
				return fmt.Errorf("environment variable PATH isn't the recorded launch environment's directories followed by its base PATH")
			}
		case n == config.AutoCompactWindowEnv:
			if !inSettings {
				return fmt.Errorf("environment variable %s is in the record's environment; niwa sets it only in the settings document's env object", n)
			}
			if profile.Name == "" {
				return fmt.Errorf("environment variable %s is one only a dispatch profile sets, and the record names none", n)
			}
			if err := config.ValidateAutoCompactWindow(v); err != nil {
				return fmt.Errorf("environment variable %s is %q, which is %v", n, v, err)
			}
		case n == config.DispatchModeEnv:
			if mode == "" {
				return fmt.Errorf("environment variable %s is set, but the record holds no dispatch mode", n)
			}
			if v != mode {
				return fmt.Errorf("environment variable %s is %q, but the record's dispatch mode is %q", n, v, mode)
			}
		case n == config.CallerKeyEnv:
			// The key dispatch minted for this worker. It rides the settings
			// document alone; the record's Env never holds it.
			if !inSettings {
				return fmt.Errorf("environment variable %s is in the record's environment; niwa sets it only in the settings document's env object", n)
			}
			if !callerplace.ValidKey(v) {
				return fmt.Errorf("environment variable %s isn't a caller key niwa dispatch mints", n)
			}
		case n == config.KotoDispatcherAnchorEnv:
			if !config.ValidKotoSessionName(v) {
				return fmt.Errorf("environment variable %s is %q, which isn't a koto session name", n, v)
			}
		case n == config.KotoDispatcherPrefixEnv:
			if !config.ValidKotoWorkspacePrefix(v) {
				return fmt.Errorf("environment variable %s is %q, which isn't 16 lowercase hex digits", n, v)
			}
			if _, ok := env[config.KotoDispatcherAnchorEnv]; !ok {
				return fmt.Errorf("environment variable %s is set, but %s isn't", n, config.KotoDispatcherAnchorEnv)
			}
		case n == config.KotoWakeWatcherEnv:
			if v != config.KotoWakeWatcherNiwa {
				return fmt.Errorf("environment variable %s is %q; niwa sets it only to %q", n, v, config.KotoWakeWatcherNiwa)
			}
		case n == config.KotoWakeWatcherOnEnv:
			if !wakeWatcherOnShape(v) {
				return fmt.Errorf("environment variable %s isn't the absolute path of a wake switch marker (.niwa/wake/on)", n)
			}
			if env[config.KotoWakeWatcherEnv] != config.KotoWakeWatcherNiwa {
				return fmt.Errorf("environment variable %s is set, but %s isn't %q", n, config.KotoWakeWatcherEnv, config.KotoWakeWatcherNiwa)
			}
		case n == config.DispatchPurposeEnv:
			if !lineage.ValidPurpose(v) {
				return fmt.Errorf("environment variable %s is %q, which is neither %q nor %q", n, v, lineage.PurposeDelivery, lineage.PurposeEvaluation)
			}
		case n == config.DispatchProfileEnv:
			if profile.Name == "" {
				return fmt.Errorf("environment variable %s is set, but the record names no dispatch profile", n)
			}
			if v != profile.Name {
				return fmt.Errorf("environment variable %s is %q, but the record names dispatch profile %q", n, v, profile.Name)
			}
		case slices.Contains(config.ProfileEnvNames, n):
			if profile.Name == "" {
				return fmt.Errorf("environment variable %s is one only a dispatch profile sets, and the record names none", n)
			}
			want, ok := profile.Env[n]
			if !ok {
				return fmt.Errorf("environment variable %s is set, but dispatch profile %q doesn't set it now", n, profile.Name)
			}
			if v != want {
				return fmt.Errorf("environment variable %s is %q, but dispatch profile %q sets it to %q now", n, v, profile.Name, want)
			}
		case !allowed(n):
			return fmt.Errorf("environment variable %s is neither one niwa sets nor one the workspace's [session.dispatch_env] passes now", n)
		}
		if len(v) > maxRecordEnvValueLen {
			return fmt.Errorf("environment variable %s is longer than %d bytes", n, maxRecordEnvValueLen)
		}
		if strings.IndexFunc(v, unicode.IsControl) >= 0 {
			return fmt.Errorf("environment variable %s holds a control character", n)
		}
	}
	if _, ok := env[config.DispatchModeEnv]; mode != "" && !ok {
		return fmt.Errorf("the record's dispatch mode is %q, but environment variable %s isn't set", mode, config.DispatchModeEnv)
	}
	if profile.Name == "" {
		return nil
	}
	if _, ok := env[config.DispatchProfileEnv]; !ok {
		return fmt.Errorf("the record names dispatch profile %q, but environment variable %s isn't set", profile.Name, config.DispatchProfileEnv)
	}
	for _, n := range slices.Sorted(maps.Keys(profile.Env)) {
		if _, ok := env[n]; !ok {
			return fmt.Errorf("dispatch profile %q sets environment variable %s now, and the record doesn't hold it", profile.Name, n)
		}
	}
	return nil
}

// checkRecordedSettings refuses a settings document holding anything dispatch
// doesn't emit: the remote-control key (true), the cross-session acceptance
// key ("accept"), the MCP approval list (names matching
// authority.MCPServerNamePattern), the env object (checked like the record's own
// environment) and the hooks key holding only the resumed hook
// (CheckRecordedHooks) or, when link isn't "", HeldHook for it. Any other key,
// another hook or a permission rule, refuses it.
//
// A dispatch profile's keys are admitted only as profile resolves now, and
// every one of them must be there: the permissions key as a lone deny list of
// names in the tool-name grammar equal to the profile's drop_tools, and each
// other key equal to the profile's value. With the zero profile none of them
// is admitted.
func checkRecordedSettings(doc string, allowed func(string) bool, profile Profile, mode, launchPath, self, link string) error {
	dec := json.NewDecoder(strings.NewReader(doc))
	var keys map[string]json.RawMessage
	if err := dec.Decode(&keys); err != nil {
		return fmt.Errorf("not a JSON object: %v", err)
	}
	if dec.More() {
		return errors.New("trailing data after the JSON object")
	}
	if !strings.HasPrefix(strings.TrimSpace(doc), "{") {
		return errors.New("not a JSON object")
	}
	names := make([]string, 0, len(keys))
	for k := range keys {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		raw := keys[k]
		switch k {
		case config.RemoteControlAtStartupKey:
			if !bytes.Equal(bytes.TrimSpace(raw), []byte("true")) {
				return fmt.Errorf("%s must be true", k)
			}
		case config.CrossSessionInboundKey:
			var v string
			if json.Unmarshal(raw, &v) != nil || v != CrossSessionInboundAccept {
				return fmt.Errorf("%s must be %q", k, CrossSessionInboundAccept)
			}
		case config.EnabledMcpjsonServersKey, config.DisabledMcpjsonServersKey:
			var list []string
			if err := json.Unmarshal(raw, &list); err != nil {
				return fmt.Errorf("%s must be a list of names", k)
			}
			if len(list) > MaxMCPServers {
				return fmt.Errorf("%s holds more than %d names", k, MaxMCPServers)
			}
			for _, n := range list {
				if !authority.MCPServerNamePattern.MatchString(n) {
					return fmt.Errorf("%s name %q must match %s", k, n, authority.MCPServerNamePattern)
				}
			}
		case "env":
			var env map[string]string
			if err := json.Unmarshal(raw, &env); err != nil {
				return errors.New("env must be an object of string values")
			}
			if err := CheckRecordedEnv(env, allowed, profile, mode, launchPath, true); err != nil {
				return err
			}
		case PermissionsKey:
			if err := checkRecordedDenyList(raw, profile); err != nil {
				return err
			}
		case HooksKey:
			if link != "" && sameHooks(raw, HeldHook(link)) {
				continue
			}
			if err := CheckRecordedHooks(raw, self); err != nil {
				return err
			}
		default:
			want, ok := profile.Keys[k]
			if !ok {
				if profile.Name != "" {
					return fmt.Errorf("key %q is not one dispatch emits, and dispatch profile %q doesn't set it now", k, profile.Name)
				}
				return fmt.Errorf("key %q is not one dispatch emits", k)
			}
			if !SameJSON(raw, want) {
				return fmt.Errorf("key %q differs from what dispatch profile %q sets now", k, profile.Name)
			}
		}
	}
	if _, ok := keys["env"]; mode != "" && !ok {
		return fmt.Errorf("the record's dispatch mode is %q, but the document has no env object to carry %s", mode, config.DispatchModeEnv)
	}
	if profile.Name == "" {
		return nil
	}
	if _, ok := keys["env"]; !ok {
		return fmt.Errorf("the record names dispatch profile %q, but the document has no env object to carry %s", profile.Name, config.DispatchProfileEnv)
	}
	for _, k := range slices.Sorted(maps.Keys(profile.Keys)) {
		if _, ok := keys[k]; !ok {
			return fmt.Errorf("dispatch profile %q sets key %q now, and the recorded document doesn't hold it", profile.Name, k)
		}
	}
	return nil
}

// checkRecordedDenyList checks a recorded settings document's permissions value.
// Its shape is checked first, whatever the profile says: only a lone deny list
// of names in the tool-name grammar is ever admitted, so an allow list or a
// planted rule never reaches a resumed worker. The list must then equal the
// deny list profile resolves to now, in order.
func checkRecordedDenyList(raw json.RawMessage, profile Profile) error {
	var perms map[string]json.RawMessage
	if err := json.Unmarshal(raw, &perms); err != nil {
		return fmt.Errorf("%s must be an object holding only a deny list", PermissionsKey)
	}
	denyRaw, ok := perms["deny"]
	if !ok || len(perms) != 1 {
		return fmt.Errorf("%s must hold only a deny list", PermissionsKey)
	}
	var deny []string
	if err := json.Unmarshal(denyRaw, &deny); err != nil || deny == nil {
		return fmt.Errorf("%s deny must be a list of tool names", PermissionsKey)
	}
	for _, n := range deny {
		if err := config.ValidateProfileToolName(n); err != nil {
			return fmt.Errorf("%s deny name %q: %w", PermissionsKey, n, err)
		}
	}
	if profile.Name == "" {
		return fmt.Errorf("key %q is one only a dispatch profile emits, and the record names no dispatch profile", PermissionsKey)
	}
	want, ok := profile.Keys[PermissionsKey].(DenyList)
	if !ok {
		return fmt.Errorf("%s holds a deny list, but dispatch profile %q drops no tools now", PermissionsKey, profile.Name)
	}
	if !slices.Equal(deny, want.Names) {
		return fmt.Errorf("%s deny %q differs from dispatch profile %q's drop_tools now (%q)", PermissionsKey, deny, profile.Name, want.Names)
	}
	return nil
}

// SameJSON reports whether raw decodes to the same value want encodes to.
func SameJSON(raw json.RawMessage, want any) bool {
	encoded, err := json.Marshal(want)
	if err != nil {
		return false
	}
	var got, exp any
	if json.Unmarshal(raw, &got) != nil || json.Unmarshal(encoded, &exp) != nil {
		return false
	}
	return reflect.DeepEqual(got, exp)
}

// wakeWatcherOnShape reports whether v has the shape of the
// KOTO_WAKE_WATCHER_ON value a launch sets: an absolute, clean path koto
// would record, ending in .niwa/wake/on. Its home isn't compared with the one
// a resume runs under, for the reason sessionStateDirShape gives: the
// record is relaunched as written, and its settings carry the same value.
func wakeWatcherOnShape(v string) bool {
	return config.ValidWakeWatcherOn(v) && hostdir.IsWakeOnPathShape(v)
}

// CheckRecordedHooks admits a recorded settings document's hooks value only
// when it is exactly the resumed hook dispatch emits, alone: one SessionStart
// entry, as ResumedHook renders it, for a fallback niwa path that is
// absolute, holds no control character and no single quote. The path is the
// one niwa held when it dispatched, which an upgrade may since have moved, so
// it isn't required to be this niwa's; the hook runs it only when PATH holds
// no niwa. Anything else, the first-read guard's entry included, refuses.
func CheckRecordedHooks(raw json.RawMessage, self string) error {
	bad := fmt.Errorf("key %q must hold only the resumed hook dispatch emits", HooksKey)
	var hooks map[string][]struct {
		Hooks []struct {
			Command string `json:"command"`
		} `json:"hooks"`
	}
	if json.Unmarshal(raw, &hooks) != nil || len(hooks) != 1 {
		return bad
	}
	entries := hooks[ResumedHookEvent]
	if len(entries) != 1 || len(entries[0].Hooks) != 1 {
		return bad
	}
	cmd := entries[0].Hooks[0].Command
	prefix := "command -v niwa >/dev/null 2>&1 && exec niwa " + ResumedHookSuffix + "; exec '"
	suffix := "' " + ResumedHookSuffix
	if !strings.HasPrefix(cmd, prefix) || !strings.HasSuffix(cmd, suffix) || len(cmd) < len(prefix)+len(suffix) {
		return bad
	}
	niwaPath := cmd[len(prefix) : len(cmd)-len(suffix)]
	if niwaPath == "" || !strings.HasPrefix(niwaPath, "/") || strings.ContainsRune(niwaPath, '\'') ||
		strings.IndexFunc(niwaPath, unicode.IsControl) >= 0 ||
		path.Clean(niwaPath) != niwaPath || !niwaBinaryName(path.Base(niwaPath), self) {
		return bad
	}
	if !sameHooks(raw, ResumedHook(niwaPath)) {
		return bad
	}
	return nil
}

// sameHooks reports whether a settings document's hooks value is one
// SessionStart entry list alone, entries.
func sameHooks(raw json.RawMessage, entries []any) bool {
	return SameJSON(raw, map[string]any{ResumedHookEvent: entries})
}

// ErrResumeOnlyHook is CheckLinkedHooks's answer to a record of a session a
// program holds whose hook runs only on a resume, as an earlier niwa wrote it.
var ErrResumeOnlyHook = errors.New("the session's start hook runs only on a resume")

// CheckLinkedHooks refuses a launch record whose settings document's hooks are
// anything but HeldHook for link, the instance's link to its niwa.
func CheckLinkedHooks(rec workspace.LaunchRecord, link string) error {
	var doc struct {
		Hooks json.RawMessage `json:"hooks"`
	}
	if err := json.Unmarshal([]byte(rec.Settings), &doc); err != nil || !sameHooks(doc.Hooks, HeldHook(link)) {
		if err == nil && sameHooks(doc.Hooks, ResumedHook(link)) {
			return recordFieldError("settings document", ErrResumeOnlyHook)
		}
		return recordFieldError("settings document", fmt.Errorf("key %q doesn't hold this instance's hook alone", HooksKey))
	}
	return nil
}

// sessionStateDirShape reports whether dir has the shape of a
// session-state directory dispatch sets: an absolute, clean path ending in
// <launch store>/<session-state>. Its root isn't compared with the workspace
// a resume runs in: a workspace moved on disk keeps its records, and a
// refusal there would leave its sessions impossible to resume. The value is
// relaunched exactly as recorded, since the saved settings carry it too and a
// different one would read as drift to the next retask.
func sessionStateDirShape(dir string) bool {
	return ValidSessionStateDir(dir) && filepath.Base(dir) == workspace.SessionStateDirName &&
		filepath.Base(filepath.Dir(dir)) == workspace.LaunchDirName
}

// CheckRecordedSessionStateDir refuses a launch record whose environment or
// settings env holds a NIWA_SESSION_STATE_DIR without the shape dispatch
// gives it, so a planted path never reaches a relaunched worker. A record
// written before dispatch set the name holds none and passes.
func CheckRecordedSessionStateDir(rec workspace.LaunchRecord) error {
	var values []string
	if v, ok := rec.Env[config.SessionStateDirEnv]; ok {
		values = append(values, v)
	}
	if rec.Settings != "" {
		var doc struct {
			Env map[string]string `json:"env"`
		}
		if err := json.Unmarshal([]byte(rec.Settings), &doc); err == nil {
			if v, ok := doc.Env[config.SessionStateDirEnv]; ok {
				values = append(values, v)
			}
		}
	}
	for _, v := range values {
		if !sessionStateDirShape(v) {
			return fmt.Errorf("environment variable %s isn't a session-state directory's absolute path", config.SessionStateDirEnv)
		}
	}
	return nil
}

// RecordedEnv is what a resume exports from the launch record into the
// worker's process environment: the record's Env, with NIWA_SESSION_STATE_DIR
// set to root's session-state directory when the record predates the name.
// The settings document is passed as recorded, so a session dispatched before
// the name keeps the settings Claude Code saved and a later retask finds no
// drift; the process environment alone carries the name for it.
func RecordedEnv(root string, recorded map[string]string) map[string]string {
	if _, ok := recorded[config.SessionStateDirEnv]; ok {
		return recorded
	}
	dir := workspace.SessionStateDir(root)
	if !ValidSessionStateDir(dir) {
		return recorded
	}
	out := maps.Clone(recorded)
	if out == nil {
		out = map[string]string{}
	}
	out[config.SessionStateDirEnv] = dir
	return out
}

// niwaBinaryName reports whether name may be the base name of the niwa a
// recorded resumed hook falls back to when PATH holds no niwa: "niwa", the
// name every install gives it, or self, the running niwa's own base name when
// a command makes the check, so a build installed under another name (a test
// binary among them) still resumes what it dispatched. It keeps a changed
// launch record from naming some other program for a resume to run.
func niwaBinaryName(name, self string) bool {
	return name == "niwa" || self != "" && name == self
}
