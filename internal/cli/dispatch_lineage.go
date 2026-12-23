package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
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
// This file resolves the inputs, validates every value, and composes the list.
// It does not decide where the value goes; the dispatch path does.

// The lineage attribute names, in the order niwa writes them. They are fixed:
// other tools read them by name, so a rename here breaks every reader
// silently. lineageAttributeNames pins the order and a test pins the list.
//
// The two authority attributes carry the dispatch's resolved level and grant
// as observability only; the authority record in the instance is what any
// reader that decides something reads.
const (
	attrDispatchID      = "niwa.dispatch.id"
	attrDispatchSlug    = "niwa.dispatch.slug"
	attrParentSessionID = "niwa.parent.session.id"
	attrRequestedSkill  = "niwa.requested.skill"
	attrBriefID         = "niwa.brief.id"
	attrWorkspace       = "niwa.workspace"
	attrAuthorityLevel  = "niwa.authority.level"
	attrAuthorityGrant  = "niwa.authority.grant"
	attrDispatchPurpose = "niwa.dispatch.purpose"
)

var lineageAttributeNames = []string{
	attrDispatchID,
	attrDispatchSlug,
	attrParentSessionID,
	attrRequestedSkill,
	attrBriefID,
	attrWorkspace,
	attrAuthorityLevel,
	attrAuthorityGrant,
	attrDispatchPurpose,
}

// lineageNamespace is the prefix niwa owns. An inherited entry under it is
// replaced by niwa's own value, or dropped when niwa sets none, so a worker
// never carries a stale lineage attribute from whatever launched niwa.
const lineageNamespace = "niwa."

// lineageValuePattern is the alphabet every niwa value must fit. It leaves out
// the characters that would split or corrupt the list (',', '=', '%', spaces,
// quotes), so no value niwa writes can add an attribute or break the ones
// beside it. A value outside it is dropped, not truncated or encoded.
var lineageValuePattern = regexp.MustCompile(`^[A-Za-z0-9._:/@-]{1,128}$`)

// The calling session's id and the dispatch id are checked through
// authority.ValidSessionID and authority.ValidDispatchID: the authority
// record carries both ids, and its reader and this code share one copy of
// each format.

// requestedSkillPattern is `<plugin>:<name>`.
var requestedSkillPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*:[a-z0-9][a-z0-9-]*$`)

// maxLineageFileBytes caps the two files lineage reads: the brief and the
// developer's settings file. Both are small documents; anything larger is not
// what it claims to be, and reading it whole would be the wrong response.
const maxLineageFileBytes = 1 << 20

// lineageInputs are the values before validation. An empty field means the
// value doesn't exist for this dispatch, and its attribute is left out.
type lineageInputs struct {
	DispatchID      string
	Slug            string
	ParentSessionID string
	RequestedSkill  string
	BriefID         string
	Workspace       string
	// AuthorityLevel is the resolved level's name. AuthorityGrant is the
	// granted authorities joined with "/" (a comma would split the list), or
	// "none" (see grantAttribute).
	AuthorityLevel string
	AuthorityGrant string
	// Purpose is the purpose the dispatch's lineage entry records, "" when
	// it records none.
	Purpose string
}

// lineageEntries renders the inputs as `key=value` entries in the fixed order.
// An empty value is left out. A value outside lineageValuePattern is left out
// too, and warn gets one line naming the attribute -- never the value, which
// may be input the developer didn't mean to publish.
func lineageEntries(in lineageInputs, warn io.Writer) []string {
	values := map[string]string{
		attrDispatchID:      in.DispatchID,
		attrDispatchSlug:    in.Slug,
		attrParentSessionID: in.ParentSessionID,
		attrRequestedSkill:  in.RequestedSkill,
		attrBriefID:         in.BriefID,
		attrWorkspace:       in.Workspace,
		attrAuthorityLevel:  in.AuthorityLevel,
		attrAuthorityGrant:  in.AuthorityGrant,
		attrDispatchPurpose: in.Purpose,
	}
	entries := make([]string, 0, len(lineageAttributeNames))
	for _, name := range lineageAttributeNames {
		v := values[name]
		if v == "" {
			continue
		}
		if !lineageValuePattern.MatchString(v) {
			fmt.Fprintf(warn, "niwa dispatch: %s left out: its value doesn't fit the attribute alphabet\n", name)
			continue
		}
		entries = append(entries, name+"="+v)
	}
	return entries
}

// newDispatchID returns a version-4 UUID read from r, the dispatch's identity.
// It is independent of the instance token: the token only has to be unique in
// one workspace's directory, and this has to be unique everywhere the
// dispatch's telemetry ends up.
func newDispatchID(r io.Reader) (string, error) {
	var b [16]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return "", fmt.Errorf("reading randomness for the dispatch id: %w", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // RFC 4122 variant
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32], nil
}

// lineageSlug is the dispatch slug as an attribute value. The instance slug
// separates words with '_', which the attribute alphabet leaves out, so each
// '_' is written as '-'. The slug has no '-' of its own (sanitizeInstanceSlug
// collapses every other character to '_'), so the mapping is one-to-one.
func lineageSlug(slug string) string {
	return strings.ReplaceAll(slug, "_", "-")
}

// lineageWorkspace is the workspace attribute's value: the name in the
// workspace's own configuration, the same for every instance and every
// machine -- not the instance's directory name, and not a local alias a
// workspace was initialized under, which only names the instance directories.
// A configuration that couldn't be read leaves the attribute out, and warn
// says so.
func lineageWorkspace(cfg *config.WorkspaceConfig, warn io.Writer) string {
	if cfg == nil {
		fmt.Fprintf(warn, "niwa dispatch: %s left out: the workspace configuration couldn't be read\n", attrWorkspace)
		return ""
	}
	return cfg.Workspace.Name
}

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
	// record root (callerRecordsRoot), so its record was not read: the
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
	// RootAgent, KeySession, RootReason and Unattended are set by atRoot.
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
	rooted     bool // atRoot has run
}

// callerHasTerminal reports whether the caller atRoot identifies has a
// controlling terminal. The functional suite, which has none on CI, says it
// has one through a hook only its build reads. A variable so a unit test
// says what the caller has.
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
			c.RecordsRoot = callerRecordsRoot(spec.Records)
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
	return fmt.Sprintf("this runs in an agent session, and %s names %s, which isn't a session record directory under %s, so the session record there isn't read; %s",
		c.recordName, strconv.Quote(c.RecordDir), c.RecordsRoot, callerWayOut)
}

// callerWayOut is what every refusal for a caller that holds none says to
// do instead. The chat a person runs at the workspace root is the common
// case: niwa dispatch didn't start it, so nothing niwa can verify says what
// it holds.
const callerWayOut = "a session niwa dispatch didn't start, such as an interactive chat at the workspace root, holds no named authority to pass on; to dispatch a worker that holds one, run niwa dispatch with --role or --grant from a terminal outside any agent session"

// callerRecordsHome is the home directory the caller's record root is under.
// It comes from the user database, not from $HOME: the caller sets its own
// environment, and a $HOME it chose would make any directory it owns the
// record root. Tests replace it.
var callerRecordsHome = func() string {
	u, err := user.Current()
	if err != nil {
		return ""
	}
	return u.HomeDir
}

// callerRecordsRoot is the directory the agent keeps its session records in,
// under callerRecordsHome, or "" when the agent declares none or the home
// can't be found. The agent's relocation variable (HomeEnv) isn't read, for
// the same reason $HOME isn't.
func callerRecordsRoot(r agentplan.SessionRecords) string {
	home := callerRecordsHome()
	if home == "" || !filepath.IsAbs(home) || len(r.HomePath) == 0 {
		return ""
	}
	return filepath.Join(append([]string{home}, r.HomePath...)...)
}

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

// maxCallerRecordBytes caps the caller's session record read. A session's
// own record is a small JSON object.
const maxCallerRecordBytes = 1 << 20

// callerRecordOwnerUID is the uid the caller's session record must belong
// to. Tests replace it to check that a record someone else owns is not read.
var callerRecordOwnerUID = os.Getuid

// readCallerRecordID is readCallerRecord's session id alone.
func readCallerRecordID(dir string, r agentplan.SessionRecords) string {
	id, _ := readCallerRecord(dir, r)
	return id
}

// readCallerRecord returns the session id in the record held by dir, laid
// out as r declares, and the id the record says the session was resumed
// under, when r declares one, or "" for both when it can't be read safely
// (readSessionRecordDoc).
func readCallerRecord(dir string, r agentplan.SessionRecords) (id, resumeID string) {
	doc, ok := readSessionRecordDoc(dir, r)
	if !ok {
		return "", ""
	}
	id = stringAt(doc, r.IDPath)
	if len(r.ResumeIDPath) > 0 {
		resumeID = stringAt(doc, r.ResumeIDPath)
	}
	return id, resumeID
}

// readSessionRecordDoc decodes the record held by dir, laid out as r
// declares, or reports false when it can't be read safely. The directory may
// come from the environment, so only an absolute path to a real directory is
// read, the record is opened without following a symlink or blocking on a
// fifo, and it must be a regular file the current user owns, no larger than
// maxCallerRecordBytes.
func readSessionRecordDoc(dir string, r agentplan.SessionRecords) (map[string]any, bool) {
	if r.FileName == "" || !filepath.IsAbs(dir) {
		return nil, false
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return nil, false
	}
	f, err := os.OpenFile(filepath.Join(dir, r.FileName), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, false
	}
	if st, ok := info.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != callerRecordOwnerUID() {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(f, maxCallerRecordBytes+1))
	if err != nil || len(data) > maxCallerRecordBytes {
		return nil, false
	}
	if r.FirstLineOnly {
		if i := strings.IndexByte(string(data), '\n'); i >= 0 {
			data = data[:i]
		}
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, false
	}
	return doc, true
}

// validateRequestedSkill checks a --skill value.
func validateRequestedSkill(skill string) error {
	if skill == "" || requestedSkillPattern.MatchString(skill) {
		return nil
	}
	return fmt.Errorf("--skill %q is not of the form <plugin>:<name> (lowercase letters, digits and dashes)", skill)
}

// briefDigest is a brief's content identity: never its path or file name.
func briefDigest(content []byte) string {
	sum := sha256.Sum256(content)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// briefBeforeOpen runs between readBriefFile's checks and its open. It does
// nothing; tests replace it to swap the file in that window.
var briefBeforeOpen = func(resolved string) {}

// readBriefFile reads a --brief file. It must resolve, symlinks followed, to a
// regular file inside the workspace root of at most maxLineageFileBytes: the
// digest of whatever it reads leaves the machine on the worker's telemetry, so
// it must not be pointed at an arbitrary file, and a FIFO or device must not
// be able to hang the dispatch.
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
	data, err := io.ReadAll(io.LimitReader(f, maxLineageFileBytes+1))
	if err != nil {
		return nil, fmt.Errorf("--brief %s: %w", path, err)
	}
	if len(data) > maxLineageFileBytes {
		return nil, fmt.Errorf("--brief %s: larger than %d bytes", path, maxLineageFileBytes)
	}
	return data, nil
}

// errInheritedAttributes is returned when an inherited value can't be carried
// safely. Its message names the source and the reason, points to the guide's
// section on what to do, and quotes nothing: the value is the developer's own
// configuration and may hold anything.
type errInheritedAttributes struct{ source, reason string }

// The reasons an inherited value can't be carried. The guide quotes the
// warning these make, so a change here is a change to it too.
const (
	reasonUnreadable    = "the file can't be read"
	reasonNotRegular    = "the file isn't a regular file"
	reasonTooLarge      = "the file is larger than 1 MiB"
	reasonInvalidJSON   = "the file isn't valid JSON"
	reasonNotString     = "its env.OTEL_RESOURCE_ATTRIBUTES isn't a string"
	reasonRejectedEntry = "it has an entry the attribute parser rejects"
)

// lineageGuideWarnings is where the guide says what to do about a warning.
const lineageGuideWarnings = "docs/guides/dispatch-lineage.md#when-you-see-a-warning"

func (e errInheritedAttributes) Error() string {
	return fmt.Sprintf("the resource attributes in %s can't be carried: %s; leaving the worker's attributes as they are, with no lineage (see %s)", e.source, e.reason, lineageGuideWarnings)
}

// userSettingsAttributes returns OTEL_RESOURCE_ATTRIBUTES from the env block of
// the agent's user settings file, located by its launch spec's Lineage. Only
// the env object is decoded, and only that one key is used. A missing file, or
// a file without the key, is not an error: it contributes "". A file that isn't
// a regular file under the size cap holding valid JSON, or a key that isn't a
// string, is errInheritedAttributes with the reason.
func userSettingsAttributes(spec agentplan.LaunchSpec, home string, getenv func(string) string) (string, error) {
	if spec.Lineage.SettingsFile == "" {
		return "", nil
	}
	dir := ""
	if spec.Lineage.SettingsHomeEnv != "" {
		// A value that isn't an absolute path is read as unset, the rule the
		// shared Claude Code directory helper (claudeconfig.Dir) applies:
		// taken as given it would resolve against niwa's own working
		// directory, which names nothing the agent wrote. A blank value is
		// unset too.
		if v := strings.TrimSpace(getenv(spec.Lineage.SettingsHomeEnv)); filepath.IsAbs(v) {
			dir = filepath.Clean(v)
		}
	}
	if dir == "" {
		if home == "" || len(spec.Lineage.SettingsHomePath) == 0 {
			return "", nil
		}
		dir = filepath.Join(append([]string{home}, spec.Lineage.SettingsHomePath...)...)
	}
	path := filepath.Join(dir, spec.Lineage.SettingsFile)
	refuse := func(reason string) (string, error) {
		return "", errInheritedAttributes{source: "the user settings file", reason: reason}
	}

	info, err := os.Stat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return "", nil
	case err != nil:
		return refuse(reasonUnreadable)
	case !info.Mode().IsRegular():
		return refuse(reasonNotRegular)
	case info.Size() > maxLineageFileBytes:
		return refuse(reasonTooLarge)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return refuse(reasonUnreadable)
	}
	var doc struct {
		Env map[string]json.RawMessage `json:"env"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return refuse(reasonInvalidJSON)
	}
	raw, ok := doc.Env["OTEL_RESOURCE_ATTRIBUTES"]
	if !ok {
		return "", nil
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return refuse(reasonNotString)
	}
	return value, nil
}

// attributeEntry is one inherited `key=value` entry: its key, and the entry
// exactly as it was written, which is what gets carried.
type attributeEntry struct {
	key, raw string
}

// splitInheritedAttributes splits an inherited value into entries and checks
// each against the rule the worker's own attribute parser applies. One entry
// that fails it makes that parser discard every attribute, the user's
// included, so niwa refuses to carry a value with such an entry rather than
// add its own beside it.
func splitInheritedAttributes(value, source string) ([]attributeEntry, error) {
	var out []attributeEntry
	for _, raw := range strings.Split(value, ",") {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		key, val, found := strings.Cut(raw, "=")
		if !found || key == "" || strings.Contains(val, "=") || len(key) > 255 || len(val) > 255 ||
			!attributeParserSafe(key) || !attributeParserSafe(val) {
			return nil, errInheritedAttributes{source: source, reason: reasonRejectedEntry}
		}
		out = append(out, attributeEntry{key: key, raw: raw})
	}
	return out, nil
}

// attributeParserSafe reports whether s uses only printable ASCII other than
// ',', ';', '\' and '"' -- the characters the attribute parser accepts.
func attributeParserSafe(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 33 || c > 126 || c == ',' || c == ';' || c == '\\' || c == '"' {
			return false
		}
	}
	return true
}

// composeResourceAttributes builds the one value the worker gets: the entries
// from the user settings value in their order, then each entry from niwa's own
// environment whose key the settings value doesn't hold, with every entry in
// niwa's namespace removed from both, then niwa's own entries. The settings
// value wins a conflict because the settings file is where the developer
// configures the agent on purpose, while the dispatching environment is
// whatever shell happened to run niwa. Inherited entries are carried byte for
// byte.
//
// It returns "" when there is nothing to send, and errInheritedAttributes when
// an inherited value can't be carried; the caller then sends nothing at all,
// so the worker keeps exactly what it would have had without niwa.
func composeResourceAttributes(settingsValue, envValue string, own []string) (string, error) {
	fromSettings, err := splitInheritedAttributes(settingsValue, "the user settings file")
	if err != nil {
		return "", err
	}
	fromEnv, err := splitInheritedAttributes(envValue, "the dispatching environment")
	if err != nil {
		return "", err
	}
	held := make(map[string]bool, len(fromSettings))
	var out []string
	for _, e := range fromSettings {
		held[e.key] = true
		if !strings.HasPrefix(e.key, lineageNamespace) {
			out = append(out, e.raw)
		}
	}
	for _, e := range fromEnv {
		if held[e.key] || strings.HasPrefix(e.key, lineageNamespace) {
			continue
		}
		held[e.key] = true
		out = append(out, e.raw)
	}
	out = append(out, own...)
	return strings.Join(out, ","), nil
}

// composeDispatchLineage builds the value a dispatched worker gets: the user
// settings attributes and the dispatching environment's, carried forward,
// then niwa's own. When an inherited value can't be carried it says so on
// warn, quoting nothing, and returns "": the dispatch goes ahead and the
// worker keeps exactly the attributes it would have had without niwa.
func composeDispatchLineage(warn io.Writer, spec agentplan.LaunchSpec, in lineageInputs) string {
	own := lineageEntries(in, warn)
	settingsValue, err := userSettingsAttributes(spec, enginebase.HomeDir(), os.Getenv)
	if err == nil {
		var value string
		value, err = composeResourceAttributes(settingsValue, os.Getenv("OTEL_RESOURCE_ATTRIBUTES"), own)
		if err == nil {
			return value
		}
	}
	fmt.Fprintf(warn, "niwa dispatch: %v\n", err)
	return ""
}
