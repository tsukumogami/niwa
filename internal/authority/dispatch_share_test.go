package authority

import (
	"errors"
	"strings"
	"testing"
)

// A record written before the share recorded dispatching reads as allowed,
// from unrecorded, and the read-back says so.
func TestParseRecord_PreDispatchRecordReadsAllowedUnrecorded(t *testing.T) {
	r := mustParse(t, doc(t, map[string]any{"dispatch": nil, "dispatch_source": nil}))
	if !r.MayDispatch || r.DispatchSource != LayerUnrecorded {
		t.Fatalf("dispatch = %v from %q, want allowed from unrecorded", r.MayDispatch, r.DispatchSource)
	}
	if !strings.Contains(r.Text(""), "dispatch: allowed from unrecorded\n") {
		t.Errorf("text does not read the default back:\n%s", r.Text(""))
	}
	b, err := r.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if again := mustParse(t, b); !again.MayDispatch || again.DispatchSource != LayerUnrecorded {
		t.Errorf("rewritten record reads %v from %q", again.MayDispatch, again.DispatchSource)
	}
}

func TestParseRecord_DispatchValues(t *testing.T) {
	r := mustParse(t, doc(t, map[string]any{"dispatch": "withheld", "dispatch_source": "flag"}))
	if r.MayDispatch || r.DispatchSource != LayerFlag {
		t.Errorf("dispatch = %v from %q, want withheld from flag", r.MayDispatch, r.DispatchSource)
	}
	for name, edits := range map[string]map[string]any{
		"unknown value shape": {"dispatch": "Not A Word"},
		"not a string":        {"dispatch": true},
		"source missing":      {"dispatch_source": nil},
		"source newer":        {"dispatch_source": "newer-version"},
		"source bad pattern":  {"dispatch_source": "Not A Name"},
		"source not a string": {"dispatch_source": 3},
	} {
		t.Run(name, func(t *testing.T) {
			var m *MalformedRecordError
			if _, err := ParseRecord(doc(t, edits)); !errors.As(err, &m) {
				t.Errorf("err = %v, want malformed", err)
			}
		})
	}
}

func withheldCap() *DispatcherCap {
	c := &DispatcherCap{DispatchID: testDispatchID, Level: CapLevel(Autonomous)}
	c.RecordDispatch(Record{DispatchID: testDispatchID, MayDispatch: false, DispatchSource: LayerFlag})
	return c
}

func allowedCap() *DispatcherCap {
	c := &DispatcherCap{DispatchID: testDispatchID, Level: CapLevel(Autonomous)}
	c.RecordDispatch(Record{DispatchID: testDispatchID, MayDispatch: true, DispatchSource: LayerRootShare})
	return c
}

// A dispatcher whose share leaves out dispatching refuses the dispatch,
// whatever the request, and the refusal names its share.
func TestCapByDispatcherRefusesAWithheldDispatcher(t *testing.T) {
	resolved, err := Resolve(Policy{}, Request{})
	if err != nil {
		t.Fatal(err)
	}
	for _, req := range []Request{{}, {NoDispatch: true}} {
		_, err := CapByDispatcher(resolved, req, withheldCap())
		var w *DispatchWithheldError
		if !errors.As(err, &w) {
			t.Fatalf("err = %v, want *DispatchWithheldError", err)
		}
		msg := err.Error()
		for _, want := range []string{"share leaves out dispatching", testDispatchID, "--no-dispatch"} {
			if !strings.Contains(msg, want) {
				t.Errorf("refusal %q does not name %q", msg, want)
			}
		}
	}
}

// The child's dispatch follows the cap: allowed only from a readable,
// identified dispatcher whose share includes it, and never when the cap
// lacks the value, the record is missing or the caller is stripped.
func TestCapByDispatcherSetsTheChildsDispatch(t *testing.T) {
	resolved, err := Resolve(Policy{}, Request{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		cap  *DispatcherCap
		req  Request
		may  bool
		src  Layer
	}{
		{"allowed dispatcher", allowedCap(), Request{}, true, LayerDispatcher},
		{"allowed dispatcher, --no-dispatch", allowedCap(), Request{NoDispatch: true}, false, LayerFlag},
		{"cap with no value set", &DispatcherCap{DispatchID: testDispatchID, Level: CapLevel(Autonomous)}, Request{}, false, LayerDispatcher},
		{"missing record", &DispatcherCap{DispatchID: testDispatchID, Missing: true, MayDispatch: true}, Request{}, false, LayerDispatcher},
		{"stripped caller", &DispatcherCap{Stripped: "unidentified", MayDispatch: true}, Request{}, false, LayerDispatcher},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := tc.req
			in := resolved
			if req.NoDispatch {
				if in, err = Resolve(Policy{}, req); err != nil {
					t.Fatal(err)
				}
			}
			out, err := CapByDispatcher(in, req, tc.cap)
			if err != nil {
				t.Fatal(err)
			}
			if out.MayDispatch != tc.may || out.DispatchSource != tc.src {
				t.Errorf("dispatch = %v from %q, want %v from %q", out.MayDispatch, out.DispatchSource, tc.may, tc.src)
			}
		})
	}
}

// A later-version dispatcher record holds nothing: its child gets no
// dispatching, but the dispatch isn't refused, as with a missing record.
func TestRecordDispatchNewerVersionDoesNotRefuse(t *testing.T) {
	c := &DispatcherCap{DispatchID: testDispatchID}
	c.RecordDispatch(newerVersionRecord("niwa.authority.record/v2", testDispatchID))
	if c.WithheldBy != "" || c.HeldDispatch() {
		t.Errorf("cap = %+v, want no refusal and no dispatching", c)
	}
}

// The root share includes dispatching, unless --no-dispatch leaves it out.
func TestRootShareDispatch(t *testing.T) {
	share := EffectiveRootShare(Policy{})
	for _, tc := range []struct {
		req Request
		may bool
		src Layer
	}{
		{Request{}, true, LayerRootShare},
		{Request{NoDispatch: true}, false, LayerFlag},
	} {
		resolved, err := Resolve(Policy{}, tc.req)
		if err != nil {
			t.Fatal(err)
		}
		out, err := CapByRootShare(resolved, tc.req, share)
		if err != nil {
			t.Fatal(err)
		}
		if out.MayDispatch != tc.may || out.DispatchSource != tc.src {
			t.Errorf("%+v: dispatch = %v from %q, want %v from %q", tc.req, out.MayDispatch, out.DispatchSource, tc.may, tc.src)
		}
	}
	if r := RootRecord(Policy{}); !r.MayDispatch || r.DispatchSource != LayerRootShare {
		t.Errorf("watch record dispatch = %v from %q, want allowed from root-share", r.MayDispatch, r.DispatchSource)
	}
}
