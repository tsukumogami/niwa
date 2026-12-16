package release

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/remoteurl"
)

// The words for a proof the forge contradicts. --unchecked never overrides
// any of them.
const (
	ReasonNotMerged       = "release-not-merged"
	ReasonWrongBase       = "release-wrong-base"
	ReasonOtherRepository = "release-other-repository"
	ReasonCommitNotInPR   = "release-commit-not-in-pr"
)

// CallTimeout bounds each forge call the check makes. A package variable so
// tests can shorten it.
var CallTimeout = 20 * time.Second

// RepoInfo is what the check reads of a repository.
type RepoInfo struct {
	DefaultBranch string
	Fork          bool
	// Parent is the fork parent's "owner/repo", empty for a non-fork.
	Parent string
}

// PullInfo is what the check reads of a pull request.
type PullInfo struct {
	Merged      bool
	BaseRef     string
	BaseSHA     string
	BaseRepo    string // "owner/repo"
	BaseDefault string // the base repository's default branch
	HeadSHA     string
}

// Forge is the part of a forge the check calls. Each call returns a
// *StatusError when the forge answered with a non-2xx status, so the check
// can tell 401, 403, 404 and 422 apart; any other error is a forge error.
type Forge interface {
	Repo(ctx context.Context, owner, repo string) (RepoInfo, error)
	Pull(ctx context.Context, owner, repo string, n int) (PullInfo, error)
	// Compare returns the forge's status of head against base: identical,
	// ahead, behind or diverged.
	Compare(ctx context.Context, owner, repo, base, head string) (string, error)
}

// StatusError is a forge answer with a non-2xx status.
type StatusError struct {
	Code int
	Err  error
}

func (e *StatusError) Error() string {
	if e.Err != nil {
		return e.Err.Error()
	}
	return fmt.Sprintf("the forge answered status %d", e.Code)
}

func (e *StatusError) Unwrap() error { return e.Err }

// ErrProofInvalid is a proof that is neither an https URL niwa takes nor a
// bare pull request number.
var ErrProofInvalid = errors.New("the proof isn't a pull request URL or number")

// Proof is a parsed --pr value.
type Proof struct {
	// URL is the proof as niwa records it: the canonical pull request URL on
	// github.com, or the https URL as given for another forge.
	URL string
	// GitHub is set when the proof names a pull request on github.com;
	// Owner, Repo and Number then name it.
	GitHub bool
	Owner  string
	Repo   string
	Number int
}

// ParseProof parses a --pr value. A bare decimal number is a pull request in
// the repository cloneOwner/cloneRepo names; it has none when the clone URL
// isn't on github.com (cloneOwner empty), and the proof then isn't GitHub. An
// https URL is taken only with no userinfo, query, fragment, percent-escape,
// backslash, control character or dot or empty path segment. One on
// github.com must be exactly /<owner>/<repo>/pull/<n>; one on any other host
// is a proof niwa can't read. Anything else is ErrProofInvalid.
func ParseProof(raw, cloneOwner, cloneRepo string) (Proof, error) {
	if n, ok := prNumber(raw); ok {
		if cloneOwner == "" {
			return Proof{URL: raw}, nil
		}
		return Proof{
			URL:    fmt.Sprintf("https://github.com/%s/%s/pull/%d", cloneOwner, cloneRepo, n),
			GitHub: true, Owner: cloneOwner, Repo: cloneRepo, Number: n,
		}, nil
	}
	rest, ok := strings.CutPrefix(raw, "https://")
	if !ok || rest == "" || !printable(raw) || strings.ContainsAny(raw, "%?#\\ @") {
		return Proof{}, ErrProofInvalid
	}
	host, p, _ := strings.Cut(rest, "/")
	if host == "" || strings.Contains(host, ":") && !validPort(host) {
		return Proof{}, ErrProofInvalid
	}
	segs := strings.Split(strings.TrimSuffix(p, "/"), "/")
	for _, s := range segs {
		if s == "" || s == "." || s == ".." {
			return Proof{}, ErrProofInvalid
		}
	}
	if strings.ToLower(host) != "github.com" {
		return Proof{URL: raw}, nil
	}
	if len(segs) != 4 || segs[2] != "pull" {
		return Proof{}, ErrProofInvalid
	}
	n, ok := prNumber(segs[3])
	if !ok {
		return Proof{}, ErrProofInvalid
	}
	return Proof{
		URL:    fmt.Sprintf("https://github.com/%s/%s/pull/%d", segs[0], segs[1], n),
		GitHub: true, Owner: segs[0], Repo: segs[1], Number: n,
	}, nil
}

func validPort(hostport string) bool {
	_, port, ok := strings.Cut(hostport, ":")
	if !ok || port == "" {
		return false
	}
	_, err := strconv.ParseUint(port, 10, 16)
	return err == nil
}

// prNumber reads a pull request number: 1 to 9 decimal digits, above zero.
func prNumber(s string) (int, bool) {
	if s == "" || len(s) > 9 {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

// Verdict is the outcome of a proof check. Exactly one of these holds: the
// proof passed (Contradiction and Cause empty), the forge contradicted it
// (Contradiction is one of the Reason words), or niwa couldn't check it
// (Cause is one of the Cause words). Proof is the proof as recorded.
type Verdict struct {
	Proof         string
	Contradiction string
	Cause         string
	// Detail says what the check found, for the refusal's text. It quotes
	// only forge metadata and niwa's own words.
	Detail string
}

// Passed reports whether the forge confirmed the proof.
func (v Verdict) Passed() bool { return v.Contradiction == "" && v.Cause == "" }

// Verify checks that the pull request proof names is merged into the
// default branch of the repository clone names (or of its fork parent) and
// that commit is one of its commits: an ancestor of, or equal to, its last
// head commit and not already in its base. It makes at most four calls,
// each bounded by CallTimeout, in this order: the pull request read, the
// repository read (only when the pull request's base repository isn't the
// clone's own), and two compare calls. The returned error is only for a
// proof or commit niwa won't send (ErrProofInvalid, a commit that isn't a
// full id); every forge outcome is in the verdict.
func Verify(ctx context.Context, f Forge, clone, proof, commit string) (Verdict, error) {
	if !IsCommitID(commit) {
		return Verdict{}, fmt.Errorf("commit %q isn't a full commit id", commit)
	}
	var cloneOwner, cloneRepo string
	if u, err := remoteurl.Parse(clone, false); err == nil {
		cloneOwner, cloneRepo, _ = u.OwnerRepo()
	}
	p, err := ParseProof(proof, cloneOwner, cloneRepo)
	if err != nil {
		return Verdict{}, err
	}
	v := Verdict{Proof: p.URL}
	if cloneOwner == "" {
		v.Cause, v.Detail = CauseNotGitHub, "the repository's clone URL isn't on github.com"
		return v, nil
	}
	if !p.GitHub {
		v.Cause, v.Detail = CauseNotGitHub, "the pull request isn't on github.com"
		return v, nil
	}

	pr, err := callPull(ctx, f, p.Owner, p.Repo, p.Number)
	if err != nil {
		v.Cause, v.Detail = readCause(err), fmt.Sprintf("reading pull request %s failed: %s", p.URL, oneLine(err))
		return v, nil
	}
	if !pr.Merged {
		v.Contradiction, v.Detail = ReasonNotMerged, fmt.Sprintf("pull request %s isn't merged", p.URL)
		return v, nil
	}

	// The base repository must be the clone's own or, when the clone's is
	// a fork, its parent. The pull request read already carries the base
	// repository's default branch; the repository read is needed only to
	// learn the clone repository's fork parent.
	clonePath := cloneOwner + "/" + cloneRepo
	if !strings.EqualFold(pr.BaseRepo, clonePath) {
		info, err := callRepo(ctx, f, cloneOwner, cloneRepo)
		if err != nil {
			v.Cause, v.Detail = readCause(err), fmt.Sprintf("reading repository %s failed: %s", clonePath, oneLine(err))
			return v, nil
		}
		if !info.Fork || !strings.EqualFold(info.Parent, pr.BaseRepo) {
			v.Contradiction, v.Detail = ReasonOtherRepository, fmt.Sprintf("pull request %s was merged into %s, which is neither %s nor its fork parent", p.URL, pr.BaseRepo, clonePath)
			return v, nil
		}
	}
	if pr.BaseRef != pr.BaseDefault {
		v.Contradiction, v.Detail = ReasonWrongBase, fmt.Sprintf("pull request %s was merged into %s, not the default branch %s", p.URL, pr.BaseRef, pr.BaseDefault)
		return v, nil
	}
	baseOwner, baseRepo, ok := strings.Cut(pr.BaseRepo, "/")
	if !ok || !IsCommitID(pr.HeadSHA) || !IsCommitID(pr.BaseSHA) {
		v.Cause, v.Detail = CauseForgeError, fmt.Sprintf("the forge's answer for pull request %s names no usable base repository or commits", p.URL)
		return v, nil
	}

	// Call 3: the item is an ancestor of, or equal to, the last head.
	st, err := callCompare(ctx, f, baseOwner, baseRepo, commit, pr.HeadSHA)
	if err != nil {
		if unknownCommit(err) {
			v.Contradiction, v.Detail = ReasonCommitNotInPR, fmt.Sprintf("the forge doesn't know commit %s, so it isn't one of pull request %s's commits", commit, p.URL)
			return v, nil
		}
		v.Cause, v.Detail = readCause(err), fmt.Sprintf("comparing commit %s with pull request %s's head failed: %s", commit, p.URL, oneLine(err))
		return v, nil
	}
	if st != "identical" && st != "ahead" {
		v.Contradiction, v.Detail = ReasonCommitNotInPR, fmt.Sprintf("commit %s isn't in the history of pull request %s's last head", commit, p.URL)
		return v, nil
	}

	// Call 4: the item isn't already in the base, where it would be
	// nobody's pull request commit.
	st, err = callCompare(ctx, f, baseOwner, baseRepo, pr.BaseSHA, commit)
	if err != nil {
		if unknownCommit(err) {
			v.Contradiction, v.Detail = ReasonCommitNotInPR, fmt.Sprintf("the forge doesn't know commit %s, so it isn't one of pull request %s's commits", commit, p.URL)
			return v, nil
		}
		v.Cause, v.Detail = readCause(err), fmt.Sprintf("comparing pull request %s's base with commit %s failed: %s", p.URL, commit, oneLine(err))
		return v, nil
	}
	if st == "behind" || st == "identical" {
		v.Contradiction, v.Detail = ReasonCommitNotInPR, fmt.Sprintf("commit %s was already in pull request %s's base", commit, p.URL)
		return v, nil
	}
	return v, nil
}

func callPull(ctx context.Context, f Forge, owner, repo string, n int) (PullInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, CallTimeout)
	defer cancel()
	return f.Pull(ctx, owner, repo, n)
}

func callRepo(ctx context.Context, f Forge, owner, repo string) (RepoInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, CallTimeout)
	defer cancel()
	return f.Repo(ctx, owner, repo)
}

func callCompare(ctx context.Context, f Forge, owner, repo, base, head string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, CallTimeout)
	defer cancel()
	return f.Compare(ctx, owner, repo, base, head)
}

// readCause is the cause for a failed repository or pull request read: 401
// and 403 are access-denied, 404 not-found, anything else forge-error.
func readCause(err error) string {
	var se *StatusError
	if errors.As(err, &se) {
		switch se.Code {
		case 401, 403:
			return CauseAccessDenied
		case 404:
			return CauseNotFound
		}
	}
	return CauseForgeError
}

// unknownCommit reports whether a compare call failed because the forge
// doesn't know one of its commits: a 404 or a 422.
func unknownCommit(err error) bool {
	var se *StatusError
	return errors.As(err, &se) && (se.Code == 404 || se.Code == 422)
}

func oneLine(err error) string {
	s := err.Error()
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	return s
}
