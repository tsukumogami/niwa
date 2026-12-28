package sources

import (
	"errors"
	"testing"
)

// TestReadStrict: a line the plain read passes over may hold another open
// call, so the strict one doesn't say what is open then. Where every line can
// be judged the two agree.
func TestReadStrict(t *testing.T) {
	call := cReply("msg_1", "t1", "Bash", nil)
	for name, tc := range map[string]struct {
		lines []string
		plain string
		same  bool
	}{
		"an open call":                    {[]string{cPrompt("go"), call}, "t1", true},
		"an answered call":                {[]string{cPrompt("go"), call, cResult("t1", false, "ok")}, "", true},
		"bookkeeping and subagent lines":  {[]string{cPrompt("go"), call, cl(map[string]any{"type": "system"}), cCalls("m", true, [2]string{"s1", "Bash"})}, "t1", true},
		"junk before the turn":            {[]string{"junk", cPrompt("go"), cEnd("m"), cPrompt("on"), call}, "t1", true},
		"a line cut off after the call":   {[]string{cPrompt("go"), call, `{"type":"assistant","message":{"id":"msg_1","con`}, "t1", false},
		"a line cut off within the reply": {[]string{cPrompt("go"), call, `{"type":"assist`, cReply("msg_1", "t2", "Bash", nil)}, "t1,t2", false},
		"content of another shape":        {[]string{cPrompt("go"), call, `{"type":"assistant","message":{"content":{"a":1}}}`}, "t1", false},
		"a call with no id":               {[]string{cPrompt("go"), call, `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"AskUserQuestion"}]}}`}, "t1", false},
		"a turn line of another shape":    {[]string{cPrompt("go"), call, `{"type":"assistant","message":["a"]}`}, "t1", false},
		"a line whose kind can't be read": {[]string{cPrompt("go"), call, `{"type":7,"message":{}}`}, "t1", false},
		"junk alone":                      {[]string{"junk"}, "", false},
		"no turn":                         {[]string{cl(map[string]any{"type": "system"})}, "", false},
	} {
		t.Run(name, func(t *testing.T) {
			path := writeLines(t, tc.lines...)
			r := new(PendingReader)
			// Twice, since the reader remembers each answer: neither may
			// be given for the other.
			for range 2 {
				if got, err := r.Read(path); err != nil || pendingIDsOf(got) != tc.plain {
					t.Errorf("Read = %q, %v; want %q", pendingIDsOf(got), err, tc.plain)
				}
				got, err := r.ReadStrict(path)
				if tc.same && (err != nil || pendingIDsOf(got) != tc.plain) {
					t.Errorf("ReadStrict = %q, %v; want %q", pendingIDsOf(got), err, tc.plain)
				}
				if !tc.same && (!errors.Is(err, ErrPendingUnknown) || got != nil) {
					t.Errorf("ReadStrict = %q, %v; want ErrPendingUnknown", pendingIDsOf(got), err)
				}
			}
		})
	}
}
