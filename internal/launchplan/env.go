package launchplan

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// identityPattern is the only shape NIWA_DISPATCH_ID and
// NIWA_WORKSPACE may have. Tools inside the worker copy them into their own
// telemetry, so a value outside it is left unset rather than sent.
var identityPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)

// ValidDispatchIdentity reports whether v may be set as an identity value.
func ValidDispatchIdentity(v string) bool {
	return identityPattern.MatchString(v)
}

// ResourceAttributes is the variable a launch's lineage rides on. Only dispatch
// and this package spell its name, so nothing else can compose a value for it.
const ResourceAttributes = "OTEL_RESOURCE_ATTRIBUTES"

// EnvShape is what a launch does to the worker's environment on top of
// the environment it starts from.
type EnvShape struct {
	// Lineage is the composed OTEL_RESOURCE_ATTRIBUTES value, "" for none.
	Lineage string
	// Passthrough and Unset are [session.dispatch_env]'s lists.
	Passthrough []string
	Unset       []string
	// ReapKey is the value NIWA_REAP_KEY gets. One that doesn't match
	// removalpass.ReapKeyPattern is not set, and an inherited value is removed either way.
	ReapKey string
	// DispatchID and Workspace are the values NIWA_DISPATCH_ID and
	// NIWA_WORKSPACE get. Only a new session's launch fills them: a dispatch,
	// or one a program holds. One that doesn't match identityPattern is not
	// set, and an inherited value is removed either way, so no other launch
	// carries one.
	DispatchID string
	Workspace  string
	// Mode is the value NIWA_DISPATCH_MODE gets: config.DispatchModeInteractive
	// or config.DispatchModeAuto. Every new session's launch fills it, a
	// dispatch's or one a program holds. Any other value, "" included, sets
	// nothing, and an inherited value is removed either way, so another launch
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
	// the launch would have passed anyway (BasePath), in the process
	// environment and the settings env alike, after every other entry. Empty,
	// it changes nothing.
	PathPrefix []string
	// KotoDispatcher makes KOTO_DISPATCHER_ANCHOR and KOTO_DISPATCHER_PREFIX
	// niwa's own: an inherited value of either is removed, a passthrough
	// declaration of either included, and DispatcherAnchor and
	// DispatcherPrefix are set in both halves when they have koto's shape.
	// Dispatch sets it with the dispatching session's values, the library's
	// PrepareInstance with none, and resume and a retask's wake with none, then
	// put back what the launch record holds. A launch that leaves it false (a watch review) shapes the two
	// names like any other.
	KotoDispatcher   bool
	DispatcherAnchor string
	DispatcherPrefix string
	// SessionStateDir is the value NIWA_SESSION_STATE_DIR gets: the
	// workspace's session-state directory, where a program inside the session
	// finds its own state file. A dispatch fills it, and the launch of a
	// session a program holds; a value that isn't an
	// absolute, clean path sets nothing, and an inherited value is removed
	// either way. Resume and a retask's wake put it back from the launch
	// record (resumeRecordedEnv, wakeRecordedEnv).
	SessionStateDir string
	// CallerKey is the value NIWA_CALLER_KEY gets: the caller key
	// minted for this session (launchreg.NewCallerKey) by a dispatch, or by
	// the prepare of a session a program holds. Nothing else fills it; a value
	// that isn't a well-formed key sets nothing, and an inherited value is
	// removed either way, so a worker never carries its dispatcher's key. It
	// goes in both halves, as the other identity values do: a background
	// worker gets its environment from the daemon and the settings document,
	// not from the process niwa starts. EnvValues leaves it out of the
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
	// ~/.niwa/wake/on (WakeWatcherOnPath). When it has koto's shape
	// (config.ValidWakeWatcherOn), KOTO_WAKE_WATCHER is set to "niwa" and
	// KOTO_WAKE_WATCHER_ON to it, in both halves, whether or not the switch
	// is on. An inherited value of either is removed on every launch, a
	// passthrough declaration included, so the only values a session sees are
	// the ones niwa sets. Dispatch, a watch review, resume and a retask's
	// wake fill it. The launch of a session a program holds doesn't: niwa can't
	// wake one.
	WakeWatcherOn string
}

// WakeWatcherOnPath is the value KOTO_WAKE_WATCHER_ON gets: the wake switch
// marker under the developer's home, or "" when the home can't be found, in
// which case a launch sets neither wake variable.
func WakeWatcherOnPath() string {
	home := enginebase.HomeDir()
	if home == "" {
		return ""
	}
	return hostdir.WakeOnPath(home)
}

// ValidSessionStateDir reports whether dir may be set as
// NIWA_SESSION_STATE_DIR: an absolute, clean path with no control character.
func ValidSessionStateDir(dir string) bool {
	return filepath.IsAbs(dir) && filepath.Clean(dir) == dir && strings.IndexFunc(dir, unicode.IsControl) < 0
}

// ComposePath is the worker's PATH under an --environment: dirs joined
// by ":", then ":", then base. An empty base adds no trailing ":", which a
// shell would read as the working directory.
func ComposePath(dirs []string, base string) string {
	p := strings.Join(dirs, ":")
	if base != "" {
		p += ":" + base
	}
	return p
}

// BasePath is the PATH a launch from base passes the worker before any
// prefix: base's PATH, or "" when base has none or the Unset list removes it.
// When base sets PATH more than once the last one counts, as it does for the
// process niwa starts.
func BasePath(base []string, unset []string) string {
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

// SettingsOnlyEnvName reports whether name is set only in a launch's settings
// env, never in its process environment or its launch record's Env.
func SettingsOnlyEnvName(name string) bool {
	return slices.Contains(agentplan.SettingsOnlyProfileEnvNames(), name)
}

// ApplyEnv shapes one launch: it returns the worker's process
// environment, built from base, and, when the agent takes a settings document,
// puts the matching "env" entry into settings. An agent with no settings flag
// gets the process environment only.
//
// The process environment is base with every Unset name, any inherited value of
// a name that is niwa's own (ShapeEnv lists them), every withheld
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
func ApplyEnv(spec agentplan.LaunchSpec, settings map[string]any, base []string, shape EnvShape) []string {
	proc, env := ShapeEnv(base, shape)
	if spec.Flags.Settings != "" && env.Len() > 0 {
		settings["env"] = env
	}
	return proc
}

// EnvValues returns the names and values ApplyEnv sets for the
// worker from the same base and shape, for the launch record. A settings-only
// name is left out: the record keeps it in its settings document alone, and a
// resume exports the record's Env into the worker's process environment.
func EnvValues(base []string, shape EnvShape) map[string]string {
	_, env := ShapeEnv(base, shape)
	values := make(map[string]string, env.Len())
	for _, k := range env.keys {
		if SettingsOnlyEnvName(k) || k == config.CallerKeyEnv {
			continue
		}
		values[k] = env.values[k]
	}
	if len(values) == 0 {
		return nil
	}
	return values
}

// ShapeEnv computes both halves of ApplyEnv. See there.
func ShapeEnv(base []string, shape EnvShape) ([]string, EnvObject) {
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
		drop[ResourceAttributes] = true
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
		basePath = BasePath(base, shape.Unset)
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

	var env EnvObject
	if shape.Lineage != "" {
		proc = append(proc, ResourceAttributes+"="+shape.Lineage)
		env.Set(ResourceAttributes, shape.Lineage)
	}
	for _, n := range shape.Passthrough {
		if v, ok := values[n]; ok {
			env.Set(n, v)
		}
	}
	if removalpass.ValidReapKey(shape.ReapKey) {
		proc = append(proc, config.ReapKeyEnv+"="+shape.ReapKey)
		env.Set(config.ReapKeyEnv, shape.ReapKey)
	}
	for _, id := range []struct{ name, value string }{
		{config.DispatchIDEnv, shape.DispatchID},
		{config.WorkspaceEnv, shape.Workspace},
	} {
		if ValidDispatchIdentity(id.value) {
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
	if shape.SessionStateDir != "" && ValidSessionStateDir(shape.SessionStateDir) {
		proc = append(proc, config.SessionStateDirEnv+"="+shape.SessionStateDir)
		env.Set(config.SessionStateDirEnv, shape.SessionStateDir)
	}
	if callerplace.ValidKey(shape.CallerKey) {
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
			if !SettingsOnlyEnvName(n) {
				proc = append(proc, n+"="+shape.ProfileEnv[n])
			}
			env.Set(n, shape.ProfileEnv[n])
		}
		proc = append(proc, config.DispatchProfileEnv+"="+shape.Profile)
		env.Set(config.DispatchProfileEnv, shape.Profile)
	}
	if len(shape.PathPrefix) > 0 {
		path := ComposePath(shape.PathPrefix, basePath)
		proc = append(proc, "PATH="+path)
		env.Set("PATH", path)
	}
	return proc, env
}

// ResumeEnv is the resumed worker's environment: the parent's, less the
// workspace's unset names, the reap key and an inherited compaction window,
// with the recorded names set to their recorded values. A recorded window
// rides the recorded settings document, never this environment.
//
// The caller's KOTO_DISPATCHER_ANCHOR and KOTO_DISPATCHER_PREFIX are
// removed too: the worker's dispatcher is the one its launch record names,
// and a record that names none (or, written before dispatch set the prefix,
// names the anchor alone) gets nothing from the shell that resumes it.
func ResumeEnv(base, unset []string, recorded map[string]string) []string {
	return ResumeEnvShaped(base, EnvShape{Unset: unset, KotoDispatcher: true, WakeWatcherOn: WakeWatcherOnPath()}, recorded)
}

// ResumeEnvShaped is ResumeEnv with the shaping of base given whole, for a
// wake that removes more than the unset names (a niwa watch continuation
// withholds credentials too). The recorded names are set after the shaping.
func ResumeEnvShaped(base []string, shape EnvShape, recorded map[string]string) []string {
	proc, _ := ShapeEnv(base, shape)
	out := make([]string, 0, len(proc)+len(recorded))
	for _, kv := range proc {
		name, _, _ := strings.Cut(kv, "=")
		if _, ok := recorded[name]; ok {
			continue
		}
		out = append(out, kv)
	}
	names := make([]string, 0, len(recorded))
	for n := range recorded {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		out = append(out, n+"="+recorded[n])
	}
	return out
}

// EnvObject is the launch settings document's "env" value: a small ordered
// map of string to string. Its fields are unexported and it marshals to a JSON
// object of string values and nothing else, so no value can add a settings
// key or change the document's shape.
type EnvObject struct {
	keys   []string
	values map[string]string
}

// Set adds name, or replaces its value in place when it is already present.
func (e *EnvObject) Set(name, value string) {
	if e.values == nil {
		e.values = map[string]string{}
	}
	if _, ok := e.values[name]; !ok {
		e.keys = append(e.keys, name)
	}
	e.values[name] = value
}

// Len is the number of entries.
func (e EnvObject) Len() int { return len(e.keys) }

// MarshalJSON renders the entries as one JSON object, in insertion order.
func (e EnvObject) MarshalJSON() ([]byte, error) {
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
