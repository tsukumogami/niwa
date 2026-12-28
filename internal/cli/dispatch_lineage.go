package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/testhook"
)

// Lineage resource attributes: what niwa puts on a dispatched worker's
// telemetry so the worker can be traced back to the dispatch that made it.
//
// Every value reaches the worker through OTEL_RESOURCE_ATTRIBUTES, a single
// comma-separated list the worker's telemetry reads its resource attributes
// from. Whichever layer sets that variable last replaces the whole list, and
// the developer's own user settings may already set it. So niwa never sets its
// own entries alone: it composes one value holding the attributes it inherited
// followed by its own, and a layer that wins with that value keeps both.
//
// This file resolves the inputs and validates the flags. internal/launchplan
// renders niwa's entries (attributes.go) and composes them with the inherited
// ones (inherited.go), and its env.go puts the value in the worker's process
// environment and settings document.

// The calling session's id and the dispatch id are checked through
// authority.ValidSessionID and authority.ValidDispatchID: the authority
// record carries both ids, and its reader and this code share one copy of
// each format.

// requestedSkillPattern is `<plugin>:<name>`.
var requestedSkillPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*:[a-z0-9][a-z0-9-]*$`)

// parentSessionVar is the raw value of the variable the agent's launch spec
// names for the calling session, or "" when the spec names none. Dispatch
// reads it once, at (2e); lineage.Resolve decides whether it is a well-formed
// session id, and the calling session's id everywhere else is the parent
// session link's id, so an unset or malformed value is "" throughout. niwa
// doesn't guess a parent from the process tree: a wrong parent is worse than
// none in a lineage tree.
func parentSessionVar(spec agentplan.LaunchSpec, getenv func(string) string) string {
	if spec.Lineage.ParentSessionEnv == "" {
		return ""
	}
	return getenv(spec.Lineage.ParentSessionEnv)
}

// callerSession is the session calling `niwa dispatch`, as the environment
// the agent's launch spec describes names it. Var is the session variable's
// raw value. RecordID is the session id in the running session's own record,
// read from the directory the spec's record variable names, so the caller
// still has a session when the variable alone was unset; "" when the spec
// names no such variable, it is unset, or the record can't be read. Marker is
// the first of the spec's agent-session variables found set, the record
// variable included, or "" when none is: a plain terminal sets none of them.
type callerSession struct {
	Var      string
	RecordID string
	Marker   string
	// RecordResumeID is the session id the same record says its session now
	// runs under after a resume, "" when it names none. It is read only to
	// tell a resumed session from a variable naming some other session when
	// the reason for a refusal is chosen; it never identifies the caller.
	RecordResumeID string
	// RecordDir is the record variable's raw value, "" when it is unset.
	// RecordElsewhere says it names a directory outside the agent's own
	// record root (removalpass.CallerRecordsRoot), so its record was not read: the
	// variable is the caller's to set, and a record it wrote itself names
	// whatever session it likes. RecordsRoot is that root, "" when it
	// can't be found.
	RecordDir       string
	RecordElsewhere bool
	RecordsRoot     string

	varName    string // the spec's session variable, for the stripped reason
	recordName string // the spec's record variable, for the unverified reason

	// Key is NIWA_CALLER_KEY's raw value, "" when it is unset.
	Key string
	// RootAgent, KeySession, RootReason and Unattended are set by atRootIn;
	// asAgent sets RootAgent and RootReason itself for an agent ancestor or
	// Codex's variable.
	// RootAgent says the caller is held as an agent session: an agent
	// variable or a caller key is set, an ancestor is an agent process (or
	// the ancestors can't be read), or it has no controlling terminal.
	// KeySession is the session its caller key identifies, "" when none
	// does, and RootReason then says why it holds none. Unattended says the
	// missing terminal is the caller's only mark, the one case the account's
	// machine config can let through (attended).
	RootAgent  bool
	KeySession string
	RootReason string
	Unattended bool
	rooted     bool // atRootIn, asPerson or asAgent has run
	// varAlone is set by atRootIn when only the session variable marks the
	// caller: no marker, no caller key and no agent among its ancestors.
	varAlone bool
}

// callerHasTerminal reports whether the caller has a controlling terminal, for
// atRootIn, for dispatchCaller and for findCaller, which authority change goes
// by. The functional suite, which has none on CI, says it has one through a
// hook only its build reads. A variable so a unit test says what the caller
// has.
var callerHasTerminal = func() bool { return callerplace.Terminal() || testhook.CallerTerminal() }

// callerLaunchSpec is the launch spec that describes the calling session:
// the first launchable agent, in agent.All's order, whose session, record or
// marker variable is set in dispatch's own environment. The caller is
// whatever agent session runs `niwa dispatch`, not the agent the child will
// be, so a Claude Code chat asking for a Codex child is still read through
// Claude Code's variables; reading them through the child's spec would let
// it pass as a plain terminal just by picking a harness whose spec names no
// variables. With none of them set the caller is a plain terminal under any
// spec, and the child's is returned.
func callerLaunchSpec(child agentplan.LaunchSpec, getenv func(string) string) agentplan.LaunchSpec {
	for _, ag := range agent.All() {
		spec, ok := enginebase.DispatchLaunchSpec(ag)
		if !ok {
			continue
		}
		l := spec.Lineage
		names := append([]string{l.ParentSessionEnv, l.SessionRecordEnv}, l.SessionMarkerEnv...)
		for _, name := range names {
			if name != "" && getenv(name) != "" {
				return spec
			}
		}
	}
	return child
}

// readCallerSession reads the calling session once, at (2e). A record that
// is missing, unsafe to read, outside the agent's record root or names no
// session leaves RecordID empty; it never fails the dispatch, since a caller
// with no session either has none (a plain terminal) or is stripped, and
// both are decided from what is here.
func readCallerSession(spec agentplan.LaunchSpec, getenv func(string) string) callerSession {
	l := spec.Lineage
	c := callerSession{Var: parentSessionVar(spec, getenv), varName: l.ParentSessionEnv, recordName: l.SessionRecordEnv, Key: getenv(config.CallerKeyEnv)}
	if l.SessionRecordEnv != "" {
		if dir := getenv(l.SessionRecordEnv); dir != "" {
			c.Marker = l.SessionRecordEnv
			c.RecordDir = dir
			c.RecordsRoot = removalpass.CallerRecordsRoot(spec.Records)
			if inRecordsRoot(dir, c.RecordsRoot, spec.Records.Depth) {
				c.RecordID, c.RecordResumeID = readCallerRecord(dir, spec.Records)
			} else {
				c.RecordElsewhere = true
			}
		}
	}
	for _, name := range l.SessionMarkerEnv {
		if c.Marker == "" && getenv(name) != "" {
			c.Marker = name
		}
	}
	return c
}

// ID is the calling session's id: the variable when it holds a session id,
// else the one the session's record names, else "".
func (c callerSession) ID() string {
	switch {
	case authority.ValidSessionID(c.Var):
		return c.Var
	case authority.ValidSessionID(c.RecordID):
		return c.RecordID
	}
	return ""
}

// Stripped says the caller runs in an agent session but no calling session
// resolves: the variable was unset or malformed, and no record stood in for
// it. Such a caller holds no named authority, wherever it dispatches from.
func (c callerSession) Stripped() bool {
	return c.Marker != "" && c.ID() == ""
}

// strippedReason says why a stripped caller holds none, for the refusal.
func (c callerSession) strippedReason() string {
	if c.RecordElsewhere {
		return c.recordElsewhereReason()
	}
	return fmt.Sprintf("this runs in an agent session (%s is set) but no calling session resolves (%s is unset or names no session, and no session record names one); %s",
		c.Marker, c.varName, callerWayOut)
}

// recordElsewhereReason says why a record outside the agent's record root
// wasn't read.
func (c callerSession) recordElsewhereReason() string {
	if c.RecordsRoot == "" {
		return fmt.Sprintf("this runs in an agent session (%s is set) and niwa can't find the agent's session record root to check it against; %s",
			c.recordName, callerWayOut)
	}
	return fmt.Sprintf("this runs in an agent session, and %s names no session record directory under %s, so the session record there isn't read; %s",
		c.recordName, c.RecordsRoot, callerWayOut)
}

// callerWayOut is what every refusal for a caller that holds none says to
// do instead. The chat a person runs at the workspace root is the common
// case: niwa dispatch didn't start it, so nothing niwa can verify says what
// it holds.
const callerWayOut = "a session niwa dispatch didn't start, such as an interactive chat at the workspace root, holds no named authority to pass on; to dispatch a worker that holds one, run niwa dispatch with --role or --grant from a terminal outside any agent session"

// inRecordsRoot reports whether dir is a record directory depth levels
// directly below root (one level when depth is unset), compared by file
// identity so a symlinked home still matches. An empty root matches nothing.
func inRecordsRoot(dir, root string, depth int) bool {
	if root == "" || !filepath.IsAbs(dir) {
		return false
	}
	// The check below is lexical (filepath.Dir of the cleaned path), while
	// the kernel resolves a ".." after a symlink physically, so a path with
	// a "." or ".." element can clean to a directory under the root while
	// naming one outside it. readCallerRecordID happens to read the cleaned
	// path, but nothing should rest on that: only a path with neither
	// element counts as under the root.
	for _, el := range strings.Split(filepath.ToSlash(dir), "/") {
		if el == "." || el == ".." {
			return false
		}
	}
	if depth < 1 {
		depth = 1
	}
	parent := filepath.Clean(dir)
	for i := 0; i < depth; i++ {
		parent = filepath.Dir(parent)
	}
	a, err := os.Stat(parent)
	if err != nil {
		return false
	}
	b, err := os.Stat(root)
	if err != nil {
		return false
	}
	return os.SameFile(a, b)
}

// readCallerRecordID is readCallerRecord's session id alone.
func readCallerRecordID(dir string, r agentplan.SessionRecords) string {
	id, _ := readCallerRecord(dir, r)
	return id
}

// readCallerRecord returns the session id in the record held by dir, laid
// out as r declares, and the id the record says the session was resumed
// under, when r declares one, or "" for both when it can't be read safely
// (removalpass.ReadSessionRecordDoc).
func readCallerRecord(dir string, r agentplan.SessionRecords) (id, resumeID string) {
	doc, ok := removalpass.ReadSessionRecordDoc(dir, r)
	if !ok {
		return "", ""
	}
	id = removalpass.StringAt(doc, r.IDPath)
	if len(r.ResumeIDPath) > 0 {
		resumeID = removalpass.StringAt(doc, r.ResumeIDPath)
	}
	return id, resumeID
}

// validateRequestedSkill checks a --skill value.
func validateRequestedSkill(skill string) error {
	if skill == "" || requestedSkillPattern.MatchString(skill) {
		return nil
	}
	return fmt.Errorf("--skill %q is not of the form <plugin>:<name> (lowercase letters, digits and dashes)", skill)
}

// briefBeforeOpen runs between readBriefFile's checks and its open. It does
// nothing; tests replace it to swap the file in that window.
var briefBeforeOpen = func(resolved string) {}

// readBriefFile reads a --brief file. It must resolve, symlinks followed, to a
// regular file inside the workspace root of at most
// launchplan.MaxLineageFileBytes: the digest of whatever it reads leaves the
// machine on the worker's telemetry, so it must not be pointed at an arbitrary
// file, and a FIFO or device must not be able to hang the dispatch.
func readBriefFile(path, workspaceRoot string) ([]byte, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, fmt.Errorf("--brief %s: %w", path, err)
	}
	resolved, err = filepath.Abs(resolved)
	if err != nil {
		return nil, fmt.Errorf("--brief %s: %w", path, err)
	}
	root, err := filepath.EvalSymlinks(workspaceRoot)
	if err != nil {
		return nil, fmt.Errorf("resolving the workspace root: %w", err)
	}
	rel, err := filepath.Rel(root, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return nil, fmt.Errorf("--brief %s: the file must be inside the workspace", path)
	}
	// Stat before opening, so a FIFO is refused early. The open neither
	// follows a symlink nor blocks on a FIFO, so a symlink swapped in after
	// the path was resolved fails the open instead of being followed out of
	// the workspace. The opened handle must then be the very file that was
	// checked, a regular file, and it is read through a limit, so a file
	// swapped or grown after the first check can't slip past either.
	info, err := os.Stat(resolved)
	if err != nil {
		return nil, fmt.Errorf("--brief %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("--brief %s: not a regular file", path)
	}
	briefBeforeOpen(resolved)
	f, err := os.OpenFile(resolved, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("--brief %s: %w", path, err)
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("--brief %s: %w", path, err)
	}
	if !opened.Mode().IsRegular() {
		return nil, fmt.Errorf("--brief %s: not a regular file", path)
	}
	if !os.SameFile(info, opened) {
		return nil, fmt.Errorf("--brief %s: the file changed while it was being read", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, launchplan.MaxLineageFileBytes+1))
	if err != nil {
		return nil, fmt.Errorf("--brief %s: %w", path, err)
	}
	if len(data) > launchplan.MaxLineageFileBytes {
		return nil, fmt.Errorf("--brief %s: larger than %d bytes", path, launchplan.MaxLineageFileBytes)
	}
	return data, nil
}

// composeDispatchLineage builds the value a dispatched worker gets: the user
// settings attributes and the dispatching environment's, carried forward,
// then niwa's own. When an inherited value can't be carried it says so on
// warn, quoting nothing, and returns "": the dispatch goes ahead and the
// worker keeps exactly the attributes it would have had without niwa.
func composeDispatchLineage(warn io.Writer, spec agentplan.LaunchSpec, in launchplan.AttributeInputs) string {
	own := launchplan.AttributeEntries(in, warn)
	settingsValue, err := launchplan.UserSettingsAttributes(spec, enginebase.HomeDir(), os.Getenv)
	if err == nil {
		var value string
		value, err = launchplan.ComposeResourceAttributes(settingsValue, os.Getenv("OTEL_RESOURCE_ATTRIBUTES"), own)
		if err == nil {
			return value
		}
	}
	fmt.Fprintf(warn, "niwa dispatch: %v\n", err)
	return ""
}
