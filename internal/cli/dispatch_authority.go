package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/authcheck"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A dispatch's authority: what level and named grant the worker runs under.
// runDispatch resolves it at step (2e), before the binary preflight, the
// prompt, the sweep and provisioning, so a refusal leaves nothing behind; it
// prints the resolution line once the dispatch id exists at (4); and at
// (8a), with the instance built but nothing launched, it resolves the same
// request again against what provisioning built the instance from and writes
// the record. Nothing after (8a) reads the resolution except the two lineage
// attributes, so argv, the permission mode and every settings document are
// the same whatever was granted.

// The authority flags. dispatchLevelSet and dispatchParentFromSet tell an
// explicit blank value (a refusal) from no flag at all.
var (
	dispatchLevel         string
	dispatchLevelSet      bool
	dispatchGrants        []string
	dispatchGrantReasons  []string
	dispatchRoles         []string
	dispatchParentFrom    string
	dispatchParentFromSet bool
	dispatchNoDispatch    bool
	dispatchMCPServers    []string
	dispatchNoMCPServer   bool
	dispatchPassOn        []string
)

const (
	dispatchLevelFlagUsage   = "authority level for this dispatch (autonomous, supervised or strict); it may only narrow the level ceiling the workspace, overlay and machine config set, and the level of the session dispatching it"
	dispatchGrantFlagUsage   = "grant this dispatch a named authority (merge-pr, close-issue, cut-release); repeatable, and a comma list splits. Every authority must be inside the grant ceiling, or nothing launches"
	dispatchGrantReasonUsage = "give the reason for an authority this dispatch names with --grant, as <authority>=<text>; repeatable, once per authority, and optional. Unlike --grant it doesn't split on commas: a comma stays in the text. The session sees the text as operator text in its authority block, and show and check print it, so never put a credential in it. A reason grants nothing"
	dispatchRoleFlagUsage    = "grant this dispatch every authority a role declared in the workspace's [authority.roles] names; repeatable, and a comma list splits"
	dispatchNoMCPServerUsage = "hold no tool server in this dispatch's share: the launch approves none and disables every server the instance approves. It can't be combined with --mcp-server"
	dispatchNoDispatchHelp   = "leave dispatching out of this dispatch's share: the session it launches, and any session started from it, can't dispatch"
	dispatchMCPServerUsage   = "narrow this dispatch's tool servers to a server the workspace declares in [mcp.servers]; repeatable, and a comma list splits. Without it a dispatch holds every declared server, or its dispatcher's when another session dispatches it, and a server the dispatcher lacks is refused"
	dispatchPassOnFlagUsage  = "give this dispatch the right to grant a named authority (merge-pr, close-issue, cut-release) to the sessions it dispatches, without holding it itself; repeatable, and a comma list splits. Only a person gives it, inside the grant ceiling and what the dispatcher holds, or nothing launches"
	dispatchParentFromHelp   = "absolute path inside the dispatching instance, to record it as this dispatch's parent when dispatch runs from somewhere else (the workspace root, say)"
)

// optionalStringValue is a string flag that records whether it was given, so
// an explicit empty value can be refused rather than read as absent.
type optionalStringValue struct {
	value *string
	set   *bool
}

func (v optionalStringValue) String() string {
	if v.value == nil {
		return ""
	}
	return *v.value
}

func (v optionalStringValue) Set(s string) error {
	*v.value = s
	*v.set = true
	return nil
}

func (optionalStringValue) Type() string { return "string" }

// writeAuthorityRecordFunc writes the record at (8a). It is a variable so a
// test can make the write fail and watch the rollback.
var writeAuthorityRecordFunc = workspace.WriteAuthorityRecord

// dispatchAuthority is what (2e) resolved: the request, the policy and
// overlay it was resolved against, the record's policy fields, the parent
// links, the principal, and the purpose, which (2e) resolves beside the
// principal from the same parent entry.
type dispatchAuthority struct {
	// act is whose act the dispatch is (callerplace.WhoseAct), an agent's
	// with its session named when niwa can (placedAct), and records the
	// session records the dispatch goes by.
	act     attribution.Attribution
	records *dispatchRecords
	request authority.Request
	// passOn is the pass-on right --pass-on asked for, in R3 order, empty
	// without the flag. Dispatch adds it to the child's record through
	// workspace.RewriteAuthorityRecord before launch.
	passOn    []authority.Authority
	policy    authority.Policy
	overlay   *config.WorkspaceOverlay
	resolved  authority.Record
	parentID  string
	parentSrc string
	// parent is the dispatcher's whole record, nil when there is none.
	parent *foundParent
	// cap is the most this dispatch may grant: what its dispatcher holds, nil
	// when there is no dispatcher to compare against. (2e) and (8a) both
	// check the grant against it.
	cap *authority.DispatcherCap
	// modes is the permission modes the worker's is held within, nil when
	// there is no dispatcher (dispatcherModes).
	modes *modeCap
	// root is true when the dispatch has no dispatcher (cap is nil): the
	// root share caps it, at (2e) and again at (8a), and its record carries
	// root_share.
	root bool
	// The lineage entry's links, with how niwa came by each. The parent
	// session link's id is the calling session's id dispatch uses everywhere
	// else (the telemetry attribute, the record, the mapping): the session
	// variable's value when it is well formed, else "".
	parentSession  lineage.Link
	parentDispatch lineage.Link
	principal      lineage.Principal
	// purpose is what the dispatch is for, nil when it has none: the
	// --purpose value, or the parent entry's (lineage.ResolvePurpose).
	purpose *lineage.Purpose
	// reasons is the reason seam's answer for the resolved grant, one per
	// authority (grantReasons). stampDispatchRecord writes it into the record.
	reasons map[authority.Authority]authority.GrantReason
	// callerAgent is true when the dispatch is held as an agent session's.
	// warnUnlinkedWorker reads it, since its warning speaks to an agent
	// session.
	callerAgent bool
}

// purposeValue is the dispatch's purpose value, "" when it has none.
func (a *dispatchAuthority) purposeValue() string {
	if a == nil || a.purpose == nil {
		return ""
	}
	return a.purpose.Value
}

// authorityRefusal is a refusal whose message may span lines (one per
// offending authority, or one per invalid value). Every line carries the
// usual prefix, so each reads on its own.
type authorityRefusal struct{ err error }

func (r authorityRefusal) Error() string {
	lines := strings.Split(r.err.Error(), "\n")
	for i, l := range lines {
		lines[i] = "niwa: error: " + l
	}
	return strings.Join(lines, "\n")
}

func (r authorityRefusal) Unwrap() error { return r.err }

func refuse(format string, args ...any) error {
	return authorityRefusal{fmt.Errorf(format, args...)}
}

// checkMachineAuthority validates the machine's authority_level,
// authority_ceiling and principal at (2a), beside the permission mode, so a
// broken machine setting stops the dispatch before anything else reads it.
func checkMachineAuthority(gc *config.GlobalConfig, cfgPath string) error {
	if _, err := gc.AuthorityLevel(); err != nil {
		return refuse("%v (in %s)", err, cfgPath)
	}
	if _, err := gc.AuthorityCeiling(); err != nil {
		return refuse("%v (in %s)", err, cfgPath)
	}
	if _, err := gc.Principal(); err != nil {
		return refuse("%v (in %s)", err, cfgPath)
	}
	return nil
}

// parseDispatchRequest turns the three request flags into an
// authority.Request. Vocabulary is checked by authority.Resolve, which names
// the flag; this only splits the comma lists, refusing an empty entry, and
// parses the level. levelSet says --level was given: ParseLevel reads a blank
// value as not set, which is right for config and wrong for a value someone
// typed, so a given --level that is blank is refused rather than resolving to
// the level ceiling.
//
// Every refusal here is a mistake on the command line alone, so each carries
// the usage word under --json. Whether a well-formed name is one the policy
// knows, or a level within the ceiling, is decided later by authority.Resolve
// and keeps failed.
func parseDispatchRequest(level string, levelSet bool, grants, roles, reasonValues []string) (authority.Request, error) {
	var req authority.Request
	if levelSet && strings.TrimSpace(level) == "" {
		return req, dispatchUsage(refuse("--level is empty; accepted values are %s. Leave out --level to take the level ceiling", strings.Join(authority.LevelNames(), ", ")))
	}
	l, err := authority.ParseLevel(level)
	if err != nil {
		var uv *authority.UnknownValueError
		if errors.As(err, &uv) {
			uv.Key = "--level"
		}
		return req, dispatchUsage(authorityRefusal{err})
	}
	req.Level = l
	g, err := authority.ParseNameList(grants)
	if err != nil {
		return req, dispatchUsage(refuse("--grant: %v", err))
	}
	for _, name := range g {
		req.Grants = append(req.Grants, authority.Authority(name))
	}
	r, err := authority.ParseNameList(roles)
	if err != nil {
		return req, dispatchUsage(refuse("--role: %v", err))
	}
	req.Roles = r
	reasons, err := parseGrantReasons(reasonValues, req.Grants)
	if err != nil {
		return req, dispatchUsage(err)
	}
	req.Reasons = reasons
	return req, nil
}

// parsePassOn reads the --pass-on values the way --grant's are split: each
// a named authority, or a comma list of them. An entry that isn't an
// authority this niwa knows is a usage error. The result is in R3 order with
// no duplicates.
func parsePassOn(values []string) ([]authority.Authority, error) {
	names, err := authority.ParseNameList(values)
	if err != nil {
		return nil, dispatchUsage(refuse("--pass-on: %v", err))
	}
	seen := map[authority.Authority]bool{}
	for _, name := range names {
		a, err := authority.ParseAuthority(name)
		if err != nil {
			var uv *authority.UnknownValueError
			if errors.As(err, &uv) {
				uv.Key = "--pass-on"
			}
			return nil, dispatchUsage(authorityRefusal{err})
		}
		seen[a] = true
	}
	var out []authority.Authority
	for _, a := range authority.Authorities() {
		if seen[a] {
			out = append(out, a)
		}
	}
	return out, nil
}

// passOnCaller refuses a --pass-on dispatch that isn't a person's act: a
// dispatched session niwa identifies with person-only, and an agent session
// it can't identify with caller-unplaced, the words niwa authority change
// gives for the same callers.
func passOnCaller(a attribution.Attribution) error {
	switch {
	case a.Kind == attribution.Person:
		return nil
	case a.Identified():
		const detail = "a session asked to give the pass-on right, which only a person gives; nothing was created or launched"
		return &dispatchRefusal{err: refuse("%s: %s", clidoc.ReasonPersonOnly, detail), reason: clidoc.ReasonPersonOnly, detail: detail}
	}
	const detail = "an agent session asked to give the pass-on right, which only a person gives, and niwa can't match that session to one it dispatched in this workspace; nothing was created or launched"
	return &dispatchRefusal{err: refuse("%s: %s", clidoc.ReasonCallerUnplaced, detail), reason: clidoc.ReasonCallerUnplaced, detail: detail}
}

// passOnCeiling refuses a right outside the grant ceiling with the
// outside-the-grant-ceiling refusal --grant gets, naming --pass-on as the
// route that asked for it.
func passOnCeiling(policy authority.Policy, passOn []authority.Authority) error {
	e := authority.EffectivePolicy(policy)
	var offenders []authority.Offender
	for _, a := range passOn {
		if !slices.Contains(e.GrantCeiling, a) {
			offenders = append(offenders, authority.Offender{Authority: a, Routes: []string{"--pass-on"}})
		}
	}
	if len(offenders) == 0 {
		return nil
	}
	return authorityRefusal{&authority.OutsideCeilingError{Offenders: offenders, Ceiling: e.GrantCeiling, CeilingSource: e.GrantCeilingSource}}
}

// passOnDispatcher refuses a right the dispatcher doesn't hold itself with
// past-dispatcher. cap is the dispatch's dispatcher cap: its Held, never its
// PassOn, bounds the right, so a carrier can't pass the right itself on. A
// nil cap is a dispatch no other session dispatched, bounded by the root
// share.
func passOnDispatcher(root string, policy authority.Policy, cap *authority.DispatcherCap, passOn []authority.Authority) error {
	if len(passOn) == 0 {
		return nil
	}
	var held []authority.Authority
	var who string
	if cap == nil {
		share := authority.EffectiveRootShare(policy)
		held = share.Grant
		who = fmt.Sprintf("the root share (%s), which bounds a dispatch no other session dispatched", share.Source)
	} else {
		held = cap.Held
		who = "the dispatcher"
		if cap.DispatchID != "" {
			if e, ok := authcheck.ReadLineage(root, cap.DispatchID); ok && e.DispatchID == cap.DispatchID && e.SessionID != "" {
				who += " session " + e.SessionID
			}
			who += fmt.Sprintf(" (dispatch %s)", cap.DispatchID)
		}
	}
	var lines []string
	for _, a := range passOn {
		if !slices.Contains(held, a) {
			list := "none"
			if len(held) > 0 {
				names := make([]string, len(held))
				for i, h := range held {
					names[i] = string(h)
				}
				list = strings.Join(names, ", ")
			}
			lines = append(lines, fmt.Sprintf("the right to pass on %s is past what %s holds (%s)", a, who, list))
		}
	}
	if len(lines) == 0 {
		return nil
	}
	detail := strings.Join(lines, "; ") + "; nothing was created or launched"
	return &dispatchRefusal{err: refuse("%s: %s", clidoc.ReasonPastDispatcher, detail), reason: clidoc.ReasonPastDispatcher, detail: detail}
}

// passOnEntries is the pass_on member for the authorities given, all since
// at.
func passOnEntries(list []authority.Authority, at time.Time) []authority.PassOnEntry {
	out := make([]authority.PassOnEntry, len(list))
	for i, a := range list {
		out[i] = authority.PassOnEntry{Authority: a, Since: at.UTC().Format(time.RFC3339)}
	}
	return out
}

// writeDispatchPassOn adds the pass-on right to a new dispatch's record,
// root copy and instance copy, through workspace.RewriteAuthorityRecord.
func writeDispatchPassOn(root, instancePath, dispatchID string, list []authority.Authority, at time.Time) error {
	entries := passOnEntries(list, at)
	return workspace.RewriteAuthorityRecord(root, instancePath, dispatchID, func(rec *authority.Record) error {
		rec.PassOn = entries
		return nil
	})
}

// parseGrantReasons reads the --grant-reason values, each <authority>=<text>
// split at the first '='. A reason pairs with a --grant on the same
// dispatch: one naming an authority this dispatch doesn't --grant (a role's
// authority included, since a role gives its own reason) is refused, and so
// is a second reason for the same authority. The text is kept as typed; it is
// cleaned where it is stored (authority.WithReasons). An empty text is no
// reason, so no flag value ever makes a reason required.
func parseGrantReasons(values []string, grants []authority.Authority) (map[authority.Authority]string, error) {
	if len(values) == 0 {
		return nil, nil
	}
	out := make(map[authority.Authority]string, len(values))
	for _, v := range values {
		name, text, ok := strings.Cut(v, "=")
		name = strings.TrimSpace(name)
		if !ok {
			return nil, refuse("--grant-reason %q has no '='; write it as <authority>=<text>", authority.CleanText(v))
		}
		if !authority.ValidName(name) {
			return nil, refuse("--grant-reason: %q is not an authority name; write it as <authority>=<text>", authority.CleanText(name))
		}
		a := authority.Authority(name)
		if !slices.Contains(grants, a) {
			return nil, refuse("--grant-reason %s has no --grant %s on this dispatch to pair with; a reason pairs with a --grant on the same dispatch (a role's authorities take the role's own reason)", name, name)
		}
		if _, dup := out[a]; dup {
			return nil, refuse("--grant-reason %s is given twice; give one reason per authority", name)
		}
		out[a] = text
	}
	return out, nil
}

// parseMCPServerFlags reads the --mcp-server values: each a name, or a comma
// list of names, in the alphabet a record and the launch approval accept.
// set reports that the flag was given, so the share is narrowed to names.
func parseMCPServerFlags(values []string) (names []string, set bool, err error) {
	if len(values) == 0 {
		return nil, false, nil
	}
	for _, v := range values {
		for _, part := range strings.Split(v, ",") {
			name := strings.TrimSpace(part)
			if name == "" {
				return nil, false, refuse("--mcp-server: %q has an empty entry", v)
			}
			if !authority.ValidMCPServerName(name) {
				return nil, false, refuse("--mcp-server: %q is not a tool server name (letters, digits, '-' and '_', at most 64)", name)
			}
			names = append(names, name)
		}
	}
	if len(names) > authority.MaxMCPServers {
		return nil, false, refuse("--mcp-server names %d servers; a share holds at most %d", len(names), authority.MaxMCPServers)
	}
	return names, true, nil
}

// resolveDispatchAuthority is step (2e). It refuses when the workspace config
// didn't load (a missing file included: neither the level nor the ceiling
// may fall back to a default because the file was unreadable), finds the
// overlay the way provisioning will, validates the three layers, parses and
// resolves the request, and reads the dispatcher's own record for the parent
// link. caller is the calling session as the launch spec's environment names
// it, read once by the caller at this step; the dispatcher cap and the
// lineage links are resolved from it and from what this step finds. Every
// refusal returns before the preflight, so nothing exists yet.
func resolveDispatchAuthority(warn io.Writer, cwd, workspaceRoot, wsConfigPath string, caller callerSession, wsConfig *config.WorkspaceConfig, cfgErr error, gc *config.GlobalConfig) (*dispatchAuthority, error) {
	if cfgErr != nil || wsConfig == nil {
		if cfgErr == nil {
			cfgErr = errors.New("no configuration was loaded")
		}
		return nil, refuse("loading %s: %v; dispatch resolves its authority from that file and won't fall back to a default", wsConfigPath, cfgErr)
	}
	sourceURL, err := removalpass.RegisteredConfigSourceURL(workspaceRoot, wsConfig, gc)
	if err != nil {
		return nil, refuse("%v", err)
	}
	overlay, err := workspace.ResolveAuthorityOverlay(workspaceRoot, sourceURL)
	if err != nil {
		return nil, refuse("%v", err)
	}
	policy, warnings, err := config.AuthorityPolicy(wsConfig, overlay, gc)
	for _, w := range warnings {
		fmt.Fprintf(warn, "niwa dispatch: warning: %s\n", w)
	}
	if err != nil {
		return nil, authorityRefusal{err}
	}
	req, err := parseDispatchRequest(dispatchLevel, dispatchLevelSet, dispatchGrants, dispatchRoles, dispatchGrantReasons)
	if err != nil {
		return nil, err
	}
	req.NoDispatch = dispatchNoDispatch
	passOn, err := parsePassOn(dispatchPassOn)
	if err != nil {
		return nil, err
	}
	if req.MCPServers, req.MCPServersSet, err = parseMCPServerFlags(dispatchMCPServers); err != nil {
		return nil, err
	}
	if dispatchNoMCPServer {
		if req.MCPServersSet {
			return nil, dispatchUsage(refuse("--no-mcp-server and --mcp-server can't be used together: --no-mcp-server holds no tool server and --mcp-server names some"))
		}
		req.MCPServers, req.MCPServersSet = []string{}, true
	}
	// Only a person gives the pass-on right: the caller is placed before any
	// bound is read, so a session asking is refused with person-only
	// whatever else its request holds.
	act := callerplace.WhoseAct(dispatchCaller(workspaceRoot))
	records := &dispatchRecords{root: workspaceRoot, person: act.IsPerson(), warn: warn}
	placed := placedAct(records, act, caller.Key)
	if len(passOn) > 0 {
		if err := passOnCaller(placed); err != nil {
			if !placed.Identified() {
				// A record that can't be read may be the session's.
				if _, unread := agentCaller(records, caller, act); unread != nil {
					return nil, unread
				}
			}
			return nil, err
		}
	}
	resolved, err := authority.Resolve(policy, req)
	if err != nil {
		return nil, authorityRefusal{err}
	}
	if err := passOnCeiling(policy, passOn); err != nil {
		return nil, err
	}
	parent, parentSrc, cwdInstance, cwdInInstance, err := dispatchParent(cwd, workspaceRoot)
	if err != nil {
		return nil, err
	}
	auth := &dispatchAuthority{
		act:       placed,
		records:   records,
		passOn:    passOn,
		request:   req,
		policy:    policy,
		overlay:   overlay,
		resolved:  resolved,
		parentSrc: parentSrc,
		parent:    parent,
	}
	if parent != nil {
		auth.parentID = parent.DispatchID
	}
	// The child may hold no named authority its dispatcher doesn't and run at
	// no wider level, refused here with the rest of (2e), before anything
	// exists. With no --level it takes the dispatcher's when that is narrower.
	if act.IsPerson() {
		caller = caller.asPerson()
	} else if caller, err = agentCaller(records, caller, act); err != nil {
		return nil, err
	}
	auth.callerAgent = caller.RootAgent
	grants := authcheck.GrantResolver{Root: workspaceRoot, Policy: policy, Session: records.lookup}
	anchored, err := instanceCap(grants, records, parent, cwdInstance, cwdInInstance)
	if err != nil {
		return nil, err
	}
	if auth.cap, err = callerCap(grants, records, caller, anchored, cwdInstance, cwdInInstance); err != nil {
		return nil, err
	}
	if auth.resolved, err = authority.CapByDispatcher(resolved, req, auth.cap); err != nil {
		return nil, authorityRefusal{err}
	}
	auth.modes = dispatcherModes(records, caller, auth.cap, anchored)
	// The first read may have been one that gives no error itself: the grant
	// resolver's, or the one for the modes, which looks for a Codex chat with
	// no caller key.
	if err := records.storeUnread(); err != nil {
		return nil, err
	}
	// With no dispatcher to cap it, the root share does: a dispatch with no
	// parent session starts from it, as a watch-started session does.
	if auth.cap == nil {
		auth.root = true
		if auth.resolved, err = authority.CapByRootShare(resolved, req, authority.EffectiveRootShare(policy)); err != nil {
			return nil, authorityRefusal{err}
		}
	}
	// The right is held to what the dispatcher holds itself, never what it
	// only passes on, or to the root share for a dispatch with none.
	if err := passOnDispatcher(workspaceRoot, policy, auth.cap, passOn); err != nil {
		return nil, err
	}
	auth.reasons = grantReasons(policy, req, auth.resolved.Grant)
	// A caller whose session isn't verified holds none, and its parent
	// session is recorded as stripped rather than as the session it named:
	// that name is what couldn't be trusted. A caller key is checked, so
	// inside an instance the session it identifies is the parent whatever
	// the variable says. The links and the principal's trust follow from
	// that; what the dispatch may hold was settled above.
	callerID, callerStripped := caller.ID(), caller.Stripped()
	keyed, err := caller.keyBoundSession(grants, records)
	if err != nil {
		return nil, err
	}
	keyedInInstance := cwdInInstance && keyed != ""
	if keyedInInstance {
		callerID, callerStripped = keyed, false
	} else if !cwdInInstance && caller.RootAgent {
		callerID, callerStripped = caller.KeySession, false
	}
	holdsNone := auth.cap != nil && auth.cap.Stripped != ""
	unverified := !callerStripped && !keyedInInstance && holdsNone
	if keyedInInstance && holdsNone {
		fmt.Fprintf(warn, "niwa dispatch: warning: the dispatch holds no named authority, and its parent session is recorded as the one the caller key identifies: %s\n", auth.cap.Stripped)
	} else if callerStripped {
		fmt.Fprintf(warn, "niwa dispatch: warning: %s is set but no calling session resolves, so the parent session is recorded as stripped and the dispatch holds no named authority\n", caller.Marker)
	} else if unverified {
		fmt.Fprintf(warn, "niwa dispatch: warning: the calling session isn't verified, so the parent session is recorded as stripped and the dispatch holds no named authority: %s\n", auth.cap.Stripped)
	}
	// checkMachineAuthority refused an invalid principal at (2a).
	declared, _ := gc.Principal()
	in, err := gatherLineageInputs(records, callerID, cwdInstance, cwdInInstance, auth.parentID, parentSrc, declared)
	if err != nil {
		return nil, err
	}
	in.CallerStripped = callerStripped || unverified
	// Only an actual caller key match sets this, never the session variable.
	in.CallerKeyMatched = keyed != "" && !in.CallerStripped
	auth.parentSession, auth.parentDispatch, auth.principal = lineage.Resolve(in)
	var overridden bool
	auth.purpose, overridden = lineage.ResolvePurpose(dispatchPurpose, in.ParentEntry, auth.parentDispatch)
	if overridden {
		fmt.Fprintf(warn, "niwa dispatch: warning: the parent dispatch's purpose is %s, which a child keeps, so --purpose %s is recorded as %s\n",
			lineage.PurposeEvaluation, dispatchPurpose, lineage.PurposeEvaluation)
	}
	return auth, nil
}

// gatherLineageInputs gathers what the link and principal rules read beyond
// what dispatchParent already found. It returns an error when records can't
// tell an agent session's dispatch which mapping there is; for a person's,
// one that can't be read counts as no mapping, which makes the session link
// handed and the root fallback none, never observed or mapped.
//
// The instance's newest mapping is read only when --parent-from was not
// given, since the rules don't consult it then. The mapping keyed by the
// variable's value is read only at the workspace root (the working directory
// in no instance) and only when the value is a lowercase UUID, the only key
// shape the store accepts. With --parent-from it names no parent; it is read
// only so an anchor can be compared with a key-bound caller's own dispatch.
//
// The parent's lineage entry is read by whichever parent dispatch id
// resolved: the dispatcher's record or the root mapping. An entry that is
// missing, unreadable or of a later version is left nil, which the principal
// rules read as a parent whose principal couldn't be inherited.
func gatherLineageInputs(records *dispatchRecords, sessionVar string, cwdInstance workspace.FoundInstance, cwdInInstance bool, parentID, parentSrc, declaredPrincipal string) (lineage.Inputs, error) {
	in := lineage.Inputs{
		SessionVar:         sessionVar,
		ParentFromSet:      dispatchParentFromSet,
		CwdInInstance:      cwdInInstance,
		ParentDispatchID:   parentID,
		ParentDispatchFrom: parentSrc,
		DeclaredPrincipal:  declaredPrincipal,
	}
	switch {
	case cwdInInstance:
		if !dispatchParentFromSet {
			newest, err := records.newest(cwdInstance.Instance)
			if err != nil {
				return lineage.Inputs{}, err
			}
			in.NewestMappedSession = newest
		}
	// workspace.ValidSessionID is the store's lowercase-UUID key shape, not
	// the looser calling-session shape lineage.Resolve accepts for the link.
	// With --parent-from the mapping is still read, so lineage.Resolve can
	// tell an anchor naming a key-bound caller's own dispatch from any other.
	case workspace.ValidSessionID(sessionVar):
		m, _, err := records.record(sessionVar)
		if err != nil {
			return lineage.Inputs{}, err
		}
		in.RootMappedDispatch = m.DispatchID
	}
	// A record's parent id is set only for the cwd and --parent-from rows.
	// The root mapping names the parent dispatch only when neither applies:
	// with --parent-from the parent is the anchor's, or none when the anchor
	// has no record. lineage.Resolve checks the entry it gets is the parent
	// link's.
	parentDispatch := parentID
	if parentDispatch == "" && !dispatchParentFromSet {
		parentDispatch = in.RootMappedDispatch
	}
	in.ParentEntry = readParentEntry(records.root, parentDispatch)
	return in, nil
}

// readParentEntry reads the parent dispatch's lineage entry, nil when there
// is no parent id, the id isn't a dispatch id, or the entry is missing,
// unreadable or of a later version.
func readParentEntry(workspaceRoot, dispatchID string) *lineage.Entry {
	if dispatchID == "" {
		return nil
	}
	stored, found, err := workspace.ReadLineageEntry(workspaceRoot, dispatchID)
	if err != nil || !found || stored.Parsed.LaterVersion {
		return nil
	}
	e := stored.Parsed.Entry
	return &e
}

// newestMappedSession is the session id of the newest mapping naming the
// instance, or "" when none does. FindInstance
// resolves symlinks and the path a mapping records may not be resolved, so a
// mapping names the instance when its cleaned path is the instance's or
// resolves to it. Every such mapping is then grouped under the instance's
// path, whatever its spelling, so NewestMappingPerInstance picks the newest
// of them all.
func newestMappedSession(mappings []workspace.SessionMapping, instance string) string {
	key := filepath.Clean(instance)
	var named []workspace.SessionMapping
	for _, m := range mappings {
		path := filepath.Clean(m.InstancePath)
		if path != key {
			resolved, err := filepath.EvalSymlinks(path)
			if err != nil || resolved != key {
				continue
			}
		}
		m.InstancePath = key
		named = append(named, m)
	}
	return workspace.NewestMappingPerInstance(named)[key].SessionID
}

// foundParent is the record dispatchParent found for the dispatcher: the
// copy at the workspace root. With noRootCopy there is none, only DispatchID
// is set, and the dispatcher holds nothing.
type foundParent struct {
	authority.Record
	noRootCopy bool
}

// dispatchParent finds the dispatcher's own record: through --parent-from
// when given, else from the working directory, never from the session id
// variable (a Codex worker inherits its dispatcher's). The instance's record
// says only which dispatch made it; the record returned is that dispatch's
// copy at the workspace root, the one niwa authority change writes first. It
// returns the whole record and how it was found, or nil and none when the
// directory is in no instance or the instance has no record. A dispatch with
// no root copy is still the parent, marked noRootCopy. A record that exists
// in either place but can't be used refuses: recording no parent for an
// instance that has one would hide the link later checks follow. It also
// returns the working directory's instance and whether there is one (the zero
// value and false when not), which the lineage links read.
func dispatchParent(cwd, workspaceRoot string) (*foundParent, string, workspace.FoundInstance, bool, error) {
	cwdInstance, cwdInInstance, err := workspace.FindInstanceUnder(workspaceRoot, cwd)
	if err != nil {
		return nil, "", workspace.FoundInstance{}, false, refuse("resolving the working directory for the parent link: %v", err)
	}
	instance, source := "", authority.ParentSourceNone
	switch {
	case dispatchParentFromSet:
		anchor, err := checkParentFrom(dispatchParentFrom, workspaceRoot)
		if err != nil {
			return nil, "", cwdInstance, cwdInInstance, err
		}
		if cwdInInstance && cwdInstance.Instance != anchor.Instance {
			return nil, "", cwdInstance, cwdInInstance, refuse("--parent-from %s is in instance %s, but this dispatch runs inside instance %s; the anchor must name the instance it runs in",
				strconv.Quote(dispatchParentFrom), anchor.Instance, cwdInstance.Instance)
		}
		instance, source = anchor.Instance, authority.ParentSourceAnchor
	case cwdInInstance:
		instance, source = cwdInstance.Instance, authority.ParentSourceCwd
	default:
		return nil, authority.ParentSourceNone, cwdInstance, cwdInInstance, nil
	}
	own, found, err := workspace.ReadAuthorityRecord(instance)
	if err != nil {
		return nil, "", cwdInstance, cwdInInstance, refuse("the dispatching instance %s has an authority record that can't be used: %v; refusing to dispatch rather than record no parent", instance, err)
	}
	if !found {
		return nil, authority.ParentSourceNone, cwdInstance, cwdInInstance, nil
	}
	rec, found, err := workspace.ReadAuthorityCopy(workspaceRoot, own.DispatchID)
	if err == nil && found && rec.DispatchID != own.DispatchID {
		err = errors.New("it names another dispatch")
	}
	if err != nil {
		return nil, "", cwdInstance, cwdInInstance, refuse("the workspace root's copy of the authority record of the dispatching instance %s can't be used: %v; refusing to dispatch", instance, err)
	}
	if !found {
		return &foundParent{Record: authority.Record{DispatchID: own.DispatchID}, noRootCopy: true}, source, cwdInstance, cwdInInstance, nil
	}
	return &foundParent{Record: rec}, source, cwdInstance, cwdInInstance, nil
}

// dispatcherCap finds what this dispatch's dispatcher holds, the most the
// child may be granted, or nil when there is no dispatcher to compare
// against and only the grant ceiling limits the child. What a dispatcher
// holds is its record's grant as grants resolves it now, not the list
// recorded when it was dispatched, so a role widened since reaches the
// children a lineage started earlier dispatches, and a narrowed one stops at
// the dispatcher.
//
// Inside an instance (the working directory's, or the one --parent-from
// names) the dispatcher is that instance's dispatch: its record's grant caps
// the child, and a later-version record holds nothing. An instance with no
// record that a dispatch-written mapping names was dispatched and lost its
// record, so it caps at nothing; one with neither (made by `niwa create`)
// has no dispatcher.
//
// At the workspace root there is no instance to read, so the dispatcher is
// the calling session, when sessionVar names a mapping dispatch wrote (for a
// caller in an agent session, callerCap passes the session its caller key
// identifies, never the raw variable): that dispatch's record caps the child, and a record that is
// missing, unusable or names another dispatch caps at nothing. A Codex worker
// inherits its dispatcher's variable, so it may name an ancestor rather than
// the caller; an ancestor dispatched under this rule holds at least what its
// descendants do, so this never refuses wrongly. No such mapping, no
// dispatcher.
//
// A dispatch from outside every instance that names an instance with
// --parent-from takes both: the named instance's cap and the calling
// session's, so the anchor can narrow what the child gets but never widen it.
//
// anchored is the instance's cap (instanceCap).
func dispatcherCap(grants authcheck.GrantResolver, records *dispatchRecords, sessionVar string, anchored *authority.DispatcherCap, cwdInInstance bool) (*authority.DispatcherCap, error) {
	if cwdInInstance {
		return anchored, nil
	}
	// Outside every instance --parent-from may have chosen the instance, and
	// it never adds to a grant: the calling session's own dispatcher, when it
	// has one, still caps the child, whatever instance the anchor names.
	session, err := sessionCap(grants, records, sessionVar)
	if err != nil {
		return nil, err
	}
	return narrowerCap(anchored, session), nil
}

// holdsNone is the cap of a caller that can't be identified: no named
// authority and no tool server. It keeps an anchored instance's
// withheld-dispatch note, so that refusal still wins.
func holdsNone(anchored *authority.DispatcherCap, reason string) *authority.DispatcherCap {
	none := &authority.DispatcherCap{Stripped: reason}
	if anchored != nil && anchored.WithheldBy != "" {
		none.WithheldBy, none.WithheldSource, none.WithheldByInstance, none.WithheldWord = anchored.WithheldBy, anchored.WithheldSource, true, anchored.WithheldWord
	}
	return none
}

// unmappedKeySession is why a caller whose key matched a mapping holds none
// when no dispatch-written mapping is found under that session's own id.
const unmappedKeySession = "the session the caller key matches has no dispatch-written mapping under its own id, so niwa can't read which dispatch caps it"

// callerCap is dispatcherCap for the calling session the environment names.
// Outside every instance, a caller in an agent session (atRootIn's RootAgent)
// is capped by the dispatch of the session its caller key identifies, and
// holds none when no key identifies one, so neither a variable nor a record
// the caller wrote or aimed elsewhere chooses its cap. A plain terminal,
// which sets no agent variable and has no agent above it, is the operator's
// own dispatch and keeps the session variable's cap or none, and so is any
// other caller with no agent detected, with a terminal or without (asPerson).
//
// Inside an instance the instance's record caps the dispatch, and a stripped
// caller holds none: it runs in an agent session that can't be identified.
// A stripped caller in, or anchored to, an instance whose record leaves
// dispatching out is still refused: the record is the instance's, not the
// caller's, so unsetting the session variable never turns a refusal into a
// launch. The working directory alone never chooses the cap, so the caller
// is placed there too (inInstance): a session its caller key identifies is
// capped by the narrower of the instance's record and its own dispatch, and
// an agent session nothing identifies, in an instance no dispatch made,
// holds none, as it would at the workspace root.
//
// A dispatch passes a caller asPerson or asAgent has settled. Only a test
// passes one that neither has, and atRootIn reads it, which holds a caller
// it can't tell to none.
func callerCap(grants authcheck.GrantResolver, records *dispatchRecords, caller callerSession, anchored *authority.DispatcherCap, cwdInstance workspace.FoundInstance, cwdInInstance bool) (*authority.DispatcherCap, error) {
	if !cwdInInstance || caller.Stripped() {
		return callerCapAt(grants, records, caller, anchored, cwdInInstance)
	}
	placed := caller
	if !placed.rooted {
		var err error
		if placed, err = placed.atRootIn(records); err != nil {
			return nil, err
		}
	}
	if !placed.RootAgent {
		return anchored, nil
	}
	switch {
	case placed.KeySession != "":
		own, err := sessionCap(grants, records, placed.KeySession)
		if err != nil {
			return nil, err
		}
		if own != nil {
			return narrowerCap(anchored, own), nil
		}
		return holdsNone(anchored, unmappedKeySession), nil
	case placed.Key != "":
		// A key that matches no session identifies nobody, here as at the
		// workspace root.
		return holdsNone(anchored, placed.RootReason), nil
	}
	// An agent session with no caller key holds none in any instance, as at
	// the root. Its session record and variables are values another worker
	// can set (a keyed worker can point its record directory at a pre-key
	// sibling's), so they can't vouch for it; a session dispatched before
	// caller keys gets the restart advice through RootReason.
	reason := placed.RootReason
	if reason == "" {
		reason = "this runs in an agent session with no caller key, and no session record verifies it as dispatched into this instance; " + callerWayOut
	}
	none := holdsNone(anchored, reason)
	if anchored == nil {
		// In an instance no dispatch made, the session a person bound at
		// its root holds the machine config's roles for it, and hands out
		// only those; it still grants no authority.
		var noProcStart bool
		none.MachineRoles, noProcStart = boundRootCallerRoles(grants, placed, cwdInstance)
		if noProcStart {
			// The machine config has [[instance_roles]] entries, for this
			// root or another (they aren't matched before the caller is
			// named), and the session record that would name the caller has
			// no procStart: say so, or the refusal is silent about why.
			none.Stripped += "; " + callerplace.EvidenceNoProcStart
		}
	}
	return none, nil
}

// dispatchAccountHome is the account's home from the user database, the
// only home dispatch reads [[instance_roles]] under. A variable so a test
// can give it a temporary home.
var dispatchAccountHome = callerplace.AccountHome

// boundRootCallerRoles is the roles the machine config gives the caller as
// the session bound at the instance root, or none. The caller is the
// session its nearest claude process's session record names, with no
// dispatch-mode variable and its project directory the instance root.
//
// The entries come only from the account's own machine config (see
// accountInstanceRoles), never from a config the caller's XDG_CONFIG_HOME or
// HOME points at, so what the bound session can hand out is limited to the
// roles that config's entries give the root. noProcStart is set when the
// config gives entries and the session record has no procStart, so the
// caller can't be named.
func boundRootCallerRoles(grants authcheck.GrantResolver, caller callerSession, inst workspace.FoundInstance) (roles []string, noProcStart bool) {
	if os.Getenv(config.DispatchModeEnv) != "" {
		return nil, false
	}
	entries := accountInstanceRoles(grants.Policy)
	if len(entries) == 0 {
		return nil, false
	}
	// The caller is the session the nearest claude process's own session
	// record names, found by a walk that refuses a process started with the
	// caller key or the dispatch mode. Its variables and job record are the
	// caller's to set, so they never choose the id; when set, they must
	// agree with it.
	id, noProcStart, ok := callerplace.NearestSessionRecord()
	if !ok {
		return nil, noProcStart
	}
	if caller.Var != "" && caller.Var != id {
		return nil, false
	}
	if caller.RecordID != "" && !caller.RecordElsewhere && caller.RecordID != id {
		return nil, false
	}
	return authority.MachineRoles(authority.MachineRoleQuery{
		SessionID:    id,
		ProjectDir:   os.Getenv("CLAUDE_PROJECT_DIR"),
		InstanceRoot: inst.Instance,
		Entries:      entries,
		Reads:        authcheck.MachineRoleReads(),
	}), false
}

// accountInstanceRoles reads [[instance_roles]] from the account home's
// .config/niwa/config.toml, the home taken from the user database, and
// resolves them against the roles policy declares. The caller sets
// XDG_CONFIG_HOME and HOME for its own command, and the gate guards the
// machine config only where the hook finds it, so a config either variable
// names elsewhere could say anything: when either names anywhere but the
// account's home and its .config, there are no entries. Any read that fails
// gives none.
func accountInstanceRoles(policy authority.Policy) []authority.InstanceRoleEntry {
	home, err := dispatchAccountHome()
	if err != nil || !filepath.IsAbs(home) {
		return nil
	}
	home = filepath.Clean(home)
	if v := os.Getenv("HOME"); v != "" && filepath.Clean(v) != home {
		return nil
	}
	configHome := filepath.Join(home, ".config")
	if v := os.Getenv("XDG_CONFIG_HOME"); v != "" && filepath.Clean(v) != configHome {
		return nil
	}
	gc, err := config.LoadGlobalConfigFrom(filepath.Join(configHome, "niwa", "config.toml"))
	if err != nil || gc == nil {
		return nil
	}
	p := policy
	p.RoleDiagnostics = nil
	authority.ResolveInstanceRoles(&p, gc.InstanceRoles)
	return p.InstanceRoles
}

// callerCapAt is callerCap outside every instance, and for a stripped caller
// anywhere.
func callerCapAt(grants authcheck.GrantResolver, records *dispatchRecords, caller callerSession, anchored *authority.DispatcherCap, cwdInInstance bool) (*authority.DispatcherCap, error) {
	if !cwdInInstance && !caller.rooted {
		var err error
		if caller, err = caller.atRootIn(records); err != nil {
			return nil, err
		}
	}
	if !cwdInInstance && caller.RootAgent {
		if caller.KeySession == "" {
			return holdsNone(anchored, caller.RootReason), nil
		}
		// The key matched a mapping, but a cap is read again by session id.
		// When that read finds no dispatch-written mapping (an id that isn't
		// valid, or a file that names another session), no dispatch caps the
		// caller, and an agent session with no dispatcher holds none rather
		// than falling through to the root share.
		own, err := sessionCap(grants, records, caller.KeySession)
		if err != nil {
			return nil, err
		}
		if own == nil {
			return holdsNone(anchored, unmappedKeySession), nil
		}
		return narrowerCap(anchored, own), nil
	}
	if caller.Stripped() {
		return holdsNone(anchored, caller.strippedReason()), nil
	}
	return dispatcherCap(grants, records, caller.Var, anchored, cwdInInstance)
}

// asPerson is c as the caller of a dispatch that is the person's act: no
// agent session is behind it, so no session's dispatch caps it.
func (c callerSession) asPerson() callerSession {
	c.rooted = true
	return c
}

// asAgent is c as the caller of a dispatch niwa detected an agent session
// behind. With none of Claude Code's variables and no caller key set, act names
// the ancestor that is an agent, or Codex's variable, and the share rests on
// that same read, as the launch record does. Codex's variable counts the same
// beside the session variable, and the reason then names Codex's, the one that
// makes the caller an agent's. Otherwise atRootIn finds which session it is. A
// caller with only the session variable set, at a terminal with no agent above
// it, isn't held as an agent session: that session's dispatch caps it when one
// made it. The error is that of records, which can't tell which session it is.
func (c callerSession) asAgent(records *dispatchRecords, act attribution.Attribution) (callerSession, error) {
	if c.Marker == "" && c.Key == "" && (c.Var == "" || os.Getenv(codexThreadEnv) != "") {
		c.rooted, c.RootAgent, c.RootReason = true, true, agentAboveReason(act.Evidence)
		if c.Var != "" || act.Evidence == callerplace.EvidenceCodexThread {
			c.RootReason = fmt.Sprintf("this runs in an agent session (%s) and no caller key is set, so niwa can't verify which session is calling; %s", callerplace.EvidenceCodexThread, callerWayOut)
		}
		return c, nil
	}
	return c.atRootIn(records)
}

// agentCaller is caller as asAgent settles it, with an error when the records
// that would tell which session it is can't be read.
func agentCaller(records *dispatchRecords, caller callerSession, act attribution.Attribution) (callerSession, error) {
	caller, err := caller.asAgent(records, act)
	if err != nil {
		return caller, err
	}
	if caller.varAlone {
		// A person's environment may still have it from an earlier session.
		records.hint = fmt.Sprintf(". The calling session comes from %s. A session can't change this for itself; a person whose terminal still has the variable from an earlier session can run the dispatch from a new terminal", caller.varName)
	}
	// Placing the caller may have read them too.
	return caller, records.storeUnread()
}

// agentAboveReason is why a caller with an agent among its ancestors, and no
// agent variable or caller key of its own, holds none.
func agentAboveReason(detail string) string {
	return fmt.Sprintf("no agent variable is set, but this runs in an agent session (%s) and no caller key is set, so niwa can't verify which session is calling; %s", detail, callerWayOut)
}

// attended settles a caller whose only mark is that it has no controlling
// terminal (Unattended). When the account's machine config lists command, the
// caller is the person's, as it is for destroy and reset: unattendedPerson
// logs the use and says so on stderr. Otherwise it still holds none, and
// RootReason gains route, the way out. Any other caller comes back as it was.
func (c callerSession) attended(stderr io.Writer, command, target, route string) callerSession {
	if !c.Unattended {
		return c
	}
	place := unattendedPerson(stderr, command, target, attribution.Attribution{Kind: attribution.Unknown, Evidence: callerplace.EvidenceNoTerminal})
	if place.Kind == attribution.Person {
		c.RootAgent, c.Unattended, c.RootReason = false, false, ""
		return c
	}
	c.RootReason += "; " + route
	return c
}

// atRoot is atRootIn for niwa watch decide, whose check watch review open and
// edit share. It reads the store at each lookup, and takes a record it can't
// read as one that isn't there.
func (c callerSession) atRoot(root string) callerSession {
	c, _ = c.atRootIn(rootRecords(root))
	return c
}

// atRootIn identifies the caller of niwa watch decide (atRoot), and of a
// dispatch niwa detected an agent session behind, at the workspace root or
// inside an instance. It looks the caller up in records, and its error is
// theirs. It decides whether the caller is held as an agent session
// (RootAgent): an agent variable or a caller key is set, or, with neither, an
// ancestor process is an agent, its ancestors can't be read, or it has no
// controlling terminal. The last is what an agent's child looks like once it
// has left the agent's process tree and cleared its environment, and what
// cron looks like too, so it fails closed. Such a caller is the session
// whose dispatch-written mapping records its caller key's hash
// (KeySession), or, with no such session, holds none for RootReason.
//
// A session dispatched before niwa minted caller keys carries none and its
// mapping records no hash. It holds none like any other caller with no key,
// and the reason says so, so the way out is clear.
func (c callerSession) atRootIn(records callerRecords) (callerSession, error) {
	c.rooted = true
	c.RootAgent = c.Marker != "" || c.Key != ""
	anc := callerplace.AncestryVerdict{}
	if !c.RootAgent {
		anc = callerplace.Ancestry()
		c.RootAgent = anc.Verdict != callerplace.AncestryNone
		c.varAlone = !c.RootAgent && c.Var != ""
	}
	if !c.RootAgent {
		if callerHasTerminal() {
			return c, nil
		}
		c.RootAgent = true
		if c.Var != "" {
			// The session variable is an agent's, so the machine config's
			// setting doesn't cover this caller, as it doesn't for destroy.
			c.RootReason = fmt.Sprintf("%s is set and this runs with no controlling terminal, so niwa counts it as an agent session, and no caller key is set; %s", c.varName, callerWayOut)
			return c, nil
		}
		c.Unattended = true
		c.RootReason = "this runs with " + callerplace.EvidenceNoTerminal + ", so niwa can't tell a scheduled job or an app from a process an agent session detached"
		return c, nil
	}
	if c.Key != "" {
		id, reason, err := records.keySession(c.Key)
		c.KeySession = id
		if id == "" {
			c.RootReason = reason + "; " + callerWayOut
		}
		return c, err
	}
	switch {
	case c.Marker != "" && c.Stripped():
		c.RootReason = c.strippedReason()
	case c.Marker != "":
		// No key, but the agent's own variables and record: #772's checks
		// say which part fails, and a session that passes them all was
		// dispatched before keys or lost its key.
		legacy, why, err := verifiedCallerSession(records, c)
		switch {
		case err != nil:
			return c, err
		case why != "":
			c.RootReason = why
		case legacy.CallerKeySHA256 == "":
			// Dispatched before the binding.
			c.RootReason = legacySessionReason(c.RecordID)
		default:
			_, reason, _ := records.keySession("")
			c.RootReason = reason + "; " + callerWayOut
		}
	case anc.Verdict == callerplace.AncestryAgent:
		c.RootReason = agentAboveReason(anc.Detail)
	default:
		c.RootReason = fmt.Sprintf("niwa can't read this process's ancestors to tell an agent session from a terminal (%s), so it counts this as an agent session, and no caller key is set; %s", anc.Detail, callerWayOut)
	}
	return c, nil
}

// legacySessionReason says why sessionID, dispatched before the binding,
// holds none, at the root or in any instance, and the ways out.
func legacySessionReason(sessionID string) string {
	return fmt.Sprintf("the calling session %s was dispatched before the binding existed, so it carries no caller key and niwa can't verify it, at the workspace root or inside any instance; restart the session under this niwa by dispatching it again, or run niwa dispatch from a terminal outside any agent session", sessionID)
}

// verifiedCallerSession is the mapping of the session a keyless caller's
// session record (RecordID) and variables point to, when they hold together,
// or says why they don't. The error is that of records.
// It decides no cap: a keyless caller at the root holds none whatever it
// returns. atRootIn uses it only to choose the reason printed, so a session
// dispatched before caller keys gets the restart advice rather than a
// forgery reason. Every value it reads is one the caller can set; it takes
// only a session record read from the agent's own record root, naming a
// session niwa dispatch started, with the session variable, when set,
// naming the same session.
//
// A session that isn't verified this way may be the caller's own, such as
// an interactive chat at the workspace root, which no dispatch started; it
// holds none too, since niwa can't tell it from a session naming another's
// id.
//
// The checks run cheapest and most specific first, so the reason names the
// first thing that is wrong: a record outside the root is never read, so
// there's no id to compare; with no record id there's nothing to look up;
// and a disagreement is reported before the mapping read, since either id
// might have a mapping.
//
// A resumed session runs under a new id while its record keeps the first
// one, and records the new one beside it, so a variable naming the record's
// resume id agrees with the record. The mapping is still read under the
// record's own id, the one dispatch wrote it for. Nothing here decides a
// cap, so accepting the pair changes only which reason is printed.
func verifiedCallerSession(records callerRecords, c callerSession) (m workspace.SessionMapping, reason string, err error) {
	switch {
	case c.RecordElsewhere:
		return m, c.recordElsewhereReason(), nil
	case c.RecordID == "":
		return m, fmt.Sprintf("this runs in an agent session (%s is set) but no session record under the agent's record root names the calling session, so niwa can't verify which session is calling; %s",
			c.Marker, callerWayOut), nil
	case c.Var != "" && c.Var != c.RecordID && !c.resumedAs(c.Var):
		return m, fmt.Sprintf("%s names session %s but the calling session's own record names %s, so niwa can't tell which session is calling; %s",
			c.varName, strconv.Quote(c.Var), c.RecordID, callerWayOut), nil
	}
	m, found, err := records.record(c.RecordID)
	if err != nil {
		return m, "", err
	}
	if !found || m.Origin != workspace.MappingOriginDispatch {
		return m, fmt.Sprintf("the calling session %s wasn't started by niwa dispatch in this workspace (no dispatch-written session mapping names it); %s",
			c.RecordID, callerWayOut), nil
	}
	return m, "", nil
}

// resumedAs reports whether the caller's own record says its session was
// resumed under id: a valid session id other than the record's own.
func (c callerSession) resumedAs(id string) bool {
	return c.RecordResumeID != "" && c.RecordResumeID != c.RecordID &&
		c.RecordResumeID == id && authority.ValidSessionID(id)
}

// instanceCap is the cap of the instance the dispatch runs from or names:
// its record's grant, nothing for a dispatched instance whose record is gone
// or has no copy at the workspace root, and nil for an instance nothing
// dispatched or no instance at all. The error is that of records, which can't
// tell whether a dispatch made the instance.
func instanceCap(grants authcheck.GrantResolver, records *dispatchRecords, parent *foundParent, cwdInstance workspace.FoundInstance, cwdInInstance bool) (*authority.DispatcherCap, error) {
	if parent != nil {
		if parent.noRootCopy {
			return &authority.DispatcherCap{DispatchID: parent.DispatchID, Missing: true}, nil
		}
		cap := grants.RecordShare(parent.Record)
		cap.RecordDispatch(parent.Record)
		cap.WithheldByInstance = cap.WithheldBy != ""
		cap.RecordMCPServers(parent.Record)
		cap.RecordRoles(parent.Record)
		return cap, nil
	}
	instance := ""
	switch {
	case dispatchParentFromSet:
		// dispatchParent has already checked the anchor.
		if found, ok, err := workspace.FindInstanceUnder(records.root, dispatchParentFrom); err == nil && ok {
			instance = found.Instance
		}
	case cwdInInstance:
		instance = cwdInstance.Instance
	}
	if instance == "" {
		return nil, nil
	}
	m, ok, err := records.naming(instance)
	if err != nil || !ok {
		return nil, err
	}
	return &authority.DispatcherCap{DispatchID: m.DispatchID, Missing: true}, nil
}

// keyBoundSession is the session the caller's key identifies, at the
// workspace root and inside any instance: atRootIn matched the key to the one
// mapping that records its hash, and that session has a dispatch-written
// mapping under its own id, the one sessionCap reads its cap from. "" when no
// key identifies one. atRootIn must have run.
func (c callerSession) keyBoundSession(grants authcheck.GrantResolver, records *dispatchRecords) (string, error) {
	if !c.RootAgent || c.KeySession == "" {
		return "", nil
	}
	if own, err := sessionCap(grants, records, c.KeySession); err != nil || own == nil {
		return "", err
	}
	return c.KeySession, nil
}

// sessionCap is the cap of the dispatch the session id variable's
// dispatch-written mapping names: that dispatch's record's grant, nothing
// when the record is missing, unusable or names another dispatch, and nil
// when the variable names no such mapping. The record is the copy at the
// workspace root, never the instance's: niwa authority change writes the root
// copy first, so the instance's can be a change behind. The error is that of
// records, which can't tell what the session's mapping says.
func sessionCap(grants authcheck.GrantResolver, records *dispatchRecords, sessionVar string) (*authority.DispatcherCap, error) {
	m, found, err := records.record(sessionVar)
	if err != nil || !found || m.Origin != workspace.MappingOriginDispatch {
		return nil, err
	}
	if m.InstancePath != "" && filepath.IsAbs(m.InstancePath) {
		if _, ok, err := workspace.FindInstanceUnder(records.root, m.InstancePath); err == nil && ok {
			rec, present, err := workspace.ReadAuthorityCopy(grants.Root, m.DispatchID)
			if err == nil && present && rec.DispatchID == m.DispatchID {
				cap := grants.RecordShare(rec)
				cap.RecordDispatch(rec)
				cap.RecordMCPServers(rec)
				cap.RecordRoles(rec)
				return cap, nil
			}
		}
	}
	return &authority.DispatcherCap{DispatchID: m.DispatchID, Missing: true}, nil
}

// narrowerCap combines two caps: nil is no cap, and with both the child may
// hold only what both allow, at the narrower of their levels, and dispatch
// only when both let it, named after the calling session's dispatcher, since
// that is the one the dispatch can't escape. A share that leaves out
// dispatching refuses the dispatch whichever cap carries it, the session's
// first, even beside a missing record.
//
// A pass-on right counts only from the dispatch the child's parent link
// names, which here is the anchored one: the resolver reads a right only
// through that link, so a calling session that only carries an authority
// would let the child launch with a grant it holds nothing of on its next
// read. Its right is dropped unless it is the anchored dispatch, and the
// grant is refused as wider than the dispatcher instead.
func narrowerCap(anchored, session *authority.DispatcherCap) *authority.DispatcherCap {
	switch {
	case anchored == nil:
		return session
	case session == nil:
		return anchored
	}
	withheld := session
	if withheld.WithheldBy == "" {
		withheld = anchored
	}
	if session.Missing || anchored.Missing {
		return &authority.DispatcherCap{DispatchID: session.DispatchID, Missing: true,
			WithheldBy: withheld.WithheldBy, WithheldSource: withheld.WithheldSource, WithheldByInstance: withheld.WithheldByInstance,
			WithheldWord: withheld.WithheldWord}
	}
	sessionShare := *session
	if sessionShare.DispatchID != anchored.DispatchID {
		sessionShare.PassOn = nil
	}
	held, passOn, derived := authority.CombineShares(sessionShare, *anchored)
	// HeldLevel holds a cap with no level to strict; a larger Level is
	// narrower, so the narrower of the two is the larger.
	level := session.HeldLevel()
	if l := anchored.HeldLevel(); l > level {
		level = l
	}
	servers, allServers := narrowerMCPServers(anchored, session)
	return &authority.DispatcherCap{DispatchID: session.DispatchID, Held: held, PassOn: passOn, Derived: derived, Level: authority.CapLevel(level),
		MayDispatch: session.HeldDispatch() && anchored.HeldDispatch(),
		WithheldBy:  withheld.WithheldBy, WithheldSource: withheld.WithheldSource, WithheldByInstance: withheld.WithheldByInstance,
		WithheldWord: withheld.WithheldWord,
		MCPServers:   servers, AllMCPServers: allServers,
		Roles: narrowerRoles(anchored, session)}
}

// narrowerRoles is the roles both caps hold: a child may take a role only
// when both its dispatchers could hand it out.
func narrowerRoles(anchored, session *authority.DispatcherCap) []string {
	inAnchored := map[string]bool{}
	for _, r := range anchored.HeldRoles() {
		inAnchored[r] = true
	}
	var out []string
	for _, r := range session.HeldRoles() {
		if inAnchored[r] {
			out = append(out, r)
		}
	}
	return out
}

// narrowerMCPServers is the tool servers both caps hold: a cap that caps no
// server (a dispatcher record from before the share recorded them) leaves
// the other's, and two of them cap none.
func narrowerMCPServers(anchored, session *authority.DispatcherCap) ([]string, bool) {
	a, aAll := anchored.HeldMCPServers()
	s, sAll := session.HeldMCPServers()
	switch {
	case aAll && sAll:
		return nil, true
	case aAll:
		return s, false
	case sAll:
		return a, false
	}
	inAnchored := map[string]bool{}
	for _, n := range a {
		inAnchored[n] = true
	}
	var both []string
	for _, n := range s {
		if inAnchored[n] {
			both = append(both, n)
		}
	}
	return both, false
}

// checkParentFrom applies --parent-from's checks: the same as `niwa authority
// show -C` (not empty, absolute, existing), and stricter in that the path
// must be in an instance of this dispatch's workspace. Both roots are
// compared with symlinks resolved, since FindInstance resolves them and the
// workspace root the dispatch found may not be.
func checkParentFrom(path, workspaceRoot string) (workspace.FoundInstance, error) {
	q := strconv.Quote(path)
	if path == "" {
		return workspace.FoundInstance{}, refuse("--parent-from is empty; pass the absolute path of a directory in the dispatching instance")
	}
	if !filepath.IsAbs(path) {
		return workspace.FoundInstance{}, refuse("--parent-from %s is not an absolute path", q)
	}
	info, err := os.Stat(path)
	if err != nil {
		return workspace.FoundInstance{}, refuse("--parent-from %s does not exist", q)
	}
	if !info.IsDir() {
		return workspace.FoundInstance{}, refuse("--parent-from %s is not a directory", q)
	}
	found, ok, err := workspace.FindInstanceUnder(workspaceRoot, path)
	if err != nil {
		return workspace.FoundInstance{}, refuse("--parent-from %s: %v", q, err)
	}
	if !ok {
		return workspace.FoundInstance{}, refuse("--parent-from %s is not inside an instance of this workspace", q)
	}
	root, err := filepath.EvalSymlinks(workspaceRoot)
	if err != nil {
		return workspace.FoundInstance{}, refuse("resolving the workspace root %s: %v", workspaceRoot, err)
	}
	if found.WorkspaceRoot != root {
		return workspace.FoundInstance{}, refuse("--parent-from %s is in an instance of the workspace at %s, not this dispatch's workspace at %s",
			q, found.WorkspaceRoot, root)
	}
	return found, nil
}

// authorityLine is R19's line: the level and its source, then each granted
// authority with its sources, written "dispatch" and "role <name>" by the
// rendering `niwa authority show` uses, so the two can't drift.
func authorityLine(rec authority.Record) string {
	return fmt.Sprintf("niwa dispatch: authority level %s from %s; grant %s", rec.Level, rec.LevelSource, authority.GrantListText(rec.Grant))
}

// grantAttribute is the niwa.authority.grant value: the granted authorities
// in R3 order joined with "/", which the lineage alphabet admits and a comma
// (the list separator) would not, or "none".
func grantAttribute(rec authority.Record) string {
	if len(rec.Grant) == 0 {
		return "none"
	}
	names := make([]string, len(rec.Grant))
	for i, g := range rec.Grant {
		names[i] = string(g.Authority)
	}
	return strings.Join(names, "/")
}

// recheckDispatchAuthority is the first half of step (8a). Provisioning may
// have refreshed the base config or cloned a convention overlay after (2e)
// resolved, so the same request is resolved again against the config now on
// disk and the overlay the new instance was built from. A refusal, or a level
// or grant different from what (2e) printed, refuses the dispatch (the
// rollback armed at (7) removes the instance unless the removal rule keeps
// it, and the refusal then says it was kept). Otherwise the record keeps
// (2e)'s level, level source and grant, which the printed line described,
// and takes this resolution's ceilings and their sources, so it never claims
// a wider ceiling than the instance has.
func recheckDispatchAuthority(auth *dispatchAuthority, workspaceRoot, wsConfigPath, instancePath string, gc *config.GlobalConfig) (authority.Record, error) {
	loaded, err := config.Load(wsConfigPath)
	if err != nil {
		return authority.Record{}, refuse("re-reading %s after provisioning: %v; "+instanceRemovedClause, wsConfigPath, err)
	}
	overlay, err := provisionedAuthorityOverlay(auth, workspaceRoot, instancePath, loaded.Config, gc)
	if err != nil {
		return authority.Record{}, refuse("%v; "+instanceRemovedClause, err)
	}
	policy, _, err := config.AuthorityPolicy(loaded.Config, overlay, gc)
	changed := changedAuthoritySettings(auth.policy, policy)
	if err != nil {
		return authority.Record{}, policyChangedRefusal(changed, err.Error())
	}
	again, err := authority.Resolve(policy, auth.request)
	if err == nil && auth.root {
		again, err = authority.CapByRootShare(again, auth.request, authority.EffectiveRootShare(policy))
	}
	if err != nil {
		return authority.Record{}, policyChangedRefusal(changed, err.Error())
	}
	// The same dispatcher as (2e), so provisioning can't widen the child: its
	// level and grant are capped before they are compared with (2e)'s. The
	// order matters: auth.resolved was capped at (2e), so comparing an
	// uncapped re-resolution with it would report a capped level as a
	// policy change.
	if again, err = authority.CapByDispatcher(again, auth.request, auth.cap); err != nil {
		return authority.Record{}, refuse("%v; "+instanceRemovedClause, err)
	}
	first := auth.resolved
	if again.Level != first.Level {
		return authority.Record{}, policyChangedRefusal(changed,
			fmt.Sprintf("the level would now resolve to %s from %s, not the %s from %s printed above", again.Level, again.LevelSource, first.Level, first.LevelSource))
	}
	if !reflect.DeepEqual(again.Grant, first.Grant) {
		return authority.Record{}, policyChangedRefusal(changed,
			fmt.Sprintf("the grant would now be %s, not the %s printed above", grantAttribute(again), grantAttribute(first)))
	}
	// The tool servers too: the launch approves what the provisioned instance
	// declares, so a record keeping (2e)'s list after provisioning changed
	// [mcp.servers] could hold a server the instance no longer declares, or
	// miss one a parentless launch approves.
	if !slices.Equal(again.MCPServers, first.MCPServers) {
		return authority.Record{}, policyChangedRefusal(changed,
			fmt.Sprintf("the tool servers would now be %s, not the %s resolved before provisioning", authority.MCPServersText(again), authority.MCPServersText(first)))
	}
	final := first
	final.LevelCeiling, final.LevelCeilingSource = again.LevelCeiling, again.LevelCeilingSource
	final.GrantCeiling, final.GrantCeilingSource = again.GrantCeiling, again.GrantCeilingSource
	final.RootShare = again.RootShare
	return final, nil
}

// provisionedAuthorityOverlay is the overlay the new instance was built from.
// The instance's own state records the overlay URL provisioning applied, and
// ResolveAuthorityOverlay reads it from there. With no URL recorded it falls
// back to the convention clone, which exists when provisioning cloned it, and
// then to (2e)'s overlay, so an overlay that narrowed at (2e) is never
// dropped because the instance state didn't record it. A workspace root that
// opted out of overlays has none.
//
// An instance state that can't be read says nothing about the overlay, so
// the workspace root's state stands in for it, as it did at (2e); a
// convention clone provisioning made is still found that way. The permission
// mode treats the same broken file as a warning rather than a refusal, and
// this keeps the two consistent without reading it as "no overlay".
func provisionedAuthorityOverlay(auth *dispatchAuthority, workspaceRoot, instancePath string, cfg *config.WorkspaceConfig, gc *config.GlobalConfig) (*config.WorkspaceOverlay, error) {
	if rootState, err := workspace.LoadState(workspaceRoot); err == nil && rootState.NoOverlay {
		return nil, nil
	}
	sourceURL, err := removalpass.RegisteredConfigSourceURL(workspaceRoot, cfg, gc)
	if err != nil {
		return nil, err
	}
	stateDir := instancePath
	if _, err := workspace.LoadState(instancePath); err != nil {
		stateDir = workspaceRoot
	}
	overlay, err := workspace.ResolveAuthorityOverlay(stateDir, sourceURL)
	if err != nil {
		return nil, err
	}
	if overlay == nil {
		overlay = auth.overlay
	}
	return overlay, nil
}

func policyChangedRefusal(changed []string, detail string) error {
	what := "the authority policy"
	if len(changed) > 0 {
		what = strings.Join(changed, ", ")
	}
	return refuse("the authority policy changed while the instance was provisioned (%s changed): %s; "+instanceRemovedClause+" and nothing launched, so dispatch again to resolve against the new policy",
		what, detail)
}

// changedAuthoritySettings names each setting that differs between the
// policy (2e) resolved against and the one (8a) found. The machine layer is
// left out: dispatch read it once, so it can't change in between.
func changedAuthoritySettings(before, after authority.Policy) []string {
	var out []string
	if !reflect.DeepEqual(before.BaseLevel, after.BaseLevel) {
		out = append(out, "the workspace config's [authority] level")
	}
	if !reflect.DeepEqual(before.BaseCeiling, after.BaseCeiling) {
		out = append(out, "the workspace config's "+authority.BaseCeilingKey)
	}
	if !reflect.DeepEqual(before.Roles, after.Roles) {
		out = append(out, "the workspace config's [authority.roles]")
	}
	if before.RootDeclared != after.RootDeclared || !reflect.DeepEqual(before.RootLevel, after.RootLevel) || !reflect.DeepEqual(before.RootGrant, after.RootGrant) {
		out = append(out, "the workspace config's [authority.root]")
	}
	if !reflect.DeepEqual(before.OverlayLevel, after.OverlayLevel) {
		out = append(out, "the overlay's [authority] level")
	}
	if !reflect.DeepEqual(before.OverlayCeiling, after.OverlayCeiling) {
		out = append(out, "the "+authority.OverlayCeilingKey)
	}
	if !slices.Equal(before.MCPServers, after.MCPServers) {
		out = append(out, "the workspace's [mcp.servers]")
	}
	return out
}

// grantReasons is the reason seam: given the policy, the dispatch request
// and the grant resolved for it, it returns the reason and the reason's
// source for each authority the grant holds, by the precedence rule in
// authority.ReasonInputs.For. It is the one place a reason enters a
// dispatch record: stampDispatchRecord stores what it returns, and show
// prints that record. The check doesn't read the record's role reasons; it
// resolves them live from Policy.RoleReasons through the same For, so a
// route that writes role reasons fills that field (config parsing) and a
// route that writes dispatch reasons fills ReasonInputs.Dispatch here.
//
// Two routes give a reason: --grant-reason fills req.Reasons, for an
// authority --grant names on the same dispatch, and a role's reason key fills
// Policy.RoleReasons. Both are optional: an authority neither gives a reason
// for gets none (authority.ReasonNone, with an empty reason), and every
// authority is still held: a reason never widens or narrows a grant.
func grantReasons(policy authority.Policy, req authority.Request, grant []authority.GrantEntry) map[authority.Authority]authority.GrantReason {
	in := authority.ReasonInputs{Dispatch: req.Reasons, Roles: policy.RoleReasons}
	out := make(map[authority.Authority]authority.GrantReason, len(grant))
	for _, g := range grant {
		out[g.Authority] = in.For(g)
	}
	return out
}

// stampDispatchRecord is the second half of step (8a): the identity fields
// dispatch holds, on the record the re-check returned.
func stampDispatchRecord(rec authority.Record, auth *dispatchAuthority, dispatchID, parentSessionID string) authority.Record {
	rec.DispatchID = dispatchID
	rec.Grant = authority.WithReasons(rec.Grant, auth.reasons)
	rec.ParentSessionID = parentSessionID
	rec.ParentDispatchID = auth.parentID
	rec.ParentDispatchSource = auth.parentSrc
	// A root caller its caller key bound found no parent record, but its
	// dispatch is the one that capped this child, and the lineage entry links
	// it as keyed. The record links the same dispatch, so the two agree. The
	// cap was settled before this, from the same mapping, so nothing it holds
	// changes; a dispatch whose parent the session variable alone named
	// (mapped) keeps none. A parent found through the working directory or
	// --parent-from (cwd, anchor) always wins: this runs only when none was.
	if auth.parentID == "" && auth.parentDispatch.Source == lineage.SourceKeyed && authority.ValidDispatchID(auth.parentDispatch.ID) {
		rec.ParentDispatchID, rec.ParentDispatchSource = auth.parentDispatch.ID, authority.ParentSourceKeyed
	}
	// The same resolution the lineage entry is written from, so the two agree
	// while the instance lives.
	rec.ParentSessionSource = auth.parentSession.Source
	rec.Principal = &authority.PrincipalDoc{
		Name:   auth.principal.Name,
		Source: auth.principal.Source,
		Trust:  auth.principal.Trust,
	}
	return rec
}
