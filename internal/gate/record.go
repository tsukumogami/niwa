package gate

import (
	"slices"
	"strings"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gaterecord"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// The names a session's record gives a step that is no catalog operation.
const (
	RecordCommandRule = "command-rule"
	RecordBindRoot    = "bind-root"
)

// The reasons a session's record gives where a verdict's own reason could
// hold a configured entry or a word of the command.
const (
	recordNoGrant        = "the session's grant couldn't be read"
	recordRule           = "matches a command rule"
	recordPossibleRule   = "could match a command rule"
	recordUndispatched   = "asked for a session niwa didn't dispatch"
	recordHelpForm       = "a help form or a marked dry run, which runs nothing"
	recordRoleLift       = "a role the session holds lets it through"
	recordWriteLiftable  = "gate-write: a role's entry could lift this, and the session holds none that does"
	recordWriteStopped   = "gate-write: something on the line stops a role's lift"
	recordWriteHolds     = "gate-write: this path holds a place the gate protects"
	recordWriteFindWord  = "gate-write: a word of a find can't be read, so it may remove something"
	recordWriteProtected = "gate-write: this path is protected"
	// recordNoPrompt follows the reason of an ask that became a deny.
	recordNoPrompt = "; denied, since the session's permission mode doesn't ask a person"
)

// guard is one guarded operation an item decides, as the session's record
// names it. Today each item has one. An item takes a list because one command
// can come to stand for several operations, and the record then keeps a step
// for each.
type guard struct {
	// op is the operation, nil for a command rule and for bind-root.
	op        *shellops.Operation
	operation string
	// needs are the authorities the operation needs, if any.
	needs []authority.Authority
	// possible: the step may be the operation, or match the rule, and niwa
	// can't tell.
	possible bool
	// fixed is the reason of a step no grant decides, in niwa's own words.
	fixed string
}

// opGuard is the guard for op under p. An operation the policy doesn't know
// gets one too, and no step comes of it: its item has no rule.
func opGuard(op *shellops.Operation, p Policy) guard {
	g := guard{op: op, operation: kindName(op.Kind)}
	switch {
	case !op.Resolved():
		g.possible, g.fixed = true, unresolvedReason(*op, false)
		if len(op.CouldBe) >= len(shellops.Catalog) {
			// It could be anything, so a list would say nothing.
			return g
		}
		for _, k := range op.CouldBe {
			if d, ok := p.mapping(k); ok {
				if a, isAuth := d.Authority(); isAuth && !holds(g.needs, a) {
					g.needs = append(g.needs, a)
				}
			}
		}
	case op.Kind == shellops.Script:
		g.needs = p.ScriptAuthorities(op.Script)
		if len(g.needs) == 0 {
			g.fixed = reasonUnlistedScript
		}
	case op.Kind == shellops.GateWrite:
	case op.Kind == shellops.SecretRead:
		g.fixed = withPath(secretReadReason(op), "")
	default:
		if d, ok := p.mapping(op.Kind); ok {
			if a, isAuth := d.Authority(); isAuth {
				g.needs = []authority.Authority{a}
			} else {
				g.fixed = FixedReason(op.Kind, d)
			}
		}
	}
	return g
}

// ruleGuard is the guard for a match of a workspace's command rule.
func ruleGuard(m CommandMatch) guard {
	g := guard{operation: RecordCommandRule, possible: m.Possible, fixed: recordRule}
	if m.Possible {
		g.fixed = recordPossibleRule
	}
	if a, isAuth := m.Decision.Authority(); isAuth {
		g.needs = []authority.Authority{a}
	}
	return g
}

// reading is what a decision read of the session's grant.
type reading struct {
	// ok is false when no item needed the grant.
	ok         bool
	b          Binding
	s          session
	fromMarker bool
}

// recordSteps lists the guarded steps of items for the session's record:
// one for each guard of each item that has a rule, whatever its verdict.
// Every reason is built here from fixed words. None is copied from an item,
// whose own reason can hold a program, an option, a path or a configured
// entry, and no rule's, role's or script's name is recorded.
//
// It runs before the verdict is printed, so a fault in it leaves no steps
// and the verdict as it was.
func recordSteps(items []*item, r reading) (out []gaterecord.Step) {
	defer gaterecord.DropOnFault(&out)
	for _, it := range items {
		if it.rule == "" {
			continue
		}
		for _, g := range it.guards() {
			out = append(out, guardStep(g, it, r))
		}
	}
	return out
}

// failedSteps lists the guarded steps of a call whose grant couldn't be
// read, which denies the whole call. A fault leaves no steps, as in
// recordSteps.
func failedSteps(items []*item) (out []gaterecord.Step) {
	defer gaterecord.DropOnFault(&out)
	for _, it := range items {
		if it.rule == "" {
			continue
		}
		for _, g := range it.guards() {
			out = append(out, gaterecord.Step{Operation: g.operation, Verdict: VerdictDeny, Possible: g.possible, Reason: recordNoGrant})
		}
	}
	return out
}

// guardStep is guard.step. A variable, so a test can make it fault.
var guardStep = guard.step

func (g guard) step(it *item, r reading) gaterecord.Step {
	st := gaterecord.Step{Operation: g.operation, Verdict: it.sev.String(), Possible: g.possible, Reason: g.reason(it, r)}
	if it.noPrompt {
		st.Reason = capTo(st.Reason, min(len(st.Reason), MaxReason-len(recordNoPrompt))) + recordNoPrompt
	}
	if r.ok && it.rule != RuleHelpForm && it.rule != RuleReapVerdictOnly {
		for _, a := range g.needs {
			st.Needs = append(st.Needs, gaterecord.Need{
				Authority: vocab(string(a), a.Known()),
				Held:      r.s == sessBound && holds(r.b.Held, a),
			})
		}
	}
	return st
}

func (g guard) reason(it *item, r reading) string {
	switch {
	case it.rule == RuleBindRoot:
		return reasonBindRoot
	case it.rule == RuleHelpForm:
		return recordHelpForm
	case it.rule == RuleReapVerdictOnly:
		return reasonReapVerdictOnly
	case strings.HasPrefix(it.rule, RuleRolePrefix):
		return recordRoleLift
	case g.op != nil && g.op.Kind == shellops.GateWrite && g.op.Resolved():
		return writeReason(it, g.op)
	case !r.ok || len(g.needs) == 0:
		return g.fixed
	case r.s == sessNotDispatched:
		return g.undispatched(it)
	case g.possible && !it.grant:
		// The step is refused for what it could be, whatever the session
		// holds.
		return g.fixed
	}
	why := g.grantWords(r)
	if g.possible {
		return g.fixed + "; " + why
	}
	return why
}

// undispatched is the reason for a session niwa didn't dispatch, which gets
// the built-in verdicts and has no grant to compare with.
func (g guard) undispatched(it *item) string {
	switch {
	case g.possible:
		return g.fixed
	case g.op == nil:
		return recordRule + "; " + recordUndispatched
	case it.sev == sevNone:
		return undispatchedReason(g.op.Kind, Allow)
	case it.sev == sevAsk:
		return undispatchedReason(g.op.Kind, Ask)
	}
	return undispatchedReason(g.op.Kind, Deny)
}

// grantWords says how the session's grant decided the guard: the strictest
// cell of its authorities, or that it holds them all.
func (g guard) grantWords(r reading) string {
	top, why := sevNone, ""
	for _, a := range g.needs {
		if sv, w := authorityCell(a, r.b, r.s, r.fromMarker, g.operation); sv > top {
			top, why = sv, w
		}
	}
	if top > sevNone {
		return why
	}
	names := make([]string, len(g.needs))
	for i, a := range g.needs {
		names[i] = vocab(string(a), a.Known())
	}
	return "holds " + strings.Join(names, ",")
}

// writeSentences are the gate-write reasons that are fixed text but for the
// path's mark. A new one belongs here, or the record gives a vaguer reason.
// Left out are the three reason...Liftable ones, which tell a person how to
// set a role up: the record says recordWriteLiftable for all of them.
var writeSentences = []string{
	reasonGateWrite, reasonSettingsWrite, reasonSecretsWrite, reasonServersWrite, reasonWakeWrite, reasonSessionEnvWrite, reasonSessionRecordWrite,
	reasonParallelConfig, reasonParallelUnplaced, reasonTakes, reasonTakesUnread, reasonTakesMany,
	reasonTree, reasonTreeRepo, reasonTreeTied, reasonTreeInstance, reasonTreeMount, reasonTreeUnread,
	reasonTreeMany, reasonTreeTime, reasonLinkUnread, reasonLinkMany, reasonSettingsUnread, reasonParallelName,
	reasonLoopNames, reasonLoopWork, reasonBraceWords,
	reasonLineDir, reasonLineBounds, reasonLineTime, reasonLineFailed, reasonUnknownName, reasonNamesUnread, reasonGateWriteEncloses,
	reasonGateWriteInterpreter, reasonSettingsInterpreter, reasonSecretsInterpreter, reasonServersInterpreter, reasonGateWriteInterpreterRole, reasonGateWriteInterpreterRemoval,
	reasonGateWriteTilde, reasonGateWriteSpace, reasonGateWriteFullPath, reasonGlobOver,
}

// writeReason is a refused gate-write's reason with no path: the fixed
// sentence the item was refused with, or a shorter one of the record's own
// where that sentence holds a role's entry or a word of the command.
func writeReason(it *item, op *shellops.Operation) string {
	if i := slices.Index(writeSentences, it.why); i >= 0 {
		return withPath(writeSentences[i], "")
	}
	switch {
	case op.FindWord > 0 && it.decide == nil:
		return recordWriteFindWord
	case op.Encloses, op.Holds != "":
		return recordWriteHolds
	case it.decide != nil:
		return recordWriteLiftable
	case op.LiftStop != "":
		return recordWriteStopped
	}
	return recordWriteProtected
}
