package sessionlist

import (
	"errors"
	"io/fs"
	"os"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/wake"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// ModeNotRecordedReason is the reason a session whose launch record holds no
// dispatch mode reads as interactive.
const ModeNotRecordedReason = "mode not recorded at dispatch"

// LaunchModeFact is the mode a session reads before anyone changes it: the
// dispatch mode its launch record holds, set by dispatch when the record was
// written and attributed to dispatch's caller when the record says who that
// was, or interactive, not recorded, when there is no record or it holds no
// mode niwa knows.
func LaunchModeFact(rec *workspace.LaunchRecord) clidoc.ModeFact {
	if rec != nil && (rec.DispatchMode == config.DispatchModeInteractive || rec.DispatchMode == config.DispatchModeAuto) {
		f := clidoc.ModeFact{Value: rec.DispatchMode, SetBy: clidoc.ModeSetByDispatch, Attribution: rec.Attribution}
		if !rec.WrittenAt.IsZero() {
			f.SetAt = rec.WrittenAt.UTC().Format(time.RFC3339)
		}
		return f
	}
	return clidoc.ModeFact{
		Value:  config.DispatchModeInteractive,
		SetBy:  clidoc.ModeSetByNotRecorded,
		Reason: ModeNotRecordedReason,
	}
}

// StateModeFact is the mode fact a session-state record holds. A person's
// change recorded without an attribution reads as a person's, unverified.
func StateModeFact(m *workspace.ModeFact) clidoc.ModeFact {
	return clidoc.ModeFact{
		Value:       m.Value,
		SetBy:       m.SetBy,
		Via:         m.Via,
		SetAt:       m.SetAt.UTC().Format(time.RFC3339),
		Attribution: m.Attribution,
		Unverified:  m.Unverified(),
	}
}

// ModeFact reads c's current mode: the session-state record's when it
// holds one, the launch record's when there is no record or it holds no mode,
// and unreadable when the record is there but fails its strict read.
func ModeFact(root string, c Candidate) clidoc.ModeFact {
	st, err := workspace.ReadSessionState(root, c.SessionID)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return LaunchModeFact(c.Launch)
	case err != nil:
		return clidoc.ModeFact{Unreadable: true}
	case st.Mode == nil:
		return LaunchModeFact(c.Launch)
	}
	return StateModeFact(st.Mode)
}

// WorkspaceModeCommand reports whether the workspace at root configures a
// mode command. A configuration that can't be read configures none, as the
// gate reads it.
func WorkspaceModeCommand(root string) bool {
	cfg, err := LoadWorkspaceConfig(root)
	return err == nil && cfg.Session.Answers.Mode.Configured()
}

// ModeAnswered is the last answer the workspace's mode command gave about
// sessionID, the id niwa's records name, as the observer kept it under home:
// nil when configured is false (the workspace has no mode command) or no
// answer is kept.
func ModeAnswered(home string, configured bool, sessionID string) *clidoc.ModeAnswered {
	return NewModeAnswers(home, configured).For(sessionID)
}

// ModeAnswers is ModeAnswered for a caller that asks about many sessions. The
// observer keeps what it knows of a session under the id it runs under, and
// only its markers tie that id to the one niwa's records name. They are read
// at most once, and only when a session has no answer under its own id.
type ModeAnswers struct {
	home       string
	configured bool
	// running gives the ids the observer watches a recorded id's session
	// under; nil until the markers are read.
	running map[string][]string
}

// NewModeAnswers is the answers the observer kept under home, none when
// configured is false.
func NewModeAnswers(home string, configured bool) *ModeAnswers {
	return &ModeAnswers{home: home, configured: configured}
}

// For is the last answer about sessionID, or nil. Two markers that name it
// say nothing about which is its session's, so they give no answer.
func (a *ModeAnswers) For(sessionID string) *clidoc.ModeAnswered {
	if !a.configured {
		return nil
	}
	st, err := observe.ReadUnstickState(a.home, sessionID)
	if err == nil && st.ModeAnswer == nil {
		if ids := a.runningIDs(sessionID); len(ids) == 1 && ids[0] != sessionID {
			st, err = observe.ReadUnstickState(a.home, ids[0])
		}
	}
	if err != nil || st.ModeAnswer == nil {
		return nil
	}
	n := st.ModeAnswer
	return &clidoc.ModeAnswered{
		Answer: n.Answer, Basis: n.Basis, Holder: n.Holder, Source: n.Command,
		At: n.At.UTC().Format(time.RFC3339), CantTell: string(n.CantTell), Detail: n.Detail,
	}
}

// runningIDs is the ids the observer's markers have sessionID's session
// running under.
func (a *ModeAnswers) runningIDs(sessionID string) []string {
	if a.running == nil {
		a.running = map[string][]string{}
		markers, _ := observe.ReadMarkers(hostdir.ObserverWatchedDir(a.home))
		for _, m := range markers {
			a.running[m.Recorded()] = append(a.running[m.Recorded()], m.SessionID)
		}
	}
	return a.running[sessionID]
}

// Hold reads the hold of sessionID under root for display, with who
// set it when the hold records that. It returns nil when the session has no
// hold. A hold record that is there but can't be
// read comes back marked unreadable with no reason or time, since a record
// that fails its checks isn't shown.
func Hold(root, sessionID string) *clidoc.HeldForPerson {
	if root == "" || !enginebase.ValidSessionID(sessionID) {
		return nil
	}
	hold, err := ReadHoldFunc(root, sessionID)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if errors.Is(err, workspace.ErrLaunchStoreRefused) {
			// Nothing is known of a record there, only of the directory.
			return &clidoc.HeldForPerson{Unreadable: true, Refused: err.Error()}
		}
		return &clidoc.HeldForPerson{Unreadable: true}
	}
	out := &clidoc.HeldForPerson{SetAt: hold.SetAt.UTC().Format(time.RFC3339), Attribution: hold.Attribution}
	if reason, ok := clidoc.Clean(hold.Reason); ok {
		out.Reason = reason
	} else {
		out.Unreadable = true
		out.SetAt = ""
		out.Attribution = nil
	}
	return out
}

// ReadHoldFunc reads a session's hold; a seam so a test can make the read
// fail.
var ReadHoldFunc = workspace.ReadHold

// WakeFact is the wake object a listing row shows for a dispatched
// session: nil when it has no wake record, state unknown when the record
// can't be read. The read takes no lock: a record is replaced whole by a
// rename, so it is the old one or the new one.
func WakeFact(home, sessionID string) *clidoc.WakeFact {
	if home == "" {
		return &clidoc.WakeFact{State: clidoc.WakeStateUnknown}
	}
	r, err := wake.ReadRecord(home, sessionID)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil
	case err != nil:
		return &clidoc.WakeFact{State: clidoc.WakeStateUnknown}
	}
	f := &clidoc.WakeFact{State: r.State, Reason: r.Reason, WaitID: r.WaitID}
	if t := r.Since(); t != nil {
		f.Since = t.UTC().Format(time.RFC3339)
	}
	return f
}
