package gate

import (
	"os/user"
	"path/filepath"
	"strings"
)

// LookupHome is the shellops HomeOf the gate passes: the home directory the
// system's user database gives the named account, as the shell's ~name
// expands to.
func LookupHome(name string) (string, bool) {
	u, err := user.Lookup(name)
	if err != nil || u.HomeDir == "" {
		return "", false
	}
	return u.HomeDir, true
}

// ExpandTilde expands a leading ~ or ~name (up to the first /) in an edit
// tool's path against env.Home and the user database. A path without one is
// returned unchanged with true; one whose tilde can't be expanded (an empty
// Home, a name no account has, ~+ or ~-) returns false, and the caller
// treats the write as protected.
func ExpandTilde(p string, env PathEnv) (string, bool) {
	if !strings.HasPrefix(p, "~") {
		return p, true
	}
	name, rest, _ := strings.Cut(p[1:], "/")
	var home string
	switch {
	case name == "":
		home = env.Home
	case name[0] == '+' || name[0] == '-':
		return "", false
	default:
		h, ok := LookupHome(name)
		if !ok {
			return "", false
		}
		home = h
	}
	if !filepath.IsAbs(home) {
		return "", false
	}
	if hasDotDot(rest) {
		// Kept as written: a .. after a link goes up from where it leads.
		return joinRaw(home, rest), true
	}
	return filepath.Join(home, rest), true
}
