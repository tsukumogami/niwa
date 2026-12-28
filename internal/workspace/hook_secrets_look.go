package workspace

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/mirror"
	"github.com/tsukumogami/niwa/internal/source"
	"github.com/tsukumogami/niwa/internal/tomlread"
)

// A look reads the workspace's configuration on this machine, every layer and
// env file of it, for the names of optional secrets alone. Scripts aren't read,
// nor are the files niwa writes into an instance, which GivenIn does. It doesn't
// go by what niwa makes of a table: a name that stands anywhere outside a comment
// may have a value there, unless the place is one that only describes or asks for
// secrets (see givesNothing) or a command rule of the gate (see dropCommandRules).
// So a misspelled table, a table for another workspace and one niwa learns to
// read later all count, and a name can be kept for a mention that gives it
// nothing. Nor does it go by --skip-global and --no-overlay:
// `niwa create` follows them and leaves them out of the instance it makes, so
// the next apply there reads those layers for its sessions.
//
// Two looks, one before the layers are resolved and one after, show whether
// anything changed in between. What counts as a change is the text of a file the
// answer rests on, and such a file that came or went. Nothing niwa writes beside
// those files counts. Neither does a fresh copy of a layer with the same text,
// which a dispatch or create puts in place for a source that isn't on GitHub, nor
// a rewrite of niwa's own config.toml, which `niwa init` and `niwa apply` make for
// any workspace: the last look has read it whole. Within one look a layer's
// directory has to stay the same one, or the look may have read half of each.
type look struct {
	// files is the text of every file a change of which counts, by path, and
	// dirs the directory of each layer as the look found it.
	files map[string][]byte
	dirs  map[string]os.FileInfo
	// named says where each name stands, for those found.
	named map[string]string
}

var errChangedWhileLooking = errors.New("the configuration changed while niwa looked at it, as `niwa apply` changes it")

// same reports whether both looks read the same text in the same files.
func (l *look) same(o *look) bool {
	return maps.EqualFunc(l.files, o.files, bytes.Equal)
}

// A look that meets a layer being swapped is made again. The swap is two
// renames, so a short wait is enough. For the workspace's own folder the next
// look starts with a read that waits for a refresh (ReadRootRecords); one that
// waited in vain ends the look.
const (
	lookTries = 3
	lookPause = 20 * time.Millisecond
)

// lookForNames looks for names in the workspace config, its overlay, the
// personal config, niwa's own config and the env files. An error is a place
// that is there and couldn't be read, or that may be there and wasn't found, and
// is marked with its layer.
func lookForNames(req HookSecretsRequest, names []string) (l *look, err error) {
	if config.ConfigDirUnread(req.GlobalConfigErr) {
		return nil, req.GlobalConfigErr
	}
	for try := range lookTries {
		if try > 0 {
			time.Sleep(lookPause)
		}
		if l, err = lookOnce(req, names); err == nil {
			return l, nil
		}
		if config.ConfigDirUnread(err) {
			// That read has waited for the refresh already.
			break
		}
	}
	return nil, err
}

// lookReads is a test seam, called before a look reads the workspace's config
// file and before it reads the env files.
var lookReads = func(what string) {}

func lookOnce(req HookSecretsRequest, names []string) (*look, error) {
	l := &look{files: map[string][]byte{}, dirs: map[string]os.FileInfo{}, named: map[string]string{}}
	machine, err := config.GlobalConfigPath()
	if err != nil {
		return nil, InLayer(LayerMachine, err)
	}
	if _, err := os.Lstat(machine); !errors.Is(err, fs.ErrNotExist) {
		if _, err := l.toml(machine, "niwa's own config.toml", false, names); err != nil {
			return nil, InLayer(LayerMachine, err)
		}
		delete(l.files, machine)
	}

	// Every layer's env files are looked for in the workspace's config
	// directory, as apply does.
	var envFiles, foreign []string
	if dir := cmp.Or(req.GlobalConfigDir, req.SkippedGlobalConfigDir); dir != "" {
		if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
			tree, err := l.layer(dir, GlobalConfigOverrideFile, LayerPersonal, names)
			if err != nil {
				return nil, err
			}
			blocks, _ := tree["workspaces"].(map[string]any)
			own := blocks[req.Config.Workspace.Name]
			delete(blocks, req.Config.Workspace.Name)
			delete(tree, "workspaces")
			envFiles = append(listedFiles(tree), listedFiles(own)...)
			foreign = listedFiles(blocks)
		}
	}
	if req.WorkspaceRoot != "" {
		overlays, err := overlayCopies(req)
		if err != nil {
			return nil, InLayer(LayerOverlay, err)
		}
		for _, overlay := range overlays {
			tree, err := l.layer(overlay, config.OverlayConfigFile, LayerOverlay, names)
			if err != nil {
				return nil, err
			}
			envFiles = append(envFiles, listedFiles(tree)...)
		}
		configDir := filepath.Join(req.WorkspaceRoot, config.ConfigDir)
		lookReads(config.ConfigFile)
		tree, err := l.layer(configDir, config.ConfigFile, LayerWorkspace, names)
		if err != nil {
			return nil, err
		}
		envFiles = append(envFiles, listedFiles(tree)...)
		lookReads("env files")
		if err := l.envFiles(configDir, envFiles, foreign, names); err != nil {
			return nil, InLayer(LayerEnvFile, err)
		}
	}

	if !l.sameDirs() {
		return nil, errChangedWhileLooking
	}
	return l, nil
}

// sameDirs reports whether each layer's directory is still the one l read.
func (l *look) sameDirs() bool {
	for dir, was := range l.dirs {
		if now, err := os.Stat(dir); err != nil || !os.SameFile(was, now) {
			return false
		}
	}
	return true
}

// layer reads the config file of the layer in dir, which is there.
func (l *look) layer(dir, file, label string, names []string) (map[string]any, error) {
	info, err := os.Stat(dir)
	if err != nil {
		return nil, InLayer(label, fmt.Errorf("%s could not be read: %w", label, config.PathLast(err)))
	}
	l.dirs[dir] = info
	tree, err := l.toml(filepath.Join(dir, file), label+"'s "+file, label != LayerPersonal, names)
	return tree, InLayer(label, err)
}

// toml reads a config file and notes which names stand in it. gated says that
// the gate reads its rules from this file.
func (l *look) toml(path, label string, gated bool, names []string) (map[string]any, error) {
	data, err := tomlread.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("%s could not be read: %w", label, config.PathLast(err))
	}
	l.files[path] = data
	tree, err := decodeForLook(path, data, gated)
	if err != nil {
		var lerr *tomlread.LimitError
		if errors.As(err, &lerr) {
			return nil, fmt.Errorf("%s could not be read: %w", label, lerr)
		}
		return nil, config.ParseProblem(label, err)
	}
	for _, n := range names {
		if standsIn(tree, nil, n) {
			l.note(n, label, sourceLine(string(data), gated, n))
		}
	}
	return tree, nil
}

// decodeForLook decodes a config file. The gate's command rules are left out
// of one it reads them from.
func decodeForLook(path string, data []byte, gated bool) (map[string]any, error) {
	tree := map[string]any{}
	if _, err := tomlread.Decode(path, data, &tree); err != nil {
		return nil, err
	}
	if gated {
		dropCommandRules(tree)
	}
	return tree, nil
}

// dropCommandRules takes out of a decoded config the command rules of its [gate]
// table, which are only matched against commands and give no key a value. What
// the gate wouldn't take for a rule there stays: a list with an entry that
// isn't a string or is blank, a key of the authority table with something else
// than an authority, and a table of another shape.
func dropCommandRules(tree map[string]any) {
	gate, _ := tree["gate"].(map[string]any)
	commands, _ := gate["commands"].(map[string]any)
	notRule := func(v any) bool {
		s, ok := v.(string)
		return !ok || strings.TrimSpace(s) == ""
	}
	for _, k := range []string{"deny", "ask", "role_liftable"} {
		if rules, ok := commands[k].([]any); ok && !slices.ContainsFunc(rules, notRule) {
			delete(commands, k)
		}
	}
	grants, _ := commands["authority"].(map[string]any)
	maps.DeleteFunc(grants, func(rule string, v any) bool {
		a, ok := v.(string)
		return ok && authority.Authority(a).Known() && !notRule(rule)
	})
}

// envFiles reads the listed env files, those apply finds by itself and any
// other file beside them. One that is listed has to be there, unless only
// another workspace's block of the personal config lists it.
func (l *look) envFiles(configDir string, listed, foreign, names []string) error {
	for _, f := range listed {
		path := filepath.Join(configDir, f)
		if err := checkContainment(path, configDir); err != nil {
			return errors.New("an env file that a config lists is outside the config directory")
		}
		if err := l.envFile(path, names); err != nil {
			return err
		}
	}
	for _, f := range foreign {
		path := filepath.Join(configDir, f)
		if checkContainment(path, configDir) != nil {
			continue
		}
		if err := l.envFile(path, names); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	repos := filepath.Join(configDir, "env", "repos")
	for _, dir := range []string{filepath.Dir(repos), repos} {
		// Lstat, so that a link to nothing is a place that can't be read and
		// not one that isn't there.
		if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return fmt.Errorf("the workspace's env files could not be looked for: %w", withoutPath(err))
		}
		for _, e := range entries {
			// env/repos has its own turn, also when it's a link.
			if path := filepath.Join(dir, e.Name()); e.IsDir() || path == repos {
				continue
			}
			if err := l.envFile(filepath.Join(dir, e.Name()), names); err != nil {
				return err
			}
		}
	}
	return nil
}

// envFile reads one env file. What it finds or says names the kind of file only.
func (l *look) envFile(path string, names []string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("an env file could not be read: %w", withoutPath(err))
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return errors.New("an env file could not be read: it isn't plain text")
	}
	l.files[path] = data
	for _, n := range names {
		if namedInEnv(string(data), n) {
			l.note(n, LayerEnvFile, 0)
		}
	}
	return nil
}

// note records the first place name was found at. line is 0 when it isn't
// known.
func (l *look) note(name, label string, line int) {
	if l.named[name] != "" {
		return
	}
	if line > 0 {
		label = fmt.Sprintf("%s, line %d", label, line)
	}
	l.named[name] = label
}

// standsIn reports whether name stands in v, a decoded config or a part of it
// at path, somewhere that may give it a value.
func standsIn(v any, path []string, name string) bool {
	switch v := v.(type) {
	case string:
		return hasName(v, name)
	case []any:
		return slices.ContainsFunc(v, func(e any) bool { return standsIn(e, path, name) })
	case []map[string]any:
		return slices.ContainsFunc(v, func(e map[string]any) bool { return standsIn(e, path, name) })
	case map[string]any:
		for k, e := range v {
			p := append(slices.Clip(path), k)
			if givesNothing(p, e) {
				continue
			}
			if (hasName(k, name) && e != "") || standsIn(e, p, name) {
				return true
			}
		}
	}
	return false
}

// givesNothing reports whether the entry v at path is one of the few that name
// a secret and can't give it a value. Everything it doesn't list may, except the
// gate's command rules, which dropCommandRules has already taken out.
func givesNothing(path []string, v any) bool {
	text, isText := v.(string)
	n := len(path)
	// A description: NAME in a requirement table of [env.secrets] or
	// [env.vars], wherever that [env] is.
	if n >= 4 && path[n-4] == "env" && isDescriptionTable(path[n-3], path[n-2]) {
		return isText && describes(text)
	}
	// The list of keys [claude.env] passes on, once [env] gives them a value.
	if n >= 3 && path[n-3] == "claude" && path[n-2] == "env" && path[n-1] == "promote" {
		_, isList := v.([]any)
		return isList
	}
	// The lists of secrets a removal or answers command asks for, and the
	// command, which gets them.
	if n < 3 || path[0] != "session" {
		return false
	}
	takesSecrets := n == 3 && (path[1] == "on_reap" || path[1] == "before_remove") || n == 4 && path[1] == "answers"
	if !takesSecrets {
		return false
	}
	_, isList := v.([]any)
	switch path[n-1] {
	case "secrets", "optional_secrets":
		return isList
	case "command":
		return isText
	}
	return false
}

// isDescriptionTable reports whether kind.level is a table that describes keys
// and gives them no value.
func isDescriptionTable(kind, level string) bool {
	return (kind == "secrets" || kind == "vars") && slices.Contains([]string{"required", "recommended", "optional"}, level)
}

// describes reports whether text in a description table reads as a
// description. A vault reference or a single word there may be a value someone
// put into the wrong table.
func describes(text string) bool {
	return text == "" || (strings.ContainsAny(strings.TrimSpace(text), " \t\n") && !strings.Contains(text, "vault://"))
}

// hasName reports whether name stands in text as a whole word.
func hasName(text, name string) bool {
	if name == "" {
		return false
	}
	word := func(b byte) bool {
		return b == '_' || '0' <= b && b <= '9' || 'a' <= b && b <= 'z' || 'A' <= b && b <= 'Z'
	}
	for from := 0; ; {
		i := strings.Index(text[from:], name)
		if i < 0 {
			return false
		}
		start, end := from+i, from+i+len(name)
		if (start == 0 || !word(text[start-1])) && (end == len(text) || !word(text[end])) {
			return true
		}
		from = start + 1
	}
}

// listedFiles are the entries of every files list in a decoded config.
func listedFiles(v any) []string {
	var out []string
	switch v := v.(type) {
	case []any:
		for _, e := range v {
			out = append(out, listedFiles(e)...)
		}
	case []map[string]any:
		for _, e := range v {
			out = append(out, listedFiles(e)...)
		}
	case map[string]any:
		for k, e := range v {
			list, ok := e.([]any)
			if !ok || !strings.EqualFold(k, "files") {
				out = append(out, listedFiles(e)...)
				continue
			}
			for _, f := range list {
				if s, ok := f.(string); ok {
					out = append(out, s)
				}
			}
		}
	}
	return out
}

// namedInEnv reports whether a line of an env file names name and may give it a
// value. It is looser than apply's reader, which takes `export KEY=x` and
// `KEY = x` for other keys.
func namedInEnv(text, name string) bool {
	for _, line := range strings.Split(text, "\n") {
		for _, part := range strings.Split(line, "\r") {
			part = strings.TrimSpace(strings.TrimPrefix(part, "\ufeff"))
			if strings.HasPrefix(part, "#") || !hasName(part, name) {
				continue
			}
			key, value, ok := strings.Cut(strings.TrimPrefix(part, "export "), "=")
			// Apply reads past a carriage return inside a line, so what
			// follows one may be the value.
			whole := !strings.Contains(strings.TrimSpace(line), "\r")
			if ok && whole && strings.TrimSpace(key) == name && strings.TrimSpace(value) == "" {
				continue
			}
			return true
		}
	}
	return false
}

// sourceLine is the line to show a person for a name standsIn found in text:
// the first that makes the name count. It asks standsIn again, with the name
// changed on every line after that one. Showing the name on one more line never
// makes it count less, so a binary search finds the line, and a file that names
// it often is decoded only a few times. The finding doesn't depend on the line,
// which is 0 when none can be told for sure, as for a name written with an escape.
func sourceLine(text string, gated bool, name string) int {
	lines := strings.SplitAfter(text, "\n")
	var named []int
	for i, line := range lines {
		if hasName(line, name) {
			named = append(named, i)
		}
	}
	unsure := false
	first := sort.Search(len(named)+1, func(n int) bool {
		part := slices.Clone(lines)
		for _, i := range named[n:] {
			part[i] = strings.ReplaceAll(part[i], name, name+"_")
		}
		tree, err := decodeForLook("", []byte(strings.Join(part, "")), gated)
		unsure = unsure || err != nil
		return standsIn(tree, nil, name)
	})
	if unsure || first == 0 || first > len(named) {
		return 0
	}
	return named[first-1] + 1
}

// errNoOverlayCopy says what an overlay is too: a workspace without one meets
// this line first. It has to fit the length a problem is printed at.
var errNoOverlayCopy = errors.New("this machine has no copy of a workspace overlay, a second config repository beside the workspace config's that may name keys too. " +
	"If there is one, `niwa apply` at an instance's root fetches it. If there is none, `niwa init --no-overlay` says so when the workspace is set up, " +
	"and unset under [env] in niwa's own config.toml does for single keys")

// overlayCopies are the directories of the local copies of every overlay a
// session of this workspace may have got a value from: the workspace's own, and
// those its instances were applied with. An instance directory that is a link
// isn't one EnumerateInstances lists. The two can differ. `niwa create`
// doesn't hand a workspace's choice of --no-overlay on to the instance it makes,
// so a later apply there finds the overlay by the workspace's source all the
// same. For such a workspace a copy of that overlay is read when there is one.
//
// The shared lookup passes over an overlay that has no copy, as apply passes over
// a derived one it has never been able to fetch. A failed fetch leaves nothing
// behind that tells an overlay that doesn't exist from one this machine didn't
// reach, so here that is an error, unless the workspace chose to have none.
func overlayCopies(req HookSecretsRequest) ([]string, error) {
	recorded, err := ReadRootRecords(req.WorkspaceRoot)
	if err != nil {
		return nil, err
	}
	state, err := recorded.StateOrNone()
	if err != nil {
		return nil, err
	}
	var copies []string
	if state.OverlayURL != "" && !state.NoOverlay {
		dir, err := overlayCopy(state.OverlayURL)
		if err != nil {
			return nil, err
		}
		copies = append(copies, dir)
	} else if derived, ok := config.DeriveOverlayURL(req.ConfigSourceURL); ok {
		dir, err := overlayCopy(derived)
		switch {
		case err == nil:
			copies = append(copies, dir)
		case !errors.Is(err, fs.ErrNotExist):
			return nil, err
		case !state.NoOverlay:
			return nil, errNoOverlayCopy
		}
	}

	instances, err := EnumerateInstances(req.WorkspaceRoot)
	if err == nil {
		err = unreachableInstance(req.WorkspaceRoot)
	}
	if err != nil {
		return nil, fmt.Errorf("the workspace's instances could not be looked for: %w", config.PathLast(err))
	}
	for _, inst := range instances {
		state, err := LoadState(inst)
		if errors.Is(err, fs.ErrNotExist) {
			// Removed meanwhile, and its sessions with it.
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("the state of the instance %s could not be read: %w", filepath.Base(inst), config.PathLast(err))
		}
		if state.OverlayURL == "" {
			continue
		}
		dir, err := overlayCopy(state.OverlayURL)
		if err != nil {
			return nil, fmt.Errorf("the instance %s was applied with an overlay: %w", filepath.Base(inst), err)
		}
		if !slices.Contains(copies, dir) {
			copies = append(copies, dir)
		}
	}
	return copies, nil
}

// unreachableInstance is the error of a directory in the workspace whose
// instance state can't be looked for. EnumerateInstances leaves such a one out.
func unreachableInstance(workspaceRoot string) error {
	entries, err := os.ReadDir(workspaceRoot)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !e.IsDir() || !ValidName(e.Name()) {
			continue
		}
		if _, err := os.Stat(statePath(filepath.Join(workspaceRoot, e.Name()))); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// overlayCopy is the directory of the local copy of the overlay at url. The
// error is fs.ErrNotExist when there is none. A copy of another repository is
// an error too, since repositories of two hosts can share a directory.
func overlayCopy(url string) (string, error) {
	dir, err := config.OverlayDir(url)
	if err == nil {
		_, err = os.Lstat(dir)
	}
	if err != nil {
		return "", fmt.Errorf("the workspace overlay could not be looked for: %w", config.PathLast(err))
	}
	fetched, err := ReadProvenance(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return "", errors.New("the copy of the workspace overlay has no record of where niwa fetched it from. `niwa apply` at an instance's root writes one when it can fetch the overlay again")
	}
	if err != nil {
		return "", fmt.Errorf("where the workspace overlay came from could not be read: %w", config.PathLast(config.ParseProblem(filepath.Join(dir, ProvenanceFile), err)))
	}
	if repo := RepositoryOf(url); repo == "" || RepositoryOf(fetched.SourceURL) != repo {
		return "", errors.New("the copy of the workspace overlay on this machine is of another repository")
	}
	return dir, nil
}

// RepositoryOf is the repository a source names, the same for every way to
// write it, or "" when it can't be read. Hosts and a forge's names don't
// distinguish case; a local path does.
func RepositoryOf(src string) string {
	src = strings.TrimSpace(src)
	first, _, _ := strings.Cut(src, "/")
	if strings.Contains(src, "://") || first == "" || strings.Contains(first, ":") {
		id := mirror.RemoteIdentity(src)
		if strings.HasPrefix(id, "/") {
			return id
		}
		return strings.ToLower(id)
	}
	parsed, err := source.Parse(src)
	if err != nil {
		return ""
	}
	return strings.ToLower(cmp.Or(parsed.Host, source.DefaultHost) + "/" + parsed.Owner + "/" + strings.TrimSuffix(parsed.Repo, ".git"))
}
