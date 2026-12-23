package shellops

import (
	"strings"
	"testing"
	"time"
)

// TestLongAndListIsFast pins that a long list of commands joined by && is
// walked in time that grows with its length, not its square: the walker
// decides once per list which moves cd - and popd may follow back through.
//
// It compares the CPU time of a list with that of one a quarter as long,
// not either with a fixed limit, so neither a slow host nor the race
// detector trips it. When each && costs the same the long list takes about
// 2 to 3 times the CPU; deciding again at every && takes it to 11 or more.
func TestLongAndListIsFast(t *testing.T) {
	const n = 8000
	for _, tail := range []string{
		"cd /tmp && cd - && echo x > notes.txt",
		"cd /tmp && popd && echo x > notes.txt",
		"true || cd /tmp && cd - && echo x > notes.txt",
	} {
		short, long := strings.Repeat(":&&", n/4)+tail, strings.Repeat(":&&", n)+tail
		bestShort, bestLong := time.Hour, time.Hour
		var r Result
		for k := 0; k < 3; k++ {
			_, cpu, _ := classifyCost(t, short, testOpts())
			bestShort = min(bestShort, cpu)
			r, cpu, _ = classifyCost(t, long, testOpts())
			bestLong = min(bestLong, cpu)
		}
		ratio := float64(bestLong) / float64(bestShort)
		t.Logf("%q: %v CPU after %d && joins, %v after %d, %.1f times", tail, bestShort, n/4, bestLong, n, ratio)
		if ratio > 8 {
			t.Errorf("%d && joins then %q took %.1f times the CPU of %d (%v to %v), want at most 8", n, tail, ratio, n/4, bestShort, bestLong)
		}
		// The write is recorded, or the walk stops at a limit and the line
		// is unresolved; either is an answer the gate can act on.
		if len(r.Writes) == 0 && !r.Unresolved() {
			t.Errorf("%q: no write target and nothing unresolved (%+v)", tail, r.Operations)
		}
	}
}
