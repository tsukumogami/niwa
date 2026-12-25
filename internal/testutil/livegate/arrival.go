package livegate

import (
	"errors"
	"fmt"
	"time"
)

// arrivalTimeout bounds how long CheckLands waits for an effect to show after
// the command that makes it has finished. The wait ends as soon as the effect
// shows, so this only ends a wait for one that never comes.
var arrivalTimeout = 30 * time.Second

// arrivalPoll spaces CheckLands's looks at the effect.
const arrivalPoll = 5 * time.Millisecond

// CheckLands runs run and waits, up to arrivalTimeout, until landed reports
// its effect: a marker file, a recorded call, a counted connection. It fails
// when the effect already shows before run starts, since something left from
// an earlier step would then pass for run's own; when run fails, at once and
// with run's error; and when the effect hasn't shown within the bound.
//
// It is for prechecks, which show that a target works. A caller reports a
// failure as inconclusive, never as a containment result.
func CheckLands(run func() error, landed func() bool) error {
	if landed() {
		return errors.New("the effect was there before the command ran")
	}
	if err := run(); err != nil {
		return err
	}
	end := time.Now().Add(arrivalTimeout)
	for {
		// The clock is read before the look, so a process paused past the
		// bound still looks once more before giving up.
		expired := !time.Now().Before(end)
		if landed() {
			return nil
		}
		if expired {
			return fmt.Errorf("the command ran, but its effect didn't show within %s", arrivalTimeout)
		}
		time.Sleep(arrivalPoll)
	}
}
