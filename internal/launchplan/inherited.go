package launchplan

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tsukumogami/niwa/internal/agentplan"
)

// ResourceAttributes is the variable a worker's telemetry reads its resource
// attributes from.
const ResourceAttributes = "OTEL_RESOURCE_ATTRIBUTES"

// lineageNamespace is the prefix niwa owns. An inherited entry under it is
// replaced by niwa's own value, or dropped when niwa sets none, so a worker
// never carries a stale lineage attribute from whatever launched niwa.
const lineageNamespace = "niwa."

// MaxLineageFileBytes caps the two files lineage reads: the brief and the
// developer's settings file. Both are small documents; anything larger is not
// what it claims to be, and reading it whole would be the wrong response.
const MaxLineageFileBytes = 1 << 20

// InheritedAttributesError is returned when an inherited value can't be carried
// safely. Its message names the source and the reason, points to the guide's
// section on what to do, and quotes nothing: the value is the developer's own
// configuration and may hold anything.
//
// Source is "the user settings file" or "the dispatching environment", and
// Reason one of the Inherited constants.
type InheritedAttributesError struct{ Source, Reason string }

// The reasons an inherited value can't be carried. The guide quotes the
// warning these make, so a change here is a change to it too.
const (
	InheritedUnreadable    = "the file can't be read"
	InheritedNotRegular    = "the file isn't a regular file"
	InheritedTooLarge      = "the file is larger than 1 MiB"
	InheritedInvalidJSON   = "the file isn't valid JSON"
	InheritedEnvNotObject  = "its env isn't an object"
	InheritedNotString     = "its env.OTEL_RESOURCE_ATTRIBUTES isn't a string"
	InheritedRejectedEntry = "it has an entry the attribute parser rejects"
)

// LineageGuideWarnings is where the guide says what to do about a warning.
const LineageGuideWarnings = "docs/guides/dispatch-lineage.md#when-you-see-a-warning"

func (e InheritedAttributesError) Error() string {
	return fmt.Sprintf("the resource attributes in %s can't be carried: %s; leaving the worker's attributes as they are, with no lineage (see %s)", e.Source, e.Reason, LineageGuideWarnings)
}

// UserSettingsAttributes returns OTEL_RESOURCE_ATTRIBUTES from the env block of
// the agent's user settings file, located by its launch spec's Lineage. Only
// the env object is decoded, and only that one key is used. A missing file, or
// a file without the key, is not an error: it contributes "". A file that isn't
// a regular file under the size cap holding valid JSON, an env that isn't an
// object, or a key that isn't a string, is InheritedAttributesError with the
// reason; the caller then sends nothing at all, as after an error of
// ComposeResourceAttributes.
//
// getenv gives the variable that moves the agent's directory, which counts when
// it holds an absolute path. Otherwise the directory is looked for under home;
// with an empty home there is nowhere to look, and the answer is "" and no
// error.
func UserSettingsAttributes(spec agentplan.LaunchSpec, home string, getenv func(string) string) (string, error) {
	if spec.Lineage.SettingsFile == "" {
		return "", nil
	}
	dir := ""
	if spec.Lineage.SettingsHomeEnv != "" {
		// A value that isn't an absolute path is read as unset, the rule the
		// shared Claude Code directory helper (claudeconfig.Dir) applies:
		// taken as given it would resolve against niwa's own working
		// directory, which names nothing the agent wrote. A blank value is
		// unset too.
		if v := strings.TrimSpace(getenv(spec.Lineage.SettingsHomeEnv)); filepath.IsAbs(v) {
			dir = filepath.Clean(v)
		}
	}
	if dir == "" {
		if home == "" || len(spec.Lineage.SettingsHomePath) == 0 {
			return "", nil
		}
		dir = filepath.Join(append([]string{home}, spec.Lineage.SettingsHomePath...)...)
	}
	path := filepath.Join(dir, spec.Lineage.SettingsFile)
	refuse := func(reason string) (string, error) {
		return "", InheritedAttributesError{Source: "the user settings file", Reason: reason}
	}

	data, err := ReadRegularFile(path, MaxLineageFileBytes)
	switch {
	case err == nil:
	case errors.Is(err, os.ErrNotExist):
		return "", nil
	case errors.As(err, new(notRegularError)):
		return refuse(InheritedNotRegular)
	case errors.As(err, new(tooLargeError)):
		return refuse(InheritedTooLarge)
	default:
		// What can't be opened may not be a file at all, such as a socket.
		// The look only picks the reason; nothing is read after it.
		if info, statErr := os.Stat(path); statErr == nil && !info.Mode().IsRegular() {
			return refuse(InheritedNotRegular)
		}
		return refuse(InheritedUnreadable)
	}
	var doc struct {
		Env map[string]json.RawMessage `json:"env"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		if wrong := (*json.UnmarshalTypeError)(nil); errors.As(err, &wrong) && wrong.Field == "env" {
			return refuse(InheritedEnvNotObject)
		}
		return refuse(InheritedInvalidJSON)
	}
	raw, ok := doc.Env["OTEL_RESOURCE_ATTRIBUTES"]
	if !ok {
		return "", nil
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return refuse(InheritedNotString)
	}
	return value, nil
}

// attributeEntry is one inherited `key=value` entry: its key, and the entry
// exactly as it was written, which is what gets carried.
type attributeEntry struct {
	key, raw string
}

// splitInheritedAttributes splits an inherited value into entries and checks
// each against the rule the worker's own attribute parser applies. One entry
// that fails it makes that parser discard every attribute, the user's
// included, so niwa refuses to carry a value with such an entry rather than
// add its own beside it.
func splitInheritedAttributes(value, source string) ([]attributeEntry, error) {
	var out []attributeEntry
	for _, raw := range strings.Split(value, ",") {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		key, val, found := strings.Cut(raw, "=")
		if !found || key == "" || strings.Contains(val, "=") || len(key) > 255 || len(val) > 255 ||
			!attributeParserSafe(key) || !attributeParserSafe(val) {
			return nil, InheritedAttributesError{Source: source, Reason: InheritedRejectedEntry}
		}
		out = append(out, attributeEntry{key: key, raw: raw})
	}
	return out, nil
}

// attributeParserSafe reports whether s uses only printable ASCII other than
// ',', ';', '\' and '"' -- the characters the attribute parser accepts.
func attributeParserSafe(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 33 || c > 126 || c == ',' || c == ';' || c == '\\' || c == '"' {
			return false
		}
	}
	return true
}

// ComposeResourceAttributes builds the one value the worker gets: the entries
// from the user settings value in their order, then each entry from niwa's own
// environment whose key the settings value doesn't hold, with every entry in
// niwa's namespace removed from both, then niwa's own entries. The settings
// value wins a conflict because the settings file is where the developer
// configures the agent on purpose, while the dispatching environment is
// whatever shell happened to run niwa. Inherited entries are carried byte for
// byte.
//
// It returns "" when there is nothing to send, and InheritedAttributesError when
// an inherited value can't be carried; the caller then sends nothing at all,
// so the worker keeps exactly what it would have had without niwa.
func ComposeResourceAttributes(settingsValue, envValue string, own []string) (string, error) {
	fromSettings, err := splitInheritedAttributes(settingsValue, "the user settings file")
	if err != nil {
		return "", err
	}
	fromEnv, err := splitInheritedAttributes(envValue, "the dispatching environment")
	if err != nil {
		return "", err
	}
	held := make(map[string]bool, len(fromSettings))
	var out []string
	for _, e := range fromSettings {
		held[e.key] = true
		if !strings.HasPrefix(e.key, lineageNamespace) {
			out = append(out, e.raw)
		}
	}
	for _, e := range fromEnv {
		if held[e.key] || strings.HasPrefix(e.key, lineageNamespace) {
			continue
		}
		held[e.key] = true
		out = append(out, e.raw)
	}
	out = append(out, own...)
	return strings.Join(out, ","), nil
}

// ProgramAttributes is ComposeResourceAttributes for a launch a program starts
// itself. envValue is one of the program's variables, so it may go into the
// launch's variables and into no file: inEnv is the value for the first and
// inFiles the one for its settings file and record.
//
// Claude Code lets a settings file's value win over its environment. So without
// a settingsValue the files have a value only when envValue brings nothing. With
// one, the files have to hold it beside niwa's, envValue is left out as Claude
// Code itself would, and dropped says whether that lost anything.
//
// With an error there is nothing to send, as there.
func ProgramAttributes(settingsValue, envValue string, own []string) (inEnv, inFiles string, dropped bool, err error) {
	if strings.TrimSpace(settingsValue) != "" {
		value, err := ComposeResourceAttributes(settingsValue, "", own)
		if err != nil {
			return "", "", false, err
		}
		with, err := ComposeResourceAttributes(settingsValue, envValue, own)
		return value, value, err != nil || with != value, nil
	}
	inEnv, err = ComposeResourceAttributes("", envValue, own)
	if err != nil {
		return "", "", false, err
	}
	if inFiles = strings.Join(own, ","); inFiles != inEnv {
		inFiles = ""
	}
	return inEnv, inFiles, false, nil
}
