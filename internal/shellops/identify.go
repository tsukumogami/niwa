package shellops

import (
	"os"
	"path/filepath"
	"strings"
)

// FileIdentify is the standard Options.Identify: it names a command word
// "gh" or "git" when the file it resolves to is the gh or git on the
// process's PATH: the same file (device and inode, so a symlink or a hard
// link under another name) or the same symlink target. A copy is a
// different file and isn't recognised. It returns "" for anything else, a
// word it can't resolve included.
//
// One file can also be many tools: on macOS /usr/bin/git, swift, clang, make
// and some seventy more are hard links to a stub that runs the tool it was
// started as. stub says the word is another name of such a file (see
// sharedStub): neither its name nor the name its symlinks lead to is git or
// one of git's own (git-shell), so it runs git only when something gives it
// git's name.
func FileIdentify(word string) (tool string, stub bool) {
	wd, _ := os.Getwd()
	return NewFileIdentify(os.Getenv("PATH"), wd)(word)
}

// stubTools are tools that no git or gh is, whose names macOS's stub has.
var stubTools = []string{"swift", "clang", "cc", "make", "python3", "ld"}

// sharedStub reports whether the file at real, with every symlink resolved,
// is also another developer tool: one of stubTools is a hard link to it in
// its own directory. A symlink there is only an alias for real.
func sharedStub(real string, info os.FileInfo) bool {
	for _, name := range stubTools {
		other, err := os.Lstat(filepath.Join(filepath.Dir(real), name))
		if err == nil && os.SameFile(other, info) {
			return true
		}
	}
	return false
}

// namesTool reports whether the file name of p is tool or one of its own
// helpers, tool-something. A case-insensitive file system finds git as GIT.
func namesTool(p, tool string) bool {
	base := foldName(filepath.Base(p))
	return base == tool || strings.HasPrefix(base, tool+"-")
}

// NewFileIdentify returns an Identify that resolves words against the given
// PATH and working directory, for a caller (the gate) that classifies on
// behalf of another process.
func NewFileIdentify(pathEnv, cwd string) func(word string) (tool string, stub bool) {
	type target struct {
		name   string
		info   os.FileInfo
		real   string
		shared bool
	}
	var targets []target
	loaded := false
	load := func() {
		loaded = true
		for _, name := range []string{"gh", "git"} {
			p := lookPath(name, pathEnv)
			if p == "" {
				continue
			}
			info, err := os.Stat(p)
			if err != nil {
				continue
			}
			real, _ := filepath.EvalSymlinks(p)
			targets = append(targets, target{name: name, info: info, real: real, shared: real != "" && sharedStub(real, info)})
		}
	}
	return func(word string) (string, bool) {
		if word == "" || strings.Contains(word, NonLiteral) {
			return "", false
		}
		if !loaded {
			load()
		}
		if len(targets) == 0 {
			return "", false
		}
		var p string
		if strings.ContainsRune(word, '/') {
			p = word
			if !filepath.IsAbs(p) {
				if cwd == "" {
					return "", false
				}
				p = filepath.Join(cwd, p)
			}
		} else {
			p = lookPath(word, pathEnv)
		}
		if p == "" {
			return "", false
		}
		info, err := os.Stat(p)
		if err != nil || info.IsDir() {
			return "", false
		}
		real, _ := filepath.EvalSymlinks(p)
		for _, t := range targets {
			if os.SameFile(info, t.info) || real != "" && real == t.real {
				return t.name, t.shared && real != "" && !namesTool(p, t.name) && !namesTool(real, t.name)
			}
		}
		return "", false
	}
}

// lookPath finds an executable file named name in the PATH list.
func lookPath(name, pathEnv string) string {
	for _, dir := range filepath.SplitList(pathEnv) {
		if dir == "" {
			continue
		}
		p := filepath.Join(dir, name)
		info, err := os.Stat(p)
		if err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return p
		}
	}
	return ""
}
