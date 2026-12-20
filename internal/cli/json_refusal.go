package cli

import (
	"errors"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/clidoc"
)

// refusalReasoner is an error that names its own reason word for a
// niwa.refusal/v1 document. A command gives an error this method when the
// error has a word of its own and isn't a *workerRefusal (a usage error, or
// one of dispatch's typed errors).
type refusalReasoner interface {
	error
	RefusalReason() string
}

// refusalExtras is an error that adds the losses and records members to its
// niwa.refusal/v1 document: cleanup's unpushed-work refusal lists what the
// removal would lose, and its cleanup-incomplete refusal what happened to each
// record. An error that doesn't implement it prints neither member.
type refusalExtras interface {
	error
	RefusalLosses() []clidoc.Loss
	RefusalRecords() []clidoc.RecordOutcome
}

// refusalAnswerer is an error that adds the removal_answer and checks members
// to its niwa.refusal/v1 document: a refusal that keeps an instance says
// whether it holds items or only has checks that couldn't run.
type refusalAnswerer interface {
	error
	RefusalAnswer() string
	RefusalChecks() []clidoc.FailedCheck
}

// refusalBlocker is an error that adds the blockers and not_checked members
// to its niwa.refusal/v1 document: cleanup lists everything that blocks it and
// the checks it didn't make.
type refusalBlocker interface {
	error
	RefusalBlockers() []clidoc.Blocker
	RefusalNotChecked() []clidoc.NotChecked
}

// refusalRooter is an error that adds the root member to its niwa.refusal/v1
// document: workspace check's not-workspace-root refusal names the root of
// the workspace the folder is inside. An error that doesn't implement it, or
// whose root is empty or fails clidoc.Clean, prints no root.
type refusalRooter interface {
	error
	RefusalRoot() string
}

// refusalSessioner is an error that adds the session member to its
// niwa.refusal/v1 document: dispatch's session-unknown refusal names the
// dispatch id and the instance of a worker whose session niwa couldn't
// identify. The session it returns holds only fields that passed their
// checks; nil prints no session.
type refusalSessioner interface {
	error
	RefusalSession() *clidoc.Session
}

// emitRefusalIfJSON is the one way a command that takes --json prints a
// refusal. With jsonOut false it does nothing. With it true it writes a
// niwa.refusal/v1 document to w for err: the reason is a *workerRefusal's
// State, or the word an error implementing refusalReasoner names, or failed
// for any other error, and always a word from the closed set. An error that
// implements refusalExtras also supplies the losses and records members, one
// that implements refusalBlocker the blockers and not_checked members, one
// that implements refusalRooter the root member, and one that implements
// refusalSessioner the session member.
// command is the verb and request what the caller asked for (for example
// {"target": arg}).
//
// It returns err itself, the same value, so cli.Execute prints the same human
// line on standard error and exits with the same code as without the flag. A
// nil err is returned as nil with nothing written.
func emitRefusalIfJSON(jsonOut bool, w io.Writer, command string, request map[string]string, err error) error {
	if !jsonOut || err == nil {
		return err
	}
	reason, detail := refusalReasonAndDetail(err)
	doc := clidoc.Refusal{
		Schema:  clidoc.KindRefusal,
		Command: command,
		Request: cleanRequest(request),
		Reason:  reason,
		Detail:  detail,
	}
	var ex refusalExtras
	if errors.As(err, &ex) {
		doc.Losses = ex.RefusalLosses()
		doc.Records = ex.RefusalRecords()
	}
	doc.RemovalAnswer = removalAnswerOf(command, reason, err)
	var an refusalAnswerer
	if errors.As(err, &an) {
		doc.Checks = an.RefusalChecks()
	}
	var bl refusalBlocker
	if errors.As(err, &bl) {
		doc.Blockers = bl.RefusalBlockers()
		doc.NotChecked = bl.RefusalNotChecked()
	}
	var rt refusalRooter
	if errors.As(err, &rt) {
		if root, ok := clidoc.Clean(rt.RefusalRoot()); ok {
			doc.Root = root
		}
	}
	var ss refusalSessioner
	if errors.As(err, &ss) {
		doc.Session = ss.RefusalSession()
	}
	// The document is best effort: a failed write must not replace the
	// refusal the caller returns.
	_ = clidoc.Encode(w, doc)
	return err
}

// removalAnswerOf is the removal_answer of command's refusal err, whose reason
// word is reason: the one err carries, or else the one the table maps the
// reason to when command removes an instance. A reason whose answer the caller
// supplies, left unanswered, is a state niwa couldn't read.
func removalAnswerOf(command, reason string, err error) string {
	var an refusalAnswerer
	if errors.As(err, &an) {
		return an.RefusalAnswer()
	}
	if !removalCommand(command) {
		return ""
	}
	answer, _ := clidoc.AnswerOfReason(reason)
	if answer == clidoc.AnswerByCaller {
		return clidoc.AnswerCouldNotCheck
	}
	return answer
}

// usageFlagError is the flag error func of a command whose usage errors exit
// 2 (stop, cleanup, sessions, workspace list and workspace check). A flag
// cobra can't parse, an unknown one or one missing its value, becomes a usage
// refusal, which exits 2. When the command's --json flag (jsonFlag) was
// parsed before the flag that failed, the refusal's document is printed too;
// a --json that comes after it was never read.
func usageFlagError(verb, jsonFlag string) func(*cobra.Command, error) error {
	return func(cmd *cobra.Command, err error) error {
		uerr := &usageRefusal{err: usageError("niwa: error: %s: %v", verb, err)}
		jsonOut, _ := cmd.Flags().GetBool(jsonFlag)
		return emitRefusalIfJSON(jsonOut, cmd.OutOrStdout(), verb, map[string]string{}, uerr)
	}
}

// documentingFlagError is the flag error func of retask and resume, whose
// usage errors exit 1 as they always have. When the command's --json flag
// (jsonFlag) was parsed before the flag that failed, it prints a usage
// refusal document. It returns cobra's error itself, the same value, so the
// human line and the exit code are what they are without the flag.
func documentingFlagError(verb, jsonFlag string) func(*cobra.Command, error) error {
	return func(cmd *cobra.Command, err error) error {
		jsonOut, _ := cmd.Flags().GetBool(jsonFlag)
		_ = emitRefusalIfJSON(jsonOut, cmd.OutOrStdout(), verb, map[string]string{}, &commandLineError{err: err})
		return err
	}
}

// refusalDetailer is an error that names the detail its niwa.refusal/v1
// document carries in place of its own text: an error that isn't a
// *workerRefusal (which has DocDetail for this) and whose text can quote what
// an agent printed or a value read from a record.
type refusalDetailer interface {
	error
	RefusalDetail() string
}

// documentedError is err with the detail its niwa.refusal/v1 document
// carries. Its text and what it unwraps to are err's, so the human line and
// the exit code don't change.
type documentedError struct {
	err    error
	detail string
}

func (e *documentedError) Error() string { return e.err.Error() }

func (e *documentedError) Unwrap() error { return e.err }

// RefusalDetail is the detail emitRefusalIfJSON puts in the document.
func (e *documentedError) RefusalDetail() string { return e.detail }

// refusalReasonAndDetail returns the reason word and the cleaned detail for
// err. A *workerRefusal's DocDetail, when set, is the detail in place of its
// Detail, and so is the detail an error implementing refusalDetailer names.
// A detail written over several lines is joined into one, its lines
// separated by "; ", and a detail that then fails clidoc.Clean is replaced by
// the reason's meaning, so the document never carries a character it
// shouldn't.
func refusalReasonAndDetail(err error) (reason, detail string) {
	var wr *workerRefusal
	var rr refusalReasoner
	switch {
	case errors.As(err, &wr):
		reason, detail = wr.State, wr.Detail
		if wr.DocDetail != "" {
			detail = wr.DocDetail
		}
	case errors.As(err, &rr):
		reason, detail = rr.RefusalReason(), err.Error()
	default:
		detail = err.Error()
	}
	var dd refusalDetailer
	if wr == nil && errors.As(err, &dd) && dd.RefusalDetail() != "" {
		detail = dd.RefusalDetail()
	}
	reason = clidoc.ReasonWord(reason)
	if cleaned, ok := clidoc.Clean(joinDetailLines(detail)); ok && cleaned != "" {
		return reason, cleaned
	}
	return reason, clidoc.ReasonMeaning(reason)
}

// joinDetailLines is detail on one line: each line trimmed of surrounding
// space, empty lines dropped, and the rest joined with "; ". A refusal that
// lists matches or commands one per line (ambiguous-target, copy-left) keeps
// them in its document this way. A detail with no line break is returned
// unchanged.
func joinDetailLines(detail string) string {
	if !strings.ContainsAny(detail, "\r\n") {
		return detail
	}
	var lines []string
	for _, line := range strings.FieldsFunc(detail, func(r rune) bool { return r == '\n' || r == '\r' }) {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "; ")
}

// cleanRequest copies request, leaving out any value clidoc.Clean refuses. It
// never returns nil, so the document's request is always an object.
func cleanRequest(request map[string]string) map[string]string {
	out := make(map[string]string, len(request))
	for k, v := range request {
		key, okKey := clidoc.Clean(k)
		val, okVal := clidoc.Clean(v)
		if okKey && okVal {
			out[key] = val
		}
	}
	return out
}
