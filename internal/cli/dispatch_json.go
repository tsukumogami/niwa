package cli

import (
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/firstread"
	"github.com/tsukumogami/niwa/internal/sessionlist"
)

// dispatchJSONFlag is the flag that makes dispatch print a niwa.dispatch/v1
// document on standard output, or a niwa.refusal/v1 document when it
// refuses. Notices, warnings and the authority line stay on standard error.
const dispatchJSONFlag = "json"

// dispatchJSON is --json.
var dispatchJSON bool

// verbDispatch is the command a dispatch refusal document names.
const verbDispatch = "dispatch"

// errDetachRequired is dispatch's refusal of --json without --detach. A
// document is printed once the command returns, and without --detach the
// worker runs its turn in this terminal or the terminal is handed to it, so
// there would be no single document to print. niwa doesn't add --detach
// itself: the caller says how the worker runs.
var errDetachRequired = errors.New(`niwa: error: --json needs --detach; run niwa dispatch --detach --json "<task>". Nothing was created`)

// runDispatchCommand is dispatch's run function. Under --json it refuses a
// dispatch without --detach before anything else, and prints the refusal
// document for any error runDispatch returns. The error is returned
// unchanged, so standard error and the exit code are what they are without
// the flag.
func runDispatchCommand(cmd *cobra.Command, args []string) error {
	jsonOut := dispatchJSON
	out := cmd.OutOrStdout()
	if jsonOut && !dispatchDetach {
		return emitRefusalIfJSON(jsonOut, out, verbDispatch, map[string]string{}, &dispatchRefusal{err: errDetachRequired, reason: clidoc.ReasonDetachRequired})
	}
	// The rollback runs inside runDispatch, so the refusal printed here is
	// the error after it: one whose instance the rollback kept says so.
	return emitRefusalIfJSON(jsonOut, out, verbDispatch, map[string]string{}, runDispatch(cmd, args))
}

// dispatchArgs is dispatch's argument check: at most one prompt. Under --json
// a second argument also prints a usage refusal document. The request is
// empty, because the one argument is the prompt, which a document doesn't
// echo.
func dispatchArgs(cmd *cobra.Command, args []string) error {
	err := cobra.MaximumNArgs(1)(cmd, args)
	if err == nil {
		return nil
	}
	jsonOut, _ := cmd.Flags().GetBool(dispatchJSONFlag)
	_ = emitRefusalIfJSON(jsonOut, cmd.OutOrStdout(), verbDispatch, map[string]string{}, &commandLineError{err: err})
	return err
}

// dispatchRefusal is one of dispatch's errors with its own reason word, and
// optionally a detail for the document in place of its text. Its text and
// what it unwraps to are the error's, so the human line and the exit code
// don't change.
type dispatchRefusal struct {
	err    error
	reason string
	detail string
	// after is a line stderr carries after the error's text, kept out of it
	// so the text and the document's detail stay the error's own. Only the
	// disk-floor refusal sets it, to the dispatch line.
	after string
}

func (e *dispatchRefusal) Error() string { return e.err.Error() }

// LineAfter is the line printed after the error's text; empty means none.
func (e *dispatchRefusal) LineAfter() string { return e.after }

// lineAfterError is an error with a line Execute prints on stderr after the
// error's own text.
type lineAfterError interface {
	error
	LineAfter() string
}

// errorText is what Execute prints on stderr for an error that reaches its
// last arm: the error's text, then the line it carries after it, if any.
func errorText(err error) string {
	text := err.Error() + "\n"
	var la lineAfterError
	if errors.As(err, &la) && la.LineAfter() != "" {
		text += la.LineAfter() + "\n"
	}
	return text
}

func (e *dispatchRefusal) Unwrap() error { return e.err }

// RefusalReason is the word emitRefusalIfJSON puts in the document.
func (e *dispatchRefusal) RefusalReason() string { return e.reason }

// RefusalDetail is the document's detail; empty means the error's text.
func (e *dispatchRefusal) RefusalDetail() string { return e.detail }

// dispatchUsage gives a command-line error found in the run the usage word:
// an empty prompt or none where none can be read, a malformed --skill, a
// --purpose that is neither delivery nor evaluation, a --harness value niwa
// doesn't know, a --first-read the command line itself
// rules out, --no-profile beside a non-empty --profile, and a blank or unknown
// --level or an empty entry in a --grant or --role list.
func dispatchUsage(err error) error {
	return &dispatchRefusal{err: err, reason: clidoc.ReasonUsage}
}

// firstReadIsUsage reports whether resolveFirstRead refused --first-read n
// for a reason on the command line: a count under 1, no --brief, or a count
// that covers the whole brief. These are its first three checks, in its
// order. Its other refusals, an agent that can't carry the guard and a brief
// path that can't be resolved, aren't the command line's fault.
func firstReadIsUsage(n int, brief string, content []byte) bool {
	return n < 0 || brief == "" || n >= firstread.CountLines(content)
}

// diskFloorDetail is the disk-floor refusal's detail: what was refused and
// what to free. The human text names the reading, the floor and the commands;
// a program needs only this.
const diskFloorDetail = "free disk on the volume holding the workspace is under this machine's launch floor; free space on that volume, for example by removing instances you no longer need, or pass --skip-admission to launch anyway"

// diskFloorRefusal is the admission error with the disk-floor word. It relies
// on admission refusing a launch for one reason only, free disk under the
// machine's floor: admitLaunch returns no other error. A second kind of
// admission refusal would need its own word, not this one.
//
// countLine is the dispatch line from the reap that ran before admission. It
// is printed after the refusal and its way-out block, so the refusal stays the
// first thing a refused dispatch says; empty means no line.
func diskFloorRefusal(err error, countLine string) error {
	return &dispatchRefusal{err: err, reason: clidoc.ReasonDiskFloor, detail: diskFloorDetail, after: countLine}
}

// sessionUnknownError is the detached dispatch's failure to capture its
// worker's session id. The worker was launched and may still run; the
// rollback has already removed the instance, unless a live process kept it.
// Its text is the one dispatch has always printed for it.
type sessionUnknownError struct {
	err          error
	dispatchID   string
	instanceName string
	instancePath string
}

func (e *sessionUnknownError) Error() string {
	return "niwa: error: capturing dispatch session id: " + e.err.Error()
}

func (e *sessionUnknownError) Unwrap() error { return e.err }

// RefusalReason is the session-unknown word.
func (e *sessionUnknownError) RefusalReason() string { return clidoc.ReasonSessionUnknown }

// RefusalSession names the dispatch and the instance its worker was launched
// in, each field that passes its check, and nothing else: the session's own
// ids are what the capture failed to learn.
func (e *sessionUnknownError) RefusalSession() *clidoc.Session {
	s := sessionlist.Identity(sessionlist.Candidate{
		DispatchID:   e.dispatchID,
		InstanceName: e.instanceName,
		InstancePath: e.instancePath,
	})
	// sessionlist.Identity reads an empty agent as the default one; this member
	// carries only the three fields above.
	s.Agent = ""
	return &s
}

// dispatchDoc is the niwa.dispatch/v1 document.
type dispatchDoc struct {
	Schema  string         `json:"schema"`
	Session clidoc.Session `json:"session"`
}

// writeDispatchDoc prints the niwa.dispatch/v1 document for the session c
// names, in place of the report a dispatch prints without --json.
func writeDispatchDoc(w io.Writer, c sessionlist.Candidate) error {
	if err := clidoc.Encode(w, dispatchDoc{Schema: clidoc.KindDispatch, Session: sessionlist.Identity(c)}); err != nil {
		return fmt.Errorf("niwa: error: writing the niwa.dispatch/v1 document: %w", err)
	}
	return nil
}
