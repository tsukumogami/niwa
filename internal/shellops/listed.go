package shellops

import (
	"path"
	"strings"
)

// linkers are the writers that can put a symbolic or hard link at their
// destination, so a later write there may land somewhere else.
var linkers = map[string]bool{"cp": true, "gcp": true, "install": true, "mv": true, "ln": true, "gln": true, "link": true}

// opaqueReadOnly are the names readOnly knows that run a project's own files
// (a Makefile, npm scripts, go generate), so nothing says what they write.
var opaqueReadOnly = map[string]bool{"make": true, "go": true, "cargo": true, "npm": true}

// listedWrappers run the command after them once, which is recorded as a
// command of its own.
var listedWrappers = map[string]bool{"command": true, "builtin": true, "-": true, "exec": true, "noglob": true, "nocorrect": true, "nohup": true, "nice": true, "timeout": true, "gtimeout": true, "env": true}

// listedGit are the git subcommands that change no file in a working tree.
var listedGit = map[string]bool{
	"add": true, "commit": true, "status": true, "diff": true, "log": true, "show": true, "push": true,
	"fetch": true, "rev-parse": true, "ls-files": true, "branch": true, "blame": true, "remote": true,
	"describe": true, "merge-base": true, "rev-list": true, "cat-file": true,
}

// systemBins are the directories whose programs are the ones their names say.
var systemBins = map[string]bool{"/bin": true, "/usr/bin": true, "/usr/local/bin": true, "/opt/homebrew/bin": true}

func (c Command) base() string {
	if len(c.Argv) == 0 {
		return ""
	}
	return foldName(path.Base(c.Argv[0]))
}

// MakesLinks reports whether the command is one that can leave a link at its
// destination.
func (c Command) MakesLinks() bool { return linkers[c.base()] }

// ListsWrites reports whether every path the command could leave a link at
// is among Result.Writes or the glob operands a caller expands. It is false
// for any program not known here: an archive extractor, a sync, a git
// subcommand that changes the working tree, a script. known says the
// caller knows where a linker writes though a word of it is only known at
// run time.
func (c Command) ListsWrites(known bool) bool {
	base := c.base()
	switch {
	case len(c.Argv) > 0 && strings.Contains(c.Argv[0], "/") && !systemBins[path.Dir(c.Argv[0])]:
		// ./cp is whatever the project put there.
		return false
	case linkers[base]:
		return c.linkerListed(base, known)
	case opaqueReadOnly[base]:
		return false
	case readOnly[base], writers[base], listedWrappers[base], producers[base], base == "gsed":
		return true
	case base == "git":
		i := 1
		for i+1 < len(c.Argv) && c.Argv[i] == "-C" {
			i += 2
		}
		return i < len(c.Argv) && listedGit[c.Argv[i]]
	case shells[base] != 0:
		// sh -n FILE only parses the file.
		return len(c.Argv) == 3 && c.Argv[1] == "-n" && c.Argv[2] != NonLiteral
	}
	return false
}

// linkerListed is ListsWrites for a linker: false where writer doesn't read
// the destination from its words.
func (c Command) linkerListed(base string, known bool) bool {
	operands := 0
	for i, w := range c.Argv {
		if i == 0 {
			continue
		}
		pattern := i < len(c.Patterns) && c.Patterns[i] != ""
		prev := c.Argv[i-1]
		switch {
		case pattern && (prev == "-t" || prev == "--target-directory"):
			return false
		case strings.Contains(w, NonLiteral) && !pattern:
			if !known {
				return false
			}
			operands++
		case strings.HasPrefix(w, "--"):
			name, _, _ := strings.Cut(w, "=")
			if len(name) > 2 && name != "--target-directory" && strings.HasPrefix("--target-directory", name) {
				return false
			}
		case len(w) > 1 && strings.HasPrefix(w, "-"):
			if strings.Contains(w[1:], "t") && (w != "-t" || i != 1) {
				return false
			}
		default:
			operands++
		}
	}
	// With one operand ln makes the link in the working directory, under a
	// name no word gives.
	return operands >= 2 || base != "ln" && base != "gln"
}

// CopiesCollide reports whether the command is a copy whose sources may give
// two files one name at the destination, so the second could be written
// through a link the first left there.
func (c Command) CopiesCollide() bool {
	switch c.base() {
	case "cp", "gcp", "install":
	default:
		return false
	}
	var srcs []string
	for i := 1; i < len(c.Argv)-1; i++ {
		w := c.Argv[i]
		if i < len(c.Patterns) && c.Patterns[i] != "" {
			w = c.Patterns[i]
		}
		if !strings.HasPrefix(w, "-") && !strings.Contains(w, NonLiteral) {
			srcs = append(srcs, w)
		}
	}
	seen := map[string]bool{}
	dir, glob := "", false
	for i, s := range srcs {
		name := foldName(path.Base(s))
		if seen[name] {
			return true
		}
		seen[name] = true
		glob = glob || strings.ContainsAny(name, "*?[")
		if i > 0 && path.Dir(s) != dir {
			dir = NonLiteral
		} else if i == 0 {
			dir = path.Dir(s)
		}
	}
	return glob && dir == NonLiteral
}
