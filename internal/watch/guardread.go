package watch

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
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

// GuardReadDecision is the read guard of review and document sessions. The
// built-in Read, Glob and Grep tools run outside the OS sandbox, so this hook
// holds them to the session's list of places (see ReadPlaces).
//
// It approves a call when every path it names is an allowed place or lies in
// one, and refuses every other. The paths are Read's file, a search root, and
// the fixed leading part of each Glob alternative, judged after symlinks are
// resolved. A refused file is refused by name, and a Grep whose root holds one
// is refused too while the file has an env entry to print, or can't be read
// as settings. The refusal names the folder to search instead.
//
// It returns the hook's exit code: 0 with an allow decision on stdout, or 2 to
// block. No other hook approves these tools, so a guard that is missing leaves
// them refused. Every call it can't decide is a block: unreadable or
// unparseable input, a call naming no path, a relative path with no working
// directory, a "~user" path, a path with white space at either end or not in
// Unicode NFC, a path through a symlink that can't be resolved, a Glob pattern with ".." after a wildcard or more than maxGlobAlternatives
// brace alternatives, and an empty list or one that isn't absolute and clean.
func GuardReadDecision(stdin io.Reader, stdout, stderr io.Writer, places ReadPlaces) int {
	data, err := readHookInput(stdin)
	if err != nil {
		fmt.Fprintf(stderr, "niwa watch guard-read: reading hook input: %v\n", err)
		return 2
	}
	for _, p := range append(slices.Clone(places.Allow), places.Refuse...) {
		if !filepath.IsAbs(p) || filepath.Clean(p) != p {
			fmt.Fprintf(stderr, "niwa watch guard-read: the place %q isn't an absolute, clean path; denying\n", p)
			return 2
		}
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
	for _, target := range targets {
		real, ok := resolveDeepestExisting(target)
		if !ok {
			fmt.Fprintf(stderr, "niwa watch guard-read: cannot resolve the path through its symlinks; denying (target %q)\n", target)
			return 2
		}
		if !places.covers(real) {
			fmt.Fprintf(stderr, "niwa watch: %q isn't in a place this session may read. Work from the files in the instance, and say in what you write what you couldn't read.\n", target)
			return 2
		}
		if places.refuses(real, in.ToolName == "Grep") {
			instead := "Search a folder that doesn't hold one."
			if places.Search != "" {
				instead = "To search, use " + places.Search
			}
			fmt.Fprintf(stderr, "niwa watch: %q is, or holds, a settings file this session may not read. %s\n", target, instead)
			return 2
		}
	}
	emitDecision(stdout, "allow", "in a place niwa watch lets this session read")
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
			if err := checkNFC(cwd); err != nil {
				return nil, err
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

// isJSSpace reports whether JavaScript's trim takes r off the end of a string.
// It isn't unicode.IsSpace, which counts U+0085 and not U+FEFF.
func isJSSpace(r rune) bool {
	return r >= '\t' && r <= '\r' || r == '\u2028' || r == '\u2029' || r == '\ufeff' || unicode.Is(unicode.Zs, r)
}

// checkNFC refuses a path that isn't in Unicode NFC: a tool may put it in that
// form and open another name than the one a guard judged.
func checkNFC(p string) error {
	if !norm.NFC.IsNormalString(p) {
		return fmt.Errorf("the path %q isn't in Unicode NFC form", p)
	}
	return nil
}

// expandTilde expands a leading "~" or "~/" to the home directory. "~user"
// isn't expanded and is an error, so the caller denies. So is a path that
// starts or ends with white space or isn't in Unicode NFC. The guards judge a
// path as written and never clean it up the way a tool may, so a tool that
// starts to clean paths differently opens nothing the guard didn't judge.
func expandTilde(p string) (string, error) {
	if strings.TrimFunc(p, isJSSpace) != p {
		return "", fmt.Errorf("the path %q starts or ends with white space", p)
	}
	if err := checkNFC(p); err != nil {
		return "", err
	}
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
	return out, checkNFC(out)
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

// withinFold is withinDir compared without regard to case, so a
// case-insensitive volume's other spellings of a denied path are denied too.
// It is for refusing only; an allowed place is matched by ReadPlaces.covers.
// The filesystem root holds every path.
func withinFold(p, root string) bool {
	if root == string(os.PathSeparator) {
		return filepath.IsAbs(p)
	}
	return withinDir(strings.ToLower(p), strings.ToLower(root))
}
