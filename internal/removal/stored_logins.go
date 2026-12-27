package removal

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/scrub"
)

// StoredLoginsTimeout bounds CheckStoredLogins over one instance. A variable so
// a test can shorten it.
var StoredLoginsTimeout = time.Minute

// ErrStoredLogin is CheckStoredLogins's refusal: a repository's git
// configuration holds a login, or can't be read.
var ErrStoredLogin = errors.New("the check for stored logins refuses the instance")

// ErrReviewFiles is the ErrStoredLogin of a review whose pull request's files
// couldn't all be searched, while the rest of the instance holds no login. It
// says nothing about the next review.
var ErrReviewFiles = fmt.Errorf("%w", ErrStoredLogin)

// ErrNoRepository is the ErrStoredLogin of an instance without any repository.
// Whether that is right is for the caller to say, who knows niwa's records of
// what belongs there.
var ErrNoRepository = fmt.Errorf("%w: no git repository was found in the instance", ErrStoredLogin)

// errLoginFound is the ErrStoredLogin over a login that is there.
var errLoginFound = fmt.Errorf("%w", ErrStoredLogin)

var (
	// addressUser is the user part of an address: its scheme, the slashes, then
	// the part. git takes more slashes than two and still sends the login.
	addressUser = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*):(/{2,})([^/?#]+)@`)
	// upToLastAt is what is cut out of a key before it is shown.
	upToLastAt = regexp.MustCompile(`(?s)://.*@`)
)

// CheckStoredLogins refuses an instance where the git configuration of a
// repository stores a login: every file git reads for a clone, a linked
// worktree or a submodule, included files too, but not the person's own global
// configuration or the host's. What can't be read is refused as well. The error
// names the repository and the key, never a value, and a login in the key is
// cut out. An instance without any repository gives ErrNoRepository.
//
// reviewClone is the pull request's clone in a review instance, relative to the
// instance, or "" in any other. Among its files, a directory that only has the
// structure of a git directory is left out; anything named .git is judged there
// too, at any depth, with its submodules and linked worktrees. Those files are
// read once the clone's own .git and every other repository are judged, and
// when they can't all be read the refusal is an ErrReviewFiles.
func CheckStoredLogins(ctx context.Context, instance, reviewClone, home, pathEnv string) error {
	limited, cancel := context.WithTimeout(ctx, StoredLoginsTimeout)
	defer cancel()
	return checkStoredLogins(ctx, limited, instance, reviewClone, home, pathEnv)
}

// checkStoredLogins is CheckStoredLogins under ctx, which is caller with the
// limit. It is a function of its own so that a test can pass a context that
// ends between two reads.
func checkStoredLogins(caller, ctx context.Context, instance, reviewClone, home, pathEnv string) error {
	root := canonical(instance)
	dirs := filterPATH(pathEnv, root)
	e := &Env{Root: root, Home: home, PATH: strings.Join(dirs, ":"), Git: lookIn(dirs, "git", root)}
	if reviewClone == "" {
		f := walkLogins(ctx, root)
		if err := e.judgeLogins(caller, ctx, f, 0); err != nil {
			return err
		}
		return foundNone(f)
	}

	// The pull request's files come last, so nothing among them keeps the rest
	// from being judged.
	w := walkReview(ctx, root, reviewClone)
	if err := e.judgeLogins(caller, ctx, *w.f, 0); err != nil {
		return err
	}
	judged := len(w.f.repos)
	unmatched := w.walkCloneFiles()
	unread := append(slices.Clone(w.f.keeps), w.f.errs...)
	if ctx.Err() == nil && len(unread) == 0 {
		// A worktree of a repository judged above still has no work tree: that
		// is the repository's, not the files'.
		for _, a := range unmatched {
			w.unreachedAdmin(a)
		}
		w.nameRepos()
		if err := unreadLogin(*w.f); err != nil {
			return err
		}
	}
	// Everything the walk found is judged even when it missed something: a
	// login that is found counts for more than what can't be read.
	w.f.keeps, w.f.errs = nil, nil
	err := e.judgeLogins(caller, ctx, *w.f, judged)
	switch {
	case caller.Err() != nil:
		return checkUnfinished(caller)
	case errors.Is(err, errLoginFound):
		return err
	case ctx.Err() != nil:
		return fmt.Errorf("%w: the check didn't finish within %s, and the files of the pull request's clone weren't all searched. %s", ErrReviewFiles, StoredLoginsTimeout, restHoldsNoLogin)
	case len(unread) > 0:
		return fmt.Errorf("%w: something among the files of the pull request's clone can't be read (%s), so niwa can't tell whether a login is stored there. %s", ErrReviewFiles, scrub.ScrubEvidence(unread[0].Evidence, 300), restHoldsNoLogin)
	case err != nil:
		return reviewFilesError{err}
	}
	return foundNone(*w.f)
}

// foundNone is ErrNoRepository when the walk found no repository.
func foundNone(f found) error {
	if len(f.repos) == 0 {
		return ErrNoRepository
	}
	return nil
}

// reviewFilesError is err, over a repository among the pull request's files, as
// an ErrReviewFiles.
type reviewFilesError struct{ error }

func (e reviewFilesError) Unwrap() []error { return []error{e.error, ErrReviewFiles} }

// restHoldsNoLogin is what a refusal over the pull request's files says of
// everything else, and of what comes next.
const restHoldsNoLogin = "The rest of the instance was checked and stores no login. A new commit whose files can all be checked can be reviewed"

// unreadLogin refuses what the walk couldn't read, nil when it read all.
func unreadLogin(f found) error {
	unread := append(slices.Clone(f.keeps), f.errs...)
	if len(unread) == 0 {
		return nil
	}
	return fmt.Errorf("%w: a git configuration can't be read (%s). The configuration itself may be fine: a worktree or git directory outside the instance, one on another filesystem or a folder niwa can't open gives this too. Put right or remove what is named, and take it out of your workspace configuration or setup script if it comes from there", ErrStoredLogin, scrub.ScrubEvidence(unread[0].Evidence, 300))
}

// judgeLogins refuses what the walk couldn't read, and then the repositories
// from the one numbered first on: over the first that holds a login, or else
// over the first whose configuration can't be read.
func (e *Env) judgeLogins(caller, ctx context.Context, f found, first int) error {
	if ctx.Err() != nil {
		return checkUnfinished(caller)
	}
	if err := unreadLogin(f); err != nil {
		return err
	}
	var unread error
	for _, r := range f.repos[first:] {
		if ctx.Err() != nil {
			break
		}
		err := e.judgeLogin(caller, ctx, r)
		if errors.Is(err, errLoginFound) {
			return err
		}
		if unread == nil {
			unread = err
		}
	}
	// Asked once more after the last repository, so that a loop left early can
	// never mean that no login is stored. It also refuses when the time ran
	// out right after the last one, which is the simple and safe answer.
	if unread == nil && ctx.Err() != nil {
		return checkUnfinished(caller)
	}
	return unread
}

// judgeLogin refuses one repository.
func (e *Env) judgeLogin(caller, ctx context.Context, r foundRepo) error {
	name := scrub.ScrubEvidence(r.Rel, 200)
	entries, slow, err := e.listConfigTimed(ctx, r.dirs())
	switch {
	case err != nil && ctx.Err() != nil:
		return checkUnfinished(caller)
	case err != nil && slow:
		return fmt.Errorf("%w: reading the git configuration of %s took longer than %s. A file it includes may be on a slow disk, or may be no ordinary file: look at the `include` and `includeIf` entries in its configuration file, and take out or replace the one that can't be read", ErrStoredLogin, name, configReadTimeout)
	case err != nil:
		// git's own message can quote the file, so it isn't passed on.
		return fmt.Errorf("%w: the git configuration of %s can't be read. `git --no-pager config --list --name-only`, run in it, says why. Run no other git command there, and don't paste what it prints anywhere: it can show a login. If it finds nothing wrong, check that git is on niwa's PATH and try again", ErrStoredLogin, name)
	}
	for _, en := range entries {
		if en.Scope != "command" && storesLogin(en.Key, en.Value) {
			key := scrub.ScrubEvidence(upToLastAt.ReplaceAllString(canonicalKey(en.Key), "://"), 200)
			return fmt.Errorf("%w: the git configuration of %s holds a login under %q (a user name alone in an https:// address counts too, since a token looks the same there). If it comes from your workspace configuration or a setup script, take it out there, or the next session's clone has it again. If the instance is still there, take it out of the clone too: `git --no-pager config --list --show-origin --name-only`, run in it, names the file. That command prints keys whole, a login in one included, so don't paste what it prints anywhere. Run no other git command there", errLoginFound, name, key)
		}
	}
	// git lists what else it has and reports success when it doesn't use the
	// repository, so only an entry of the repository's own shows that its
	// configuration was read. A clone always has one.
	if !slices.ContainsFunc(entries, func(en configEntry) bool { return en.Scope == "local" }) {
		return fmt.Errorf("%w: the git configuration of %s can't be read: git took no setting from it. The configuration file or the HEAD file beside it may be missing or empty, or a newer git may have made the repository. `git --no-pager config --list --name-only`, run in it, may print a warning that says why. Run no other git command there, and don't paste what it prints anywhere: it can show a login", ErrStoredLogin, name)
	}
	return nil
}

// checkUnfinished is the refusal of a check that ended before it had read
// everything: over its limit, or stopped with the caller's context.
func checkUnfinished(caller context.Context) error {
	if caller.Err() != nil {
		return fmt.Errorf("%w: the check was stopped before it had read every git configuration in the instance", ErrStoredLogin)
	}
	return fmt.Errorf("%w: the check didn't finish within %s, so not every git configuration in the instance was read. A busy machine or a slow disk can cause that", ErrStoredLogin, StoredLoginsTimeout)
}

// listConfigTimed is listConfig, and whether a failed read ran out of its own
// time.
func (e *Env) listConfigTimed(ctx context.Context, r repoDirs) (entries []configEntry, slow bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, configReadTimeout)
	defer cancel()
	entries, err = e.listConfig(ctx, r)
	return entries, errors.Is(ctx.Err(), context.DeadlineExceeded), err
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
// for ssh, and with onlyPassword, it takes a password. After file:/// comes a
// path, which has no user part.
func hasLogin(s string, onlyPassword bool) bool {
	for _, m := range addressUser.FindAllStringSubmatch(s, -1) {
		scheme, slashes, user := strings.ToLower(m[1]), m[2], m[3]
		if scheme == "file" && len(slashes) > 2 {
			continue
		}
		if strings.Contains(user, ":") || !onlyPassword && !strings.Contains(scheme, "ssh") {
			return true
		}
	}
	return false
}
