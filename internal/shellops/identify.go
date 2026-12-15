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
func FileIdentify(word string) string {
	wd, _ := os.Getwd()
	return NewFileIdentify(os.Getenv("PATH"), wd)(word)
}

// NewFileIdentify returns an Identify that resolves words against the given
// PATH and working directory, for a caller (the gate) that classifies on
// behalf of another process.
func NewFileIdentify(pathEnv, cwd string) func(string) string {
	type target struct {
		name string
		info os.FileInfo
		real string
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
			targets = append(targets, target{name: name, info: info, real: real})
		}
	}
	return func(word string) string {
		if word == "" || strings.Contains(word, NonLiteral) {
			return ""
		}
		if !loaded {
			load()
		}
		if len(targets) == 0 {
			return ""
		}
		var p string
		if strings.ContainsRune(word, '/') {
			p = word
			if !filepath.IsAbs(p) {
				if cwd == "" {
					return ""
				}
				p = filepath.Join(cwd, p)
			}
		} else {
			p = lookPath(word, pathEnv)
		}
		if p == "" {
			return ""
		}
		info, err := os.Stat(p)
		if err != nil || info.IsDir() {
			return ""
		}
		real, _ := filepath.EvalSymlinks(p)
		for _, t := range targets {
			if os.SameFile(info, t.info) || real != "" && real == t.real {
				return t.name
			}
		}
		return ""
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
