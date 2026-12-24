package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// usageRefusal is a wrong command line that a command taking --json reports
// with the reason usage. It wraps the usageError that decides the human line
// and the exit code, 2, of a command whose usage errors exit 2 (stop, cleanup,
// sessions, workspace list and workspace check). Unwrap hands that error to
// cli.Execute unchanged. Retask and resume, whose usage errors exit 1, use
// commandLineError instead.
type usageRefusal struct {
	err error
}

func (e *usageRefusal) Error() string { return e.err.Error() }

func (e *usageRefusal) Unwrap() error { return e.err }

// RefusalReason is the word emitRefusalIfJSON puts in the document.
func (e *usageRefusal) RefusalReason() string { return clidoc.ReasonUsage }

// workspaceUnknownError refuses a --workspace value that names no registered
// workspace, or whose root isn't usable. Value is the flag as given.
type workspaceUnknownError struct {
	Value  string
	Detail string
}

func (e *workspaceUnknownError) Error() string {
	return fmt.Sprintf("niwa: error: workspace %q: %s", e.Value, e.Detail)
}

// RefusalReason is the word emitRefusalIfJSON puts in the document.
func (e *workspaceUnknownError) RefusalReason() string { return clidoc.ReasonWorkspaceUnknown }

func workspaceUnknown(value, format string, args ...any) error {
	return &workspaceUnknownError{Value: value, Detail: fmt.Sprintf(format, args...)}
}

// sessionCandidate is one session in a workspace as the session target
// resolver sees it: its session record and its launch record joined, either
// of which may be missing. The identity fields take the session record's
// value and fall back to the launch record's.
type sessionCandidate struct {
	SessionID   string
	DispatchID  string
	SessionName string
	// ShortID is the handle the session record holds for the session, the
	// string the agent's own verbs accept. A session with no session record
	// has none.
	ShortID      string
	InstanceName string
	// InstancePath is the canonical workspace root joined with InstanceName.
	// It is never copied from a record, and it is empty when InstanceName
	// isn't a single path element.
	InstancePath string
	// WorkspaceRoot is the canonical workspace root.
	WorkspaceRoot string
	Agent         string

	// Mapping is the session record, nil when there is none.
	Mapping *workspace.SessionMapping
	// Launch is the launch record, nil when there is none. For the candidate
	// resolveSessionTarget returns, it has been read a second time, strictly
	// (ReadLaunchRecordChecked).
	Launch *workspace.LaunchRecord

	// transcripts holds the transcript reads the observer keeps between
	// passes. Only observerBringBackFacts sets it; nil, as everywhere else,
	// reads the file each time.
	transcripts *transcriptMemory
}

// resolveSessionTarget finds the one session arg names in the workspace at
// root, for verb. Its candidates are the session records
// (workspace.ReadSessionStore) joined to the launch records
// (workspace.ListLaunchRecords) by session id, then by dispatch id, so a
// session with only one of the two records is a candidate too.
//
// It matches the six identifiers resolveLaunchRecord matches, exactly and in
// the same order: the instance name, the full instance path (an absolute path
// whose parent is the root), the session id, the session name, the short id
// and the dispatch id. Unlike resolveLaunchRecord it doesn't stop at the first
// class that matches: when the argument names different sessions in two
// classes (one session's name is another's short id, say) it refuses with
// ambiguous-target, because the verbs that use it act without a person
// confirming the target. No match refuses with unknown-target. For cleanup and
// retire it refuses with state-unknown instead while a session record can't be
// read, since that one may be the target's.
//
// An empty argument, or one that starts with '-', is a usage error, refused
// before either store is read. A launch store that fails its checks, or a
// store that can't be read, refuses with invalid-record.
//
// A launch record that fails its file checks (ErrLaunchRecordUnchecked) is
// listed but never read, so it can't be matched by what it holds. It refuses
// with invalid-record, naming the record, whenever it may be the target's:
// when the argument is its dispatch id, when nothing else matches (as resume
// refuses, uncheckedRecordsRefusal), and when the session matched has a
// session record but no launch record that passes its checks, since the
// failing record may be the one that session record would join. No verb
// goes on from a session record alone while a launch record it may join is
// unsafe to read.
func resolveSessionTarget(root, verb, arg string) (sessionCandidate, error) {
	if arg == "" {
		return sessionCandidate{}, &usageRefusal{err: usageError("niwa: error: %s needs a target", verb)}
	}
	if strings.HasPrefix(arg, "-") {
		return sessionCandidate{}, &usageRefusal{err: usageError("niwa: error: cannot %s %q: a target can't start with '-'", verb, arg)}
	}

	var records []workspace.LaunchRecord
	var unchecked []uncheckedRecord
	switch err := workspace.CheckLaunchStore(root); {
	case err == nil:
		entries, err := workspace.ListLaunchRecords(root)
		if err != nil {
			return sessionCandidate{}, workerRefuse(verb, arg, retaskInvalidRecord, "reading the launch store %s: %v", workspace.LaunchDir(root), err)
		}
		for _, e := range entries {
			if e.Err == nil {
				records = append(records, e.Record)
			}
		}
		unchecked = uncheckedRecords(entries)
	case errors.Is(err, fs.ErrNotExist):
		// No launch store: sessions come from their session records alone.
	default:
		return sessionCandidate{}, workerRefuse(verb, arg, retaskInvalidRecord, "%v", err)
	}
	mappings, unread, err := workspace.ReadSessionStore(root)
	if err != nil {
		return sessionCandidate{}, workerRefuse(verb, arg, retaskInvalidRecord, "reading the session store: %v", err)
	}

	// A record that fails its file checks is never read, so the only thing
	// known about it is the dispatch id its file is named for. An argument
	// that is that id names the record, whatever else it matches. When the
	// listing read every record, the same word naming two sessions refused
	// as ambiguous; an unread record can't be listed among the matches, and
	// resolving to the other session would act on a target the caller may
	// not have meant.
	for _, b := range unchecked {
		if b.id == arg {
			return sessionCandidate{}, uncheckedRecordRefusal(verb, arg, b)
		}
	}

	canonRoot := workspace.CanonicalPath(root)
	candidates := joinSessionCandidates(canonRoot, mappings, records)
	matched := matchSessionCandidates(canonRoot, candidates, arg)
	switch len(matched) {
	case 0:
		if err := uncheckedRecordsRefusal(verb, arg, unchecked); err != nil {
			return sessionCandidate{}, err
		}
		if len(unread) > 0 && (verb == verbCleanup || verb == verbRetire) {
			return sessionCandidate{}, workerRefuse(verb, arg, retaskStateUnknown, "no session record or launch record niwa can read names it, and one it can't read may; %s", removal.ScrubEvidence(repairRecordStep(unread), unitEvidenceMax))
		}
		return sessionCandidate{}, workerRefuse(verb, arg, retaskUnknownTarget, "no session record or launch record names it")
	case 1:
	default:
		matches := make([]sessionCandidate, 0, len(matched))
		for _, i := range matched {
			matches = append(matches, candidates[i])
		}
		lines := ambiguousMatchLines(fmt.Sprintf("%d sessions match it:", len(matched)), matches)
		return sessionCandidate{}, workerRefuse(verb, arg, retaskAmbiguousTarget, "%s", lines)
	}

	c := candidates[matched[0]]
	if c.Launch == nil && len(unchecked) > 0 {
		// A session record joins its launch record by session id, then by
		// dispatch id. A record that failed its checks was never read, so
		// only its file name is known. When that is this session's dispatch
		// id, the session's launch record is that one, and the refusal names
		// it. Otherwise any of them may hold this session's id, so the
		// refusal names them all.
		for _, b := range unchecked {
			if b.id == c.DispatchID {
				return sessionCandidate{}, uncheckedRecordRefusal(verb, arg, b)
			}
		}
		return sessionCandidate{}, uncheckedRecordsRefusal(verb, arg, unchecked)
	}
	if c.Launch != nil {
		rec, err := workspace.ReadLaunchRecordChecked(root, c.Launch.DispatchID)
		if err != nil {
			return sessionCandidate{}, strictReadRefusal(verb, arg, c.Launch.DispatchID, err)
		}
		c.Launch = &rec
	}
	return c, nil
}

// unreadableValue stands in, in an ambiguous-target list, for a record value
// that fails its field's format check.
const unreadableValue = "(unreadable)"

// ambiguousMatchLines is the ambiguous-target detail: header, then one line
// per match naming its session id and instance name, and its dispatch id and
// session name when the records hold them. Each value is the one
// sessionIdentity passes, so a record value that fails clidoc.Clean or its
// field's format check shows as unreadableValue and is never quoted.
func ambiguousMatchLines(header string, matches []sessionCandidate) string {
	var b strings.Builder
	b.WriteString(header)
	for _, c := range matches {
		s := sessionIdentity(c)
		fmt.Fprintf(&b, "\n  session %s: instance %s", checkedValue(c.SessionID, s.SessionID), checkedValue(c.InstanceName, s.InstanceName))
		if c.DispatchID != "" {
			fmt.Fprintf(&b, ", dispatch %s", checkedValue(c.DispatchID, s.DispatchID))
		}
		if c.SessionName != "" {
			fmt.Fprintf(&b, ", session name %s", checkedValue(c.SessionName, s.SessionName))
		}
	}
	return b.String()
}

// checkedValue is checked when the raw value passed its check, "(none)" when
// there was no value, and unreadableValue otherwise.
func checkedValue(raw, checked string) string {
	switch {
	case checked != "":
		return checked
	case raw == "":
		return "(none)"
	}
	return unreadableValue
}

// joinSessionCandidates builds one candidate per session record, each joined
// to the first launch record not yet taken with the same session id, else the
// same dispatch id, and one more candidate for every launch record no session
// record took. canonRoot is the canonical workspace root.
func joinSessionCandidates(canonRoot string, mappings []workspace.SessionMapping, records []workspace.LaunchRecord) []sessionCandidate {
	taken := make([]bool, len(records))
	find := func(match func(workspace.LaunchRecord) bool) int {
		for i, r := range records {
			if !taken[i] && match(r) {
				return i
			}
		}
		return -1
	}

	var out []sessionCandidate
	for i := range mappings {
		m := mappings[i]
		j := -1
		if m.SessionID != "" {
			j = find(func(r workspace.LaunchRecord) bool { return r.SessionID == m.SessionID })
		}
		if j < 0 && m.DispatchID != "" {
			j = find(func(r workspace.LaunchRecord) bool { return r.DispatchID == m.DispatchID })
		}
		var rec *workspace.LaunchRecord
		if j >= 0 {
			taken[j] = true
			r := records[j]
			rec = &r
		}
		out = append(out, newSessionCandidate(canonRoot, &m, rec))
	}
	for i := range records {
		if !taken[i] {
			r := records[i]
			out = append(out, newSessionCandidate(canonRoot, nil, &r))
		}
	}
	return out
}

// newSessionCandidate fills a candidate's identity from its records, the
// session record's value first.
func newSessionCandidate(canonRoot string, m *workspace.SessionMapping, rec *workspace.LaunchRecord) sessionCandidate {
	c := sessionCandidate{WorkspaceRoot: canonRoot, Mapping: m, Launch: rec}
	if m != nil {
		c.SessionID = m.SessionID
		c.DispatchID = m.DispatchID
		c.SessionName = m.SessionName
		c.ShortID = m.Handle
		c.InstanceName = m.InstanceName
		c.Agent = m.Agent
	}
	if rec != nil {
		c.SessionID = firstNonEmpty(c.SessionID, rec.SessionID)
		c.DispatchID = firstNonEmpty(c.DispatchID, rec.DispatchID)
		c.SessionName = firstNonEmpty(c.SessionName, rec.SessionName)
		c.InstanceName = firstNonEmpty(c.InstanceName, rec.InstanceName)
		c.Agent = firstNonEmpty(c.Agent, rec.Agent)
	}
	if validInstanceName(c.InstanceName) {
		c.InstancePath = filepath.Join(canonRoot, c.InstanceName)
	}
	return c
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// matchSessionCandidates returns the indexes of every candidate arg names in
// any of the six identifier classes, each candidate once, in candidate order.
// arg must not be empty.
func matchSessionCandidates(canonRoot string, candidates []sessionCandidate, arg string) []int {
	// A full instance path names the instance only when its parent is the
	// workspace root, so a path inside an instance, or one outside the
	// workspace that ends in an instance's name, names nothing.
	pathName := ""
	if filepath.IsAbs(arg) {
		clean := filepath.Clean(arg)
		if workspace.CanonicalPath(filepath.Dir(clean)) == canonRoot {
			pathName = filepath.Base(clean)
		}
	}
	classes := []func(sessionCandidate) bool{
		func(c sessionCandidate) bool { return c.InstancePath != "" && c.InstanceName == arg },
		func(c sessionCandidate) bool {
			return c.InstancePath != "" && pathName != "" && c.InstanceName == pathName
		},
		func(c sessionCandidate) bool { return c.SessionID == arg },
		func(c sessionCandidate) bool { return c.SessionName == arg },
		func(c sessionCandidate) bool { return c.ShortID == arg },
		func(c sessionCandidate) bool { return c.DispatchID == arg },
	}
	var matched []int
	for i, c := range candidates {
		for _, match := range classes {
			if match(c) {
				matched = append(matched, i)
				break
			}
		}
	}
	return matched
}

// sessionWorkspaceRoot is the root of the workspace a session command (stop,
// cleanup) works in: the root its --workspace flag, named flag, gives when
// wsSet, or with no flag the root of the workspace the working directory is
// in. A working directory outside any workspace refuses not-in-workspace, the
// word workspace check gives such a folder; verb and flag name the command
// and the flag in its detail.
func sessionWorkspaceRoot(verb, flag string, wsSet bool, wsValue string) (string, error) {
	if wsSet {
		return resolveWorkspaceFlag(wsValue)
	}
	cwd, err := resolvedCwd()
	if err != nil {
		return "", fmt.Errorf("niwa: error: %w", err)
	}
	class, err := workspace.ClassifyCwd(cwd)
	if err != nil {
		return "", fmt.Errorf("niwa: error: classifying working directory: %w", err)
	}
	if class.WorkspaceRoot == "" {
		return "", workspaceRefuse(clidoc.ReasonNotInWorkspace, "not inside a niwa workspace; run %s from within a workspace or pass --%s", verb, flag)
	}
	return class.WorkspaceRoot, nil
}

// resolveWorkspaceFlag turns a --workspace value into the canonical root of a
// registered workspace. An absolute path is made canonical
// (workspace.CanonicalPath) and must equal the canonical Root of some registry
// entry; any other value is a registry name, looked up with LookupWorkspace,
// whose Root is made canonical. The root must then probe ok
// (probeWorkspaceRoot).
//
// A value the registry doesn't hold, a global config that can't be read or
// doesn't parse, and a root whose probe isn't ok all refuse with
// workspace-unknown; the detail names the probe's word when there is one. The
// registry is read only through config.LoadGlobalConfig, RegisteredNames and
// LookupWorkspace, and nothing is written or locked.
func resolveWorkspaceFlag(value string) (string, error) {
	gc, err := config.LoadGlobalConfig()
	if err != nil {
		return "", workspaceUnknown(value, "can't read niwa's global config: %v", err)
	}

	var root string
	if filepath.IsAbs(value) {
		want := workspace.CanonicalPath(value)
		for _, name := range gc.RegisteredNames() {
			e := gc.LookupWorkspace(name)
			if e == nil || !filepath.IsAbs(e.Root) {
				continue
			}
			if workspace.CanonicalPath(e.Root) == want {
				root = want
				break
			}
		}
		if root == "" {
			return "", workspaceUnknown(value, "no registered workspace has this root")
		}
	} else {
		e := gc.LookupWorkspace(value)
		if e == nil || !filepath.IsAbs(e.Root) {
			return "", workspaceUnknown(value, "no workspace is registered under this name")
		}
		root = workspace.CanonicalPath(e.Root)
	}

	if state := probeWorkspaceRoot(root); state != clidoc.RowOK {
		return "", workspaceUnknown(value, "the workspace root %s is %s", root, state)
	}
	return root, nil
}
