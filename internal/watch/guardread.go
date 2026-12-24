package watch

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// guardReadInput is the subset of a Read, Glob or Grep PreToolUse payload the
// read guard needs. Read carries file_path; Glob carries pattern and an
// optional path (the search root); Grep carries an optional path. cwd is the
// session's working directory, the root a relative path or an absent search
// root resolves against.
type guardReadInput struct {
	ToolName  string `json:"tool_name"`
	ToolInput struct {
		FilePath string `json:"file_path"`
		Path     string `json:"path"`
		Pattern  string `json:"pattern"`
	} `json:"tool_input"`
	Cwd string `json:"cwd"`
}

// maxGlobAlternatives caps how many patterns a Glob pattern's braces may
// expand to before the guard stops counting and denies.
const maxGlobAlternatives = 256

// GuardReadDecision is the read guard for a staged document session. The OS
// sandbox read-denies the developer's koto home and every koto store but the
// session's own live/ directory, but it cages Bash only: the built-in Read,
// Glob and Grep tools run outside it. This guard refuses the same paths for
// those three tools, the way the filesystem guard mirrors the sandbox's write
// rules for Write and Edit.
//
// A path, a search root or the fixed leading part of a Glob pattern is
// refused when it equals, lies inside, or contains a denied path: the
// developer's koto home (kotoHome), or anything under the stores root
// (storesRoot) that isn't the session's own live/ directory (storeLive), so
// every other handle's store and this handle's decided/. A Grep rooted at the
// home directory or at ~/.niwa holds a denied path and is refused; so is an
// absolute Glob pattern that reaches one. Symlinks are resolved on the
// deepest existing ancestor, and both the path as written and the resolved
// path are compared against both spellings of each denied path, as the
// filesystem guard does.
//
// It returns the hook's exit code: 0 to let the call go on, 2 to block. It
// prints no decision object, so the
// auto-allow hook's allow stands for a permitted read and the block wins for
// a refused one. Every path it can't decide is a block: unreadable or
// unparseable input, a call naming no path, a relative path with no working
// directory, a "~user" path, a path through a symlink that can't be resolved,
// a Glob pattern with ".." after a wildcard or more than
// maxGlobAlternatives brace alternatives, and guard paths that aren't
// absolute and clean.
func GuardReadDecision(stdin io.Reader, stderr io.Writer, storeLive, storesRoot, kotoHome string) int {
	data, err := readHookInput(stdin)
	if err != nil {
		fmt.Fprintf(stderr, "niwa watch guard-read: reading hook input: %v\n", err)
		return 2
	}
	for name, p := range map[string]string{"--store": storeLive, "--stores-root": storesRoot, "--koto-home": kotoHome} {
		if p == "" || !filepath.IsAbs(p) || filepath.Clean(p) != p {
			fmt.Fprintf(stderr, "niwa watch guard-read: %s %q isn't an absolute, clean path; denying\n", name, p)
			return 2
		}
	}
	if !withinDir(storeLive, storesRoot) || storeLive == storesRoot {
		fmt.Fprintf(stderr, "niwa watch guard-read: --store %q isn't under --stores-root %q; denying\n", storeLive, storesRoot)
		return 2
	}
	var in guardReadInput
	if err := json.Unmarshal(data, &in); err != nil {
		fmt.Fprintf(stderr, "niwa watch guard-read: parsing hook input: %v\n", err)
		return 2
	}
	in.ToolInput.FilePath, in.ToolInput.Path, in.ToolInput.Pattern = "", "", ""
	if err := readToolInput(data, &in.ToolInput, "file_path", "path", "pattern"); err != nil {
		fmt.Fprintf(stderr, "niwa watch guard-read: %v; denying\n", err)
		return 2
	}
	targets, err := readTargets(in)
	if err != nil {
		fmt.Fprintf(stderr, "niwa watch guard-read: %v; denying\n", err)
		return 2
	}
	g := readGuard{live: storeLive, stores: storesRoot, kotoHome: kotoHome}
	for _, target := range targets {
		denied, err := g.denies(target)
		if err != nil {
			fmt.Fprintf(stderr, "niwa watch guard-read: %v; denying (target %q)\n", err, target)
			return 2
		}
		if denied {
			fmt.Fprintf(stderr, "niwa watch: reading the developer's koto home, another staged session's koto store or this session's decided/ copy is denied (target %q)\n", target)
			return 2
		}
	}
	return 0
}

// readTargets returns the absolute, clean paths a call reads: Read's file,
// Grep's search root, and for Glob the search root joined with the fixed
// leading part of each brace alternative of its pattern.
func readTargets(in guardReadInput) ([]string, error) {
	cwd := in.Cwd
	if cwd != "" && !filepath.IsAbs(cwd) {
		return nil, fmt.Errorf("the working directory %q isn't absolute", cwd)
	}
	abs := func(p string) ([]string, error) {
		p, err := expandTilde(p)
		if err != nil {
			return nil, err
		}
		if !filepath.IsAbs(p) {
			if cwd == "" {
				return nil, fmt.Errorf("the relative path %q has no working directory to resolve against", p)
			}
			p = cwd + string(os.PathSeparator) + p
		}
		return bothSpellings(p)
	}
	var targets []string
	if in.ToolInput.FilePath != "" {
		t, err := abs(in.ToolInput.FilePath)
		if err != nil {
			return nil, err
		}
		targets = append(targets, t...)
	}
	var searchRoots []string
	if in.ToolInput.Path != "" {
		t, err := abs(in.ToolInput.Path)
		if err != nil {
			return nil, err
		}
		searchRoots = t
	} else if in.ToolName == "Glob" || in.ToolName == "Grep" {
		// With no path, the search runs from the working directory.
		t, err := abs(".")
		if err != nil {
			return nil, err
		}
		searchRoots = t
	}
	targets = append(targets, searchRoots...)
	if in.ToolName == "Glob" {
		if in.ToolInput.Pattern == "" {
			return nil, fmt.Errorf("a Glob call with no pattern")
		}
		alts, ok := expandBraces(in.ToolInput.Pattern, maxGlobAlternatives)
		if !ok {
			return nil, fmt.Errorf("the Glob pattern has more than %d brace alternatives", maxGlobAlternatives)
		}
		for _, alt := range alts {
			prefix, err := globStaticPrefix(alt)
			if err != nil {
				return nil, err
			}
			prefix, err = expandTilde(prefix)
			if err != nil {
				return nil, err
			}
			bases := []string{""}
			if !filepath.IsAbs(prefix) {
				if len(searchRoots) == 0 {
					return nil, fmt.Errorf("the relative Glob pattern %q has no search root", alt)
				}
				bases = nil
				for _, r := range searchRoots {
					bases = append(bases, r+string(os.PathSeparator))
				}
			}
			for _, b := range bases {
				t, err := bothSpellings(b + prefix)
				if err != nil {
					return nil, err
				}
				targets = append(targets, t...)
			}
		}
	}
	if len(targets) == 0 {
		return nil, fmt.Errorf("the call names no path")
	}
	return targets, nil
}

// bothSpellings returns an absolute path cleaned both ways: as the kernel
// walks it (physicalDotDot) and lexically (filepath.Clean, the way Node's
// path.resolve normalizes a tool's path before it opens it). The guards
// judge every spelling returned and refuse when any one is refused, so a
// ".." after a symlink can't reach a denied path whichever way the tool
// cleans it. The lexical spelling is left out when it is the same path.
func bothSpellings(p string) ([]string, error) {
	physical, err := physicalDotDot(p)
	if err != nil {
		return nil, err
	}
	if lexical := filepath.Clean(p); lexical != physical {
		return []string{physical, lexical}, nil
	}
	return []string{physical}, nil
}

// physicalDotDot cleans an absolute path the way the kernel walks it. Lexical
// cleaning would judge link/../x as x, though the open climbs out of the
// symlink's target, so the part up to the last ".." component is resolved
// through its symlinks first and the rest is joined on. A part that can't be
// resolved is an error, so the caller denies; the open would fail there too.
func physicalDotDot(p string) (string, error) {
	parts := strings.Split(p, string(os.PathSeparator))
	last := -1
	for i, part := range parts {
		if part == ".." {
			last = i
		}
	}
	if last < 0 {
		return filepath.Clean(p), nil
	}
	head := strings.Join(parts[:last+1], string(os.PathSeparator))
	real, err := filepath.EvalSymlinks(head)
	if err != nil {
		return "", fmt.Errorf("cannot resolve %q through its symlinks before its .. component", head)
	}
	return filepath.Join(append([]string{real}, parts[last+1:]...)...), nil
}

// expandTilde expands a leading "~" or "~/" to the home directory. "~user"
// isn't expanded and is an error, so the caller denies.
func expandTilde(p string) (string, error) {
	if p != "~" && !strings.HasPrefix(p, "~/") {
		if strings.HasPrefix(p, "~") {
			return "", fmt.Errorf("the path %q names another user's home directory", p)
		}
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", fmt.Errorf("the path %q starts with ~ and the home directory is unknown", p)
	}
	// Not filepath.Join: it cleans lexically, and a ".." after the "~/" must
	// reach bothSpellings as written so its physical spelling is judged too.
	out := strings.TrimRight(home, string(os.PathSeparator)) + strings.TrimPrefix(p, "~")
	if out == "" {
		out = string(os.PathSeparator) // a home of "/" and a path of "~"
	}
	return out, nil
}

// globMeta are the characters that make a pattern component match more than
// its own name. A backslash is counted too, so an escaped component is never
// read as a fixed one, and so are the extglob characters ( ) @ ! + a
// picomatch-style engine reads as patterns (@(.koto) matches .koto). Counting
// one that is only a name character shortens the prefix, which is the safe
// direction: the guard judges an ancestor of what the pattern can match.
const globMeta = `*?[]{}\()@!+`

// globStaticPrefix returns the leading components of a pattern that hold no
// glob metacharacter: the directory the pattern's matches all lie under. A
// ".." component after the first wildcard component is an error, since the
// matches could then climb out of that directory.
func globStaticPrefix(pattern string) (string, error) {
	parts := strings.Split(pattern, "/")
	i := 0
	for ; i < len(parts); i++ {
		if strings.ContainsAny(parts[i], globMeta) {
			break
		}
	}
	for _, rest := range parts[i:] {
		if rest == ".." {
			return "", fmt.Errorf("the Glob pattern %q climbs with .. after a wildcard", pattern)
		}
	}
	prefix := strings.Join(parts[:i], "/")
	if prefix == "" && strings.HasPrefix(pattern, "/") {
		prefix = "/"
	}
	if prefix == "" {
		prefix = "."
	}
	return prefix, nil
}

// expandBraces expands each {a,b} group of a pattern, nested groups
// included, into the patterns it stands for. It reports false when they
// would number more than limit. An unmatched "{" is left as it is.
func expandBraces(pattern string, limit int) ([]string, bool) {
	open := strings.IndexByte(pattern, '{')
	if open < 0 {
		return []string{pattern}, true
	}
	depth, end := 0, -1
	var commas []int
	for i := open; i < len(pattern) && end < 0; i++ {
		switch pattern[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				end = i
			}
		case ',':
			if depth == 1 {
				commas = append(commas, i)
			}
		}
	}
	if end < 0 {
		return []string{pattern}, true
	}
	head, tail := pattern[:open], pattern[end+1:]
	var alts []string
	start := open + 1
	for _, c := range append(commas, end) {
		alts = append(alts, pattern[start:c])
		start = c + 1
	}
	var out []string
	for _, a := range alts {
		more, ok := expandBraces(head+a+tail, limit-len(out))
		if !ok {
			return nil, false
		}
		out = append(out, more...)
		if len(out) > limit {
			return nil, false
		}
	}
	return out, true
}

// readGuard holds the paths a document session's reads are judged against.
type readGuard struct {
	live, stores, kotoHome string
}

// denies reports whether target, an absolute clean path, equals, lies inside
// or contains a denied path. It errors when target or a guard path can't be
// resolved through its symlinks.
func (g readGuard) denies(target string) (bool, error) {
	targetReal, ok := resolveDeepestExisting(target)
	if !ok {
		return false, fmt.Errorf("cannot resolve the path through its symlinks")
	}
	homeReal, ok1 := resolveDeepestExisting(g.kotoHome)
	storesReal, ok2 := resolveDeepestExisting(g.stores)
	liveReal, ok3 := resolveDeepestExisting(g.live)
	if !ok1 || !ok2 || !ok3 {
		return false, fmt.Errorf("cannot resolve the guard's own paths through their symlinks")
	}
	for _, p := range []string{target, targetReal} {
		for _, home := range []string{g.kotoHome, homeReal} {
			if withinFold(p, home) || withinFold(home, p) {
				return true, nil
			}
		}
		for _, pair := range [][2]string{{g.stores, g.live}, {storesReal, liveReal}} {
			stores, live := pair[0], pair[1]
			// The stores root itself and every directory above it hold
			// another handle's store and this handle's decided/.
			if withinFold(stores, p) {
				return true, nil
			}
			// Under the stores root, only the session's own live/ is
			// readable. The exception is matched exactly, never by case.
			if withinFold(p, stores) && !withinDir(p, live) {
				return true, nil
			}
		}
	}
	return false, nil
}

// withinFold is withinDir compared without regard to case, so a
// case-insensitive volume's other spellings of a denied path are denied too.
// The filesystem root holds every path.
func withinFold(p, root string) bool {
	if root == string(os.PathSeparator) {
		return filepath.IsAbs(p)
	}
	return withinDir(strings.ToLower(p), strings.ToLower(root))
}
