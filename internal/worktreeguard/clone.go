package worktreeguard

import (
	"os"
	"path"
	"path/filepath"
	"strings"
)

// GuardedRepo is one repo of the instance as the clone check sees it: the
// clone's directory and the URLs its remotes point at.
type GuardedRepo struct {
	// Name is the repo's name, as in Scope.Repos.
	Name string
	// Dir is the clone's directory, absolute and symlink-resolved.
	Dir string
	// Remotes holds the url values of the clone's remotes, as git config
	// stores them.
	Remotes []string
}

// gitCloneValueOptions are git clone's options that take their value as the
// next word. Any other option is a flag, or carries its value after "=".
var gitCloneValueOptions = map[string]bool{
	"-o": true, "--origin": true,
	"-b": true, "--branch": true,
	"-u": true, "--upload-pack": true,
	"-c": true, "--config": true,
	"-j": true, "--jobs": true,
	"--reference": true, "--reference-if-able": true,
	"--separate-git-dir": true,
	"--depth":            true, "--shallow-since": true, "--shallow-exclude": true,
	"--server-option": true, "--template": true, "--filter": true,
	"--bundle-uri": true, "--ref-format": true, "--revision": true,
}

// expandHome replaces a leading ~, $HOME or ${HOME} with the home
// directory. p is returned unchanged when there is none or it can't be
// found, and the guard then can't place it.
func expandHome(p string) string {
	for _, pre := range []string{"~", "$HOME", "${HOME}"} {
		if p == pre || strings.HasPrefix(p, pre+"/") {
			home, err := os.UserHomeDir()
			if err != nil || home == "" {
				return p
			}
			return home + p[len(pre):]
		}
	}
	return p
}

// clonedSource returns the source a simple command clones from and the
// directory a relative local source is read from, or ok=false when the
// command isn't a clone. It recognizes `git [global options] clone
// [options] <source> [<dir>]` and `gh repo clone <repo> [<dir>]`, after the
// same assignment and env prefixes isWorktreeAdd skips. git's -C moves the
// directory a relative source is resolved from. isGH reports the gh form,
// whose source may be a bare OWNER/REPO.
func clonedSource(words []string, dir string) (source, from string, isGH, ok bool) {
	i := skipPrefixes(words)
	if i >= len(words) {
		return "", "", false, false
	}
	switch path.Base(words[i]) {
	case "gh":
		i++
		if i+2 < len(words) && words[i] == "repo" && words[i+1] == "clone" {
			rest := words[i+2:]
			for k := 0; k < len(rest); k++ {
				w := rest[k]
				if w == "--" {
					break
				}
				// -u/--upstream-remote-name takes a value, which isn't the repo.
				if w == "-u" || w == "--upstream-remote-name" {
					k++
					continue
				}
				if !strings.HasPrefix(w, "-") {
					return w, dir, true, true
				}
			}
		}
		return "", "", false, false
	case "git":
		from = dir
		i++
		// git's global options, as isWorktreeAdd skips them; this loop also
		// follows -C, so a change to one belongs in the other.
		for i < len(words) && strings.HasPrefix(words[i], "-") {
			switch words[i] {
			case "-C":
				if i+1 < len(words) {
					from = joinDir(from, words[i+1])
				}
				i++
			case "-c":
				i++
			}
			i++
		}
		if i >= len(words) || words[i] != "clone" {
			return "", "", false, false
		}
		for i++; i < len(words); i++ {
			w := words[i]
			if w == "--" {
				if i+1 < len(words) {
					return words[i+1], from, false, true
				}
				return "", "", false, false
			}
			if strings.HasPrefix(w, "-") && w != "-" {
				if gitCloneValueOptions[w] {
					i++
				}
				continue
			}
			return w, from, false, true
		}
	}
	return "", "", false, false
}

// skipPrefixes returns the index of a simple command's command word, past
// leading VAR=value assignments and an env word with its options and
// assignments.
func skipPrefixes(words []string) int {
	i := 0
	for i < len(words) && isAssignment(words[i]) {
		i++
	}
	if i < len(words) && path.Base(words[i]) == "env" {
		i++
		for i < len(words) && (isAssignment(words[i]) || strings.HasPrefix(words[i], "-")) {
			i++
		}
	}
	return i
}

// joinDir moves dir by p the way cd and git -C do. An empty dir stays empty
// for a relative p: the guard then can't place a relative path. A leading
// ~, $HOME or ${HOME} is the home directory, as the shell would expand it.
func joinDir(dir, p string) string {
	p = expandHome(p)
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, p)
}

// commandClonesGuarded reports the first guarded repo a command line clones,
// following plain `cd <dir>` commands earlier in the line. An unparseable
// line reports nothing, as commandAddsWorktree does.
func commandClonesGuarded(line, cwd string, s Scope, resolve PathResolver) (GuardedRepo, bool) {
	if len(s.Guarded) == 0 && s.WorktreesDir == "" {
		return GuardedRepo{}, false
	}
	commands, err := splitSimpleCommands(line)
	if err != nil {
		return GuardedRepo{}, false
	}
	dir := cwd
	for _, words := range commands {
		if len(words) == 2 && words[0] == "cd" {
			dir = joinDir(dir, words[1])
			continue
		}
		src, from, isGH, ok := clonedSource(words, dir)
		if !ok {
			continue
		}
		if r, hit := matchSource(src, from, isGH, s, resolve); hit {
			return r, true
		}
	}
	return GuardedRepo{}, false
}

// matchSource reports the guarded repo a clone source names: a remote URL
// one of the repos' remotes points at, an OWNER/REPO (gh) naming one, or a
// local path at or under a repo's clone or the instance's worktrees.
func matchSource(src, from string, isGH bool, s Scope, resolve PathResolver) (GuardedRepo, bool) {
	if !isGH {
		if p, local := localPath(src); local {
			return matchPath(p, from, s, resolve)
		}
	}
	want := normalizeRemote(src)
	if isGH && !strings.Contains(src, ":") {
		// gh's OWNER/REPO or bare REPO form: match the remote's path tail.
		want = strings.ToLower(strings.TrimSuffix(strings.Trim(src, "/"), ".git"))
		for _, r := range s.Guarded {
			for _, u := range r.Remotes {
				n := normalizeRemote(u)
				if n == want || strings.HasSuffix(n, "/"+want) {
					return r, true
				}
			}
		}
		return GuardedRepo{}, false
	}
	for _, r := range s.Guarded {
		for _, u := range r.Remotes {
			if normalizeRemote(u) == want {
				return r, true
			}
		}
	}
	return GuardedRepo{}, false
}

// localPath reports whether a clone source is a local path, and the path:
// a file:// URL, or a word git reads as a path (no scheme and no scp-like
// host: before the first slash).
func localPath(src string) (string, bool) {
	if rest, ok := strings.CutPrefix(src, "file://"); ok {
		return rest, true
	}
	if strings.Contains(src, "://") {
		return "", false
	}
	colon := strings.Index(src, ":")
	slash := strings.Index(src, "/")
	if colon >= 0 && (slash < 0 || colon < slash) {
		return "", false
	}
	return src, true
}

// matchPath reports the guarded repo whose clone holds p, resolved from
// from. A path in the instance's worktrees directory is a checkout of a
// guarded repo too; it is reported with the repo name left empty. A path the
// guard can't resolve matches nothing: git couldn't clone it either.
func matchPath(p, from string, s Scope, resolve PathResolver) (GuardedRepo, bool) {
	p = joinDir(from, p)
	if p == "" {
		return GuardedRepo{}, false
	}
	resolved, err := resolve(filepath.Clean(p))
	if err != nil {
		return GuardedRepo{}, false
	}
	for _, r := range s.Guarded {
		if within(r.Dir, resolved) {
			return r, true
		}
	}
	if s.WorktreesDir != "" && within(s.WorktreesDir, resolved) && resolved != s.WorktreesDir {
		return GuardedRepo{Dir: resolved}, true
	}
	return GuardedRepo{}, false
}

// within reports whether p is dir or lies under it.
func within(dir, p string) bool {
	if dir == "" {
		return false
	}
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// normalizeRemote reduces a remote URL to host/path, lower-cased, without a
// scheme, user, port, trailing slash or .git, so the https, ssh and scp-like
// spellings of one repository compare equal.
func normalizeRemote(u string) string {
	u = strings.TrimSpace(u)
	if i := strings.Index(u, "://"); i >= 0 {
		u = u[i+3:]
		if at := strings.Index(u, "@"); at >= 0 && at < strings.Index(u+"/", "/") {
			u = u[at+1:]
		}
		if slash := strings.Index(u, "/"); slash >= 0 {
			host := u[:slash]
			if c := strings.Index(host, ":"); c >= 0 {
				host = host[:c]
			}
			u = host + u[slash:]
		}
	} else if c := strings.Index(u, ":"); c >= 0 {
		host := u[:c]
		if at := strings.LastIndex(host, "@"); at >= 0 {
			host = host[at+1:]
		}
		u = host + "/" + strings.TrimPrefix(u[c+1:], "/")
	}
	u = strings.TrimRight(u, "/")
	u = strings.TrimSuffix(u, ".git")
	return strings.ToLower(u)
}

// ParseRemoteURLs returns the url values of the [remote "..."] sections of a
// git config file's text. It reads the plain `url = value` form git writes;
// anything it doesn't follow (includes, continuation lines) is skipped.
func ParseRemoteURLs(config string) []string {
	var urls []string
	inRemote := false
	for _, line := range strings.Split(config, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			inRemote = strings.HasPrefix(line, "[remote ")
			continue
		}
		if !inRemote {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(key), "url") {
			continue
		}
		value = strings.Trim(strings.TrimSpace(value), `"`)
		if value != "" {
			urls = append(urls, value)
		}
	}
	return urls
}
