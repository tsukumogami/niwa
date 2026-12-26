package removal

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/scrub"
)

// storedLoginsTimeout bounds CheckStoredLogins over one instance.
const storedLoginsTimeout = time.Minute

// ErrStoredLogin is CheckStoredLogins's refusal: a repository's git
// configuration holds a login, or can't be read.
var ErrStoredLogin = errors.New("the check for stored logins refuses the instance")

var (
	// addressUser is the user part of an address: its scheme, then the part.
	addressUser = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*)://([^/?#]+)@`)
	// upToLastAt is what is cut out of a key before it is shown.
	upToLastAt = regexp.MustCompile(`(?s)://.*@`)
)

// CheckStoredLogins refuses an instance where the git configuration of a
// repository stores a login: every file git reads for a clone, a linked
// worktree or a submodule, included files too, but not the person's own global
// configuration. What can't be read is refused as well. The error names the
// repository and the key, never a value, and a login in the key is cut out.
func CheckStoredLogins(ctx context.Context, instance, home, pathEnv string) error {
	ctx, cancel := context.WithTimeout(ctx, storedLoginsTimeout)
	defer cancel()
	root := canonical(instance)
	dirs := filterPATH(pathEnv, root)
	e := &Env{Root: root, Home: home, PATH: strings.Join(dirs, ":"), Git: lookIn(dirs, "git", root)}
	f := walkUnit(ctx, Unit{InstancePath: instance}, Policy{})
	if unread := append(f.keeps, f.errs...); len(unread) > 0 {
		return fmt.Errorf("%w: a git configuration can't be read (%s)", ErrStoredLogin, scrub.ScrubEvidence(unread[0].Evidence, 300))
	}
	for _, r := range f.repos {
		name := scrub.ScrubEvidence(r.Rel, 200)
		entries, err := e.listConfig(ctx, r.dirs())
		if err != nil {
			// git's own message can quote the file, so it isn't passed on.
			return fmt.Errorf("%w: the git configuration of %s can't be read", ErrStoredLogin, name)
		}
		for _, en := range entries {
			if en.Scope != "command" && storesLogin(en.Key, en.Value) {
				key := scrub.ScrubEvidence(upToLastAt.ReplaceAllString(canonicalKey(en.Key), "://"), 200)
				return fmt.Errorf("%w: the git configuration of %s holds a login under %q. `git --no-pager config --list --show-origin --name-only`, run there, names the file: take the login out of it. If the address comes from your workspace configuration, change it there too, or the next session's clone has it again", ErrStoredLogin, name, key)
			}
		}
	}
	return nil
}

// storesLogin reports whether a git setting holds a login: an extra header, or
// an address with one, in the value or in the key. Commands aren't judged.
func storesLogin(key, value string) bool {
	section, rest, _ := strings.Cut(canonicalKey(key), ".")
	last := strings.LastIndex(rest, ".")
	address, name := rest[:max(last, 0)], rest[last+1:]
	if (section == "http" || section == "credential") && hasLogin(address, true) {
		return true
	}
	switch section + "." + name {
	case "http.extraheader":
		return value != ""
	case "http.proxy", "remote.proxy":
		if !strings.Contains(value, "://") {
			value = "http://" + value
		}
		return hasLogin(value, false)
	case "remote.url", "remote.pushurl", "submodule.url":
		return hasLogin(value, false)
	case "url.insteadof", "url.pushinsteadof":
		return hasLogin(value, false) || hasLogin(address, false)
	}
	return false
}

// hasLogin reports whether s holds an address with a login. A token looks like
// a user name, so any user part counts, except where a plain name is ordinary:
// for ssh, and with onlyPassword, it takes a password.
func hasLogin(s string, onlyPassword bool) bool {
	for _, m := range addressUser.FindAllStringSubmatch(s, -1) {
		if strings.Contains(m[2], ":") || !onlyPassword && !strings.Contains(strings.ToLower(m[1]), "ssh") {
			return true
		}
	}
	return false
}
