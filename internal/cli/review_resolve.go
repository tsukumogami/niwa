package cli

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// reviewMatch is one staged review a name resolved to: the workspace it is
// staged in and its record.
type reviewMatch struct {
	Root   string
	Record watch.StagedRecord
}

// reviewNameRefusal refuses a review name that matches no review, or more
// than one. It exits 2, before anything else is read or done, and under
// --json its reason is the document's.
type reviewNameRefusal struct {
	reason string
	// detail is the refusal's text after the name, for a command that words
	// the refusal its own way (niwa retask, which exits 1).
	detail string
	err    error
}

func (e *reviewNameRefusal) Error() string { return e.err.Error() }

// Unwrap hands Execute the exit code 2.
func (e *reviewNameRefusal) Unwrap() error { return &exitCodeError{code: 2, err: e.err} }

// RefusalReason is the word emitRefusalIfJSON puts in the document.
func (e *reviewNameRefusal) RefusalReason() string { return e.reason }

// resolveReview finds the one staged review name names in the workspaces at
// roots. A name matches a review by its handle, its Claude Code session id or
// its short id, read from the staged records only; a document session's
// record is never a match. found is false, with no error, when nothing
// matches, so a caller with another lookup can go on to it. A name that
// matches more than one review, in one workspace or several, is refused with
// ambiguous-target, naming each candidate with its workspace. An empty name,
// or one that starts with '-', is a usage error.
//
// Nothing is locked or written, and no network or koto call is made.
func resolveReview(roots []string, verb, name string) (m reviewMatch, found bool, err error) {
	return resolveStaged(roots, verb, name, sessionlist.StagedReviewRecords)
}

// resolveStaged is resolveReview over the records staged gives for each
// workspace: niwa watch discard also takes a document session by its name.
func resolveStaged(roots []string, verb, name string, staged func(root string) []watch.StagedRecord) (m reviewMatch, found bool, err error) {
	if name == "" {
		return reviewMatch{}, false, &usageRefusal{err: usageError("niwa: error: %s needs a handle, session id or short id", verb)}
	}
	if strings.HasPrefix(name, "-") {
		return reviewMatch{}, false, &usageRefusal{err: usageError("niwa: error: cannot %s %q: a name can't start with '-'", verb, name)}
	}
	var matches []reviewMatch
	seen := map[string]bool{}
	for _, root := range roots {
		root = filepath.Clean(root)
		if root == "" || seen[root] {
			continue
		}
		seen[root] = true
		for _, rec := range staged(root) {
			if reviewNamed(rec, name) {
				matches = append(matches, reviewMatch{Root: root, Record: rec})
			}
		}
	}
	switch len(matches) {
	case 0:
		return reviewMatch{}, false, nil
	case 1:
		return matches[0], true, nil
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].Root != matches[j].Root {
			return matches[i].Root < matches[j].Root
		}
		return matches[i].Record.Handle < matches[j].Record.Handle
	})
	var names []string
	for _, c := range matches {
		names = append(names, reviewCandidateLine(c))
	}
	detail := fmt.Sprintf("it names %d reviews: %s; name one by its session id, or run this with --workspace where the command takes it",
		len(matches), strings.Join(names, "; "))
	return reviewMatch{}, false, &reviewNameRefusal{
		reason: retaskAmbiguousTarget,
		detail: detail,
		err:    fmt.Errorf("niwa: error: cannot %s %q: %s", verb, name, detail),
	}
}

// unknownReviewRefusal refuses a name resolveReview found no review for.
func unknownReviewRefusal(verb, name string) error {
	return unknownStagedRefusal(verb, name, "review")
}

// unknownStagedRefusal refuses a name no staged session of the kinds looked
// among has.
func unknownStagedRefusal(verb, name, kinds string) error {
	return &reviewNameRefusal{
		reason: retaskUnknownTarget,
		err:    fmt.Errorf("niwa: error: cannot %s %q: no %s niwa watch staged in a registered workspace has this handle, session id or short id", verb, name, kinds),
	}
}

// reviewNamed reports whether name is rec's handle, session id or short id.
func reviewNamed(rec watch.StagedRecord, name string) bool {
	switch {
	case rec.Handle == name:
		return true
	case workspace.ValidSessionID(name) && rec.SessionID == name:
		return true
	case watch.IsSafeHandle(rec.ShortID) && rec.ShortID == name:
		return true
	}
	return false
}

// reviewCandidateLine names one candidate of an ambiguous name: its handle,
// its request when the record holds one, and its workspace, each cleaned.
func reviewCandidateLine(c reviewMatch) string {
	handle, _ := clidoc.Clean(c.Record.Handle)
	root, _ := clidoc.Clean(c.Root)
	line := handle
	if watch.ValidGitHubOwner(c.Record.Owner) && watch.ValidGitHubRepo(c.Record.Repo) && c.Record.Number > 0 {
		line += fmt.Sprintf(" (%s/%s#%d)", c.Record.Owner, c.Record.Repo, c.Record.Number)
	} else if c.Record.IsDocument() {
		line += " (" + safeText(watch.RequestIdentity(c.Record)) + ")"
	}
	return line + " in the workspace at " + root
}

// registeredReviewRoots is the canonical root of every registered workspace
// whose root probes ok, the workspaces a review name is looked up in. A
// registry that can't be read gives none.
func registeredReviewRoots() []string {
	gc, err := enginebase.LoadRegistry()
	if err != nil {
		return nil
	}
	var roots []string
	for _, g := range enginebase.GroupRegistryRoots(gc) {
		if sessionlist.ProbeWorkspaceRoot(g.Root) == clidoc.RowOK {
			roots = append(roots, g.Root)
		}
	}
	return roots
}

// reviewCandidate is the session candidate of a staged review, for the
// readers niwa sessions <target> shares with dispatched sessions (the
// transcript's activity and last message). The instance path is the
// workspace root joined with the record's instance's name, never the
// record's own path, and only when that name is one path element directly
// under the root; otherwise the candidate has no instance and no transcript
// is read.
func reviewCandidate(m reviewMatch) sessionlist.Candidate {
	rec := m.Record
	c := sessionlist.Candidate{
		WorkspaceRoot: m.Root,
		Agent:         string(sessionlist.ObservedAgent),
		SessionName:   rec.Handle,
	}
	if workspace.ValidSessionID(rec.SessionID) {
		c.SessionID = rec.SessionID
	}
	if watch.IsSafeHandle(rec.ShortID) {
		c.ShortID = rec.ShortID
	}
	if rec.InstancePath != "" && filepath.IsAbs(rec.InstancePath) {
		inst := filepath.Clean(rec.InstancePath)
		if filepath.Dir(inst) == filepath.Clean(m.Root) && enginebase.ValidInstanceName(filepath.Base(inst)) {
			c.InstanceName = filepath.Base(inst)
			c.InstancePath = filepath.Join(m.Root, c.InstanceName)
		}
	}
	return c
}
