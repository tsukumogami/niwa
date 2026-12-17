package authority

import (
	"errors"
	"strings"
	"testing"
)

// A dispatch word this build doesn't know (one a later niwa might write)
// doesn't void the record: the level and grant read as usual, the share is
// read as withholding dispatching, and the stored word is kept and reported.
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
	if want := "dispatch: sometimes from dispatcher (not known to this niwa, read as withheld)\n"; !strings.Contains(r.Text(""), want) {
		t.Errorf("text does not report the stored word; want %q in:\n%s", want, r.Text(""))
	}
	out, err := r.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"dispatch": "sometimes"`) {
		t.Errorf("show --json does not keep the stored word:\n%s", out)
	}
	again, err := ParseRecord(out)
	if err != nil || again.MayDispatch || !strings.Contains(again.Text(""), "dispatch: sometimes from dispatcher") {
		t.Errorf("rewritten record reads %v, %v", again.MayDispatch, err)
	}
}

// A dispatcher whose record holds an unknown dispatch word, a typo such as
// "witheld" or a word a later niwa writes, fails narrow: the share is read as
// withholding dispatching, the dispatch is refused, and the refusal names the
// stored word. check still reads the rest of the record and reports the word.
func TestRecordDispatchUnknownWordWithholds(t *testing.T) {
	r, err := ParseRecord(doc(t, map[string]any{"dispatch": "witheld", "dispatch_source": "flag"}))
	if err != nil {
		t.Fatalf("an unknown dispatch word got the whole record rejected as a malformed record: %v", err)
	}
	c := &DispatcherCap{DispatchID: r.DispatchID, Level: CapLevel(r.Level)}
	c.RecordDispatch(r)
	if c.WithheldBy != r.DispatchID || c.HeldDispatch() {
		t.Errorf("cap = %+v, want the share read as withholding dispatching", c)
	}
	_, err = CapByDispatcher(Record{}, Request{}, c)
	var withheld *DispatchWithheldError
	if !errors.As(err, &withheld) {
		t.Fatalf("CapByDispatcher err = %v, want a refusal for an unknown dispatch word", err)
	}
	for _, want := range []string{"share leaves out dispatching", `"witheld"`, "dispatch " + r.DispatchID} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal %q does not name %q", err.Error(), want)
		}
	}
	check := CheckBound(BindingMapping, r, nil, LaunchPermission{}, nil)
	if check.Dispatch != "witheld" {
		t.Errorf("check reports dispatch %q, want the stored word", check.Dispatch)
	}
	if want := "dispatch: witheld from flag (not known to this niwa, read as withheld)\n"; !strings.Contains(check.Text(), want) {
		t.Errorf("check text; want %q in:\n%s", want, check.Text())
	}
}
