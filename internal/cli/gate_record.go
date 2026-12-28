package cli

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/gate"
	"github.com/tsukumogami/niwa/internal/gaterecord"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// gateRecordLimit is how long the hook and niwa authority check wait for
// their entry to be written, after the verdict or the answer is printed. The
// hook waits for the mode it keeps in the same time (writeAfterVerdict). A
// write takes well under a millisecond, and a wait this long isn't noticed
// beside the start of the process.
const gateRecordLimit = 100 * time.Millisecond

// gateRecordHome is the home whose records the hook and the check write and
// niwa gate record reads. A variable, so no test writes to the account's own.
var gateRecordHome = func() string { return enginebase.HomeDir() }

// appendGateRecord adds e to its session's record. Every failure is ignored:
// the record never changes a verdict or an answer.
func appendGateRecord(e gaterecord.Entry) {
	gaterecord.AppendWithin(gateRecordLimit, gaterecord.Dir(gateRecordHome()), e)
}

// recordStep is the record's entry for a decided call, nil for one with no
// guarded step or no valid session id. It runs before the verdict is
// printed, so a fault in it leaves no entry and the verdict as it was.
func (g *gateContext) recordStep(v gate.Verdict, subagent bool) (e *gaterecord.Entry) {
	defer gaterecord.DropOnFault(&e)
	return stepEntry(g, v, subagent)
}

// stepEntry and answerEntry are variables, so a test can make them fault.
var (
	stepEntry   = buildStepEntry
	answerEntry = buildAnswerEntry
)

func buildStepEntry(g *gateContext, v gate.Verdict, subagent bool) *gaterecord.Entry {
	if len(v.Steps) == 0 || !workspace.ValidSessionID(g.sessionID) {
		return nil
	}
	e := gaterecord.Entry{
		Time: g.readAt, Session: g.sessionID, Instance: g.instanceName(), Kind: gaterecord.KindStep,
		Verdict: v.Verdict, Failure: v.Failure, Subagent: subagent,
	}
	if e.Time.IsZero() {
		// Decided without the grant.
		e.Time = time.Now()
	}
	if c := v.Check; c != nil {
		e.Dispatch, e.State, e.Level = c.DispatchID, string(c.State), c.Level
		e.JudgedByMarker = c.State == authority.StateNotDispatched && g.marker
	}
	e.SetSteps(v.Steps)
	return &e
}

// recordCheck is e, which names the session, the instance and the time, as
// the record's entry for an answer of niwa authority check. It runs before
// the answer is printed, so a fault in it leaves no entry and the answer as
// it was.
func recordCheck(e gaterecord.Entry, doc authority.CheckDoc) (out *gaterecord.Entry) {
	defer gaterecord.DropOnFault(&out)
	a := answerEntry(e, doc)
	return &a
}

func buildAnswerEntry(e gaterecord.Entry, doc authority.CheckDoc) gaterecord.Entry {
	e.Kind, e.Dispatch, e.State, e.Level = gaterecord.KindAnswer, doc.DispatchID, string(doc.State), doc.Level
	if doc.State != authority.StateBound {
		e.ReasonCode = doc.Reason
		return e
	}
	for _, a := range doc.Held() {
		e.Authorities = append(e.Authorities, string(a))
	}
	return e
}

// newGateRecordCmd builds `niwa gate record`. Each call returns a command
// with its own flag state, so a test can run it more than once.
func newGateRecordCmd() *cobra.Command {
	var sessionID string
	var jsonOut bool
	cmd := &cobra.Command{
		Use:   "record",
		Short: "Show what the gate decided for a session and what the authority check answered about it",
		Long: `Show, oldest first, the guarded steps niwa's gate decided for a session, the
ones that passed included, and the answers niwa authority check gave about it.

A step says what the gate decided, not that the command ran: "passed the gate"
leaves Claude Code's own permissions to decide. An answer was given for the
session, whoever asked. A step that read the session's state, level or an
authority otherwise than the last answer before it from the same instance is
marked "disagrees". A mark means look here: a grant changed between the two
gives one too. A step refused although its authority is held gives none.

--session takes any id the session ran under: entries under every id of the
same dispatch are shown together. Entries hold no command text, no argument
and no path. Times are UTC.

` + gaterecord.GapNote + `
A call the gate denied because it failed before a decision, on a policy it
couldn't load or out of time, is only in the verdict log, ~/.niwa/gate.log. An
entry lists at most 8 different steps, and "disagrees" looks at those alone.

A session's record is kept for 14 days after its last entry, and holds at
least its newest 512 KiB and at most about 1 MiB. It is there to find mistakes,
not to prove anything: nothing signs it.

--json prints one ` + clidoc.KindGateRecord + ` document.

Exit codes: 0 printed a record, one with no entries included, 1 a record that
can't be read, 2 usage or a session id that isn't a lowercase UUID.`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !cmd.Flags().Changed("session") {
				return usageError("--session is required")
			}
			if !workspace.ValidSessionID(sessionID) {
				return usageError("invalid --session %s: a session id is a lowercase UUID", strconv.Quote(sessionID))
			}
			rec, err := gaterecord.ReadSession(cmd.Context(), gaterecord.Dir(gateRecordHome()), sessionID)
			if err != nil {
				return readError("%v", err)
			}
			if jsonOut {
				return rec.WriteJSON(cmd.OutOrStdout())
			}
			return writeGateRecord(cmd.OutOrStdout(), rec)
		},
	}
	cmd.Flags().StringVar(&sessionID, "session", "", "the session id to show (a lowercase UUID)")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "print the record as one "+clidoc.KindGateRecord+" JSON document")
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return &exitCodeError{code: 2, err: err}
	})
	return cmd
}

// writeGateRecord writes rec for a person. gaterecord has cleaned every
// string it prints.
func writeGateRecord(w io.Writer, rec gaterecord.Record) error {
	var b strings.Builder
	if len(rec.Sessions) > 1 {
		fmt.Fprintf(&b, "sessions of one dispatch: %s\n", strings.Join(rec.Sessions, ", "))
	}
	steps := false
	for _, e := range rec.Entries {
		at := e.Time.UTC().Format("2006-01-02 15:04:05")
		switch e.Kind {
		case gaterecord.KindAnswer:
			fmt.Fprintf(&b, "%s  answered for this session: %s\n", at, answerWords(e.Entry))
		case gaterecord.KindStep:
			steps = true
			writeStep(&b, at, e)
		default:
			fmt.Fprintf(&b, "%s  %s: an entry this niwa doesn't know; --json shows it\n", at, e.Kind)
		}
	}
	if !steps {
		b.WriteString("no step recorded\n")
	}
	if rec.Unread > 0 {
		fmt.Fprintf(&b, "lines that can't be read: %d\n", rec.Unread)
	}
	fmt.Fprintf(&b, "\n%s\n", gaterecord.GapNote)
	_, err := io.WriteString(w, b.String())
	return err
}

func answerWords(e gaterecord.Entry) string {
	switch e.State {
	case gaterecord.StateUnknown:
		return "unknown; the check gave no answer"
	case string(authority.StateBound):
		held := "none"
		if len(e.Authorities) > 0 {
			held = strings.Join(e.Authorities, ",")
		}
		return e.State + ", " + e.Level + "; holds " + held
	}
	if e.ReasonCode != "" {
		return e.State + " (" + e.ReasonCode + ")"
	}
	return e.State
}

// verdictWords says a step's verdict. A step with verdict none passed the
// gate and no more: the agent's own permissions still decide.
func verdictWords(v string) string {
	switch v {
	case gate.VerdictNone:
		return "passed the gate"
	case gate.VerdictAsk:
		return "asks a person"
	case gate.VerdictDeny:
		return "denied"
	}
	return v
}

func writeStep(b *strings.Builder, at string, e gaterecord.Read) {
	var notes []string
	if e.JudgedByMarker {
		notes = append(notes, "judged as record-unusable: the session carries a dispatch marker")
	}
	if e.Subagent {
		notes = append(notes, "from an agent inside the session")
	}
	if len(e.Steps) > 1 || e.More > 0 {
		notes = append(notes, "the whole line: "+verdictWords(e.Verdict))
	}
	if e.More > 0 {
		notes = append(notes, fmt.Sprintf("%d more steps", e.More))
	}
	if len(e.Disagrees) > 0 {
		notes = append(notes, "<< disagrees: "+strings.Join(e.Disagrees, ","))
	}
	for i, s := range e.Steps {
		name := s.Operation
		if s.Possible {
			name += "?"
		}
		line := fmt.Sprintf("%s  %-18s  %-15s  %s", at, name, verdictWords(s.Verdict), s.Reason)
		if i == len(e.Steps)-1 && len(notes) > 0 {
			line += "   [" + strings.Join(notes, "; ") + "]"
		}
		b.WriteString(strings.TrimRight(line, " ") + "\n")
	}
}
