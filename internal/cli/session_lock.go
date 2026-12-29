package cli

import (
	"errors"

	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// sessionLocks are the locks a wake holds on the ids its session goes by, from
// before it asks about a hold until it is over. A registration of one of those
// ids holds the same lock, so of the two the second is refused.
type sessionLocks struct {
	holder string // the line the lock files get
	held   map[string]func()
}

// take takes the lock on id, unless this wake has it already. It doesn't wait.
func (l *sessionLocks) take(id string) error {
	if _, ok := l.held[id]; ok {
		return nil
	}
	release, err := instancelock.TakeSession(id, l.holder)
	if err != nil {
		return err
	}
	if l.held == nil {
		l.held = map[string]func(){}
	}
	l.held[id] = release
	return nil
}

func (l *sessionLocks) release() {
	for _, release := range l.held {
		release()
	}
	l.held = nil
}

// refuseStart takes the locks on sessionID, the recorded id, and on the id the
// session runs under, and is then refuseHeldStart for the two. Every wake asks
// it before it stops, writes or starts anything. A lock that is taken refuses
// with concurrency, and records that don't say which id the session runs under
// with state-unknown. held says whether the refusal is for a taken lock.
func (l *sessionLocks) refuseStart(verb, target, root, instancePath, dispatchID, sessionID string) (held bool, err error) {
	running, err := removalpass.WakeRunningID(sessionID, instancePath, root)
	if err != nil {
		return false, workerRefuse(verb, target, retaskStateUnknown, "%v; nothing was stopped or started", err)
	}
	for _, id := range []string{sessionID, running} {
		if err := l.take(id); err != nil {
			return true, workerRefuse(verb, target, retaskConcurrency, "%s; nothing was stopped or started; try again once that is done", instancelock.SessionReason(id, err))
		}
	}
	return false, refuseHeldStart(verb, target, root, instancePath, dispatchID, sessionID, running)
}

// refuseNewID takes the lock on id, which a resume has just learned its session
// runs under, and asks about a hold on it. An error means a program is
// registering the id or holds it, and the resume then leaves the id's records
// alone.
func (l *sessionLocks) refuseNewID(target, root, instancePath, id string) error {
	if err := l.take(id); err != nil {
		return errors.New(instancelock.SessionReason(id, err))
	}
	return refuseWorkerHold(verbResume, target, root, instancePath, id, "")
}
