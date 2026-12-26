package removal

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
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
// configuration or the host's. What can't be read is refused as well. The error names the
// repository and the key, never a value, and a login in the key is cut out.
//
// reviewClone is the pull request's clone in a review instance, relative to the
// instance, or "" in any other. Among its files, a directory that only has the
// structure of a git directory is left out; anything named .git is judged there
// too, at any depth, with its submodules and linked worktrees.
func CheckStoredLogins(ctx context.Context, instance, reviewClone, home, pathEnv string) error {
	ctx, cancel := context.WithTimeout(ctx, storedLoginsTimeout)
	defer cancel()
	root := canonical(instance)
	dirs := filterPATH(pathEnv, root)
	e := &Env{Root: root, Home: home, PATH: strings.Join(dirs, ":"), Git: lookIn(dirs, "git", root)}
	namedOnly := ""
	if reviewClone != "" {
		namedOnly = filepath.Join(instance, reviewClone)
	}
	f := walkUnitNamedOnly(ctx, Unit{InstancePath: instance}, Policy{}, namedOnly)
	if unread := append(f.keeps, f.errs...); len(unread) > 0 {
		return fmt.Errorf("%w: a git configuration can't be read (%s). The configuration itself may be fine: a worktree or git directory outside the instance, one on another filesystem or a folder niwa can't open gives this too. Put right or remove what is named, and take it out of your workspace configuration or setup script if it comes from there", ErrStoredLogin, scrub.ScrubEvidence(unread[0].Evidence, 300))
	}
	for _, r := range f.repos {
		name := scrub.ScrubEvidence(r.Rel, 200)
		entries, err := e.listConfig(ctx, r.dirs())
		if err != nil {
			// git's own message can quote the file, so it isn't passed on.
			return fmt.Errorf("%w: the git configuration of %s can't be read. `git --no-pager config --list --name-only`, run in it, says why. Run no other git command there, and don't paste what it prints anywhere: it can show a login. If it finds nothing wrong, check that git is on niwa's PATH and try again", ErrStoredLogin, name)
		}
		for _, en := range entries {
			if en.Scope != "command" && storesLogin(en.Key, en.Value) {
				key := scrub.ScrubEvidence(upToLastAt.ReplaceAllString(canonicalKey(en.Key), "://"), 200)
				return fmt.Errorf("%w: the git configuration of %s holds a login under %q (a user name alone in an https:// address counts too, since a token looks the same there). If it comes from your workspace configuration or a setup script, take it out there, or the next session's clone has it again. If the instance is still there, take it out of the clone too: `git --no-pager config --list --show-origin --name-only`, run in it, names the file. It prints keys whole, a login in one included, so don't paste what it prints anywhere", ErrStoredLogin, name, key)
			}
		}
	}
	return nil
}

// storesLogin reports whether a git setting holds a login: an extra header, or
// an address with one, in the value or in the key. It asks that of every key,
// since git and its extensions store addresses under many. In the key a user
// name alone counts only under url.* and remote.*, where git keeps an address
// it uses: elsewhere it picks an account. Of a command only the addresses in
// it are judged.
func storesLogin(key, value string) bool {
	key = canonicalKey(key)
	section, rest, _ := strings.Cut(key, ".")
	switch section + "." + rest[strings.LastIndex(rest, ".")+1:] {
	case "http.extraheader":
		if value != "" {
			return true
		}
	case "http.proxy", "remote.proxy":
		if !strings.Contains(value, "://") {
			value = "http://" + value
		}
	}
	return hasLogin(value, false) || hasLogin(key, section != "url" && section != "remote")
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
