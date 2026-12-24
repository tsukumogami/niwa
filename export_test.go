package niwa

import "time"

// SetClock replaces the clock an instance's wait is measured from, and returns
// what puts it back.
func SetClock(clock func() time.Time) (restore func()) {
	was := now
	now = clock
	return func() { now = was }
}
