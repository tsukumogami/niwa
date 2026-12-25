package niwa

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The values of Verdict.RemovalAnswer. A Reason's Answer is one of the last
// two.
const (
	AnswerRemoved       = "removed"         // nothing needs the instance
	AnswerHeld          = "held"            // a check found something that does
	AnswerCouldNotCheck = "could-not-check" // a check couldn't run, and none found anything
)

// VerdictOptions says how RemovalVerdict asks.
type VerdictOptions struct {
	// Lock, when set, is the instance's lock, which the caller holds. Without
	// one the call reads the lock as niwa reap --verdict-only does, and an
	// instance another holder has locked gives AnswerCouldNotCheck.
	//
	// A verdict says what was true when it was read. To act on one, take the
	// lock first and hold it until the action is done.
	Lock *InstanceLock
}

// Verdict is the removal answer for one instance.
//
// The instance is safe to remove only when RemovalAnswer is AnswerRemoved.
// Empty Reasons doesn't say so: a read that ended before it judged the
// instance has none either, and then Reached is false.
type Verdict struct {
	Instance string // the name of the instance's directory
	Verdict  string // keep or reap, what niwa reap would do
	Reached  bool   // false when the read ended before it judged the instance
	// RemovalAnswer is AnswerRemoved, AnswerHeld or AnswerCouldNotCheck.
	RemovalAnswer string
	Gone          bool     // not reached: the instance was removed meanwhile
	OutOfTime     string   // not reached: what ran out of time
	Reasons       []Reason // each check that keeps the instance
	// LookupsStopped is why the read stopped asking GitHub about pull requests
	// with a branch still unchecked: rate-limit, credentials or limit, niwa's
	// own limit on one call's requests. It is empty otherwise.
	LookupsStopped string
	// Warnings are the lines niwa reap --verdict-only prints to standard
	// error.
	Warnings []string

	doc removalpass.VerdictsDoc
}

// Reason is one check that keeps an instance.
type Reason struct {
	Check    string // the check's name, such as session or lock
	Answer   string // AnswerHeld or AnswerCouldNotCheck
	Evidence string // what it found, for a person to read
}

// RemovalVerdict asks whether anything still needs the instance whose root is
// instancePath, an absolute path. It judges as niwa reap --verdict-only does
// and doesn't remove the instance.
//
// It runs programs, as the command does: git, the agent, and the commands
// the workspace configures. It can take minutes, and it stops when ctx ends:
// the call returns an error, and the programs it started are stopped first.
//
// The error is an *Error. A niwa command that gives no verdict gives an error
// here: the workspace's removal settings are invalid, or niwa has no readable
// record of the instance. An instance removed while the call reads it, or one
// whose time runs out, is no error; its Reached is false.
//
// Several goroutines may call it at once, for one instance too. Without a
// lock in opts, a call reads the instance's lock, which a LockInstance made at
// that instant finds held, with no holder to name. In a workspace with a
// [session.over] command it takes the lock while it judges, so a LockInstance
// or another such call can find it held by this process.
func RemovalVerdict(ctx context.Context, instancePath string, opts VerdictOptions) (*Verdict, error) {
	found, err := workspace.InstanceRoot(instancePath)
	if err != nil {
		return nil, newError(err)
	}
	if opts.Lock != nil {
		done, err := opts.Lock.take(ctx, found.Instance)
		if err != nil {
			return nil, newError(err)
		}
		defer done()
	}
	var warnings bytes.Buffer
	jobsDir, jobsErr := removalpass.JobsRoot(os.UserHomeDir)
	units, stop, err := removalpass.Verdicts(ctx, found.WorkspaceRoot, removalpass.PassScope{
		JobsDir:      jobsDir,
		JobsErr:      jobsErr,
		Instance:     filepath.Base(found.Instance),
		LockHeld:     opts.Lock != nil,
		Out:          &warnings,
		Grace:        &sessionlist.GraceWarning{Out: &warnings},
		GateWarnings: &warnings,
	})
	if err != nil {
		return nil, newError(err)
	}
	v := projectVerdict(removalpass.VerdictsDocument(units, stop))
	for line := range strings.Lines(warnings.String()) {
		v.Warnings = append(v.Warnings, enginebase.Text(line))
	}
	return v, nil
}

// WriteJSON writes the verdict as the JSON document niwa reap --verdict-only
// --json prints for the instance. It writes the document as the command does,
// not the exported fields: changing a field doesn't change it. It holds
// members no field has.
//
// Several goroutines may call it at once on one Verdict, and read its fields
// meanwhile.
func (v *Verdict) WriteJSON(w io.Writer) error {
	return removalpass.EncodeVerdicts(w, v.doc)
}

// projectVerdict fills the exported fields from doc, which holds one unit. A
// member it leaves out is on the verdictOnlyInDocument list in
// verdict_test.go, with the reason. The document's text is already cleaned.
func projectVerdict(doc removalpass.VerdictsDoc) *Verdict {
	u := doc.Units[0]
	v := &Verdict{
		Instance:      u.Instance,
		Verdict:       u.Verdict,
		Reached:       u.Reached,
		RemovalAnswer: u.RemovalAnswer,
		Gone:          u.Gone,
		OutOfTime:     u.OutOfTime,
		doc:           doc,
	}
	for _, c := range u.Checks {
		v.Reasons = append(v.Reasons, Reason{Check: c.Check, Answer: c.Answer, Evidence: c.Evidence})
	}
	if doc.LookupsStopped != nil {
		v.LookupsStopped = doc.LookupsStopped.Reason
	}
	return v
}
