package authority

import (
	"fmt"
	"strings"
)

// HomeConfigTool is a tool whose own configuration under the home directory
// a base role's writes entry may name. The gate protects these files because
// what they say changes what a later run of the tool does, not because they
// are niwa's, so a role whose job is to set the tool up may be given them.
type HomeConfigTool struct {
	// Name is the tool's name, for messages.
	Name string
	// Dirs are the tool's configuration directories, and Files its single
	// configuration files, as paths relative to the home directory.
	Dirs, Files []string
}

// HomeConfigTools is every tool whose configuration under the home
// directory a writes entry may name. Nothing else under the home directory
// can be listed. A row here lifts nothing by itself: the gate lifts a write
// only where the path is protected as that tool's configuration and nothing
// else, so a new row needs the gate's matching check too.
var HomeConfigTools = []HomeConfigTool{
	{Name: "GNU parallel", Dirs: []string{".parallel", ".config/parallel"}, Files: []string{".parallelrc"}},
}

// HomeConfigPath reports whether rel, a path's components below the home
// directory, is a listed tool's configuration file or directory or lies in
// one of its directories, comparing without case.
func HomeConfigPath(rel []string) bool {
	_, ok := homeConfigRoot(rel)
	return ok
}

// homeConfigRoot returns the number of components of rel that name a listed
// tool's directory or file, when rel is or lies in one.
func homeConfigRoot(rel []string) (int, bool) {
	for _, t := range HomeConfigTools {
		for _, d := range t.Dirs {
			if ds := strings.Split(d, "/"); hasFoldPrefix(rel, ds) {
				return len(ds), true
			}
		}
		for _, f := range t.Files {
			if fs := strings.Split(f, "/"); len(rel) == len(fs) && hasFoldPrefix(rel, fs) {
				return len(fs), true
			}
		}
	}
	return 0, false
}

func hasFoldPrefix(cs, prefix []string) bool {
	if len(cs) < len(prefix) {
		return false
	}
	for i, p := range prefix {
		if !strings.EqualFold(cs[i], p) {
			return false
		}
	}
	return true
}

// homeConfigList names every listed path, for a refusal.
func homeConfigList() string {
	var out []string
	for _, t := range HomeConfigTools {
		var ps []string
		for _, p := range append(append([]string{}, t.Dirs...), t.Files...) {
			ps = append(ps, "~/"+p)
		}
		out = append(out, joinOr(ps)+" ("+t.Name+")")
	}
	return strings.Join(out, "; ")
}

func joinOr(ps []string) string {
	if len(ps) < 2 {
		return strings.Join(ps, "")
	}
	return strings.Join(ps[:len(ps)-1], ", ") + " or " + ps[len(ps)-1]
}

// checkHomeWritePattern returns why a writes entry starting with ~ is
// refused, or "" when it may be used. Such an entry starts with ~/, means
// the hook's home directory, and names a listed tool's configuration
// directory or file literally, with * and ** only below a directory. It may
// not name anything on the never-list or a .niwa directory.
func checkHomeWritePattern(pattern string) string {
	rest, ok := strings.CutPrefix(pattern, "~/")
	if !ok || rest == "" {
		return "an entry under the home directory starts with ~/ and names a path below it"
	}
	cs := strings.Split(rest, "/")
	for i, c := range cs {
		switch {
		case c == "":
			return "an entry has no empty component (no // and no trailing /)"
		case c == "." || c == "..":
			return "an entry can't name . or .."
		case c == "**":
			if i != len(cs)-1 {
				return "** stands only as the last component"
			}
		case c == "*":
		case strings.ContainsAny(c, "*?[]\\"):
			return fmt.Sprintf("the component %q is a pattern: * and ** stand only as a whole component", c)
		}
	}
	n, ok := homeConfigRoot(cs)
	literal := ok
	for _, c := range cs[:n] {
		if c == "*" || c == "**" {
			literal = false
		}
	}
	if !literal {
		return "under the home directory a role lifts only a tool's own configuration, named literally up to its directory or file: " + homeConfigList()
	}
	for _, c := range cs {
		for _, never := range append([]string{".niwa"}, neverWriteNames...) {
			if strings.EqualFold(c, never) {
				return fmt.Sprintf("the entry names %s, which no role lifts", never)
			}
		}
	}
	return ""
}
