package niwa

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/tsukumogami/niwa/internal/authcheck"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The values of Authority.State.
const (
	AuthorityBound          = "bound"           // the instance's own dispatched session; the grant applies
	AuthorityRecordUnusable = "record-unusable" // that session, but its record can't be used
	AuthorityNotDispatched  = "not-dispatched"  // any other session
)

// AuthorityOptions says what SessionAuthority answers besides the grant.
type AuthorityOptions struct {
	// Points are the decision points to answer, as niwa authority check's
	// --point values.
	Points []string
}

// Authority is what one session may settle in an instance.
//
// The session holds an authority only when State is AuthorityBound and Grant
// names it.
type Authority struct {
	State      string // AuthorityBound, AuthorityRecordUnusable or AuthorityNotDispatched
	Reason     string // why State isn't AuthorityBound
	DispatchID string // the dispatch the session is bound to
	Level      string // the authority level of a bound session
	Grant      []Grant
	Points     []PointAnswer // one for each point asked, in that order

	// PermissionMode is the agent permission mode the session was last
	// launched with, "none" when that launch passed no mode, and
	// PermissionModeSource where niwa read it: "launch-record", or
	// "unrecorded" when no usable launch record gives the mode.
	//
	// They describe the launch and grant nothing. A mode switched inside the
	// session isn't seen. Only a session whose State is AuthorityBound has
	// them. An empty PermissionMode means niwa doesn't know the mode, never that
	// nothing limits the session.
	PermissionMode       string
	PermissionModeSource string

	// UntoldChanges is how many changes made with niwa authority change the
	// session hasn't been told about: those whose notice niwa hasn't marked as
	// told. Nil means niwa doesn't know, never 0. It is nil when State isn't
	// AuthorityBound, and when the session's record is one a later niwa wrote,
	// its changes can't be read, or it marks more of them as told than it has.
	UntoldChanges *int

	doc authority.CheckDoc
}

// Grant is one authority a session holds.
type Grant struct {
	Authority    string   // such as merge-pr
	Sources      []string // where the session has it from
	Reason       string   // why it was granted, for a person to read
	ReasonSource string
	// Since is when the session got the authority, and zero when niwa doesn't
	// know. With SinceAtOrBefore it got it then or earlier.
	Since           time.Time
	SinceAtOrBefore bool
}

// PointAnswer says who settles one decision point.
type PointAnswer struct {
	Point   string
	Decider string // session, dispatcher or person
	// AuthorExclusion is true when whoever wrote the change can't settle the
	// point.
	AuthorExclusion bool
	Source          string // where the answer came from
	Refused         bool   // the workspace's gate refuses every operation under the point
	MayPassOn       bool   // the session may grant the authority to one it dispatches
}

// SessionAuthority answers what the session sessionID holds in the instance
// whose root is instancePath, an absolute path. It judges as niwa authority
// check does and writes nothing.
//
// The session id is the caller's word for which session it asks about; the
// answer doesn't prove who is asking. An id that niwa's caller key named is
// better evidence than one read from an agent's own session record, which any
// program under the same account can write. CallerStanding works out which
// session is calling, and its Evidence says which of the two named it.
//
// The answer depends on the calling process's environment as the command's
// does: HOME and XDG_CONFIG_HOME say where niwa's settings are, an agent's own
// variable, such as CLAUDE_CONFIG_DIR, where its session files are, and
// CLAUDE_PROJECT_DIR and NIWA_DISPATCH_MODE decide what a session that niwa
// didn't dispatch is told about the machine and its roles. With
// CLAUDE_PROJECT_DIR naming the instance's root, that answer also looks at the
// processes above this one. The records that tie a session resumed under a new
// id to its dispatch are looked for in the home directory the user database
// names, whatever HOME and the agent's variable say.
//
// The error is an *Error. A path that isn't an instance's root has the reason
// not-instance-root, and an id that isn't a lowercase UUID session-id-invalid.
// A point whose name the command refuses, and records the command can't answer
// from, have the reason failed; so does a refresh of the workspace's
// configuration during the call, after which the caller can ask again. While
// the configuration is aside before the call starts, no instance is found
// there, and the reason is not-instance-root. A session niwa has no record of
// is no error: its State is AuthorityNotDispatched.
//
// It sets no time limit of its own. Once ctx has ended the call returns ctx's
// error, though a single read of a file isn't cut short. Several goroutines
// may call it at once, for one session too.
func SessionAuthority(ctx context.Context, instancePath, sessionID string, opts AuthorityOptions) (*Authority, error) {
	if err := ctx.Err(); err != nil {
		return nil, newError(err)
	}
	found, err := workspace.InstanceRoot(instancePath)
	if err != nil {
		return nil, newError(err)
	}
	if !workspace.ValidSessionID(sessionID) {
		return nil, newError(enginebase.Refuse(clidoc.ReasonSessionIDInvalid, "the session id %s isn't a lowercase UUID", strconv.Quote(sessionID)))
	}
	for _, p := range opts.Points {
		if !authority.ValidPoint(p) {
			return nil, newError(fmt.Errorf("invalid point %s; a point name matches %s", strconv.Quote(p), authority.NamePatternText))
		}
	}
	configDir := filepath.Join(found.WorkspaceRoot, config.ConfigDir)
	before, err := os.Stat(configDir)
	if err != nil {
		return nil, newError(err)
	}
	doc, err := authcheck.Check(ctx, sessionID, found, slices.Clone(opts.Points), config.DiscoverReadOnly)
	if err != nil {
		return nil, newError(err)
	}
	// A refresh replaces the directory that holds the configuration, the
	// overlay's record and the session mappings. Read across one, a file that
	// is missing for a moment reads as nothing recorded, and an overlay that
	// narrows the authority would be left out, so there is no answer. A
	// directory moved aside and put back during the call isn't seen, nor is a
	// refresh of the overlay's own copy; niwa authority check sees neither.
	if after, err := os.Stat(configDir); err != nil || !os.SameFile(before, after) {
		return nil, newError(fmt.Errorf("the configuration of the workspace %s was refreshed during the call", found.WorkspaceRoot))
	}
	return projectAuthority(doc), nil
}

// WriteJSON writes the answer as the JSON document niwa authority check --json
// prints for the session, the instance and the points, in the same
// environment. It writes the document as the command does, not the exported
// fields: changing a field doesn't change it. It holds members no field has.
//
// Several goroutines may call it at once on one Authority, and read its fields
// meanwhile.
func (a *Authority) WriteJSON(w io.Writer) error {
	b, err := a.doc.MarshalJSON()
	if err != nil {
		return err
	}
	_, err = w.Write(append(b, '\n'))
	return err
}

// projectAuthority fills the exported fields from doc. A member it leaves out
// is on the authorityOnlyInDocument list in authority_test.go, with the reason.
// What can hold text from a file goes through enginebase.Text. The rest is
// niwa's own words, a mode or level it knows, or an id or point it has checked.
func projectAuthority(doc authority.CheckDoc) *Authority {
	a := &Authority{
		State:                string(doc.State),
		Reason:               doc.Reason,
		DispatchID:           doc.DispatchID,
		Level:                doc.Level,
		PermissionMode:       doc.PermissionMode,
		PermissionModeSource: doc.PermissionModeSource,
		doc:                  doc,
	}
	if doc.UntoldChanges != nil {
		// A copy: setting the field doesn't change what WriteJSON writes.
		n := *doc.UntoldChanges
		a.UntoldChanges = &n
	}
	for _, g := range doc.Grant {
		sources := make([]string, len(g.Sources))
		for i, s := range g.Sources {
			sources[i] = enginebase.Text(s)
		}
		a.Grant = append(a.Grant, Grant{
			Authority:       enginebase.Text(g.Authority),
			Sources:         sources,
			Reason:          enginebase.Text(g.Reason),
			ReasonSource:    enginebase.Text(g.ReasonSource),
			Since:           timeOf(g.Since),
			SinceAtOrBefore: g.SinceAtOrBefore,
		})
	}
	for _, p := range doc.Points {
		a.Points = append(a.Points, PointAnswer{
			Point:           p.Point,
			Decider:         p.Decider,
			AuthorExclusion: p.AuthorExclusion != "off",
			Source:          enginebase.Text(p.Source),
			Refused:         p.Refused,
			MayPassOn:       p.MayPassOn,
		})
	}
	return a
}
