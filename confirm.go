package niwa

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/launchreg"
)

// composed is what a compose call keeps in the Launch it returns, for
// ConfirmHooks. It's how that call knows a launch from one put together by
// hand, or read back from a file.
type composed struct {
	root, dir          string
	sessionID, startID string
	// asked is set by the first ConfirmHooks. Copies of a Launch share it.
	asked atomic.Bool
}

// confirmEvery is how often ConfirmHooks looks for the marks.
const confirmEvery = 50 * time.Millisecond

// confirmWithin is how long it waits for them. Only tests change it.
var confirmWithin = 30 * time.Second

// ConfirmHooks returns nil once niwa's start hooks have run in the process
// started from l. There are two, one in the settings of the folder the session
// starts in and one in the launch's settings file, and it waits for both, up to
// 30 seconds or until ctx ends.
//
// Call it after every start and before sending the process anything. On an
// error, end the process: the session would run without niwa's guards. A
// program that stopped between starting a session and confirming it ends that
// process too, and composes again.
//
// A launch is for one start and gets one answer, whatever that is, a call cut
// off by ctx included: a second call for it gives an error, since the marks of
// its first start would confirm a second one whose hooks never ran. End every
// process started from it before composing again. Two processes started from it
// before the one call can't be told apart: the marks of either confirm it. Once
// EndHold ended the session's hold, no launch of it is confirmed.
//
// It doesn't show that each guard works, or that hooks stay on.
//
// The reasons of its error are hooks-not-confirmed and failed.
func ConfirmHooks(ctx context.Context, l *Launch) error {
	if err := confirmHooks(ctx, l); err != nil {
		return newError(err)
	}
	return nil
}

func confirmHooks(ctx context.Context, l *Launch) error {
	if l == nil || l.made == nil {
		return errors.New("the launch isn't one ComposeLaunch or ComposeResume returned in this process")
	}
	m := l.made
	if m.asked.Swap(true) {
		return errors.New("this launch was confirmed or refused before, and it's for one start only. End every process started from it, then compose again")
	}
	limit := time.NewTimer(confirmWithin)
	defer limit.Stop()
	again := time.NewTicker(confirmEvery)
	defer again.Stop()
	for last := false; ; {
		missing, err := launchreg.MissingMarks(m.root, m.sessionID, m.startID)
		if err != nil {
			return err
		}
		if len(missing) == 0 {
			return nil
		}
		if last {
			return notConfirmed(m, missing)
		}
		// The marks are looked for once more after the wait ends, however it
		// ends.
		select {
		case <-ctx.Done():
			last = true
		case <-limit.C:
			last = true
		case <-again.C:
		}
	}
}

// notConfirmed says which start hooks didn't run.
func notConfirmed(m *composed, missing []launchreg.Place) error {
	which := ""
	for _, p := range missing {
		if which != "" {
			which += ", and "
		}
		switch p {
		case launchreg.PlaceFolder:
			which += "the one in the settings of the folder it starts in, " + m.dir
		case launchreg.PlaceLaunch:
			which += "the one in the launch's settings file"
		}
	}
	return enginebase.Refuse(clidoc.ReasonHooksNotConfirmed,
		"no sign that niwa's start hooks ran in this start of session %s: missing is %s. End its process. Claude Code may have hooks turned off, or the first niwa on the PATH may be another one", m.sessionID, which)
}
