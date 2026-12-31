package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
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
func resolveSessionTarget(root, verb, arg string) (sessionlist.Candidate, error) {
	if arg == "" {
		return sessionlist.Candidate{}, &usageRefusal{err: usageError("niwa: error: %s needs a target", verb)}
	}
	if strings.HasPrefix(arg, "-") {
		return sessionlist.Candidate{}, &usageRefusal{err: usageError("niwa: error: cannot %s %q: a target can't start with '-'", verb, arg)}
	}

	var records []workspace.LaunchRecord
	var unchecked []uncheckedRecord
	switch err := workspace.CheckLaunchStore(root); {
	case err == nil:
		entries, err := workspace.ListLaunchRecords(root)
		if err != nil {
			return sessionlist.Candidate{}, workerRefuse(verb, arg, retaskInvalidRecord, "reading the launch store %s: %v", workspace.LaunchDir(root), err)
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
		return sessionlist.Candidate{}, workerRefuse(verb, arg, retaskInvalidRecord, "%v", err)
	}
	readStore := workspace.ReadSessionStore
	switch verb {
	case verbStop, verbSessions, waitSetCommand, modeSetCommand, authorityChangeCommand:
		// To these a workspace without a .niwa is one without session
		// records. Every other verb gets the error.
		readStore = workspace.ReadSessionStoreOrNone
	}
	mappings, unread, err := readStore(root)
	if err != nil {
		return sessionlist.Candidate{}, workerRefuse(verb, arg, retaskInvalidRecord, "reading the session store: %v", err)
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
			return sessionlist.Candidate{}, uncheckedRecordRefusal(verb, arg, b)
		}
	}

	canonRoot := workspace.CanonicalPath(root)
	candidates := sessionlist.JoinCandidates(canonRoot, mappings, records)
	matched := matchSessionCandidates(canonRoot, candidates, arg)
	switch len(matched) {
	case 0:
		if err := uncheckedRecordsRefusal(verb, arg, unchecked); err != nil {
			return sessionlist.Candidate{}, err
		}
		if len(unread) > 0 && (verb == verbCleanup || verb == verbRetire) {
			return sessionlist.Candidate{}, workerRefuse(verb, arg, retaskStateUnknown, "no session record or launch record niwa can read names it, and one it can't read may; %s", removal.ScrubEvidence(removalpass.RepairRecordStep(unread), removalpass.UnitEvidenceMax))
		}
		return sessionlist.Candidate{}, workerRefuse(verb, arg, retaskUnknownTarget, "no session record or launch record names it")
	case 1:
	default:
		matches := make([]sessionlist.Candidate, 0, len(matched))
		for _, i := range matched {
			matches = append(matches, candidates[i])
		}
		lines := ambiguousMatchLines(fmt.Sprintf("%d sessions match it:", len(matched)), matches)
		return sessionlist.Candidate{}, workerRefuse(verb, arg, retaskAmbiguousTarget, "%s", lines)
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
				return sessionlist.Candidate{}, uncheckedRecordRefusal(verb, arg, b)
			}
		}
		return sessionlist.Candidate{}, uncheckedRecordsRefusal(verb, arg, unchecked)
	}
	if c.Launch != nil {
		rec, err := workspace.ReadLaunchRecordChecked(root, c.Launch.DispatchID)
		if err != nil {
			return sessionlist.Candidate{}, strictReadRefusal(verb, arg, c.Launch.DispatchID, err)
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
// sessionlist.Identity passes, so a record value that fails clidoc.Clean or its
// field's format check shows as unreadableValue and is never quoted.
func ambiguousMatchLines(header string, matches []sessionlist.Candidate) string {
	var b strings.Builder
	b.WriteString(header)
	for _, c := range matches {
		s := sessionlist.Identity(c)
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

// matchSessionCandidates returns the indexes of every candidate arg names in
// any of the six identifier classes, each candidate once, in candidate order.
// arg must not be empty.
func matchSessionCandidates(canonRoot string, candidates []sessionlist.Candidate, arg string) []int {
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
	classes := []func(sessionlist.Candidate) bool{
		func(c sessionlist.Candidate) bool { return c.InstancePath != "" && c.InstanceName == arg },
		func(c sessionlist.Candidate) bool {
			return c.InstancePath != "" && pathName != "" && c.InstanceName == pathName
		},
		func(c sessionlist.Candidate) bool { return c.SessionID == arg },
		func(c sessionlist.Candidate) bool { return c.SessionName == arg },
		func(c sessionlist.Candidate) bool { return c.ShortID == arg },
		func(c sessionlist.Candidate) bool { return c.DispatchID == arg },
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
		return "", refuseOutsideWorkspace(verb, flag)
	}
	return class.WorkspaceRoot, nil
}

// refuseOutsideWorkspace refuses a session command run without its --workspace
// flag, named flag, from a working directory outside any workspace.
func refuseOutsideWorkspace(verb, flag string) error {
	return enginebase.Refuse(clidoc.ReasonNotInWorkspace, "not inside a niwa workspace; run %s from within a workspace or pass --%s", verb, flag)
}

// resolveWorkspaceFlag turns a --workspace value into the canonical root of a
// registered workspace. An absolute path is made canonical
// (workspace.CanonicalPath) and must equal the canonical Root of some registry
// entry; any other value is a registry name, looked up with LookupWorkspace,
// whose Root is made canonical. The root must then probe ok
// (sessionlist.ProbeWorkspaceRoot).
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

	if state := sessionlist.ProbeWorkspaceRoot(root); state != clidoc.RowOK {
		// A root whose configuration file is gone reads as no workspace. The
		// file is named, since a person who sees the folder there would look
		// for the fault elsewhere.
		if path := sessionlist.WorkspaceConfigPath(root); state == clidoc.RowNotAWorkspace {
			if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
				return "", workspaceUnknown(value, "the workspace root %s is %s: its configuration %s is missing", root, state, path)
			}
		}
		return "", workspaceUnknown(value, "the workspace root %s is %s", root, state)
	}
	return root, nil
}
