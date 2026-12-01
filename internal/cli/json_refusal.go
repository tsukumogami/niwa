package cli

import (
	"errors"
	"io"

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

// refusalRooter is an error that adds the root member to its niwa.refusal/v1
// document: workspace check's not-workspace-root refusal names the root of
// the workspace the folder is inside. An error that doesn't implement it, or
// whose root is empty or fails clidoc.Clean, prints no root.
type refusalRooter interface {
	error
	RefusalRoot() string
}

// emitRefusalIfJSON is the one way a command that takes --json prints a
// refusal. With jsonOut false it does nothing. With it true it writes a
// niwa.refusal/v1 document to w for err: the reason is a *workerRefusal's
// State, or the word an error implementing refusalReasoner names, or failed
// for any other error, and always a word from the closed set. An error that
// implements refusalExtras also supplies the losses and records members, and
// one that implements refusalRooter the root member.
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
	var rt refusalRooter
	if errors.As(err, &rt) {
		if root, ok := clidoc.Clean(rt.RefusalRoot()); ok {
			doc.Root = root
		}
	}
	// The document is best effort: a failed write must not replace the
	// refusal the caller returns.
	_ = clidoc.Encode(w, doc)
	return err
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

// refusalReasonAndDetail returns the reason word and the cleaned detail for
// err. A *workerRefusal's DocDetail, when set, is the detail in place of its
// Detail. A detail that fails clidoc.Clean is replaced by the reason's
// meaning, so the document never carries a character it shouldn't.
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
	reason = clidoc.ReasonWord(reason)
	if cleaned, ok := clidoc.Clean(detail); ok && cleaned != "" {
		return reason, cleaned
	}
	return reason, clidoc.ReasonMeaning(reason)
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
