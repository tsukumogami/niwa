package cli

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/testutil/claudestub"
)

// TestRetaskLeavesACopyUnderTheWorkersShortID rebuilds niwa#728's case: the
// wake starts a copy, and Claude Code lists it under the worker's own short id
// with a new session id. A stop or a removal by that short id would reach the
// worker's job entry, so the clean-up runs neither, whatever state the worker
// was in, and the refusal doesn't tell a person to remove it by that id.
func TestRetaskLeavesACopyUnderTheWorkersShortID(t *testing.T) {
	const copySID = "c0de0001-0001-4001-8001-000000000001"
	stoppedJob := func(_ *retaskFixture, s *retaskSetup) {
		s.Session.Alive, s.Session.Status = false, ""
	}
	for _, c := range []struct {
		name  string
		mod   func(*retaskFixture, *retaskSetup)
		stops int
	}{
		{name: "a stopped worker", mod: stoppedJob},
		{name: "a live idle worker", stops: 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			rf := newRetaskFixture(t, c.mod)
			// verify waits its whole bound before it calls this a copy.
			shortenRetaskBounds(t, 5*time.Second, 300*time.Millisecond)
			setKnob(t, rf, "ALWAYS_COPY", "1")
			setKnob(t, rf, "COPY_SHORT", "same")
			_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
			msg := assertRefusal(t, err, resumeTestInstance, retaskCopyLeft)

			calls := rf.stubCalls(t)
			stops, rms, wakes := actionCount(calls)
			if stops != c.stops || rms != 0 || wakes != 1 {
				t.Errorf("stub log holds %d stop, %d rm and %d wake calls, want %d, 0 and 1:\n%s", stops, rms, wakes, c.stops, claudestub.Quote(calls))
			}
			wake := slices.IndexFunc(calls, func(c []string) bool { return claudestub.HasPrefix(c, "--bg") })
			if n := claudestub.Count(calls[wake:], "stop"); n != 0 {
				t.Errorf("%d stops ran after the wake, by the worker's own short id:\n%s", n, claudestub.Quote(calls))
			}
			if got, _ := rf.stub.JobEntries(); !slices.Equal(got, []string{retaskTestShort}) {
				t.Errorf("job entries %q, want %s still there", got, retaskTestShort)
			}
			if got, _ := rf.stub.SessionID(retaskTestShort); got != copySID {
				t.Fatalf("short id %s names session %s; the stub didn't rebuild the case", retaskTestShort, got)
			}
			for _, w := range []string{copySID, "the worker's own short id " + retaskTestShort} {
				if !strings.Contains(msg, w) {
					t.Errorf("refusal lacks %q: %s", w, msg)
				}
			}
			for _, w := range []string{"\nshort id " + retaskTestShort, "stays resumable", "wakes it in place"} {
				if strings.Contains(msg, w) {
					t.Errorf("refusal says %q: %s", w, msg)
				}
			}

			// What the refusal says of the next retask holds.
			rf.resetLog(t)
			_, _, err = rf.run(t, resumeTestInstance, retaskTestPrompt)
			assertRefusal(t, err, resumeTestInstance, retaskStateUnknown)
			rf.assertNoAction(t)
		})
	}
}
