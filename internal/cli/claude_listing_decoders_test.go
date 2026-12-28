package cli

import (
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/observe/runner"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// TestClaudeListingDecodersAgree holds niwa's two readers of `claude agents
// --json --all` output, destroy's removalpass.DecodeClaudeRows and the session watcher's
// runner.DecodeListing, to one reading (#599). Both go through
// runner.DecodeObjects, and this test is what notices if either stops doing
// so or reads a shared field differently.
//
// Over the fields both read (id, sessionId, pid, status) they must accept
// and refuse the same listings, and on a listing both accept they must read
// the same values, except where the watcher deliberately drops one: a value
// it won't keep reads "" in its row and marks the row Unusable, while
// destroy keeps the value and checks it before use. The fields only one of
// them reads are listed in oneSided below, each with what the other does.
func TestClaudeListingDecodersAgree(t *testing.T) {
	long := strings.Repeat("x", 200)
	shared := []string{
		``, `null`, `{}`, `"[]"`, `[] []`, `[]x`, `[`,
		`[]`, " [] \n",
		`[null]`, `[1]`, `["x"]`, `[[1]]`,
		`[{"id":"a","sessionId":"a-1"}]`,
		`[{"id":"a","sessionId":"a-1","pid":4242,"status":"busy"}]`,
		`[{"id":"a","sessionId":"a-1","pid":null,"status":null}]`,
		`[{"id":1}]`, `[{"sessionId":true}]`, `[{"pid":"x"}]`, `[{"pid":1.5}]`, `[{"pid":1e3}]`,
		`[{"pid":99999999999999999999999}]`, `[{"status":1}]`, `[{"status":{}}]`,
		`[{"ID":"x","PID":3,"Status":"busy","id":"c","sessionId":"c-1"}]`,
		`[{"Id":"x","SessionId":"y","Pid":3}]`,
		`[{"id":"../a","sessionId":"a-1"},{"id":"b","sessionId":"b-1","pid":7,"status":"idle"}]`,
		`[{"id":"a","sessionId":"../../a"},{"id":"b","sessionId":"b-1"}]`,
		`[{"id":"` + long + `","sessionId":"a-1","status":"` + long + `"}]`,
		`[{"id":"a","sessionId":"a-1","kind":"background","nested":{"x":[1]}}]`,
	}
	for _, in := range shared {
		destroy, derr := removalpass.DecodeClaudeRows([]byte(in))
		watcher, werr := runner.DecodeListing([]byte(in))
		if (derr == nil) != (werr == nil) {
			t.Errorf("%q: destroy's decoder err = %v, the watcher's err = %v", in, derr, werr)
			continue
		}
		if derr != nil {
			continue
		}
		if len(destroy) != len(watcher.Rows) {
			t.Errorf("%q: destroy read %d rows, the watcher %d", in, len(destroy), len(watcher.Rows))
			continue
		}
		for i, d := range destroy {
			w := watcher.Rows[i]
			if d.PID != w.PID {
				t.Errorf("%q row %d: pid %d against %d", in, i, d.PID, w.PID)
			}
			for _, f := range []struct{ name, d, w string }{{"id", d.ID, w.ID}, {"sessionId", d.SessionID, w.SessionID}, {"status", d.Status, w.Status}} {
				if f.d != f.w && !(w.Unusable && f.w == "") {
					t.Errorf("%q row %d: %s %q against %q", in, i, f.name, f.d, f.w)
				}
			}
		}
	}

	// The fields only one decoder reads. Each case is a listing one accepts
	// and the other refuses for a field of the wrong type, which the other
	// doesn't read at all.
	oneSided := []struct {
		in             string
		destroyRefuses bool
	}{
		{`[{"id":"a","cwd":1}]`, true},          // cwd: destroy needs it, the watcher drops a bad one
		{`[{"id":"a","state":true}]`, false},    // state: the watcher reads it, destroy doesn't
		{`[{"id":"a","waitingFor":{}}]`, false}, // waitingFor: destroy takes a bad one as a word niwa doesn't know
	}
	for _, c := range oneSided {
		_, derr := removalpass.DecodeClaudeRows([]byte(c.in))
		_, werr := runner.DecodeListing([]byte(c.in))
		if (derr != nil) != c.destroyRefuses || (werr != nil) == c.destroyRefuses {
			t.Errorf("%q: destroy's err = %v, the watcher's err = %v; the documented difference no longer holds", c.in, derr, werr)
		}
	}
}
