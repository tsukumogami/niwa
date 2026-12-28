package niwa

import (
	"bytes"
	"context"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/sessionlist"
)

// SessionsOptions says what ListSessions lists. Its zero value lists every
// registered workspace.
type SessionsOptions struct {
	// Workspace, when set, is the absolute path of the root of the one
	// workspace to list. It has to be registered.
	Workspace string
}

// SessionList is what ListSessions found.
type SessionList struct {
	// Workspaces are the workspaces listed, ordered by root. One whose
	// sessions can't be read is here with a State that says so.
	Workspaces []ListedWorkspace
	Sessions   []Session
	// Warnings are the lines niwa sessions prints to standard error.
	Warnings []string

	doc sessionlist.Document
}

// ListedWorkspace is one registered workspace.
type ListedWorkspace struct {
	Root  string
	Names []string // the names registered for Root, without any niwa can't print
	// State is ok when the workspace was read, and otherwise says what
	// stopped it: root-missing, root-unreadable, mid-refresh,
	// not-a-workspace or sessions-unreadable.
	State string
}

// Session is one session a workspace has a record of. A string is empty, and
// a time zero, when niwa doesn't know it.
type Session struct {
	WorkspaceRoot string
	SessionID     string
	ShortID       string
	DispatchID    string
	Agent         string
	Name          string // the name the session was dispatched with
	CurrentName   string // the name its agent has for it now
	InstanceName  string
	InstancePath  string
	HasInstance   bool // InstancePath is on disk

	// Exists is yes, no, or unknown when niwa can't tell. For a Claude Code
	// session it says whether its job entry is still there. Codex never
	// removes a session's record, so for a Codex session it is no once
	// nothing has been written to the record for a day, which
	// NIWA_REAP_IDLE_GRACE can lengthen, and no process is writing to it.
	// A yes doesn't prove that a process runs.
	Exists  string
	Created time.Time

	DispatchRole string // none when the session was dispatched in no role
	SessionRole  string // pr-reviewer for a review niwa watch started, else none

	// Throwaway is true when niwa dispatch started the session under a name
	// that begins with throwaway_dont_approve_, so it exists only for a test.
	// It is false for every other session, a review niwa watch started
	// included.
	Throwaway bool

	// Held is true while the session is set aside until a person answers.
	// The three fields after it describe the hold. HoldUnreadable is true
	// when the record of holds can't be read: niwa can't say then that the
	// session isn't held, so Held is true and the other two are empty.
	Held           bool
	HoldReason     string
	HeldAt         time.Time
	HoldUnreadable bool

	// Mode is interactive or auto, and ModeSetBy who set it. ModeUnverified
	// is true when a change was recorded as a person's without a check of
	// who made it, and ModeUnreadable when the mode's record can't be read.
	Mode           string
	ModeSetBy      string
	ModeUnverified bool
	ModeUnreadable bool

	// Activity says when a person was last active in the session: at, with
	// LastActive set; none; or unknown, with ActivityReason saying why.
	Activity       string
	LastActive     time.Time
	ActivityReason string

	// WakeState is the state of niwa's wake of the session, empty when it
	// has none, and WakeReason says more about it.
	WakeState  string
	WakeReason string

	// The review a pr-reviewer session works on.
	ReviewRequest string
	ReviewURL     string
	ReviewHandle  string
	ReviewState   string
	ReviewNeed    string // what the review needs from a person
}

// ListSessions lists the sessions of every workspace niwa's registry binds,
// or of the one opts names. It reads the registry niwa's commands read for
// the same account and environment, and changes nothing.
//
// The error is an *Error. A registry that can't be read, or that doesn't
// parse, gives the reason niwa sessions --json gives. A Workspace that isn't
// registered, or that isn't an absolute path, gives workspace-unknown: it is
// never resolved against the working directory. A workspace that is
// registered and can't be read is no error; its State says what is wrong.
//
// Several goroutines may call it at once.
func ListSessions(ctx context.Context, opts SessionsOptions) (*SessionList, error) {
	var warnings bytes.Buffer
	doc, err := sessionlist.List(ctx, sessionlist.Options{Workspace: opts.Workspace, Warnings: &warnings})
	if err != nil {
		return nil, newError(err)
	}
	l := project(doc)
	for line := range strings.Lines(warnings.String()) {
		l.Warnings = append(l.Warnings, enginebase.Text(line))
	}
	return l, nil
}

// WriteJSON writes the listing as the JSON document niwa sessions --json
// prints. The document of a listing of every registered workspace equals the
// one the command prints when the same account runs it in the same
// environment. The document of a listing of one workspace is the command's
// without the other workspaces' entries and sessions, so it equals the
// command's only when no other workspace is registered.
//
// It writes the document as the command does, not the exported fields:
// changing a field doesn't change it. It holds members no field has.
//
// Several goroutines may call it at once on one SessionList, and read its
// fields meanwhile.
func (l *SessionList) WriteJSON(w io.Writer) error {
	return sessionlist.Encode(w, l.doc)
}

// project fills the exported fields from doc. A member it leaves out is on
// the documentOnly list in sessions_test.go, with the reason.
//
// A path or an id is copied as it is, since the caller uses it to find
// something. Any other text passes through enginebase.Text.
func project(doc sessionlist.Document) *SessionList {
	l := &SessionList{doc: doc}
	for _, w := range doc.Workspaces {
		e := ListedWorkspace{Root: w.Root, Names: slices.Clone(w.Names), State: w.State}
		for i := range e.Names {
			e.Names[i] = enginebase.Text(e.Names[i])
		}
		l.Workspaces = append(l.Workspaces, e)
	}
	for _, r := range doc.Sessions {
		l.Sessions = append(l.Sessions, projectSession(r))
	}
	return l
}

func projectSession(r sessionlist.Row) Session {
	s := Session{
		WorkspaceRoot: r.Session.WorkspaceRoot,
		SessionID:     r.Session.SessionID,
		ShortID:       r.Session.ShortID,
		DispatchID:    r.Session.DispatchID,
		Agent:         enginebase.Text(r.Session.Agent),
		Name:          enginebase.Text(r.Session.SessionName),
		CurrentName:   enginebase.Text(r.Session.CurrentName),
		InstanceName:  r.Session.InstanceName,
		InstancePath:  r.Session.InstancePath,
		HasInstance:   r.HasInstance,
		Exists:        r.Exists,
		Created:       timeOf(r.Created),
		DispatchRole:  r.DispatchRole,
		SessionRole:   r.SessionRole,
		Throwaway:     r.Throwaway,
	}
	if h := r.Session.HeldForPerson; h != nil {
		s.Held, s.HoldReason, s.HeldAt, s.HoldUnreadable = true, enginebase.Text(h.Reason), timeOf(h.SetAt), h.Unreadable
	}
	if m := r.Mode; m != nil {
		s.Mode, s.ModeSetBy, s.ModeUnverified, s.ModeUnreadable = m.Value, m.SetBy, m.Unverified, m.Unreadable
	}
	if a := r.Activity; a != nil {
		s.Activity, s.LastActive, s.ActivityReason = a.State, timeOf(a.At), a.Reason
	}
	if w := r.Wake; w != nil {
		s.WakeState, s.WakeReason = w.State, enginebase.Text(w.Reason)
	}
	if v := r.Review; v != nil {
		projectReview(&s, v)
	}
	return s
}

func projectReview(s *Session, v *clidoc.Review) {
	s.ReviewRequest = enginebase.Text(v.Request)
	s.ReviewURL = enginebase.Text(v.URL)
	s.ReviewHandle = v.Handle
	s.ReviewState = v.State
	s.ReviewNeed = enginebase.Text(v.Need)
}

// timeOf reads a document's time, which is RFC 3339 or absent.
func timeOf(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}
	}
	return t
}
