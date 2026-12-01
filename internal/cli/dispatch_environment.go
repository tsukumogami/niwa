package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/clidoc"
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

// maxPluginManifestBytes is the most a plugin manifest read takes.
const maxPluginManifestBytes = 64 << 10

// maxQuotedEntryRunes is how much of a rejected value a message quotes. A
// rejected value is the text most likely to hold something a terminal would
// act on, so it is escaped and cut rather than printed as given.
const maxQuotedEntryRunes = 80

// pluginManifestPath is where a plugin directory names its plugin, relative
// to the directory.
var pluginManifestPath = filepath.Join(".claude-plugin", "plugin.json")

// The document's two fields, as they appear in messages.
const (
	environmentPathField   = "path"
	environmentPluginField = "plugin_dirs"
)

// launchEnvironment is a checked --environment: the PATH directories and the
// plugin directories, each the string the caller wrote, and the plugin name
// each plugin directory's manifest gives, in the same order.
type launchEnvironment struct {
	PathDirs    []string
	PluginDirs  []string
	PluginNames []string
}

// environmentDocument is the --environment document's shape. The decoder
// refuses any other field.
type environmentDocument struct {
	Path       []string `json:"path"`
	PluginDirs []string `json:"plugin_dirs"`
}

// errEnvironmentUnusable is every refusal of a launch environment. Its reason
// word is environment-unusable, so a --json refusal names it with no change
// to the refusal path.
//
// err holds the problem alone. Error() puts the flag in front of it, which is
// what dispatch prints; resume and retask, which check a recorded environment
// the user never passed a flag for, quote Problem() instead.
type errEnvironmentUnusable struct {
	err error
}

// environmentErrorPrefix starts every dispatch refusal of a launch
// environment.
const environmentErrorPrefix = "niwa: error: --environment: "

func (e *errEnvironmentUnusable) Error() string { return environmentErrorPrefix + e.err.Error() }

func (e *errEnvironmentUnusable) Unwrap() error { return e.err }

// Problem is the refusal without the flag in front of it.
func (e *errEnvironmentUnusable) Problem() string { return e.err.Error() }

// RefusalReason is the word a niwa.refusal/v1 document carries.
func (e *errEnvironmentUnusable) RefusalReason() string {
	return clidoc.ReasonEnvironmentUnusable
}

// environmentUnusable builds a refusal of a launch environment.
func environmentUnusable(format string, args ...any) error {
	return &errEnvironmentUnusable{err: fmt.Errorf(format, args...)}
}

// quoteEntry escapes s and cuts it to maxQuotedEntryRunes, so a message can
// name a rejected value without printing a control character or repeating a
// long input.
func quoteEntry(s string) string {
	r := []rune(s)
	if len(r) > maxQuotedEntryRunes {
		return strconv.Quote(string(r[:maxQuotedEntryRunes])) + "..."
	}
	return strconv.Quote(s)
}

// resolveLaunchEnvironment reads and checks the --environment document named
// by source, a file path or "-" for stdin, for a worker of agent ag launched
// by spec. It returns nil when source is empty or when the document names no
// directory at all, so such a launch is the one it was before the flag
// existed. Every refusal is an *errEnvironmentUnusable.
//
// The checks run in a fixed order: the read, the decode, the agent's
// capability, each entry's shape, duplicates within each list, then the
// filesystem and the plugin manifests (checkEnvironmentDirs).
func resolveLaunchEnvironment(source string, stdin io.Reader, ag agent.Agent, spec agentplan.LaunchSpec) (*launchEnvironment, error) {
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
		return nil, environmentUnusable("%v", err)
	}
	if decl.State != agentplan.StateImplemented {
		return nil, environmentUnusable("the %q agent can't carry a launch environment: %s", ag, decl.Reason)
	}
	if spec.Flags.Settings == "" || spec.Flags.PluginDir == "" {
		return nil, environmentUnusable("the %q agent declares no flag to carry a launch environment with", ag)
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
			if err := checkEnvironmentEntry(list.field, entry); err != nil {
				return nil, environmentUnusable("%v", err)
			}
			if seen[entry] {
				return nil, environmentUnusable("%s entry %s is listed more than once", list.field, quoteEntry(entry))
			}
			seen[entry] = true
		}
	}

	names, err := checkEnvironmentDirs(doc.Path, doc.PluginDirs)
	if err != nil {
		return nil, err
	}
	return &launchEnvironment{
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
			return nil, environmentUnusable("standard input can't be read")
		}
		r = stdin
	} else {
		f, err := os.OpenFile(source, os.O_RDONLY|syscall.O_NONBLOCK, 0)
		if err != nil {
			return nil, environmentUnusable("can't read %s: %v", quoteEntry(source), pathErrCause(err))
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return nil, environmentUnusable("can't read %s: %v", quoteEntry(source), err)
		}
		if !info.Mode().IsRegular() {
			return nil, environmentUnusable("%s is not a regular file", quoteEntry(source))
		}
		r = f
	}
	data, err := io.ReadAll(io.LimitReader(r, maxEnvironmentBytes+1))
	if err != nil {
		return nil, environmentUnusable("reading the document: %v", err)
	}
	if len(data) > maxEnvironmentBytes {
		return nil, environmentUnusable("the document is larger than %d bytes", maxEnvironmentBytes)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, environmentUnusable("the document is empty")
	}
	return data, nil
}

// decodeEnvironmentDocument decodes one JSON object holding only path and
// plugin_dirs, each a list of strings. A message never repeats the document.
func decodeEnvironmentDocument(data []byte) (environmentDocument, error) {
	var doc environmentDocument
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return doc, environmentUnusable("the document must be a JSON object holding %s and %s", environmentPathField, environmentPluginField)
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return environmentDocument{}, environmentUnusable("the document must be a JSON object holding only %s and %s, each a list of strings: %s",
			environmentPathField, environmentPluginField, quoteEntry(err.Error()))
	}
	if _, err := dec.Token(); err != io.EOF {
		return environmentDocument{}, environmentUnusable("the document holds more than one JSON value")
	}
	return doc, nil
}

// checkEnvironmentEntry refuses a directory entry that is empty, relative, or
// holds a ':' (the PATH separator), a NUL or another control character.
func checkEnvironmentEntry(field, entry string) error {
	switch {
	case entry == "":
		return fmt.Errorf("%s holds an empty entry", field)
	case !filepath.IsAbs(entry):
		return fmt.Errorf("%s entry %s must be an absolute path", field, quoteEntry(entry))
	case strings.ContainsRune(entry, ':'):
		return fmt.Errorf("%s entry %s must not contain ':'", field, quoteEntry(entry))
	case strings.IndexFunc(entry, isEnvironmentControl) >= 0:
		return fmt.Errorf("%s entry %s must not contain a NUL or control character", field, quoteEntry(entry))
	}
	return nil
}

// isEnvironmentControl reports the characters no entry may hold: NUL, U+0001
// to U+001F, and U+007F.
func isEnvironmentControl(r rune) bool {
	return r < 0x20 || r == 0x7f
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
			if err := checkEnvironmentDir(dir); err != nil {
				return nil, environmentUnusable("%s directory %s %v", list.field, quoteEntry(dir), err)
			}
		}
	}
	names := make([]string, 0, len(pluginDirs))
	owner := make(map[string]string, len(pluginDirs))
	for _, dir := range pluginDirs {
		name, err := readPluginName(dir)
		if err != nil {
			return nil, environmentUnusable("%s directory %s: %v", environmentPluginField, quoteEntry(dir), err)
		}
		if prev, dup := owner[name]; dup {
			return nil, environmentUnusable("%s directories %s and %s both name the plugin %s", environmentPluginField, quoteEntry(prev), quoteEntry(dir), quoteEntry(name))
		}
		owner[name] = dir
		names = append(names, name)
	}
	return names, nil
}

// checkEnvironmentDir refuses a path that, following symlinks, isn't a
// directory, is writable by everyone, or can't be opened and listed. The
// error completes a sentence that starts with the directory's name.
func checkEnvironmentDir(dir string) error {
	info, err := os.Stat(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return errors.New("doesn't exist")
		}
		return fmt.Errorf("can't be read: %v", pathErrCause(err))
	}
	if !info.IsDir() {
		return errors.New("is not a directory")
	}
	if info.Mode().Perm()&0o002 != 0 {
		return errors.New("is writable by everyone")
	}
	f, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("can't be opened: %v", pathErrCause(err))
	}
	defer f.Close()
	if _, err := f.ReadDir(1); err != nil && err != io.EOF {
		return fmt.Errorf("can't be listed: %v", err)
	}
	return nil
}

// pathErrCause is the cause inside a path error, so a message that already
// names the path doesn't print it twice. Any other error is returned as is.
func pathErrCause(err error) error {
	var pe *os.PathError
	if errors.As(err, &pe) && pe.Err != nil {
		return pe.Err
	}
	return err
}

// readPluginName reads the name a plugin directory's manifest gives.
func readPluginName(dir string) (string, error) {
	path := filepath.Join(dir, pluginManifestPath)
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("has no %s", pluginManifestPath)
		}
		return "", fmt.Errorf("%s can't be read: %v", pluginManifestPath, pathErrCause(err))
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", pluginManifestPath)
	}
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("%s can't be read: %v", pluginManifestPath, pathErrCause(err))
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxPluginManifestBytes+1))
	if err != nil {
		return "", fmt.Errorf("%s can't be read: %v", pluginManifestPath, err)
	}
	if len(data) > maxPluginManifestBytes {
		return "", fmt.Errorf("%s is larger than %d bytes", pluginManifestPath, maxPluginManifestBytes)
	}
	var manifest struct {
		Name any `json:"name"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return "", fmt.Errorf("%s is not a JSON object", pluginManifestPath)
	}
	name, ok := manifest.Name.(string)
	if !ok || strings.TrimSpace(name) == "" {
		return "", fmt.Errorf("%s gives no name", pluginManifestPath)
	}
	return name, nil
}
