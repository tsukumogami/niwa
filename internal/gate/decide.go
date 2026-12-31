package gate

import (
	"sort"
	"strings"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gaterecord"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// Mode is the permission mode a PreToolUse payload reports
// (permission_mode): the mode the session runs in now.
type Mode string

// ModeUnknown is the mode niwa gate explain decides under: there is no
// payload, so the ask rule isn't applied and an ask a dispatched session
// would see turned to deny in a mode that doesn't prompt is flagged instead
// (Verdict.AskNeedsPromptingMode). A payload's mode reaches Decide only
// through PayloadMode, which never returns it.
const ModeUnknown Mode = "\x00explain"

// PayloadMode is the Mode a hook payload's permission_mode decides under.
// JSON can spell a NUL byte (\u0000), so a payload could otherwise carry
// ModeUnknown and keep a dispatched session's ask as an ask; any value
// holding a NUL byte reads as the empty mode, which doesn't prompt.
func PayloadMode(s string) Mode {
	if strings.IndexByte(s, 0) >= 0 {
		return ""
	}
	return Mode(s)
}

// Prompts reports whether a person is asked before a tool runs in the mode:
// default, acceptEdits and plan. Every other mode, bypassPermissions and an
// empty or unknown one included, doesn't prompt, since Claude Code treats a
// hook's ask as allow there.
func (m Mode) Prompts() bool {
	switch m {
	case "default", "acceptEdits", "plan":
		return true
	}
	return false
}

// recordedPrompts reports whether the permission mode recorded at launch
// lets an ask stand: an unrecorded mode ("") and a launch that passed none
// (authority.PermissionModeNone) don't tighten, so the payload's mode
// decides; any other recorded mode must prompt too.
func recordedPrompts(recorded string) bool {
	return recorded == "" || recorded == authority.PermissionModeNone || Mode(recorded).Prompts()
}

// The verdicts a decision ends in. None is the PRD's allow: the gate adds no
// restriction and Claude Code's own permissions decide.
const (
	VerdictNone = "none"
	VerdictAsk  = "ask"
	VerdictDeny = "deny"
)

// severity orders the verdicts so the most restrictive wins.
type severity int

const (
	sevNone severity = iota
	sevAsk
	sevDeny
)

func (s severity) String() string {
	switch s {
	case sevAsk:
		return VerdictAsk
	case sevDeny:
		return VerdictDeny
	}
	return VerdictNone
}

// sevOf maps a fixed decision to its severity. An authority name, which
// isn't a fixed verdict, maps to deny: a caller that reaches here with one
// has a bug, and deny never widens.
func sevOf(d Decision) severity {
	switch d {
	case Allow:
		return sevNone
	case Ask:
		return sevAsk
	}
	return sevDeny
}

// Input is what one call decides: the operations a command or tool call
// would run, the commands it holds and the instance it runs in.
type Input struct {
	// Operations are the classifier's operations plus those ResolveWrites,
	// ResolveRefs and ClassifyTool add.
	Operations []shellops.Operation
	// Commands are the line's commands, which the command rules and the
	// dispatch-harness rule match.
	Commands []shellops.Command
	// Instance is the resolved instance directory, for Policy.Exempt.
	Instance string
	// DefaultHarness is the harness a niwa dispatch with no --harness and
	// no literal NIWA_DISPATCH_HARNESS assignment launches, as the caller
	// resolved it from the hook's environment and the configured defaults.
	// Empty reads as claude.
	DefaultHarness string
	// NiwaFlags is niwa's own command tree, which the help-form check reads
	// for niwa's --help, -h and marked --dry-run forms. Nil trusts no niwa
	// help form.
	NiwaFlags FlagTable
	// Text is the command line as the tool call gave it, before any
	// parsing, which the bind-root word check reads (BindRootWord), and
	// which the verdict-only reap check compares whole (ReapVerdictOnly).
	// Empty for a call that isn't a command line; a caller that leaves it
	// empty gets no verdict-only lift, so niwa reap --verdict-only stays
	// denied there.
	Text string
}

// Binding is what the gate needs from a session's check answer.
type Binding struct {
	State  authority.CheckState
	Reason string
	// Marker is set when the session carries a dispatch marker
	// (NIWA_DISPATCH_MODE, or the instance's .niwa/authority.json). A
	// not-dispatched answer for a session carrying one is judged as
	// record-unusable.
	Marker bool
	// Held lists the authorities a bound session's grant holds.
	Held []authority.Authority
	// Level is a bound session's level name.
	Level string
	// Points holds a bound session's decision-point answers, by the
	// authority each point is named after.
	Points map[authority.Authority]authority.CheckPoint
	// RecordedMode is the permission mode recorded at launch
	// (CheckDoc.PermissionMode), "" when unrecorded.
	RecordedMode string
	// Check is the check document the binding came from.
	Check authority.CheckDoc
	// RoleCommands are the command entries of the roles the session
	// holds, resolved from the current policy. An entry lets exactly its
	// command line past an ask command rule (RoleMatch); it never answers
	// an authority rule, a deny rule, an operation or the unresolved rule.
	RoleCommands []authority.RoleCommand
	// RoleWrites are the writes entries of the roles the session holds,
	// resolved from the current policy. An entry lets a gate-write past
	// only when the target is protected by a .niwa directory under a
	// repository checkout alone (Operation.LiftPaths); it never answers
	// anything else.
	RoleWrites []authority.RoleWrite
	// DeclaredWrites are the writes entries of every role the policy
	// declares, which a refused gate-write's reason names when one would
	// lift it.
	DeclaredWrites []authority.RoleWrite
	// RoleGlobWrites are the glob_writes entries of the roles the session
	// holds, resolved from the current policy. An entry lets a removal
	// through a glob past the expansion bounds past gate-write when the
	// directory the glob starts in is at or under it
	// (Operation.GlobRoot); it never answers anything else.
	RoleGlobWrites []authority.RoleWrite
	// DeclaredGlobWrites are the glob_writes entries of every role the
	// policy declares, which a refused removal's reason names when one
	// would lift it.
	DeclaredGlobWrites []authority.RoleWrite
}

// BindingFromCheck builds a Binding from a check answer, the points named
// after the authorities, and the session's dispatch marker. Authorities this
// niwa doesn't know are left out of Held: they can't widen anything here.
func BindingFromCheck(doc authority.CheckDoc, marker bool) Binding {
	b := Binding{
		State:        doc.State,
		Reason:       doc.Reason,
		Marker:       marker,
		Level:        doc.Level,
		RecordedMode: doc.PermissionMode,
		Points:       map[authority.Authority]authority.CheckPoint{},
		Check:        doc,
	}
	if held := doc.Held(); len(held) > 0 {
		b.Held = held
	}
	for _, p := range doc.Points {
		if a := authority.Authority(p.Point); a.Known() {
			b.Points[a] = p
		}
	}
	return b
}

// session is the binding's effective state.
type session int

const (
	sessNotDispatched session = iota
	sessBound
	sessUnusable
)

// effective is the state the gate judges the binding by. A not-dispatched
// answer for a session carrying a marker is record-unusable, and so is any
// state this niwa doesn't know: neither may fall to the undispatched
// verdicts. fromMarker reports the first case, whose rule is "marker".
func (b Binding) effective() (s session, fromMarker bool) {
	switch b.State {
	case authority.StateBound:
		return sessBound, false
	case authority.StateNotDispatched:
		if b.Marker {
			return sessUnusable, true
		}
		return sessNotDispatched, false
	}
	return sessUnusable, false
}

// Verdict is a decision: the most restrictive of every operation's and
// command rule's verdict, with the rule and reason of the first item that
// reached it.
type Verdict struct {
	// Verdict is VerdictNone, VerdictAsk or VerdictDeny.
	Verdict string
	// Reason is built from closed vocabularies only, but for a gate-write's
	// path (ShownPath) and the program, option or mode that stopped a role's
	// lift, and is at most MaxReason bytes.
	Reason string
	// LogReason is Reason with "this path" for the path and without the
	// program, option or mode from the command, for the verdict log, which holds
	// none of the command's text.
	LogReason string
	// Rule names what produced the verdict: operation:<kind>,
	// script:<file>, command:<prefix>, tool:<entry>, gate-write,
	// unresolved, marker, floor or role:<name>. Empty for none, unless a
	// held grant decided a possible match or a held role's entry let a
	// command through: then it is that item's rule, and Reason names the
	// grant or the role entry.
	Rule string
	// Operations lists the distinct operation kinds, sorted.
	Operations []shellops.Kind
	// AskNeedsPromptingMode is set, under ModeUnknown only, on an ask a
	// dispatched session would see turned to deny in a mode that doesn't
	// prompt.
	AskNeedsPromptingMode bool
	// Items holds each operation's and each matched rule's verdict, in
	// input order, for explain.
	Items []ItemVerdict
	// Check is the check answer used, nil when the binding wasn't needed
	// or failed.
	Check *authority.CheckDoc
	// Failure is FailureBind when the binding the decision needed failed,
	// "" otherwise. The verdict is then FailureDoc's, deny for every
	// session, and a hook prints the failure document.
	Failure string
	// Steps are the call's guarded steps for the session's record: one for
	// each operation and each command rule's match, the ones that passed
	// included. No document prints them.
	Steps []gaterecord.Step
}

// ItemVerdict is one operation's or one command rule's verdict.
type ItemVerdict struct {
	// Operation is the operation decided, nil for a command rule.
	Operation *shellops.Operation
	// Command is the command a rule matched, nil for an operation.
	Command *shellops.Command
	Verdict string
	Rule    string
	Reason  string
}

// item is an ItemVerdict while it's being decided.
type item struct {
	op   *shellops.Operation
	cmd  *shellops.Command
	sev  severity
	rule string
	why  string
	// shown, when set, is the path the reason shows in place of op.Shown.
	shown string
	// decide, when set, decides the item from the binding; the item needs
	// it.
	decide func(b Binding, s session, fromMarker bool) (severity, string, string)
	// grant is set by decide when a held grant decided a possible match
	// (an unresolved operation or a rule matched through a glob word).
	// An allowed verdict takes its rule and reason from the first such
	// item, so explain names the grant. Decide runs every decide once,
	// before finish reads the flag.
	grant bool
	// guards gives the guarded operations the item stands for, as the
	// session's record names them. Only the record's own code calls it, so
	// a fault in it can't reach the verdict. Every item with a rule must
	// set it: without it the steps of the whole call go unrecorded, and
	// nothing reports that.
	guards func() []guard
	// noPrompt is set when the item's ask became a deny because the
	// session's permission mode doesn't prompt.
	noPrompt bool
}

// Decide applies the gate's verdict table, the unresolved rule, the command
// rules, the exemption and the ask rule to one call. bind is called at most
// once, and only when an operation maps to an authority, a script runs, an
// operation or a rule match is unresolved, or the verdict before the ask
// rule is ask. When bind fails the call gets the failure verdict: deny with
// Failure set to FailureBind, the document a hook's shim reads as niwa
// failing, so a dispatched session is denied and any other falls back to
// the shim's own verdict. It is never more than a dispatched session gets.
// A line holding niwa authority bind-root is denied first, by RuleBindRoot,
// for every session and without the binding.
func Decide(in Input, p Policy, bind func() (Binding, error), mode Mode) Verdict {
	// The bind-root deny decides the call alone: nothing else on the line
	// can make it less than deny, so its rule is the one reported, and no
	// binding is read, so a binding that fails can't put the failure
	// verdict in its place.
	if it := bindRootItem(in); it != nil {
		it.guards = func() []guard { return []guard{{operation: RecordBindRoot}} }
		items := []*item{it}
		out := finish(Verdict{Verdict: VerdictNone, Operations: opKinds(in.Operations)}, items)
		out.Steps = recordSteps(items, reading{})
		return out
	}
	// A line past a limit keeps the reason it has for anything else, so the
	// limits' items come last.
	var items, limits []*item
	for i := range in.Operations {
		it := opItem(&in.Operations[i], p, in.Instance)
		if limitReasons[it.op.Reason] != "" {
			limits = append(limits, it)
			continue
		}
		items = append(items, it)
	}
	for i := range in.Commands {
		items = append(items, commandItems(&in.Commands[i], in.Commands, in.Text, p, in.DefaultHarness, in.NiwaFlags)...)
	}
	items = append(items, limits...)

	needBind := false
	for _, it := range items {
		if it.decide != nil || it.sev == sevAsk {
			needBind = true
		}
	}
	out := Verdict{Verdict: VerdictNone, Operations: opKinds(in.Operations)}
	if !needBind {
		out = finish(out, items)
		out.Steps = recordSteps(items, reading{})
		return out
	}

	b, err := bind()
	if err != nil {
		f := FailureDoc(FailureBind)
		out.Verdict, out.Reason, out.LogReason, out.Failure = f.Verdict, f.Reason, f.Reason, f.Failure
		out.Steps = failedSteps(items)
		return out
	}
	check := b.Check
	out.Check = &check
	s, fromMarker := b.effective()
	for _, it := range items {
		if it.decide != nil {
			it.sev, it.rule, it.why = it.decide(b, s, fromMarker)
		}
	}
	if s != sessNotDispatched {
		recorded := recordedPrompts(b.RecordedMode)
		for _, it := range items {
			if it.sev != sevAsk {
				continue
			}
			// Order matters: under explain (ModeUnknown) an ask whose
			// launch mode would let it stand is only flagged; every
			// other ModeUnknown ask, and any ask in a mode that
			// doesn't prompt, becomes deny.
			switch {
			case mode == ModeUnknown && recorded:
				out.AskNeedsPromptingMode = true
			case mode == ModeUnknown, !mode.Prompts(), !recorded:
				it.sev, it.noPrompt = sevDeny, true
			}
		}
	}
	out = finish(out, items)
	if out.Verdict != VerdictAsk {
		out.AskNeedsPromptingMode = false
	}
	out.Steps = recordSteps(items, reading{ok: true, b: b, s: s, fromMarker: fromMarker})
	return out
}

// finish fills the verdict from the items: the most restrictive wins, and
// the first item that reached it gives the rule and reason. An allowed
// verdict has neither, unless a held grant decided a possible match: then
// the first such item gives them, naming the grant.
func finish(out Verdict, items []*item) Verdict {
	top := sevNone
	for _, it := range items {
		if it.sev > top {
			top = it.sev
		}
	}
	for _, it := range items {
		why, logged := it.why, it.why
		if it.op != nil && (it.op.Kind == shellops.GateWrite || it.op.Kind == shellops.SecretRead) {
			shown := it.op.Shown
			if it.shown != "" {
				shown = it.shown
			}
			if stop := it.op.LiftStop; stop != "" {
				logged = strings.Replace(logged, stop, logStop(stop), 1)
			}
			if it.sev > sevNone {
				// An allowed write's reason names the entry, and no path.
				why, logged = withPath(why, shown), withPath(logged, "")
			}
		}
		out.Items = append(out.Items, ItemVerdict{
			Operation: it.op, Command: it.cmd,
			Verdict: it.sev.String(), Rule: it.rule, Reason: capReason(why),
		})
		if it.sev == top && out.Rule == "" && (top > sevNone || it.grant) {
			out.Rule, out.Reason, out.LogReason = it.rule, capReason(why), capReason(logged)
		}
	}
	out.Verdict = top.String()
	return out
}

// opKinds lists the distinct kinds of ops, sorted.
func opKinds(ops []shellops.Operation) []shellops.Kind {
	seen := map[shellops.Kind]bool{}
	out := []shellops.Kind{}
	for _, o := range ops {
		if !seen[o.Kind] {
			seen[o.Kind] = true
			out = append(out, o.Kind)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// mapping returns what the policy maps a catalog operation to, falling back
// to the catalog's floor when the policy omits it.
func (p Policy) mapping(k shellops.Kind) (Decision, bool) {
	if d, ok := p.Operations[k]; ok {
		return d, true
	}
	e, ok := catalog[k]
	return e.floor, ok
}

// undispatchedSev is the severity a session niwa didn't dispatch gets for a
// kind, with no exemption: a fixed mapping as mapped, an authority-mapped
// operation at its built-in default, a script at ScriptDefault. A kind
// outside the catalog asks.
func (p Policy) undispatchedSev(k shellops.Kind) severity {
	if k == shellops.Script {
		return sevOf(ScriptDefault)
	}
	d, ok := p.mapping(k)
	if !ok {
		return sevAsk
	}
	if _, isAuth := d.Authority(); isAuth {
		def, _ := Default(k)
		return sevOf(def)
	}
	return sevOf(d)
}

// coveringGrant returns the held authorities that decide an unresolved
// operation that could be any of ks, or nil when the grant doesn't cover
// it. It covers it only for a bound session, and only when every candidate
// maps to an authority the session holds or to a fixed allow, with at least
// one held authority among them. A candidate mapped to ask or deny, to an
// authority not held, or unknown to the policy leaves it uncovered: the
// command could then be something the session may not do.
func (p Policy) coveringGrant(ks []shellops.Kind, b Binding, s session) []authority.Authority {
	if s != sessBound {
		return nil
	}
	var held []authority.Authority
	for _, k := range ks {
		d, ok := p.mapping(k)
		if !ok {
			return nil
		}
		a, isAuth := d.Authority()
		if !isAuth {
			if d != Allow {
				return nil
			}
			continue
		}
		if !holds(b.Held, a) {
			return nil
		}
		if !holds(held, a) {
			held = append(held, a)
		}
	}
	return held
}

// opItem decides, or prepares to decide, one operation.
func opItem(op *shellops.Operation, p Policy, instance string) *item {
	it := &item{op: op, guards: func() []guard { return []guard{opGuard(op, p)} }}
	tool := strings.HasPrefix(op.Via, ViaToolPrefix)
	switch {
	case !op.Resolved():
		it.rule = RuleUnresolved
		it.decide = func(b Binding, s session, _ bool) (severity, string, string) {
			if held := p.coveringGrant(op.CouldBe, b, s); len(held) > 0 {
				// Every operation this could be is one the grant
				// covers: decide it as the grant would, the most
				// restrictive of the held authorities' cells.
				it.grant = true
				top, why := sevNone, ""
				for _, a := range held {
					sv, r := authorityCell(a, b, s, false, "unresolved")
					if sv > top {
						top, why = sv, r
					}
				}
				return top, RuleUnresolved, grantReason(unresolvedReason(*op, false), held, why)
			}
			if s != sessNotDispatched {
				return sevDeny, RuleUnresolved, unresolvedReason(*op, true)
			}
			for _, k := range op.CouldBe {
				if p.undispatchedSev(k) != sevNone {
					return sevAsk, RuleUnresolved, unresolvedReason(*op, false)
				}
			}
			return sevNone, RuleUnresolved, ""
		}
	case op.Kind == shellops.Script:
		rule := RuleScriptPrefix + op.Script
		auths := p.ScriptAuthorities(op.Script)
		if len(auths) == 0 {
			// The classifier matched a name the policy doesn't list:
			// the policy it was given isn't this one, so niwa can't tell
			// which authority the script needs. A session no dispatch
			// started keeps the script default; a dispatched one is
			// denied, since niwa can't decide.
			it.rule = rule
			it.decide = func(_ Binding, s session, _ bool) (severity, string, string) {
				if s == sessNotDispatched {
					return sevOf(ScriptDefault), rule, ""
				}
				return sevDeny, rule, reasonUnlistedScript
			}
			return it
		}
		it.rule = rule
		it.decide = func(b Binding, s session, fromMarker bool) (severity, string, string) {
			if s == sessNotDispatched {
				return sevOf(ScriptDefault), rule, ""
			}
			top, why := sevNone, ""
			for _, a := range auths {
				sv, r := authorityCell(a, b, s, fromMarker, kindName(op.Kind))
				if sv > top {
					top, why = sv, r
				}
			}
			got := rule
			if fromMarker {
				got = RuleMarker
			}
			return top, got, why
		}
	case op.Kind == shellops.GateWrite:
		it.sev, it.rule, it.why = sevDeny, RuleGateWrite, reasonGateWrite
		lift := niwaLift
		if op.Reason == ReasonParallelConfig {
			// GNU parallel's configuration under the hook's home, which a
			// held role's ~/ entry may lift (homeLiftPath).
			lift = parallelLift
		}
		switch {
		case op.Reason == ReasonWakeFiles:
			it.why = reasonWakeWrite
		case op.Reason == ReasonParallelConfig && op.LiftStop == "" && len(op.LiftFull) == 0 && len(op.LiftPaths) == 0:
			it.why = reasonParallelConfig
			if op.Unplaced {
				it.why = reasonParallelUnplaced
			}
		case op.Reason == ReasonTakes:
			it.why = reasonTakes
		case op.Reason == ReasonTakesUnread:
			it.why = reasonTakesUnread
		case op.Reason == ReasonTakesMany:
			it.why = reasonTakesMany
		case treeReasons[op.Reason] != "":
			it.why = treeReasons[op.Reason]
		case limitReasons[op.Reason] != "":
			it.why = limitReasons[op.Reason]
		case op.Reason == ReasonLinkUnread:
			it.why = reasonLinkUnread
		case op.Reason == ReasonLinkMany:
			it.why = reasonLinkMany
		case op.Reason == ReasonSettingsUnread:
			it.why = reasonSettingsUnread
		case op.Reason == ReasonPathSpace:
			it.why = reasonGateWriteSpace
		case op.Reason == ReasonTildeUnexpanded:
			it.why = reasonGateWriteTilde
		case op.Reason == ReasonLineDir:
			it.why = reasonLineDir
		case op.Reason == ReasonLineBounds:
			it.why = reasonLineBounds
		case op.Reason == ReasonLineTime:
			it.why = reasonLineTime
		case op.Reason == ReasonLineFailed:
			it.why = reasonLineFailed
		case op.Reason == ReasonUnknownName:
			it.why = reasonUnknownName
		case op.Reason == ReasonNamesUnread:
			it.why = reasonNamesUnread
		case op.Reason == ReasonParallelName:
			it.why = reasonParallelName
		case op.GlobOver && shellops.IsInterpreterVia(op.Via):
			// What the glob matches isn't known, so not that it is protected.
			it.why = reasonGlobOver
		case shellops.IsInterpreterVia(op.Via):
			// Before any role lift: the code may read the file as well
			// as write it, and no role's entry names interpreter code.
			it.why = reasonGateWriteInterpreter
			switch op.Reason {
			case ReasonSettingsFile:
				it.why = reasonSettingsInterpreter
			case ReasonSecretsFile:
				it.why = reasonSecretsInterpreter
			case ReasonServersFile:
				it.why = reasonServersInterpreter
			}
			// A file that can hold a secret keeps its own reason, which names
			// how to read it.
			if it.why == reasonGateWriteInterpreter && (op.LiftStop != "" || len(op.LiftFull) > 0 || len(op.LiftPaths) > 0) {
				it.why = reasonGateWriteInterpreterRole
			}
			if op.Via == shellops.ViaInterpreterRemoval {
				it.why = reasonGateWriteInterpreterRemoval
			}
		case op.Encloses:
			it.why = holdsReason(op)
		case op.GlobRoot != "":
			// A removal through a glob past the bounds: only a held role's
			// glob_writes entry naming where it starts lets it through.
			it.decide = globWriteDecide(it, op)
		case op.GlobOver:
			it.why = reasonGlobOver
		case op.LiftStop != "":
			it.why = lift.stopped(op.LiftStop)
		case len(op.LiftFull) > 0:
			it.decide = fullPathDecide(it, op, lift)
		case len(op.LiftPaths) > 0:
			// Protected only by a repository's .niwa directory, or as
			// parallel's configuration under home: a held role's writes
			// entry naming it lets it through.
			it.decide = gateWriteDecide(it, op, lift)
		case op.Reason == ReasonSessionEnv:
			// Last, so only the reason changes: no role lifts Claude Code's
			// session directories, and the cases above keep their say.
			it.why = reasonSessionEnvWrite
		case op.Reason == ReasonSessionRecords:
			it.why = reasonSessionRecordWrite
		case op.Reason == ReasonSettingsFile:
			it.why = reasonSettingsWrite
		case op.Reason == ReasonSecretsFile:
			it.why = reasonSecretsWrite
		case op.Reason == ReasonServersFile:
			it.why = reasonServersWrite
		case op.Holds != "":
			// A glob's match that holds a protected name.
			it.why = holdsReason(op)
		}
		if op.FindWord > 0 && it.decide == nil && !op.GlobOver {
			// The find may only read: the word to change says more than
			// what its path is. A write a role could lift keeps its say.
			it.why = findWordReason(*op)
		}
	case op.Kind == shellops.SecretRead:
		it.sev, it.rule, it.why = sevDeny, RuleOperationPrefix+string(op.Kind), secretReadReason(op)
	default:
		d, ok := p.mapping(op.Kind)
		rule := RuleOperationPrefix + string(op.Kind)
		if tool {
			rule = op.Via
		}
		if !ok {
			// Posting, or a kind this policy doesn't know: not a gate
			// operation.
			return it
		}
		a, isAuth := d.Authority()
		if !isAuth {
			it.sev, it.rule = sevOf(d), rule
			if it.sev != sevNone {
				it.why = FixedReason(op.Kind, d)
			}
			return it
		}
		it.rule = rule
		it.decide = func(b Binding, s session, fromMarker bool) (severity, string, string) {
			if s == sessNotDispatched {
				def, _ := Default(op.Kind)
				if p.Exempt(instance, *op, true) {
					def = Allow
				}
				sv := sevOf(def)
				if sv == sevNone {
					return sv, RuleFloor, ""
				}
				return sv, RuleFloor, undispatchedReason(op.Kind, def)
			}
			sv, why := authorityCell(a, b, s, fromMarker, kindName(op.Kind))
			if fromMarker {
				return sv, RuleMarker, why
			}
			return sv, rule, why
		}
	}
	return it
}

// commandItems returns an item for each command rule the command matches,
// and for the built-in dispatch-harness rule.
func commandItems(cmd *shellops.Command, line []shellops.Command, text string, p Policy, defaultHarness string, flags FlagTable) []*item {
	var out []*item
	for _, m := range p.MatchCommand(*cmd) {
		rule := RuleCommandPrefix + m.Rule
		it := &item{cmd: cmd, rule: rule, guards: func() []guard { return []guard{ruleGuard(m)} }}
		if m.Decision == Deny && !m.Possible && liftsReapDeny(m.Rule) && ReapVerdictOnly(*cmd, line, text) {
			// niwa reap --verdict-only, exactly as written, reads the
			// removal verdicts and removes nothing, so a niwa reap deny
			// rule doesn't refuse it, for any session. Every other niwa
			// reap line, and every other deny rule, is decided as before.
			it.sev, it.rule, it.why, it.grant = sevNone, RuleReapVerdictOnly, reasonReapVerdictOnly, true
			out = append(out, it)
			continue
		}
		if _, isAuth := m.Decision.Authority(); !m.Possible && (isAuth || m.Decision == Ask) && HelpForm(*cmd, line, flags) {
			// A help form reads help or a marked dry run and runs nothing,
			// so an ask or authority rule doesn't ask about it, for any
			// session and with no role. A deny rule, an operation and the
			// unresolved rule never reach here.
			it.sev, it.rule, it.why, it.grant = sevNone, RuleHelpForm, helpReason(*cmd), true
			out = append(out, it)
			continue
		}
		if a, isAuth := m.Decision.Authority(); isAuth && !m.Possible {
			// A [gate.commands.authority] rule: the grant decides, as for
			// an operation mapped to the authority. A session niwa didn't
			// dispatch is asked, as an ask rule would. A role never
			// answers it: a line the config tied to an authority stays
			// with that authority.
			m := m
			it.decide = func(b Binding, s session, fromMarker bool) (severity, string, string) {
				if s == sessNotDispatched {
					return sevAsk, rule, commandReason(m)
				}
				sv, why := authorityCell(a, b, s, fromMarker, "command "+m.Rule)
				if fromMarker {
					return sv, RuleMarker, why
				}
				return sv, rule, why
			}
			out = append(out, it)
			continue
		}
		if !m.Possible {
			it.sev, it.why = sevOf(m.Decision), commandReason(m)
			if m.Decision == Ask {
				// An ask rule: a held role entry naming exactly this
				// command lets it through; otherwise it asks.
				sev, why := it.sev, it.why
				it.decide = func(b Binding, s session, _ bool) (severity, string, string) {
					if sv, r, w, ok := roleDecide(it, cmd, line, b, s); ok {
						return sv, r, w
					}
					return sev, rule, why
				}
			}
			out = append(out, it)
			continue
		}
		// A rule matched only through a glob word is unresolved: a
		// dispatched session is denied it, any other asked. The exception
		// is a [gate.commands.authority] rule whose authority a bound
		// session holds: whether or not the command matches it, the grant
		// already covers it, so the grant decides.
		m := m
		a, isAuth := m.Decision.Authority()
		it.decide = func(b Binding, s session, _ bool) (severity, string, string) {
			if isAuth && s == sessBound && holds(b.Held, a) {
				it.grant = true
				sv, why := authorityCell(a, b, s, false, "command "+m.Rule)
				return sv, rule, grantReason(commandReason(m), []authority.Authority{a}, why)
			}
			if s != sessNotDispatched {
				return sevDeny, rule, commandReason(m)
			}
			return sevAsk, rule, commandReason(m)
		}
		out = append(out, it)
	}
	if m, ok := DispatchHarnessRule(*cmd, line, defaultHarness); ok {
		out = append(out, &item{cmd: cmd, sev: sevAsk, rule: RuleCommandPrefix + m.Rule, why: reasonDispatchHarness,
			guards: func() []guard {
				return []guard{{operation: RecordCommandRule, fixed: reasonDispatchHarness}}
			}})
	}
	return out
}

// roleDecide lets a command through when a role the session holds has an
// entry naming it exactly (RoleMatch). It runs only inside a certain ask
// rule's decision, so an authority rule, a deny rule, an operation and the
// unresolved rule never reach it. A session judged record-unusable never
// gets a role's lift. A lift is reported like a held grant deciding a
// possible match: finish names its rule and reason on an allowed verdict.
func roleDecide(it *item, cmd *shellops.Command, line []shellops.Command, b Binding, s session) (severity, string, string, bool) {
	if s == sessUnusable {
		return 0, "", "", false
	}
	e, ok := RoleMatch(*cmd, line, b.RoleCommands)
	if !ok {
		return 0, "", "", false
	}
	it.grant = true
	return sevNone, RuleRolePrefix + e.Role, roleReason(e), true
}
