package observe

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A member a later niwa wrote is there after this one read and wrote the
// state, at the top and in both wakes, and one niwa knows under another
// spelling isn't written twice.
func TestTheStateKeepsMembersItDoesntKnow(t *testing.T) {
	home := testHome(t, sessA)
	at := rfc(armAt)
	path := seedFile(t, home, sessA+".json", `{"schema":"`+UnstickSchema+`","ATTEMPTS":3,"later":{"b":[1, 2],"a":"<x>"},`+
		`"pending_wake":{"stopped_at":`+at+`,"turn_id":"turn-1","later_wake":7},`+
		`"dropped_wake":{"stopped_at":`+at+`,"turn_id":"turn-1","dropped_at":`+at+`,"why":"too-old","later_mark":null},`+
		`"another":true,"updated":`+at+`}`)
	for range 2 {
		st, err := ReadUnstickState(home, sessA)
		if err != nil {
			t.Fatal(err)
		}
		if st.Attempts != 3 || st.PendingWake == nil || st.DroppedWake == nil {
			t.Fatalf("state = %+v", st)
		}
		if err := WriteUnstickState(home, sessA, st); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Later struct {
			A string
			B []int
		}
		Another     bool
		PendingWake map[string]json.RawMessage `json:"pending_wake"`
		DroppedWake map[string]json.RawMessage `json:"dropped_wake"`
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("%v in %s", err, data)
	}
	if got.Later.A != "<x>" || len(got.Later.B) != 2 || !got.Another {
		t.Errorf("the state's own members were lost: %s", data)
	}
	if string(got.PendingWake["later_wake"]) != "7" || string(got.DroppedWake["later_mark"]) != "null" {
		t.Errorf("a wake's members were lost: %s", data)
	}
	if n := strings.Count(strings.ToLower(string(data)), `"attempts"`); n != 1 {
		t.Errorf("attempts is written %d times: %s", n, data)
	}
}

// A wake with nothing but members niwa doesn't know, and one with none, are
// both still JSON.
func TestExtraMembersStandAlone(t *testing.T) {
	for _, c := range []struct{ object, extra, want string }{
		{`{}`, `{"b":1,"a":2}`, `{"a":2,"b":1}`},
		{`{"x":0}`, `{"a":2}`, `{"x":0,"a":2}`},
		{`{"x":0}`, `{}`, `{"x":0}`},
	} {
		var byName map[string]json.RawMessage
		if err := json.Unmarshal([]byte(c.extra), &byName); err != nil {
			t.Fatal(err)
		}
		got, err := (&extraMembers{byName: byName}).addTo([]byte(c.object))
		if err != nil || string(got) != c.want {
			t.Errorf("%s with %s = %s, %v; want %s", c.object, c.extra, got, err, c.want)
		}
	}
}

// A state with only the members this niwa knows is written as it always was:
// its own fields, in their order, and nothing else.
func TestAStateWithNoOtherMembersIsWrittenAsBefore(t *testing.T) {
	home := testHome(t, sessA)
	st := UnstickState{Class: ClassPermissionPrompt, Attempts: 1, PendingWake: owed(), Updated: armAt,
		DroppedWake: &DroppedWake{StoppedAt: armAt, TurnID: "turn-1", DroppedAt: armAt, Why: DropTooOld}}
	if err := WriteUnstickState(home, sessA, st); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(UnstickDir(home), sessA+".json")
	first, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	back, err := ReadUnstickState(home, sessA)
	if err != nil {
		t.Fatal(err)
	}
	if back.extra != nil || back.PendingWake.extra != nil || back.DroppedWake.extra != nil {
		t.Fatalf("a known member was kept as an unknown one: %+v", back)
	}
	if err := WriteUnstickState(home, sessA, back); err != nil {
		t.Fatal(err)
	}
	second, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(first) != string(second) {
		t.Errorf("written again it is\n%s\nafter\n%s", second, first)
	}
	// The plain type is the encoding the store had before it kept unknown
	// members.
	var plain plainState
	if err := json.Unmarshal(first, &plain); err != nil {
		t.Fatal(err)
	}
	old, err := json.Marshal(plain)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(first)); got != string(old) {
		t.Errorf("written %s\nwant    %s", got, old)
	}
}
