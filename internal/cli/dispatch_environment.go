package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"strconv"
	"syscall"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/launchplan"
)

// The caller's launch environment.
//
// `niwa dispatch --environment <file|->` hands a worker PATH directories, put
// first on its PATH, and plugin directories, loaded with the agent's plugin
// directory flag. resolveLaunchEnvironment reads and checks the document
// before dispatch creates anything, so every input niwa can't use is refused
// while there is still nothing to roll back.

// maxEnvironmentBytes is the most an --environment read takes. A document
// larger than this is refused rather than cut.
const maxEnvironmentBytes = 64 << 10

// The document's two fields, as they appear in messages.
const (
	environmentPathField   = "path"
	environmentPluginField = "plugin_dirs"
)

// environmentDocument is the --environment document's shape. The decoder
// refuses any other field.
type environmentDocument struct {
	Path       []string `json:"path"`
	PluginDirs []string `json:"plugin_dirs"`
}

// quoteMessage is launchplan.QuoteEntry for a message rather than a path: it keeps the
// first launchplan.MaxQuotedEntryRunes, where a message says what went wrong.
func quoteMessage(s string) string {
	r := []rune(s)
	if len(r) > launchplan.MaxQuotedEntryRunes {
		return strconv.Quote(string(r[:launchplan.MaxQuotedEntryRunes])) + "..."
	}
	return strconv.Quote(s)
}

// resolveLaunchEnvironment reads and checks the --environment document named
// by source, a file path or "-" for stdin, for a worker of agent ag launched
// by spec. It returns nil when source is empty, or when the document names no
// directory at all and the agent can carry an environment, so such a launch is
// the one it was before the flag existed; an agent that can't is refused even
// for an empty document. Every refusal is an *launchplan.UnusableError.
//
// The checks run in a fixed order: the read, the decode, the agent's
// capability, each entry's shape, duplicates within each list, then the
// filesystem and the plugin manifests (checkEnvironmentDirs).
func resolveLaunchEnvironment(source string, stdin io.Reader, ag agent.Agent, spec agentplan.LaunchSpec) (*launchplan.Environment, error) {
	if source == "" {
		return nil, nil
	}
	data, err := readEnvironmentSource(source, stdin)
	if err != nil {
		return nil, err
	}
	doc, err := decodeEnvironmentDocument(data)
	if err != nil {
		return nil, err
	}

	decl, err := agentplan.Lookup(agentplan.DispatchLaunchEnvironment, ag)
	if err != nil {
		return nil, launchplan.EnvironmentUnusable("%v", err)
	}
	if decl.State != agentplan.StateImplemented {
		return nil, launchplan.EnvironmentUnusable("the %q agent can't carry a launch environment: %s", ag, decl.Reason)
	}
	if spec.Flags.Settings == "" || spec.Flags.PluginDir == "" {
		return nil, launchplan.EnvironmentUnusable("the %q agent declares no flag to carry a launch environment with", ag)
	}

	if len(doc.Path) == 0 && len(doc.PluginDirs) == 0 {
		return nil, nil
	}
	for _, list := range []struct {
		field   string
		entries []string
	}{
		{environmentPathField, doc.Path},
		{environmentPluginField, doc.PluginDirs},
	} {
		seen := make(map[string]bool, len(list.entries))
		for _, entry := range list.entries {
			if err := launchplan.CheckEnvironmentEntry(list.field, entry); err != nil {
				return nil, launchplan.EnvironmentUnusable("%v", err)
			}
			if seen[entry] {
				return nil, launchplan.EnvironmentUnusable("%s entry %s is listed more than once", list.field, launchplan.QuoteEntry(entry))
			}
			seen[entry] = true
		}
	}

	names, err := checkEnvironmentDirs(doc.Path, doc.PluginDirs)
	if err != nil {
		return nil, err
	}
	return &launchplan.Environment{
		PathDirs:    doc.Path,
		PluginDirs:  doc.PluginDirs,
		PluginNames: names,
	}, nil
}

// readEnvironmentSource reads the document from source, refusing anything
// that isn't a regular file (or stdin for "-"), an empty document and one
// over maxEnvironmentBytes. A named file is opened without blocking, so a
// FIFO is refused instead of waited on.
func readEnvironmentSource(source string, stdin io.Reader) ([]byte, error) {
	var r io.Reader
	if source == "-" {
		if stdin == nil {
			return nil, launchplan.EnvironmentUnusable("standard input can't be read")
		}
		r = stdin
	} else {
		f, err := os.OpenFile(source, os.O_RDONLY|syscall.O_NONBLOCK, 0)
		if err != nil {
			return nil, launchplan.EnvironmentUnusable("can't read %s: %v", launchplan.QuoteEntry(source), launchplan.PathErrCause(err))
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return nil, launchplan.EnvironmentUnusable("can't read %s: %v", launchplan.QuoteEntry(source), err)
		}
		if !info.Mode().IsRegular() {
			return nil, launchplan.EnvironmentUnusable("%s is not a regular file", launchplan.QuoteEntry(source))
		}
		r = f
	}
	data, err := io.ReadAll(io.LimitReader(r, maxEnvironmentBytes+1))
	if err != nil {
		return nil, launchplan.EnvironmentUnusable("reading the document: %v", err)
	}
	if len(data) > maxEnvironmentBytes {
		return nil, launchplan.EnvironmentUnusable("the document is larger than %d bytes", maxEnvironmentBytes)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, launchplan.EnvironmentUnusable("the document is empty")
	}
	return data, nil
}

// decodeEnvironmentDocument decodes one JSON object holding only path and
// plugin_dirs, each a list of strings. A message never repeats the document.
func decodeEnvironmentDocument(data []byte) (environmentDocument, error) {
	var doc environmentDocument
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return doc, launchplan.EnvironmentUnusable("the document must be a JSON object holding %s and %s", environmentPathField, environmentPluginField)
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return environmentDocument{}, launchplan.EnvironmentUnusable("the document must be a JSON object holding only %s and %s, each a list of strings: %s",
			environmentPathField, environmentPluginField, quoteMessage(err.Error()))
	}
	if _, err := dec.Token(); err != io.EOF {
		return environmentDocument{}, launchplan.EnvironmentUnusable("the document holds more than one JSON value")
	}
	if err := checkEnvironmentKeys(trimmed); err != nil {
		return environmentDocument{}, err
	}
	return doc, nil
}

// checkEnvironmentKeys refuses a document whose keys encoding/json accepted
// but a reader would take differently: a key that matches a field only when
// case is ignored (encoding/json's matching), or a key given twice (it keeps
// the last). data has already decoded as one object.
func checkEnvironmentKeys(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	if _, err := dec.Token(); err != nil {
		return launchplan.EnvironmentUnusable("the document can't be read: %v", err)
	}
	seen := map[string]bool{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return launchplan.EnvironmentUnusable("the document can't be read: %v", err)
		}
		key, _ := tok.(string)
		if key != environmentPathField && key != environmentPluginField {
			return launchplan.EnvironmentUnusable("the document's key %s must be spelled exactly %s or %s", launchplan.QuoteEntry(key), environmentPathField, environmentPluginField)
		}
		if seen[key] {
			return launchplan.EnvironmentUnusable("the document gives %s more than once", key)
		}
		seen[key] = true
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return launchplan.EnvironmentUnusable("the document can't be read: %v", err)
		}
	}
	return nil
}

// checkEnvironmentDirs checks every directory against the filesystem, then
// reads each plugin directory's manifest, and returns the plugin names in
// order. Dispatch runs it before anything is created; it takes only paths so
// a later check of a recorded environment can run it again.
func checkEnvironmentDirs(pathDirs, pluginDirs []string) ([]string, error) {
	for _, list := range []struct {
		field string
		dirs  []string
	}{
		{environmentPathField, pathDirs},
		{environmentPluginField, pluginDirs},
	} {
		for _, dir := range list.dirs {
			if err := launchplan.CheckEnvironmentDir(dir); err != nil {
				return nil, launchplan.EnvironmentUnusable("%s directory %s %v", list.field, launchplan.QuoteEntry(dir), err)
			}
		}
	}
	names := make([]string, 0, len(pluginDirs))
	owner := make(map[string]string, len(pluginDirs))
	for _, dir := range pluginDirs {
		name, err := launchplan.ReadPluginName(dir)
		if err != nil {
			return nil, launchplan.EnvironmentUnusable("%s directory %s: %v", environmentPluginField, launchplan.QuoteEntry(dir), err)
		}
		if prev, dup := owner[name]; dup {
			return nil, launchplan.EnvironmentUnusable("%s directories %s and %s both name the plugin %s", environmentPluginField, launchplan.QuoteEntry(prev), launchplan.QuoteEntry(dir), launchplan.QuoteEntry(name))
		}
		owner[name] = dir
		names = append(names, name)
	}
	return names, nil
}
