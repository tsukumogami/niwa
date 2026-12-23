package livegate

import "testing"

func TestSessionWaitingOnPermission(t *testing.T) {
	const inst = "/tmp/niwa-live-egress-0/inst/review"
	cases := []struct {
		name                 string
		raw                  string
		waiting, found, read bool
	}{
		{"waiting on a permission", `[{"cwd":"` + inst + `","status":"waiting","waitingFor":"permission"}]`, true, true, true},
		{"blocked state", `{"agents":[{"cwd":"` + inst + `","state":"blocked"}]}`, true, true, true},
		{"running", `[{"cwd":"` + inst + `","status":"running"}]`, false, true, true},
		{"a subdirectory of the instance", `[{"cwd":"` + inst + `/sub","waitingFor":"Permission prompt"}]`, true, true, true},
		{"another session only", `[{"cwd":"` + inst + `-other","status":"waiting"}]`, false, false, true},
		{"empty list", `[]`, false, false, true},
		{"not a session list", `no sessions`, false, false, false},
		{"an object without agents", `{"count":0}`, false, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w, f, ok := sessionWaitingOnPermission([]byte(c.raw), inst)
			if w != c.waiting || f != c.found || ok != c.read {
				t.Fatalf("got waiting=%v found=%v read=%v, want %v %v %v", w, f, ok, c.waiting, c.found, c.read)
			}
		})
	}
}
