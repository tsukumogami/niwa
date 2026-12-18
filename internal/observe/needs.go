package observe

import (
	"encoding/json"
	"strings"

	"github.com/tsukumogami/niwa/internal/observe/sources"
)

// A workspace can configure a needs read ([session.answers.needs]): a command
// that lists a session's open needs, each with its identity, its kind,
// whether it is blocking, and the tag a dialog asking it carries. Package cli
// runs it (Config.Needs); this file holds what the watcher and the act's
// re-checks do with the list. Where the read is configured, its rows take the
// place of the held row: niwa's own wait record no longer decides a dialog.
//
// niwa matches the tags itself, so a line's case shows what niwa saw. The text
// matched is the input of the pending calls to the question tool and nothing
// else: on a question dialog that is the question, and on a permission prompt
// it leaves out every other pending call, whose input (a shell command, a
// file's contents) the agent writes freely.

// NeedsCase is the case a dialog is in by the needs read, as a decision line's
// case field names it.
type NeedsCase string

// The cases.
const (
	// CaseUntagged is a dialog whose text carries no listed need's tag,
	// including any dialog when the read lists no needs. It moves.
	CaseUntagged NeedsCase = "untagged"
	// CaseNonBlocking is a dialog whose text carries only non-blocking needs'
	// tags. It moves.
	CaseNonBlocking NeedsCase = "non-blocking"
	// CaseBlocking is a dialog whose text carries at least one blocking
	// need's tag, or a permission prompt while a blocking need of the
	// permission-prompt kind is open. It stands.
	CaseBlocking NeedsCase = "blocking"
	// CaseUnreadable is a dialog whose case couldn't be told: the read
	// couldn't be used, the dialog's pending calls couldn't be read, or a
	// question dialog left no question text to match.
	CaseUnreadable NeedsCase = "unreadable"
)

// NeedKindPermissionPrompt is the need kind that marks a need raised for a
// permission prompt: a permission prompt standing while such a need is open
// and blocking stands with no tag to match, and nothing in the prompt's call
// input is read for it.
//
// TODO: the permission-prompt need kind is not yet defined upstream. No kind
// the needs read lists today names a permission prompt (its kinds are ask,
// action, check and review), so this value matches nothing until one is
// defined; replace it with that value then.
const NeedKindPermissionPrompt = "permission-prompt"

// Need is one open need a needs read lists. Tag is the exact text a dialog
// asking it carries, `[need <identity>]`.
type Need struct {
	Identity string
	Kind     string
	Blocking bool
	Tag      string
}

// NeedTag is the tag a dialog carries for the need identity.
func NeedTag(identity string) string {
	return "[need " + identity + "]"
}

// Needs is what a session's needs read gave. Configured false means the
// workspace configures no needs read: niwa's own wait record decides, as
// before. Unreadable means the read couldn't be used, and Detail says why;
// a failed read is never an empty list. Command names the command, as a
// decision line does.
type Needs struct {
	Configured bool
	Unreadable bool
	Command    string
	Detail     string
	List       []Need
}

// DialogCase is the case a session standing on class's dialog is in by the
// needs n, given the calls its transcript leaves pending (callsErr non-nil
// when they couldn't be read). Only the input of calls to the question tool is
// matched, each tag as an exact substring of one of its strings. A question
// dialog whose pending calls leave no question text to match is unreadable,
// not untagged: niwa can't see what is being asked, so it can't say no listed
// need is.
func DialogCase(class Class, calls []sources.PendingCall, callsErr error, n Needs) NeedsCase {
	if n.Unreadable || callsErr != nil {
		return CaseUnreadable
	}
	texts, ok := questionTexts(calls)
	if !ok {
		return CaseUnreadable
	}
	if class == ClassQuestionDialog && len(texts) == 0 {
		return CaseUnreadable
	}
	out := CaseUntagged
	for _, need := range n.List {
		if class == ClassPermissionPrompt && need.Blocking && need.Kind == NeedKindPermissionPrompt {
			return CaseBlocking
		}
		if need.Tag == "" || !carries(texts, need.Tag) {
			continue
		}
		if need.Blocking {
			return CaseBlocking
		}
		out = CaseNonBlocking
	}
	return out
}

// carries reports whether any of texts holds tag.
func carries(texts []string, tag string) bool {
	for _, t := range texts {
		if strings.Contains(t, tag) {
			return true
		}
	}
	return false
}

// questionTexts is every string in the input of the pending calls to the
// question tool, decoded. ok is false when one of those inputs isn't JSON. The
// input of any other call is never read.
func questionTexts(calls []sources.PendingCall) (texts []string, ok bool) {
	for _, c := range calls {
		if !IsQuestionTool(c.Name) || len(c.Input) == 0 {
			continue
		}
		var v any
		if err := json.Unmarshal(c.Input, &v); err != nil {
			return nil, false
		}
		texts = appendStrings(texts, v)
	}
	return texts, true
}

// appendStrings appends every string in the decoded JSON value v.
func appendStrings(out []string, v any) []string {
	switch x := v.(type) {
	case string:
		out = append(out, x)
	case []any:
		for _, e := range x {
			out = appendStrings(out, e)
		}
	case map[string]any:
		for _, e := range x {
			out = appendStrings(out, e)
		}
	}
	return out
}

// NeedsRows is the table's rows after interactive, which the pass's Decide and
// the act's re-checks share. Without a needs read it is the held row: niwa's
// wait record and a question dialog (held). With one, it is needs-unreadable
// (cant-tell) when the case couldn't be told, then blocking-need (leave) when
// the case is blocking; c is "" when the case wasn't read, and nothing
// applies. ok is false when no row applies.
func NeedsRows(connected bool, c NeedsCase, held bool) (Decision, DecisionReason, bool) {
	if !connected {
		if held {
			return DecisionLeave, WhyHeld, true
		}
		return "", "", false
	}
	switch c {
	case CaseUnreadable:
		return DecisionCantTell, WhyNeedsUnreadable, true
	case CaseBlocking:
		return DecisionLeave, WhyBlockingNeed, true
	}
	return "", "", false
}
