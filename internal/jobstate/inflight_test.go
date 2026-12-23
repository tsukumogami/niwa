package jobstate

import (
	"encoding/json"
	"testing"
)

// TestInFlightEmpty: Empty needs both counts stated as 0, and NothingQueued
// needs tasks stated and queued stated as 0. Anything missing or odd leaves
// them false, and an odd queued never fails the decode.
func TestInFlightEmpty(t *testing.T) {
	for _, tc := range []struct {
		name    string
		body    string
		tasks   int
		empty   bool
		nothing bool
	}{
		{"both counts 0", `{"inFlight":{"tasks":0,"queued":0,"kinds":[]}}`, 0, true, true},
		{"both counts 0, no kinds", `{"inFlight":{"tasks":0,"queued":0}}`, 0, true, true},
		{"a task", `{"inFlight":{"tasks":1,"queued":0,"kinds":["local_bash"]}}`, 1, false, true},
		{"a queued message", `{"inFlight":{"tasks":0,"queued":1}}`, 0, false, false},
		{"a task and a queued message", `{"inFlight":{"tasks":1,"queued":1,"kinds":["monitor"]}}`, 1, false, false},
		{"no queued", `{"inFlight":{"tasks":0}}`, 0, false, false},
		{"no tasks", `{"inFlight":{"queued":0}}`, 0, false, false},
		{"null queued", `{"inFlight":{"tasks":0,"queued":null}}`, 0, false, false},
		{"null tasks", `{"inFlight":{"tasks":null,"queued":0}}`, 0, false, false},
		{"queued as a list", `{"inFlight":{"tasks":2,"queued":[]}}`, 2, false, false},
		{"queued as text", `{"inFlight":{"tasks":0,"queued":"0"}}`, 0, false, false},
		{"an empty object", `{"inFlight":{}}`, 0, false, false},
		{"null inFlight", `{"inFlight":null}`, 0, false, false},
		{"no inFlight", `{}`, 0, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var s State
			if err := json.Unmarshal([]byte(tc.body), &s); err != nil {
				t.Fatal(err)
			}
			if s.InFlight.Tasks != tc.tasks || s.InFlight.Empty != tc.empty || s.InFlight.NothingQueued != tc.nothing {
				t.Errorf("tasks %d empty %v nothing queued %v, want %d %v %v", s.InFlight.Tasks, s.InFlight.Empty, s.InFlight.NothingQueued, tc.tasks, tc.empty, tc.nothing)
			}
		})
	}
}
