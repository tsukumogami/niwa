// Package release holds the per-item releases a person makes on a merged
// pull request, the removal records written when a removal lets a released
// item go, the one matcher both removal engines consult, and the check of a
// pull request proof against the forge.
//
// Both stores live in niwa's host store, under ~/.niwa/w-<key>/, never inside
// an instance: the instance's own agent can write anything inside the
// instance, so a release counts only because of where it is. A release file
// the reader can't read as niwa's own (a symlink, another owner, a wider
// mode, an oversized or malformed file, or one bound to another instance or
// an earlier instance of the same name) reads as no release, so every doubt
// keeps the work.
//
// It is a leaf package: it imports only internal/hostdir and
// internal/remoteurl, so the unpushed-work scan, the removal rule and the CLI
// can all use it.
package release

import (
	"context"
	"path"
	"strings"
	"time"
)

// Request is what release add asks an Authorizer about, before the forge is
// asked anything: the item, the commit it would be pinned to, the proof as
// the caller gave it, whether the caller acknowledged a proof niwa can't
// check, and who is making the release.
type Request struct {
	Item       Item
	Commit     string
	Proof      string
	Unchecked  bool
	ReleasedBy Attribution
}

// Authorizer decides whether a release may be made. A non-nil error refuses
// it, and nothing is checked or written.
type Authorizer func(ctx context.Context, req Request) error

// AllowAll is the default Authorizer: every caller may release.
func AllowAll(context.Context, Request) error { return nil }

// Kind is what an item is: a local branch, or a worktree's detached HEAD.
type Kind string

const (
	KindBranch   Kind = "branch"
	KindDetached Kind = "detached"
)

// Item names one releasable thing in one instance.
type Item struct {
	// Repo is the repository's path inside the instance, slash-separated
	// (the clone's path, for a linked worktree too).
	Repo string
	Kind Kind
	// Name is the branch's short name, or for a detached HEAD the worktree's
	// path inside the instance.
	Name string
}

// Attribution is who made a release, in the actor-attribution form niwa uses
// for facts that loosen removal. Until niwa can place a caller, Kind is
// "unknown" with the evidence niwa has.
type Attribution struct {
	Kind     string   `json:"kind"`
	Session  string   `json:"session,omitempty"`
	Evidence []string `json:"evidence"`
}

// The attribution kinds.
const (
	AttributionPerson  = "person"
	AttributionAgent   = "agent"
	AttributionUnknown = "unknown"
)

// Release is one item released on a proof, pinned to the commit the item
// pointed at when the release was made.
type Release struct {
	Item   Item
	Commit string
	// Proof is the pull request URL, as niwa resolved it.
	Proof string
	// APIBase is set only when NIWA_GITHUB_API_URL overrode the default API
	// base, so a check made against another server shows afterwards.
	APIBase string
	// Checked is true when the forge confirmed the proof; Cause says why it
	// couldn't, when it isn't.
	Checked     bool
	Cause       string
	ReleasedBy  Attribution
	NiwaVersion string
	ReleasedAt  time.Time
}

// Set is the releases one instance holds, as the store read them.
type Set struct {
	releases []Release
}

// NewSet is a set holding rs. The reader builds sets; tests and callers that
// already hold releases use this.
func NewSet(rs ...Release) Set {
	return Set{releases: append([]Release(nil), rs...)}
}

// Applies returns the release for item in repo when one exists and was
// pinned to oid, the item's commit now. A release made for another commit
// doesn't apply: new work on a released branch is judged again.
func (s Set) Applies(repo string, it Item, oid string) (Release, bool) {
	repo = path.Clean(strings.ReplaceAll(repo, "\\", "/"))
	for _, r := range s.releases {
		if r.Item.Repo == repo && r.Item.Kind == it.Kind && r.Item.Name == it.Name && r.Commit == oid && oid != "" {
			return r, true
		}
	}
	return Release{}, false
}

// All returns every release in the set.
func (s Set) All() []Release {
	return append([]Release(nil), s.releases...)
}

// Len is the number of releases in the set.
func (s Set) Len() int { return len(s.releases) }

// IsCommitID reports whether s is a full 40-hex commit id, the only form a
// release is pinned to.
func IsCommitID(s string) bool {
	if len(s) != 40 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
