package niwa

import "time"

// ConfirmWithin is how long ConfirmHooks waits.
func ConfirmWithin() time.Duration { return confirmWithin }

// SetConfirmWithin replaces how long ConfirmHooks waits, and returns what puts
// it back.
func SetConfirmWithin(d time.Duration) (restore func()) {
	was := confirmWithin
	confirmWithin = d
	return func() { confirmWithin = was }
}

// SetClock replaces the clock an instance's wait is measured from, and returns
// what puts it back.
func SetClock(clock func() time.Time) (restore func()) {
	was := now
	now = clock
	return func() { now = was }
}
