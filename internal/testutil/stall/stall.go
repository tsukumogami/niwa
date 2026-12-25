// Package stall lets a test with a time limit tell a step that takes too long
// from a machine that stalled while the step ran.
//
// A clock runs beside each attempt. An attempt that failed is repeated only
// when the clock's longest stall is long enough to explain the failure, so a
// step that is really late still fails, at once. The clock sees only that
// goroutines weren't run: a slow disk, or a slow child process, is no excuse.
package stall

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// attempts caps how often Retry runs an attempt.
const attempts = 5

// InTime runs attempt, which returns how long the measured step took, and
// fails the test when that is over limit. An attempt is repeated when the
// machine's longest stall accounts for the whole overrun, so it has to be able
// to run again, as Retry says.
func InTime(t testing.TB, limit time.Duration, attempt func() time.Duration) {
	t.Helper()
	Retry(t, func() (string, time.Duration) {
		took := attempt()
		if took <= limit {
			return "", 0
		}
		return fmt.Sprintf("took %s, want at most %s", took, limit), took - limit
	})
}

// Retry runs attempt until it returns no problem. With a problem it returns
// the shortest stall that could have caused it: when the machine stalled for
// at least that long the attempt is repeated, at most 5 times in all, and
// otherwise the test fails at once. A problem no stall can cause needs 0, and
// is never repeated.
//
// An attempt starts from the same state each time: it resets or makes anew
// whatever an earlier one changed. What it leaves behind for the test to read
// is the last attempt's.
//
// An attempt that calls t.Error or t.Fatal fails the test whatever the clock
// says, which is right for anything a stall can't cause.
func Retry(t testing.TB, attempt func() (problem string, needs time.Duration)) {
	t.Helper()
	retry(t, clock, attempt)
}

func retry(t testing.TB, clock func() func() time.Duration, attempt func() (string, time.Duration)) {
	t.Helper()
	var failed []string
	for range attempts {
		problem, needs, stalled := watched(clock, attempt)
		if problem == "" {
			return
		}
		failed = append(failed, fmt.Sprintf("%s (longest stall of the machine %s)", problem, stalled))
		if needs <= 0 || stalled < needs {
			break
		}
	}
	t.Fatalf("failed %d of %d attempts allowed: %s", len(failed), attempts, strings.Join(failed, "; "))
}

// watched runs attempt with a clock beside it, which it stops even when the
// attempt ends the test.
func watched(clock func() func() time.Duration, attempt func() (string, time.Duration)) (problem string, needs, stalled time.Duration) {
	stop := clock()
	defer func() { stalled = stop() }()
	problem, needs = attempt()
	return
}

// clock ticks until the returned function is called, which returns the longest
// a tick came late.
func clock() (stop func() time.Duration) {
	const tick = 5 * time.Millisecond
	quit, longest := make(chan struct{}), make(chan time.Duration, 1)
	started := make(chan struct{})
	go func() {
		var most time.Duration
		last := time.Now()
		close(started)
		for {
			time.Sleep(tick)
			now := time.Now()
			most = max(most, now.Sub(last)-tick)
			last = now
			select {
			case <-quit:
				longest <- most
				return
			default:
			}
		}
	}()
	<-started
	return func() time.Duration {
		close(quit)
		return <-longest
	}
}
