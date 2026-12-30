package gate

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/tsukumogami/niwa/internal/shellops"
)

// secretKind says which of the files a read is refused for a path names.
type secretKind int

const (
	// notSecret is any other file.
	notSecret secretKind = iota
	// secretSettings is one of Claude Code's settings files, or niwa's
	// .niwa/launch-settings.json. Both hold secrets under env.
	secretSettings
	// secretServers is an .mcp.json, whose servers can hold one in an env
	// value, a header, an argument or an address.
	secretServers
)

// The reasons a secret-read operation carries (shellops.Operation.Reason).
const (
	ReasonReadSettings = "settings-read"
	ReasonReadServers  = "servers-read"
)

// secretFileOf says which kind of file word names, read in the directory dir
// ("" when the walker lost track of it).
type secretFileOf func(word shellops.ReadWord, dir string, env PathEnv) secretKind

// secretReadFile is the secretFileOf the gate uses. A relative word resolves
// against dir, itself relative to env.Cwd when not absolute, and one whose
// directory isn't known is matched by its names alone, with dir's in front
// when only env.Cwd isn't known. A glob counts when a
// path a shell would expand it to is one of these files, and past the
// expansion bounds, or in a directory that isn't known, when its names could
// be one's.
func secretReadFile(word shellops.ReadWord, dir string, env PathEnv) secretKind {
	if word.Path == "" {
		return notSecret
	}
	switch {
	case dir == "":
		env.Cwd = ""
	case filepath.IsAbs(dir):
		env.Cwd = dir
	case env.Cwd != "":
		env.Cwd = joinRaw(env.Cwd, dir)
	case !filepath.IsAbs(word.Path):
		// The call gave no folder: the line's own cd still says what the file
		// is under.
		if word.Glob {
			dir = escapeGlob(dir)
		}
		word.Path = joinRaw(dir, word.Path)
	}
	if !word.Glob {
		return secretPath(word.Path, env)
	}
	// An unquoted jq filter such as .jobs[].name comes here as a pattern.
	pattern := closeBrackets(word.Path)
	if !filepath.IsAbs(pattern) {
		if !filepath.IsAbs(env.Cwd) {
			return secretNames(pattern)
		}
		pattern = joinRaw(escapeGlob(env.Cwd), pattern)
	}
	matches, over := env.expandGlob(pattern, "")
	if over {
		return secretNames(pattern)
	}
	raw, clean := splitFold(pattern), splitFold(filepath.Clean(pattern))
	for _, m := range matches {
		if cs := splitFold(m); !shellMatches(clean, cs) && !shellMatches(raw, cs) {
			continue
		}
		if k := secretPath(m, env); k != notSecret {
			return k
		}
	}
	return notSecret
}

// secretPath says which kind of file p is, read as written, with its links
// resolved and by identity. Of two kinds it is secretServers, which lets less
// through.
func secretPath(p string, env PathEnv) secretKind {
	written, resolved, ok := pathReadings(p, env.Cwd)
	if !ok {
		return kindOfReason(secretFile(splitFold(filepath.Clean(p)), nil))
	}
	a := newAnchors(env)
	kind := kindOfReason(secretFile(splitFold(written), a))
	for _, r := range resolved {
		kind = max(kind, kindOfReason(secretFile(splitFold(r), a)))
		info, err := os.Stat(r)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		for _, s := range a.secrets() {
			if os.SameFile(info, s.info) {
				kind = max(kind, s.kind)
			}
		}
	}
	return kind
}

// kindOfReason is the kind of the file SecretFileWrite gives reason for. The
// files ReasonSecretsFile stands for can be read.
func kindOfReason(reason string) secretKind {
	switch reason {
	case ReasonSettingsFile:
		return secretSettings
	case ReasonServersFile:
		return secretServers
	}
	return notSecret
}

// secretIdentity is one existing file a read is refused for.
type secretIdentity struct {
	info os.FileInfo
	kind secretKind
}

// readSecrets lists the files a read is refused for that exist at the instance
// and the workspace root and in Claude Code's user directories.
func (a *anchors) readSecrets() []secretIdentity {
	var out []secretIdentity
	add := func(p string, kind secretKind) {
		if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() {
			out = append(out, secretIdentity{info, kind})
		}
	}
	dirs := slices.Clone(a.settingsDirs)
	for _, base := range []string{a.env.Instance, a.env.WorkspaceRoot, a.env.Home, a.env.AccountHome} {
		if filepath.IsAbs(base) {
			dirs = append(dirs, filepath.Join(base, ".claude"))
		}
	}
	for _, d := range dirs {
		found, _ := settingsFiles(d)
		for _, f := range found {
			add(f, secretSettings)
		}
	}
	for _, base := range []string{a.env.Instance, a.env.WorkspaceRoot} {
		if filepath.IsAbs(base) {
			add(filepath.Join(base, ".niwa", "launch-settings.json"), secretSettings)
			add(filepath.Join(base, ".mcp.json"), secretServers)
		}
	}
	return out
}

// secretNames says which kind of file the pattern could name, by names alone.
func secretNames(pattern string) secretKind {
	cs := splitFold(filepath.Clean(pattern))
	switch {
	case globMayBe(cs, func(cs []string) bool { return len(cs) > 0 && couldBe(cs[len(cs)-1], fMCP) }):
		return secretServers
	case globMayBe(cs, func(cs []string) bool {
		if len(cs) < 2 {
			return false
		}
		parent, name := cs[len(cs)-2], cs[len(cs)-1]
		return couldBe(parent, fNiwa) && couldBe(name, fLaunchSettings) ||
			couldBe(parent, fClaude) && (isSettings(name) || couldBe(name, fSettings+fJSON) ||
				couldBe(name, foldKey("settings.local.json")) || couldBe(name, fRemoteSettings))
	}):
		return secretSettings
	}
	return notSecret
}

// shellMatches reports whether a shell expands the folded pattern to the
// folded path. expandGlob also gives names starting with a dot, which a shell
// leaves out unless the pattern's own component starts with one: cat * doesn't
// print .mcp.json.
func shellMatches(pattern, path []string) bool {
	at := make([]bool, len(path)+1)
	at[0] = true
	for _, c := range pattern {
		if c == "." || c == "" {
			continue
		}
		next := make([]bool, len(path)+1)
		dotted := strings.HasPrefix(c, ".") || strings.HasPrefix(c, `\.`)
		for i := range at {
			switch {
			case c == "**" || c == "***":
				next[i] = next[i] || at[i]
				if next[i] && i < len(path) && !strings.HasPrefix(path[i], ".") {
					next[i+1] = true
				}
			case !at[i] || i == len(path):
			case !hasGlob(c):
				next[i+1] = unescapeGlob(c) == path[i]
			case dotted || !strings.HasPrefix(path[i], "."):
				ok, err := filepath.Match(shellops.GoPattern(c), path[i])
				next[i+1] = ok || err != nil
			}
		}
		at = next
	}
	return at[len(path)]
}

// plainKey is a jq filter that prints one key: .hooks.
var plainKey = regexp.MustCompile(`^\.[A-Za-z_][A-Za-z0-9_]*$`)

// namesOnly reports whether filter is one of the jq filters let through for a
// file of this kind: those that print key names, and for settings one plain
// key other than env.
func (k secretKind) namesOnly(filter string) bool {
	switch k {
	case secretSettings:
		return filter == "keys" || filter == ".env | keys" || filter != ".env" && plainKey.MatchString(filter)
	case secretServers:
		return filter == "keys" || filter == ".mcpServers | keys"
	}
	return false
}

// allowedRead reports whether cmd is a read let through for a file of kind k:
// jq, one filter namesOnly takes, and one file, with every word literal and
// nothing assigned in front.
func allowedRead(cmd shellops.Command, k secretKind) bool {
	return len(cmd.Argv) == 3 && cmd.Argv[0] == "jq" && len(cmd.Assigns) == 0 &&
		!slices.Contains(cmd.Argv, shellops.NonLiteral) && k.namesOnly(cmd.Argv[1])
}

// SecretReads returns a secret-read operation when a command of the line
// prints a file that can hold a secret in a way allowedRead doesn't take. The
// first one found is enough, since nothing lifts it. res is what ClassifyLine
// made of text with opts.
func SecretReads(text string, opts shellops.Options, res shellops.Result, env PathEnv) []shellops.Operation {
	if opts.Cwd == "" {
		res = withoutFolder(text, opts)
	}
	return secretReads(res, env, secretReadFile)
}

// startMark stands for the folder of a call that gave none.
const startMark = "/niwa-gate-start"

// withoutFolder reads text again for a call that gave no folder. The walker
// follows a relative cd only from a folder it knows, so it gets startMark, and
// each command's Dir comes back relative to it: ./.claude after cd .claude.
func withoutFolder(text string, opts shellops.Options) shellops.Result {
	opts.Cwd = startMark
	res := ClassifyLine(text, opts)
	for _, cmds := range [][]shellops.Command{res.Commands, res.Reads} {
		for i := range cmds {
			if rest, ok := strings.CutPrefix(cmds[i].Dir, startMark); ok && (rest == "" || rest[0] == '/') {
				cmds[i].Dir = "." + rest
			}
			for n, p := range cmds[i].Patterns {
				cmds[i].Patterns[n] = strings.TrimPrefix(p, startMark+"/")
			}
		}
	}
	return res
}

func secretReads(res shellops.Result, env PathEnv, fileOf secretFileOf) []shellops.Operation {
	for _, cmd := range slices.Concat(res.Commands, res.Reads) {
		for _, w := range shellops.ReadWords(cmd) {
			if env.globs == nil {
				// Shared by every read of the line, so its work is bounded
				// however many globs it has.
				env.built = newAnchors(env)
				env.globs = newGlobReader()
				env.globs.maxCost = maxPatternCost
			}
			if k := fileOf(w, cmd.Dir, env); k != notSecret && !allowedRead(cmd, k) {
				return []shellops.Operation{secretReadOp(k, w.Path, cmd.Dir, cmd.Via, env)}
			}
		}
	}
	return nil
}

// SecretFileRead is SecretReads for a tool that prints the file at p whole.
// A path starting with ~ is checked expanded and as given, and one with space
// around it also without, U+FEFF included: a tool written in JavaScript may
// trim that.
func SecretFileRead(p string, env PathEnv) []shellops.Operation {
	return secretFileRead(p, env, secretReadFile)
}

func secretFileRead(p string, env PathEnv, fileOf secretFileOf) []shellops.Operation {
	words := []string{p, strings.TrimFunc(p, func(r rune) bool { return unicode.IsSpace(r) || r == '\ufeff' })}
	for _, w := range words {
		if expanded, known := ExpandTilde(w, env); known {
			words = append(words, expanded)
		}
	}
	env.built = newAnchors(env)
	for _, w := range words {
		if k := fileOf(shellops.ReadWord{Path: w}, env.Cwd, env); k != notSecret {
			return []shellops.Operation{secretReadOp(k, p, "", "", env)}
		}
	}
	return nil
}

func secretReadOp(k secretKind, p, dir, via string, env PathEnv) shellops.Operation {
	op := shellops.Operation{Kind: shellops.SecretRead, Dir: dir, Via: via, Shown: ShownPath(p, env), Reason: ReasonReadSettings}
	if k == secretServers {
		op.Reason = ReasonReadServers
	}
	return op
}

// secretReadReason is a secret-read's reason, with its path's mark.
func secretReadReason(op *shellops.Operation) string {
	if op.Reason == ReasonReadServers {
		return reasonServersRead
	}
	return reasonSettingsRead
}
