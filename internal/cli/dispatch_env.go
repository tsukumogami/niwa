package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The environment a launched worker starts with.
//
// Every launch niwa makes -- `niwa dispatch`, and `niwa watch`'s review and
// its continuation -- shapes the worker's environment the same way, through
// applyLaunchEnv. Keeping it in one function is the point: a second launch
// path that built its own environment would be the one that leaks a removed
// variable or forgets the reap key.

// reapKeyPattern is the only shape a reap key may have when niwa sets it,
// writes it, or hands it to the on-reap command. Dispatch ids and session ids
// match it; anything else is left unset.
var reapKeyPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// validReapKey reports whether key may be used as a reap key.
func validReapKey(key string) bool {
	return reapKeyPattern.MatchString(key)
}

// dispatchIdentityPattern is the only shape NIWA_DISPATCH_ID and
// NIWA_WORKSPACE may have. Tools inside the worker copy them into their own
// telemetry, so a value outside it is left unset rather than sent.
var dispatchIdentityPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)

// validDispatchIdentity reports whether v may be set as an identity value.
func validDispatchIdentity(v string) bool {
	return dispatchIdentityPattern.MatchString(v)
}

// launchEnvShape is what a launch does to the worker's environment on top of
// the environment it starts from.
type launchEnvShape struct {
	// Lineage is the composed OTEL_RESOURCE_ATTRIBUTES value, "" for none.
	Lineage string
	// Passthrough and Unset are [session.dispatch_env]'s lists.
	Passthrough []string
	Unset       []string
	// ReapKey is the value NIWA_REAP_KEY gets. One that doesn't match
	// reapKeyPattern is not set, and an inherited value is removed either way.
	ReapKey string
	// DispatchID and Workspace are the values NIWA_DISPATCH_ID and
	// NIWA_WORKSPACE get. Only dispatch fills them. One that doesn't match
	// dispatchIdentityPattern is not set, and an inherited value is removed
	// either way, so a launch that isn't a dispatch never carries one.
	DispatchID string
	Workspace  string
	// Mode is the value NIWA_DISPATCH_MODE gets: config.DispatchModeInteractive
	// or config.DispatchModeAuto. Only dispatch fills it, and it fills it on
	// every dispatch. Any other value, "" included, sets nothing, and an
	// inherited value is removed either way, so a launch that isn't a dispatch
	// (a watch review or continuation, a resume's or a wake's base) never
	// carries one from the environment niwa was started in.
	Mode string
	// Purpose is the value NIWA_DISPATCH_PURPOSE gets: lineage.PurposeDelivery
	// or lineage.PurposeEvaluation, the purpose the dispatch's lineage entry
	// records. Only dispatch fills it, and only when the dispatch has a
	// purpose. Any other value, "" included, sets nothing, and an inherited
	// value is removed either way, as the dispatch id is.
	Purpose string
	// Profile is the dispatch profile's name, set as NIWA_DISPATCH_PROFILE,
	// "" for a launch without one. ProfileEnv is the profile's env values, the
	// agent's spelling from agentplan.ProfileSettings. Both go into the
	// process environment and the settings env, after the identity entries,
	// with one exception: a name agentplan.SettingsOnlyProfileEnvNames lists
	// (the compaction window) goes into the settings env only.
	Profile    string
	ProfileEnv map[string]string
	// PathPrefix is the caller's --environment PATH directories. When it
	// isn't empty, PATH is set to them joined by ":", then ":", then the PATH
	// the launch would have passed anyway (launchBasePath), in the process
	// environment and the settings env alike, after every other entry. Empty,
	// it changes nothing.
	PathPrefix []string
	// KotoDispatcher makes KOTO_DISPATCHER_ANCHOR and KOTO_DISPATCHER_PREFIX
	// niwa's own: an inherited value of either is removed, a passthrough
	// declaration of either included, and DispatcherAnchor and
	// DispatcherPrefix are set in both halves when they have koto's shape.
	// Dispatch sets it with the dispatching session's values, and resume and
	// a retask's wake set it with none, then put back what the launch record
	// holds. A launch that leaves it false (a watch review) shapes the two
	// names like any other.
	KotoDispatcher   bool
	DispatcherAnchor string
	DispatcherPrefix string
	// SessionStateDir is the value NIWA_SESSION_STATE_DIR gets: the
	// workspace's session-state directory, where a program inside the session
	// finds its own state file. Only dispatch fills it; a value that isn't an
	// absolute, clean path sets nothing, and an inherited value is removed
	// either way. Resume and a retask's wake put it back from the launch
	// record (resumeRecordedEnv, wakeRecordedEnv).
	SessionStateDir string
	// CallerKey is the value NIWA_CALLER_KEY gets: the caller key dispatch
	// minted for this worker (newCallerKey). Only dispatch fills it; a value
	// that isn't a well-formed key sets nothing, and an inherited value is
	// removed either way, so a worker never carries its dispatcher's key. It
	// goes in both halves, as the other identity values do: a background
	// worker gets its environment from the daemon and the settings document,
	// not from the process niwa starts. launchEnvValues leaves it out of the
	// launch record's Env.
	CallerKey string
	// StagedSession and KotoHome are a staged document session's marker
	// (config.StagedSessionEnv) and its koto store (config.KotoHomeEnv). Only
	// niwa watch fills them, for a document session. An inherited marker is
	// removed on every launch, so no other session carries one; an inherited
	// KOTO_HOME is removed when KotoHome is set. Each is set in both halves
	// only when it has its shape: a koto session name, and an absolute, clean
	// path.
	StagedSession string
	KotoHome      string
	// WithholdCredentials removes every inherited name
	// config.ReviewWithheldEnvName matches: a credential-shaped name other
	// than the model's. Only niwa watch sets it, for a review session and its
	// continuation, which read untrusted pull request content. The values
	// niwa sets itself (the reap key and the rest) are added after the
	// removal, so it never touches them.
	//
	// It's a name rule rather than the allowlist a review instance's files
	// get, because base is the caller's own environment: the session needs
	// PATH, HOME, the locale, the terminal and whatever else the caller's
	// tools read, a set no list here could name in advance. Workspace values
	// never enter base, so they are held to the allowlist on the file side.
	WithholdCredentials bool
	// WakeWatcherOn is the absolute path of the wake switch marker,
	// ~/.niwa/wake/on (wakeWatcherOnPath). When it has koto's shape
	// (config.ValidWakeWatcherOn), KOTO_WAKE_WATCHER is set to "niwa" and
	// KOTO_WAKE_WATCHER_ON to it, in both halves, whether or not the switch
	// is on. An inherited value of either is removed on every launch, a
	// passthrough declaration included, so the only values a session sees are
	// the ones niwa sets. Every launch fills it: dispatch, a watch review,
	// resume and a retask's wake.
	WakeWatcherOn string
}

// wakeWatcherOnPath is the value KOTO_WAKE_WATCHER_ON gets: the wake switch
// marker under the developer's home, or "" when the home can't be found, in
// which case a launch sets neither wake variable.
func wakeWatcherOnPath() string {
	home := enginebase.HomeDir()
	if home == "" {
		return ""
	}
	return hostdir.WakeOnPath(home)
}

// touchWakeNeeded touches ~/.niwa/wake/needed after a launch wrote a session
// mapping, so a later niwa command knows a wake daemon should run. A failure
// is a warning only: the stamp is a hint for starting the daemon, and the
// launch has already happened.
func touchWakeNeeded(w io.Writer, cmdName string) {
	home := enginebase.HomeDir()
	if home == "" {
		return
	}
	if err := hostdir.TouchWakeNeeded(home, time.Now()); err != nil {
		fmt.Fprintf(w, "%s: warning: couldn't mark that a wake pass should run: %v\n", cmdName, err)
	}
}

// withheldEnvNames lists, sorted and once each, the names in base that a
// launch with WithholdCredentials removes. It returns names only, never a
// value, so a caller can say what it kept out.
func withheldEnvNames(base []string) []string {
	var names []string
	for _, kv := range base {
		name, _, _ := strings.Cut(kv, "=")
		if config.ReviewWithheldEnvName(name) && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// validSessionStateDir reports whether dir may be set as
// NIWA_SESSION_STATE_DIR: an absolute, clean path with no control character.
func validSessionStateDir(dir string) bool {
	return filepath.IsAbs(dir) && filepath.Clean(dir) == dir && strings.IndexFunc(dir, unicode.IsControl) < 0
}

// recordedSessionStateDirShape reports whether dir has the shape of a
// session-state directory dispatch sets: an absolute, clean path ending in
// <launch store>/<session-state>. Its root isn't compared with the workspace
// a resume runs in: a workspace moved on disk keeps its records, and a
// refusal there would leave its sessions impossible to resume. The value is
// relaunched exactly as recorded, since the saved settings carry it too and a
// different one would read as drift to the next retask.
func recordedSessionStateDirShape(dir string) bool {
	return validSessionStateDir(dir) && filepath.Base(dir) == workspace.SessionStateDirName &&
		filepath.Base(filepath.Dir(dir)) == workspace.LaunchDirName
}

// checkRecordedSessionStateDir refuses a launch record whose environment or
// settings env holds a NIWA_SESSION_STATE_DIR without the shape dispatch
// gives it, so a planted path never reaches a relaunched worker. A record
// written before dispatch set the name holds none and passes.
func checkRecordedSessionStateDir(rec workspace.LaunchRecord) error {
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
		if !recordedSessionStateDirShape(v) {
			return fmt.Errorf("environment variable %s isn't a session-state directory's absolute path", config.SessionStateDirEnv)
		}
	}
	return nil
}

// resumeRecordedEnv is what a resume exports from the launch record into the
// worker's process environment: the record's Env, with NIWA_SESSION_STATE_DIR
// set to root's session-state directory when the record predates the name.
// The settings document is passed as recorded, so a session dispatched before
// the name keeps the settings Claude Code saved and a later retask finds no
// drift; the process environment alone carries the name for it.
func resumeRecordedEnv(root string, recorded map[string]string) map[string]string {
	if _, ok := recorded[config.SessionStateDirEnv]; ok {
		return recorded
	}
	dir := workspace.SessionStateDir(root)
	if !validSessionStateDir(dir) {
		return recorded
	}
	out := maps.Clone(recorded)
	if out == nil {
		out = map[string]string{}
	}
	out[config.SessionStateDirEnv] = dir
	return out
}

// composeLaunchPath is the worker's PATH under an --environment: dirs joined
// by ":", then ":", then base. An empty base adds no trailing ":", which a
// shell would read as the working directory.
func composeLaunchPath(dirs []string, base string) string {
	p := strings.Join(dirs, ":")
	if base != "" {
		p += ":" + base
	}
	return p
}

// launchBasePath is the PATH a launch from base passes the worker before any
// prefix: base's PATH, or "" when base has none or the Unset list removes it.
// When base sets PATH more than once the last one counts, as it does for the
// process niwa starts.
func launchBasePath(base []string, unset []string) string {
	if slices.Contains(unset, "PATH") {
		return ""
	}
	path := ""
	for _, kv := range base {
		if name, value, _ := strings.Cut(kv, "="); name == "PATH" {
			path = value
		}
	}
	return path
}

// settingsOnlyEnvName reports whether name is set only in a launch's settings
// env, never in its process environment or its launch record's Env.
func settingsOnlyEnvName(name string) bool {
	return slices.Contains(agentplan.SettingsOnlyProfileEnvNames(), name)
}

// dispatchEnvLists reads [session.dispatch_env] from a loaded workspace
// configuration. A configuration that couldn't be loaded declares nothing.
func dispatchEnvLists(cfg *config.WorkspaceConfig) (passthrough, unset []string) {
	if cfg == nil {
		return nil, nil
	}
	return cfg.Session.DispatchEnv.Passthrough, cfg.Session.DispatchEnv.Unset
}

// loadDispatchEnvLists reads [session.dispatch_env] from the workspace
// configuration under workspaceRoot, for a launch path that hasn't loaded it.
//
// A configuration that can't be loaded declares nothing here, as it does for
// dispatch. It isn't reported because a launch can't get this far with one:
// dispatch provisions the instance from the same file first, and `niwa watch`
// loads it at the start of every pass (for the workspace's repository scope)
// and stops the pass when it can't, before either of its launches. The
// on-reap path is stricter because there the file is read after the session
// is gone, and a silent "nothing declared" would skip a close nobody could
// repeat.
func loadDispatchEnvLists(workspaceRoot string) (passthrough, unset []string) {
	cfg, _ := sessionlist.LoadWorkspaceConfig(workspaceRoot)
	return dispatchEnvLists(cfg)
}

// applyLaunchEnv shapes one launch: it returns the worker's process
// environment, built from base, and, when the agent takes a settings document,
// puts the matching "env" entry into settings. An agent with no settings flag
// gets the process environment only.
//
// The process environment is base with every Unset name, any inherited
// NIWA_REAP_KEY, NIWA_DISPATCH_ID, NIWA_WORKSPACE, NIWA_DISPATCH_MODE,
// NIWA_DISPATCH_PURPOSE and CLAUDE_CODE_AUTO_COMPACT_WINDOW, every withheld
// credential name when WithholdCredentials is set, and, when a
// lineage value is composed, the inherited OTEL_RESOURCE_ATTRIBUTES removed;
// then the lineage value, the reap key, the dispatch identity, the dispatch
// mode and the dispatch purpose are appended. Passthrough names need nothing here: base is niwa's own
// environment, so a declared name that is set is already in it.
//
// The settings env holds the lineage value, each Passthrough name set in base
// with its value from base, the reap key, the dispatch identity, the dispatch
// mode and the dispatch purpose. A name set to an empty string is
// set; one absent from base is skipped without a word.
//
// KOTO_WAKE_WATCHER and KOTO_WAKE_WATCHER_ON are dropped from base on every
// launch and, when WakeWatcherOn is a valid switch path, set to "niwa" and
// that path in both halves, after any passthrough value.
//
// The gate is the agent's settings flag, not a capability-table row of its
// own: the "env" object is part of the settings document itself, so an agent
// that takes the document takes the object, and the one value that does
// depend on the agent (lineage) is already gated by its own row before it
// reaches Lineage here. An agent with no settings flag still gets the whole
// shaping in its process environment, which is the half every agent reads.
func applyLaunchEnv(spec agentplan.LaunchSpec, settings map[string]any, base []string, shape launchEnvShape) []string {
	proc, env := shapeLaunchEnv(base, shape)
	if spec.Flags.Settings != "" && env.Len() > 0 {
		settings["env"] = env
	}
	return proc
}

// launchEnvValues returns the names and values applyLaunchEnv sets for the
// worker from the same base and shape, for the launch record. A settings-only
// name is left out: the record keeps it in its settings document alone, and a
// resume exports the record's Env into the worker's process environment.
func launchEnvValues(base []string, shape launchEnvShape) map[string]string {
	_, env := shapeLaunchEnv(base, shape)
	values := make(map[string]string, env.Len())
	for _, k := range env.keys {
		if settingsOnlyEnvName(k) || k == config.CallerKeyEnv {
			continue
		}
		values[k] = env.values[k]
	}
	if len(values) == 0 {
		return nil
	}
	return values
}

// shapeLaunchEnv computes both halves of applyLaunchEnv. See there.
func shapeLaunchEnv(base []string, shape launchEnvShape) ([]string, launchEnv) {
	drop := map[string]bool{config.ReapKeyEnv: true, config.DispatchIDEnv: true, config.WorkspaceEnv: true, config.DispatchModeEnv: true, config.DispatchPurposeEnv: true, config.SessionStateDirEnv: true, config.CallerKeyEnv: true, config.ResumedFromEnv: true, config.StagedSessionEnv: true, config.KotoWakeWatcherEnv: true, config.KotoWakeWatcherOnEnv: true}
	if shape.KotoHome != "" {
		drop[config.KotoHomeEnv] = true
	}
	for _, n := range shape.Unset {
		drop[n] = true
	}
	// A settings-only name is never inherited, by any launch and whatever its
	// profile: the compaction window a worker runs with comes from the
	// profile its dispatch resolved to, or from its launch record, and from
	// nothing the launching shell exports.
	for _, n := range agentplan.SettingsOnlyProfileEnvNames() {
		drop[n] = true
	}
	if shape.Lineage != "" {
		drop["OTEL_RESOURCE_ATTRIBUTES"] = true
	}
	// A profile stops at the session it was asked for. An inherited marker
	// means the dispatcher itself runs under a profile, so its profile's env
	// values are removed with the marker, for every agent's names at once:
	// which agent launched the dispatcher isn't known here. Without the
	// marker nothing is removed, so a switch the developer exported keeps
	// working. A profiled launch also drops the names it is about to set.
	for _, kv := range base {
		if name, _, _ := strings.Cut(kv, "="); name == config.DispatchProfileEnv {
			drop[config.DispatchProfileEnv] = true
			for _, n := range agentplan.AllProfileEnvNames() {
				drop[n] = true
			}
			break
		}
	}
	for n := range shape.ProfileEnv {
		drop[n] = true
	}
	if shape.KotoDispatcher {
		drop[config.KotoDispatcherAnchorEnv] = true
		drop[config.KotoDispatcherPrefixEnv] = true
	}
	// A caller's PATH directories replace the inherited PATH with the
	// composed one, which is appended last. The base is read before PATH is
	// dropped from the copy.
	basePath := ""
	if len(shape.PathPrefix) > 0 {
		basePath = launchBasePath(base, shape.Unset)
		drop["PATH"] = true
	}

	values := make(map[string]string, len(base))
	proc := make([]string, 0, len(base)+2)
	for _, kv := range base {
		name, value, _ := strings.Cut(kv, "=")
		if drop[name] || (shape.WithholdCredentials && config.ReviewWithheldEnvName(name)) {
			continue
		}
		values[name] = value
		proc = append(proc, kv)
	}

	var env launchEnv
	if shape.Lineage != "" {
		proc = append(proc, "OTEL_RESOURCE_ATTRIBUTES="+shape.Lineage)
		env.Set("OTEL_RESOURCE_ATTRIBUTES", shape.Lineage)
	}
	for _, n := range shape.Passthrough {
		if v, ok := values[n]; ok {
			env.Set(n, v)
		}
	}
	if validReapKey(shape.ReapKey) {
		proc = append(proc, config.ReapKeyEnv+"="+shape.ReapKey)
		env.Set(config.ReapKeyEnv, shape.ReapKey)
	}
	for _, id := range []struct{ name, value string }{
		{config.DispatchIDEnv, shape.DispatchID},
		{config.WorkspaceEnv, shape.Workspace},
	} {
		if validDispatchIdentity(id.value) {
			proc = append(proc, id.name+"="+id.value)
			env.Set(id.name, id.value)
		}
	}
	if config.ValidDispatchMode(shape.Mode) {
		proc = append(proc, config.DispatchModeEnv+"="+shape.Mode)
		env.Set(config.DispatchModeEnv, shape.Mode)
	}
	if lineage.ValidPurpose(shape.Purpose) {
		proc = append(proc, config.DispatchPurposeEnv+"="+shape.Purpose)
		env.Set(config.DispatchPurposeEnv, shape.Purpose)
	}
	if shape.SessionStateDir != "" && validSessionStateDir(shape.SessionStateDir) {
		proc = append(proc, config.SessionStateDirEnv+"="+shape.SessionStateDir)
		env.Set(config.SessionStateDirEnv, shape.SessionStateDir)
	}
	if validCallerKey(shape.CallerKey) {
		proc = append(proc, config.CallerKeyEnv+"="+shape.CallerKey)
		env.Set(config.CallerKeyEnv, shape.CallerKey)
	}
	if config.ValidKotoSessionName(shape.StagedSession) {
		proc = append(proc, config.StagedSessionEnv+"="+shape.StagedSession)
		env.Set(config.StagedSessionEnv, shape.StagedSession)
	}
	if shape.KotoHome != "" && filepath.IsAbs(shape.KotoHome) && filepath.Clean(shape.KotoHome) == shape.KotoHome {
		proc = append(proc, config.KotoHomeEnv+"="+shape.KotoHome)
		env.Set(config.KotoHomeEnv, shape.KotoHome)
	}
	if shape.KotoDispatcher && config.ValidKotoSessionName(shape.DispatcherAnchor) {
		proc = append(proc, config.KotoDispatcherAnchorEnv+"="+shape.DispatcherAnchor)
		env.Set(config.KotoDispatcherAnchorEnv, shape.DispatcherAnchor)
		// A prefix only means something beside the anchor it locates.
		if config.ValidKotoWorkspacePrefix(shape.DispatcherPrefix) {
			proc = append(proc, config.KotoDispatcherPrefixEnv+"="+shape.DispatcherPrefix)
			env.Set(config.KotoDispatcherPrefixEnv, shape.DispatcherPrefix)
		}
	}
	if config.ValidWakeWatcherOn(shape.WakeWatcherOn) {
		proc = append(proc, config.KotoWakeWatcherEnv+"="+config.KotoWakeWatcherNiwa, config.KotoWakeWatcherOnEnv+"="+shape.WakeWatcherOn)
		env.Set(config.KotoWakeWatcherEnv, config.KotoWakeWatcherNiwa)
		env.Set(config.KotoWakeWatcherOnEnv, shape.WakeWatcherOn)
	}
	if config.ValidProfileName(shape.Profile) {
		names := make([]string, 0, len(shape.ProfileEnv))
		for n := range shape.ProfileEnv {
			names = append(names, n)
		}
		slices.Sort(names)
		for _, n := range names {
			// The one deliberate exception to "both places": a settings-only
			// name reaches the worker through its settings document alone.
			if !settingsOnlyEnvName(n) {
				proc = append(proc, n+"="+shape.ProfileEnv[n])
			}
			env.Set(n, shape.ProfileEnv[n])
		}
		proc = append(proc, config.DispatchProfileEnv+"="+shape.Profile)
		env.Set(config.DispatchProfileEnv, shape.Profile)
	}
	if len(shape.PathPrefix) > 0 {
		path := composeLaunchPath(shape.PathPrefix, basePath)
		proc = append(proc, "PATH="+path)
		env.Set("PATH", path)
	}
	return proc, env
}

// launchEnv is the launch settings document's "env" value: a small ordered
// map of string to string. Its fields are unexported and it marshals to a JSON
// object of string values and nothing else, so no value can add a settings
// key or change the document's shape.
type launchEnv struct {
	keys   []string
	values map[string]string
}

// Set adds name, or replaces its value in place when it is already present.
func (e *launchEnv) Set(name, value string) {
	if e.values == nil {
		e.values = map[string]string{}
	}
	if _, ok := e.values[name]; !ok {
		e.keys = append(e.keys, name)
	}
	e.values[name] = value
}

// Len is the number of entries.
func (e launchEnv) Len() int { return len(e.keys) }

// MarshalJSON renders the entries as one JSON object, in insertion order.
func (e launchEnv) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, k := range e.keys {
		if i > 0 {
			buf.WriteByte(',')
		}
		kb, err := json.Marshal(k)
		if err != nil {
			return nil, err
		}
		vb, err := json.Marshal(e.values[k])
		if err != nil {
			return nil, err
		}
		buf.Write(kb)
		buf.WriteByte(':')
		buf.Write(vb)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}
