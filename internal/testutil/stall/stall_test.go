package stall

import (
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"
)

// recorder stands in for the test Retry would fail.
type recorder struct {
	testing.TB
	fatal string
}

func (r *recorder) Helper() {}

func (r *recorder) Fatalf(format string, args ...any) {
	r.fatal = fmt.Sprintf(format, args...)
	runtime.Goexit()
}

// TestRetry checks which failed attempts are repeated: only those the longest
// stall beside them can explain, and never more than attempts in all.
func TestRetry(t *testing.T) {
	cases := []struct {
		name     string
		problems int             // how many attempts fail before one passes
		needs    time.Duration   // the stall that would explain a failure
		stalls   []time.Duration // the stall beside each attempt, the last one repeated
		runs     int
		fails    bool
	}{
		{"passes", 0, time.Second, []time.Duration{0}, 1, false},
		{"passes in spite of a stall", 0, time.Second, []time.Duration{time.Minute}, 1, false},
		{"no stall", 1, time.Second, []time.Duration{0}, 1, true},
		{"a stall too short to explain it", 1, time.Second, []time.Duration{time.Second - 1}, 1, true},
		{"a stall that just explains it", 1, time.Second, []time.Duration{time.Second}, 2, false},
		{"late again without a stall", 2, time.Second, []time.Duration{time.Second, 0}, 2, true},
		{"passes on the last attempt", attempts - 1, time.Second, []time.Duration{time.Second}, attempts, false},
		{"nothing a stall can cause", 1, 0, []time.Duration{time.Minute}, 1, true},
		{"stalls every time", attempts, time.Second, []time.Duration{time.Second}, attempts, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runs, stopped := 0, 0
			clock := func() func() time.Duration {
				stalled := tc.stalls[min(runs, len(tc.stalls)-1)]
				return func() time.Duration { stopped++; return stalled }
			}
			rec := &recorder{TB: t}
			done := make(chan struct{})
			go func() {
				defer close(done)
				retry(rec, clock, func() (string, time.Duration) {
					runs++
					if runs <= tc.problems {
						return "late", tc.needs
					}
					return "", 0
				})
			}()
			<-done
			if runs != tc.runs || stopped != runs {
				t.Errorf("attempts = %d (clocks stopped %d), want %d", runs, stopped, tc.runs)
			}
			if (rec.fatal != "") != tc.fails {
				t.Errorf("failure = %q, want one: %v", rec.fatal, tc.fails)
			}
			if tc.fails && strings.Count(rec.fatal, "late") != runs {
				t.Errorf("failure = %q, want each of the %d attempts named", rec.fatal, runs)
			}
		})
	}
}

// TestInTimeFailsAStepOverItsLimit checks, with the real clock, that a step
// over its limit fails. The step sleeps, so the machine isn't stalled.
func TestInTimeFailsAStepOverItsLimit(t *testing.T) {
	rec := &recorder{TB: t}
	done := make(chan struct{})
	go func() {
		defer close(done)
		InTime(rec, 20*time.Millisecond, func() time.Duration {
			start := time.Now()
			time.Sleep(200 * time.Millisecond)
			return time.Since(start)
		})
	}()
	<-done
	if !strings.Contains(rec.fatal, "want at most 20ms") {
		t.Errorf("failure = %q, want one naming the 20ms limit", rec.fatal)
	}
}
