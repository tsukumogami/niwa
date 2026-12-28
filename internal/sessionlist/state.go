package sessionlist

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removal"
)

// DefaultReapIdleGrace bounds how long a session an agent will never delete may
// sit untouched before the instance provisioned for it is reclaimed.
//
// It is not a TTL on an instance, and it is unrelated to
// removalpass.DispatchBackstopTTL, which bounds an in-flight dispatch -- seconds to tens of
// seconds of clone and capture. This bounds a person: how long after last
// working in a session they might reasonably come back to it. A day is chosen to cover
// stopping for the night, because the cost of guessing short is real. Resuming
// a session in practice means working in the instance it ran in, so reclaiming
// that instance is what ends practical resumability, and there is no undo.
//
// It applies only to an agent declaring LivenessRecordActivity. An agent whose
// records disappear when a session is deleted has an exact signal and needs no
// grace period, and one that offers neither is spared rather than timed.
const DefaultReapIdleGrace = 24 * time.Hour

// ReapIdleGraceFloor is the shortest idle grace NIWA_REAP_IDLE_GRACE can set.
// It is the default itself: the variable can lengthen the window but never
// shorten it, because the session being judged can set its own environment and
// a shorter grace would let it hasten another session's removal. Only tests
// lower it, to watch the rule act without waiting a day.
var ReapIdleGraceFloor = DefaultReapIdleGrace

// GraceWarning takes the below-floor warning: the caller's writer, and
// whether the line went there already, since one caller reads the grace once
// for each instance it judges. Its zero value drops the warning.
type GraceWarning struct {
	// Out is where the line goes; nil drops it.
	Out io.Writer

	once sync.Once
}

// idleGraceGivenMax caps how much of the given NIWA_REAP_IDLE_GRACE value the
// below-floor warning prints. A value that parses as a duration is short.
const idleGraceGivenMax = 64

// ReapIdleGrace resolves the grace period, honoring NIWA_REAP_IDLE_GRACE.
//
// The override exists because the default is a judgment about how people work
// rather than a fact about an agent. A value that will not parse, or is not
// positive, is ignored in favor of the default: a typo here would otherwise
// silently shorten the window before instances are destroyed, which is the one
// direction a misreading must never go. For the same reason a positive value
// below ReapIdleGraceFloor is raised to the floor, with one warning line on
// warn so whoever set it sees it wasn't used. A nil warn drops the line, as a
// zero GraceWarning does.
func ReapIdleGrace(warn *GraceWarning) time.Duration {
	env := strings.TrimSpace(os.Getenv("NIWA_REAP_IDLE_GRACE"))
	if env == "" {
		return DefaultReapIdleGrace
	}
	d, err := time.ParseDuration(env)
	if err != nil || d <= 0 {
		return DefaultReapIdleGrace
	}
	if floor := ReapIdleGraceFloor; d < floor {
		if warn == nil {
			return floor
		}
		warn.once.Do(func() {
			if warn.Out == nil {
				return
			}
			// The given value came from the environment, which the session
			// being judged can set, so it is scrubbed before it is printed.
			fmt.Fprintf(warn.Out, "niwa: warning: NIWA_REAP_IDLE_GRACE=%s is below the %s floor; using %s\n",
				removal.ScrubEvidence(env, idleGraceGivenMax), floor, floor)
		})
		return floor
	}
	return d
}

// Verdict is what the sweep concluded about the session behind a
// mapping. Three answers, and the third is not a shade of the second: an
// instance whose session is gone is reclaimed, and one whose session cannot be
// read is left alone.
// It is removal.SessionVerdict, the verdict the removal rule's liveness
// reading gives.
type Verdict = removal.SessionVerdict

const (
	// IsLive means the session is still there -- running, between
	// turns, or waiting to be come back to.
	IsLive = removal.SessionLive

	// IsGone means the session has been proven finished with.
	IsGone = removal.SessionGone

	// IsUnreadable means no conclusion was reached.
	IsUnreadable = removal.SessionUnreadable
)

// State decides which of the three a mapping is in, by asking the
// launching agent's own declaration what proves a session is still there.
//
// The rule is the declaration's, not this function's, and that is the whole
// shape: a second agent arrives answered by whichever kind it declares, and an
// agent declaring a kind this build does not know is unreadable rather than
// silently reclaimed. Three shapes never get as far as a kind at all -- a
// mapping written by something this build does not recognize, an agent niwa
// launches no worker for and so keeps no records of, and an agent that declares
// no readable signal -- and all three mean the same thing here.
//
// The decision is removal.SessionState, which the removal rule's liveness
// reading makes; this resolves its environment the way the sweep always has,
// a grace period below its floor warned of on warn.
func State(recorded, sessionID, jobsDir, instancePath string, now time.Time, warn *GraceWarning) (Verdict, string) {
	return removal.SessionState(LivenessEnv(jobsDir, now, warn), recorded, sessionID, instancePath)
}

// LivenessEnv is the liveness reading's environment as this package resolves
// it: the given jobs directory, enginebase.HomeDir and os.Getenv read now, and the
// reap's grace period, warn taking its warning.
func LivenessEnv(jobsDir string, now time.Time, warn *GraceWarning) removal.LivenessEnv {
	return removal.LivenessEnv{
		JobsDir:   jobsDir,
		Home:      enginebase.HomeDir(),
		LookupEnv: os.Getenv,
		IdleGrace: ReapIdleGrace(warn),
		Now:       now,
	}
}
