package jobstate

import (
	"encoding/json"
	"testing"
)

// TestInFlightEmpty: Empty needs both counts stated as 0. Anything missing or
// odd leaves it false, and an odd queued never fails the decode.
func TestInFlightEmpty(t *testing.T) {
	for _, tc := range []struct {
		name  string
		body  string
		tasks int
		empty bool
	}{
		{"both counts 0", `{"inFlight":{"tasks":0,"queued":0,"kinds":[]}}`, 0, true},
		{"both counts 0, no kinds", `{"inFlight":{"tasks":0,"queued":0}}`, 0, true},
		{"a task", `{"inFlight":{"tasks":1,"queued":0,"kinds":["local_bash"]}}`, 1, false},
		{"a queued message", `{"inFlight":{"tasks":0,"queued":1}}`, 0, false},
		{"no queued", `{"inFlight":{"tasks":0}}`, 0, false},
		{"no tasks", `{"inFlight":{"queued":0}}`, 0, false},
		{"null queued", `{"inFlight":{"tasks":0,"queued":null}}`, 0, false},
		{"null tasks", `{"inFlight":{"tasks":null,"queued":0}}`, 0, false},
		{"queued as a list", `{"inFlight":{"tasks":2,"queued":[]}}`, 2, false},
		{"queued as text", `{"inFlight":{"tasks":0,"queued":"0"}}`, 0, false},
		{"an empty object", `{"inFlight":{}}`, 0, false},
		{"null inFlight", `{"inFlight":null}`, 0, false},
		{"no inFlight", `{}`, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var s State
			if err := json.Unmarshal([]byte(tc.body), &s); err != nil {
				t.Fatal(err)
			}
			if s.InFlight.Tasks != tc.tasks || s.InFlight.Empty != tc.empty {
				t.Errorf("tasks %d empty %v, want %d %v", s.InFlight.Tasks, s.InFlight.Empty, tc.tasks, tc.empty)
			}
		})
	}
}
