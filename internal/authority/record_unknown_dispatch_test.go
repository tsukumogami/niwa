package authority

import (
	"strings"
	"testing"
)

// A dispatch word this build doesn't know (one a later niwa might write)
// doesn't void the record: the level and grant read as usual, the share is
// read as not holding dispatching, and the stored word is kept and reported.
func TestParseRecord_UnknownDispatchWordReadsTheRest(t *testing.T) {
	r, err := ParseRecord(doc(t, map[string]any{"dispatch": "sometimes", "dispatch_source": "dispatcher"}))
	if err != nil {
		t.Fatalf("an unknown dispatch word got the whole record rejected as a malformed record: %v", err)
	}
	if r.Level != Strict || r.LevelSource != LayerFlag || len(r.Grant) != 2 {
		t.Errorf("level %s from %s, grant %v: the rest of the record should read as stored", r.Level, r.LevelSource, r.Grant)
	}
	if r.MayDispatch {
		t.Errorf("an unknown dispatch word reads as allowed; want no dispatching")
	}
	if r.DispatchSource != LayerDispatcher {
		t.Errorf("dispatch source %q, want the stored dispatcher", r.DispatchSource)
	}
	if want := "dispatch: sometimes from dispatcher (not known to this niwa, read as no dispatching)\n"; !strings.Contains(r.Text(), want) {
		t.Errorf("text does not report the stored word; want %q in:\n%s", want, r.Text())
	}
	out, err := r.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"dispatch": "sometimes"`) {
		t.Errorf("show --json does not keep the stored word:\n%s", out)
	}
	again, err := ParseRecord(out)
	if err != nil || again.MayDispatch || !strings.Contains(again.Text(), "dispatch: sometimes from dispatcher") {
		t.Errorf("rewritten record reads %v, %v", again.MayDispatch, err)
	}
}

// A dispatcher whose record holds an unknown dispatch word isn't read as
// withholding: the dispatch isn't refused, and the child gets no
// dispatching, as with a later-version record. check reports the word too.
func TestRecordDispatchUnknownWordDoesNotRefuse(t *testing.T) {
	r, err := ParseRecord(doc(t, map[string]any{"dispatch": "sometimes", "dispatch_source": "flag"}))
	if err != nil {
		t.Fatalf("an unknown dispatch word got the whole record rejected as a malformed record: %v", err)
	}
	c := &DispatcherCap{DispatchID: r.DispatchID, Level: CapLevel(r.Level)}
	c.RecordDispatch(r)
	if c.WithheldBy != "" || c.HeldDispatch() {
		t.Errorf("cap = %+v, want no refusal and no dispatching", c)
	}
	check := CheckBound(BindingMapping, r, nil, nil)
	if check.Dispatch != "sometimes" {
		t.Errorf("check reports dispatch %q, want the stored word", check.Dispatch)
	}
	if want := "dispatch: sometimes from flag (not known to this niwa, read as no dispatching)\n"; !strings.Contains(check.Text(), want) {
		t.Errorf("check text; want %q in:\n%s", want, check.Text())
	}
}
