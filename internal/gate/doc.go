package gate

import (
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// The schema strings of the two documents niwa gate prints. Fields added
// later are additive and don't change them.
const (
	HookSchemaV1    = "niwa.gate/v1"
	ExplainSchemaV1 = "niwa.gate.explain/v1"
)

// The failures a failure document names.
const (
	FailureTimeout = "timeout"
	FailurePanic   = "panic"
	FailurePolicy  = "policy"
	FailurePayload = "payload"
	// FailureInternal is an error the decision returned, such as a
	// verdict that couldn't be encoded: not a panic, so it's named apart.
	FailureInternal = "internal"
	// FailureBind is a binding the decision needed that failed: a session
	// id that isn't one, a mapping that can't be read, or an authority
	// policy that can't be loaded for a session tied to a dispatch.
	FailureBind = "bind"
)

// HookDoc is the niwa.gate/v1 document niwa gate hook prints: one line, the
// verdict, a reason from closed vocabularies, but for the path a gate-write's
// shows (ShownPath), and the operation kinds.
// Failure is set only on a failure document, and Cause only on a failure
// document whose failure niwa can name the source of: for a policy failure,
// the config load or validation error, which names the file and the key.
type HookDoc struct {
	Schema     string   `json:"schema"`
	Verdict    string   `json:"verdict"`
	Reason     string   `json:"reason"`
	Operations []string `json:"operations"`
	Failure    string   `json:"failure,omitempty"`
	Cause      string   `json:"cause,omitempty"`
}

// NewHookDoc is the hook document for a decision.
func NewHookDoc(v Verdict) HookDoc {
	return HookDoc{Schema: HookSchemaV1, Verdict: v.Verdict, Reason: capReason(v.Reason), Operations: kindNames(v.Operations)}
}

// FailureDoc is the document printed when niwa can't decide: verdict deny
// for every session, with failure naming why (one of the Failure
// constants; anything else reads as panic). Denying every session never
// widens; an undispatched session loses an allow only while niwa fails.
func FailureDoc(failure string) HookDoc {
	switch failure {
	case FailureTimeout, FailurePanic, FailureInternal, FailurePolicy, FailurePayload, FailureBind:
	default:
		failure = FailurePanic
	}
	reason := "the gate failed (" + failure + ")"
	if failure == FailurePolicy {
		reason += PolicyFailureHint
	}
	return HookDoc{
		Schema:     HookSchemaV1,
		Verdict:    VerdictDeny,
		Reason:     reason,
		Operations: []string{},
		Failure:    failure,
	}
}

// PolicyFailureHint follows a policy failure's reason: the usual cause is
// an instance whose applied config was written for another niwa. niwa apply
// is for the person (a dispatched session is refused it); niwa gate explain
// still runs while the policy can't load. It is short so a hook that shows
// only the start of the reason still shows the fix; the cause names the key.
const PolicyFailureHint = "; config didn't load (see cause): fix it, then niwa apply; niwa gate explain '<cmd>' checks one"

// FailureDocCause is FailureDoc with the failure's cause: one line, with
// control characters dropped and the length capped as a reason's is. An
// empty cause leaves the field out.
func FailureDocCause(failure, cause string) HookDoc {
	d := FailureDoc(failure)
	d.Cause = CleanCause(cause)
	return d
}

// MaxCause bounds a failure's cause in bytes. It is larger than a reason
// because a config error can name several problems at once.
const MaxCause = 1024

// CleanCause is cause as a document or the verdict log carries it: control
// characters replaced and at most MaxCause bytes, cut at a rune boundary.
func CleanCause(cause string) string {
	cause = cleanText(cause)
	if len(cause) > MaxCause {
		cause = capTo(cause, MaxCause)
	}
	return cause
}

// ExplainDoc is the niwa.gate.explain/v1 document niwa gate explain prints.
// Check is the check answer used, null when no call needed the binding.
type ExplainDoc struct {
	Schema  string              `json:"schema"`
	Session string              `json:"session"`
	Check   *authority.CheckDoc `json:"check"`
	Results []ExplainResult     `json:"results"`
}

// ExplainResult is one command's or one tool call's decision.
type ExplainResult struct {
	Command               string      `json:"command,omitempty"`
	Tool                  string      `json:"tool,omitempty"`
	Operations            []ExplainOp `json:"operations"`
	Verdict               string      `json:"verdict"`
	Rule                  string      `json:"rule"`
	Reason                string      `json:"reason"`
	AskNeedsPromptingMode bool        `json:"ask_needs_prompting_mode,omitempty"`
	Cause                 string      `json:"cause,omitempty"`
}

// ExplainOp is one operation in an explain result. Argv is the command it
// came from; a word only known at run time is shellops.NonLiteral. Reason is
// an unresolved operation's shellops reason.
type ExplainOp struct {
	Kind     string   `json:"kind"`
	Resolved bool     `json:"resolved"`
	CouldBe  []string `json:"could_be"`
	Via      string   `json:"via"`
	Argv     []string `json:"argv"`
	Reason   string   `json:"reason"`
}

// NewExplainDoc starts an explain document for a session.
func NewExplainDoc(session string) ExplainDoc {
	return ExplainDoc{Schema: ExplainSchemaV1, Session: session, Results: []ExplainResult{}}
}

// Add appends a decision for command (or tool, for a tool call) and keeps
// the first check answer any decision used.
func (d *ExplainDoc) Add(command, tool string, ops []shellops.Operation, v Verdict) {
	d.AddCause(command, tool, ops, v, "")
}

// AddCause is Add for a decision that failed with a cause the result
// carries (see FailureDocCause).
func (d *ExplainDoc) AddCause(command, tool string, ops []shellops.Operation, v Verdict, cause string) {
	r := ExplainResult{
		Command: command, Tool: tool, Operations: []ExplainOp{},
		Verdict: v.Verdict, Rule: v.Rule, Reason: capReason(v.Reason),
		AskNeedsPromptingMode: v.AskNeedsPromptingMode,
		Cause:                 CleanCause(cause),
	}
	for _, op := range ops {
		e := ExplainOp{
			Kind: string(op.Kind), Resolved: op.Resolved(), CouldBe: kindNames(op.CouldBe),
			Via: op.Via, Argv: append([]string{}, op.Argv...), Reason: op.Reason,
		}
		r.Operations = append(r.Operations, e)
	}
	d.Results = append(d.Results, r)
	if d.Check == nil && v.Check != nil {
		c := *v.Check
		d.Check = &c
	}
}

func kindNames(ks []shellops.Kind) []string {
	out := make([]string, len(ks))
	for i, k := range ks {
		out[i] = string(k)
	}
	return out
}
