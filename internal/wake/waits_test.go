package wake

import (
	"strings"
	"testing"
)

const waitsSession = "sess-1"

// waitsDocWith is a wait show v1 document whose wait is wait, verbatim.
func waitsDocWith(wait string) []byte {
	return []byte(`{"v":1,"session":"work-x","armed":true,"reason":"task","wait":` + wait + `,"needs":[]}`)
}

// inEffect is a wait in effect for waitsSession with the given items.
func inEffect(items string) []byte {
	return waitsDocWith(`{"id":"w-3f9a1c2b7d4e","source":"declared","recorded_at":"2026-12-18T10:00:00Z","harness_session":"sess-1","activity_hook":"seen","items":[` + items + `],"ended_at":null,"ended_reason":null}`)
}

func TestReadWaitsMetTimeItem(t *testing.T) {
	a := ReadWaits(inEffect(`{"kind":"time","at":"2026-12-18T10:05:00Z","met":true}`), waitsSession)
	if a.Kind != InEffect {
		t.Fatalf("kind = %v (%s), want InEffect", a.Kind, a.Reason)
	}
	if a.WaitID != "w-3f9a1c2b7d4e" {
		t.Errorf("wait id = %q", a.WaitID)
	}
	met := a.MetItems()
	if len(met) != 1 || met[0].Kind != "time" || met[0].At != "2026-12-18T10:05:00Z" {
		t.Fatalf("met = %+v", met)
	}
}

func TestReadWaitsRecordedAt(t *testing.T) {
	if a := ReadWaits(inEffect(`{"kind":"time","at":"2999-01-01T00:00:00Z","met":false}`), waitsSession); a.Kind != InEffect || a.RecordedAt != "2026-12-18T10:00:00Z" {
		t.Fatalf("kind %v, recorded_at %q; want InEffect, 2026-12-18T10:00:00Z", a.Kind, a.RecordedAt)
	}
	// A missing recorded_at, or one of the wrong kind, leaves the wait in
	// effect with no recorded time: the removal keep reads that as no date.
	for _, rec := range []string{``, `"recorded_at":12,`, `"recorded_at":null,`} {
		doc := waitsDocWith(`{"id":"w-3f9a1c2b7d4e",` + rec + `"harness_session":"sess-1","activity_hook":"seen","items":[],"ended_at":null}`)
		if a := ReadWaits(doc, waitsSession); a.Kind != InEffect || a.RecordedAt != "" {
			t.Errorf("recorded_at %q: kind %v (%s), recorded_at %q; want InEffect, empty", rec, a.Kind, a.Reason, a.RecordedAt)
		}
	}
}

func TestReadWaitsMetValues(t *testing.T) {
	for _, tc := range []struct {
		name, item string
		met        bool
	}{
		{"time not yet", `{"kind":"time","at":"2027-01-01T00:00:00Z","met":false}`, false},
		{"unknown", `{"kind":"time","at":"2026-12-18T10:05:00Z","met":"unknown"}`, false},
		{"need met", `{"kind":"need","needs":["q-1"],"met":true}`, true},
		{"session met", `{"kind":"session","sessions":["worker-a"],"met":true}`, true},
		{"checks never met here", `{"kind":"checks","ref":"abc","checks":["build"],"met":true}`, false},
		{"event never met here", `{"kind":"event","met":true}`, false},
		{"met as string true", `{"kind":"time","at":"2026-12-18T10:05:00Z","met":"true"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := ReadWaits(inEffect(tc.item), waitsSession)
			if a.Kind != InEffect {
				t.Fatalf("kind = %v (%s), want InEffect", a.Kind, a.Reason)
			}
			if got := len(a.MetItems()) == 1; got != tc.met {
				t.Errorf("met = %v, want %v", got, tc.met)
			}
		})
	}
}

// A task item's label and koto's met are read as printed into Task and Done,
// and the item is never met for a wake. A met that isn't the boolean true
// reads as not done, so a stop is never made on doubt.
func TestReadWaitsTaskItem(t *testing.T) {
	for _, tc := range []struct {
		name, item, task string
		done             bool
	}{
		{"running", `{"kind":"task","task":"heartbeat","met":false}`, "heartbeat", false},
		{"ended", `{"kind":"task","task":"heartbeat","met":true}`, "heartbeat", true},
		{"met unknown", `{"kind":"task","task":"heartbeat","met":"unknown"}`, "heartbeat", false},
		{"label of the wrong kind", `{"kind":"task","task":7,"met":false}`, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := ReadWaits(inEffect(tc.item), waitsSession)
			if a.Kind != InEffect || len(a.Items) != 1 {
				t.Fatalf("kind = %v (%s), items %+v", a.Kind, a.Reason, a.Items)
			}
			it := a.Items[0]
			if it.Task != tc.task || it.Done != tc.done || it.Met || len(a.MetItems()) != 0 {
				t.Errorf("item = %+v, want task %q done %v and never met", it, tc.task, tc.done)
			}
		})
	}
}

// A checks item's ref and check names are read as printed, and the item is
// never met here, whatever koto's met says.
func TestReadWaitsChecksItem(t *testing.T) {
	for _, met := range []string{`"unknown"`, `true`, `false`} {
		a := ReadWaits(inEffect(`{"kind":"checks","ref":"https://github.com/acme/app/pull/7","checks":["build","lint"],"met":`+met+`}`), waitsSession)
		if a.Kind != InEffect || len(a.Items) != 1 {
			t.Fatalf("met %s: answer = %+v", met, a)
		}
		it := a.Items[0]
		if it.Kind != "checks" || it.Ref != "https://github.com/acme/app/pull/7" || len(it.Checks) != 2 || it.Checks[0] != "build" || it.Checks[1] != "lint" {
			t.Errorf("met %s: item = %+v", met, it)
		}
		if it.Met || len(a.MetItems()) != 0 {
			t.Errorf("met %s: a checks item reads as met", met)
		}
		if it.Pull != (PullCoords{}) {
			t.Errorf("met %s: the read set the pull coordinates %+v", met, it.Pull)
		}
	}
}

// A ref or a checks list of the wrong kind leaves the fields empty and the
// wait in effect: an unknown item never makes the read can't tell.
func TestReadWaitsChecksItemOfTheWrongKind(t *testing.T) {
	a := ReadWaits(inEffect(`{"kind":"checks","ref":7,"checks":"build","met":"unknown"}`), waitsSession)
	if a.Kind != InEffect || len(a.Items) != 1 {
		t.Fatalf("answer = %+v, want a wait in effect", a)
	}
	if it := a.Items[0]; it.Ref != "" || it.Checks != nil || it.Met {
		t.Fatalf("item = %+v", it)
	}
}

func TestReadWaitsNoWait(t *testing.T) {
	for name, doc := range map[string][]byte{
		"null wait": waitsDocWith(`null`),
		"ended":     waitsDocWith(`{"id":"w-1","harness_session":"sess-1","activity_hook":"seen","items":[],"ended_at":"2026-12-18T10:00:00Z","ended_reason":"turn"}`),
	} {
		t.Run(name, func(t *testing.T) {
			if a := ReadWaits(doc, waitsSession); a.Kind != NoWait {
				t.Fatalf("kind = %v (%s), want NoWait", a.Kind, a.Reason)
			}
		})
	}
}

func TestReadWaitsCantTell(t *testing.T) {
	seen := `"activity_hook":"seen","items":[],"ended_at":null`
	for name, doc := range map[string][]byte{
		"empty":             nil,
		"not json":          []byte("w-1 met"),
		"array":             []byte(`[1]`),
		"two values":        append(inEffect(""), []byte(" {}")...),
		"error object":      []byte(`{"error":{"code":"no_session","message":"x"}}`),
		"v2":                []byte(`{"v":2,"wait":null}`),
		"no v":              []byte(`{"wait":null}`),
		"no wait key":       []byte(`{"v":1}`),
		"other session":     waitsDocWith(`{"id":"w-1","harness_session":"sess-2",` + seen + `}`),
		"no harness":        waitsDocWith(`{"id":"w-1",` + seen + `}`),
		"no id":             waitsDocWith(`{"harness_session":"sess-1",` + seen + `}`),
		"bad id":            waitsDocWith(`{"id":"../x","harness_session":"sess-1",` + seen + `}`),
		"unseen hook":       waitsDocWith(`{"id":"w-1","harness_session":"sess-1","activity_hook":"unseen","items":[],"ended_at":null}`),
		"host other ender":  waitsDocWith(`{"id":"w-1","harness_session":"sess-1","activity_hook":"host","ended_by":"other","items":[],"ended_at":null}`),
		"wait not object":   waitsDocWith(`"w-1"`),
		"over the size cap": []byte(`{"v":1,"pad":"` + strings.Repeat("x", MaxWaitsDocument) + `","wait":null}`),
	} {
		t.Run(name, func(t *testing.T) {
			a := ReadWaits(doc, waitsSession)
			if a.Kind != CantTell {
				t.Fatalf("kind = %v, want CantTell", a.Kind)
			}
			if a.Reason == "" {
				t.Error("a can't-tell answer carries no reason")
			}
		})
	}
}

// anchorDoc is a wait show v1 document for the koto session session whose
// wait is wait, verbatim; a session of "" leaves the key out.
func anchorDoc(session, wait string) []byte {
	s := ``
	if session != "" {
		s = `"session":"` + session + `",`
	}
	return []byte(`{"v":1,` + s + `"wait":` + wait + `,"needs":[]}`)
}

// A wait niwa recorded on a review's own anchor names no harness session. It
// is trusted only with the host hook, ended by niwa, on exactly
// anchor-<the id asked about>.
func TestReadWaitsOnTheReviewAnchor(t *testing.T) {
	anchor := "anchor-" + waitsSession
	hostNiwa := `{"id":"w-1","harness_session":null,"activity_hook":"host","ended_by":"niwa","items":[{"kind":"need","needs":["u/1"],"met":false}],"ended_at":null}`
	if a := ReadWaits(anchorDoc(anchor, hostNiwa), waitsSession); a.Kind != InEffect || a.WaitID != "w-1" || len(a.Items) != 1 {
		t.Fatalf("answer = %+v, want the anchor's wait in effect", a)
	}
	for name, doc := range map[string][]byte{
		"no session key":       anchorDoc("", hostNiwa),
		"session null":         []byte(`{"v":1,"session":null,"wait":` + hostNiwa + `}`),
		"another anchor":       anchorDoc("anchor-sess-2", hostNiwa),
		"the bare session id":  anchorDoc(waitsSession, hostNiwa),
		"anchor with a suffix": anchorDoc(anchor+"x", hostNiwa),
		"seen hook":            anchorDoc(anchor, `{"id":"w-1","harness_session":null,"activity_hook":"seen","items":[],"ended_at":null}`),
		"host, another ender":  anchorDoc(anchor, `{"id":"w-1","harness_session":null,"activity_hook":"host","ended_by":"other","items":[],"ended_at":null}`),
		"host, no ender":       anchorDoc(anchor, `{"id":"w-1","harness_session":null,"activity_hook":"host","items":[],"ended_at":null}`),
		"no hook":              anchorDoc(anchor, `{"id":"w-1","harness_session":null,"ended_by":"niwa","items":[],"ended_at":null}`),
		"harness of a number":  anchorDoc(anchor, `{"id":"w-1","harness_session":7,"activity_hook":"host","ended_by":"niwa","items":[],"ended_at":null}`),
	} {
		t.Run(name, func(t *testing.T) {
			if a := ReadWaits(doc, waitsSession); a.Kind != CantTell || a.Reason == "" {
				t.Fatalf("answer = %+v, want can't tell with a reason", a)
			}
		})
	}
	// Asked about no session, nothing is the anchor.
	if a := ReadWaits(anchorDoc("anchor-", hostNiwa), ""); a.Kind != CantTell {
		t.Errorf("asked about no session: %+v", a)
	}
}

func TestReadWaitsHostEndedByNiwa(t *testing.T) {
	doc := waitsDocWith(`{"id":"w-1","harness_session":"sess-1","activity_hook":"host","ended_by":"niwa","items":[{"kind":"time","at":"2026-12-18T10:05:00Z","met":true}],"ended_at":null}`)
	if a := ReadWaits(doc, waitsSession); a.Kind != InEffect || len(a.MetItems()) != 1 {
		t.Fatalf("answer = %+v, want a wait in effect with one met item", a)
	}
}
