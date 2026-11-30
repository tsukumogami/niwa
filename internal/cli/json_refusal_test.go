package cli

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
)

// reasonedTestError is a typed error that names its own reason word, the
// shape later commands use for usage errors and dispatch's typed errors.
type reasonedTestError struct{ reason string }

func (e *reasonedTestError) Error() string         { return "niwa: error: typed failure" }
func (e *reasonedTestError) RefusalReason() string { return e.reason }

// decodeRefusal decodes the one document emitRefusalIfJSON wrote, failing the
// test when out isn't exactly one JSON object and a newline.
func decodeRefusal(t *testing.T, out []byte) clidoc.Refusal {
	t.Helper()
	if !bytes.HasSuffix(out, []byte("\n")) || bytes.Count(out, []byte("\n")) != 1 {
		t.Fatalf("want one line ending in a newline, got %q", out)
	}
	if !json.Valid(out) {
		t.Fatalf("not valid JSON: %q", out)
	}
	var doc clidoc.Refusal
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if doc.Schema != clidoc.KindRefusal {
		t.Fatalf("schema = %q, want %q", doc.Schema, clidoc.KindRefusal)
	}
	return doc
}

func TestEmitRefusalIfJSONWritesNothingWithTheFlagOff(t *testing.T) {
	var out bytes.Buffer
	in := workerRefuse(verbRetask, "t", retaskBusy, "the worker is mid-turn")
	got := emitRefusalIfJSON(false, &out, verbRetask, map[string]string{"target": "t"}, in)
	if got != in {
		t.Fatalf("returned %v, want the same error value", got)
	}
	if out.Len() != 0 {
		t.Fatalf("wrote %q with the flag off", out.String())
	}
}

func TestEmitRefusalIfJSONWritesNothingForNoError(t *testing.T) {
	var out bytes.Buffer
	if got := emitRefusalIfJSON(true, &out, "stop", nil, nil); got != nil {
		t.Fatalf("returned %v for a nil error", got)
	}
	if out.Len() != 0 {
		t.Fatalf("wrote %q for a nil error", out.String())
	}
}

func TestEmitRefusalIfJSONTakesAWorkerRefusalsState(t *testing.T) {
	var out bytes.Buffer
	in := workerRefuse(verbRetask, "ws+a-0123abcd", retaskBusy, "the worker is in the middle of a turn")
	got := emitRefusalIfJSON(true, &out, verbRetask, map[string]string{"target": "ws+a-0123abcd"}, in)
	if got != in {
		t.Fatalf("returned %v, want the same error value", got)
	}
	doc := decodeRefusal(t, out.Bytes())
	if doc.Reason != retaskBusy {
		t.Errorf("reason = %q, want %q", doc.Reason, retaskBusy)
	}
	if doc.Command != verbRetask {
		t.Errorf("command = %q, want %q", doc.Command, verbRetask)
	}
	if doc.Request["target"] != "ws+a-0123abcd" {
		t.Errorf("request = %v", doc.Request)
	}
	if doc.Detail != "the worker is in the middle of a turn" {
		t.Errorf("detail = %q", doc.Detail)
	}
}

func TestEmitRefusalIfJSONGivesAResumeRefusalFailed(t *testing.T) {
	var out bytes.Buffer
	in := resumeRefusal(verbResume, "t", "no launch record")
	emitRefusalIfJSON(true, &out, verbResume, map[string]string{"target": "t"}, in)
	if doc := decodeRefusal(t, out.Bytes()); doc.Reason != clidoc.ReasonFailed {
		t.Errorf("reason = %q, want %q", doc.Reason, clidoc.ReasonFailed)
	}
}

func TestEmitRefusalIfJSONTakesATypedErrorsReason(t *testing.T) {
	var out bytes.Buffer
	in := fmt.Errorf("wrapped: %w", &reasonedTestError{reason: "usage"})
	got := emitRefusalIfJSON(true, &out, "stop", map[string]string{"target": ""}, in)
	if got != in {
		t.Fatalf("returned %v, want the same error value", got)
	}
	doc := decodeRefusal(t, out.Bytes())
	if doc.Reason != "usage" {
		t.Errorf("reason = %q, want usage", doc.Reason)
	}
	if doc.Detail != in.Error() {
		t.Errorf("detail = %q, want %q", doc.Detail, in.Error())
	}
}

func TestEmitRefusalIfJSONMapsAnUnlistedTypedReasonToFailed(t *testing.T) {
	var out bytes.Buffer
	emitRefusalIfJSON(true, &out, "stop", nil, &reasonedTestError{reason: "no-such-word"})
	if doc := decodeRefusal(t, out.Bytes()); doc.Reason != clidoc.ReasonFailed {
		t.Errorf("reason = %q, want %q", doc.Reason, clidoc.ReasonFailed)
	}
}

func TestEmitRefusalIfJSONGivesAPlainErrorFailed(t *testing.T) {
	var out bytes.Buffer
	in := fmt.Errorf("reading the launch store: permission denied")
	got := emitRefusalIfJSON(true, &out, verbResume, map[string]string{"target": "t"}, in)
	if got != in {
		t.Fatalf("returned %v, want the same error value", got)
	}
	doc := decodeRefusal(t, out.Bytes())
	if doc.Reason != clidoc.ReasonFailed {
		t.Errorf("reason = %q, want %q", doc.Reason, clidoc.ReasonFailed)
	}
	if doc.Detail != in.Error() {
		t.Errorf("detail = %q, want %q", doc.Detail, in.Error())
	}
}

func TestEmitRefusalIfJSONCleansWhatItEchoes(t *testing.T) {
	// The trailing bytes are U+202E, a right-to-left override, spelled as
	// UTF-8 so the source holds none.
	const rlo = "\xe2\x80\xae"
	const target = "evil\x1b[31mtarget" + rlo
	var out bytes.Buffer
	in := workerRefuse(verbRetask, target, retaskUnknownTarget, "no session matches %s", target)
	got := emitRefusalIfJSON(true, &out, verbRetask, map[string]string{"target": target}, in)
	if got != in {
		t.Fatalf("returned %v, want the same error value", got)
	}
	doc := decodeRefusal(t, out.Bytes())
	if _, ok := doc.Request["target"]; ok {
		t.Errorf("request kept an unclean target: %q", doc.Request["target"])
	}
	if doc.Request == nil {
		t.Errorf("request decoded as null, want an object")
	}
	if strings.ContainsAny(doc.Detail, "\x1b"+rlo) {
		t.Errorf("detail carries a control character: %q", doc.Detail)
	}
	if doc.Detail == "" {
		t.Errorf("detail is empty; want the reason's meaning in place of the unclean text")
	}
	for _, bad := range []string{"\x1b", "\\u001b", rlo, "\\u202e", "\\u202E"} {
		if bytes.Contains(out.Bytes(), []byte(bad)) {
			t.Errorf("document carries %q: %s", bad, out.Bytes())
		}
	}
	if doc.Reason != retaskUnknownTarget {
		t.Errorf("reason = %q, want %q", doc.Reason, retaskUnknownTarget)
	}
}

// Retask's published state words are reason words unchanged, so a retask
// refusal's word reaches its document as the word itself.
func TestEveryRetaskStateWordIsAReasonWord(t *testing.T) {
	for _, w := range retaskStateWords {
		if got := clidoc.ReasonWord(w); got != w {
			t.Errorf("ReasonWord(%q) = %q, want it unchanged", w, got)
		}
	}
}

// A dispatch id niwa mints passes the dispatch-id format check.
func TestAMintedDispatchIDPassesTheFormatCheck(t *testing.T) {
	for i := 0; i < 32; i++ {
		id, err := newDispatchID(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		if !clidoc.ValidDispatchID(id) {
			t.Fatalf("ValidDispatchID(%q) = false for a minted id", id)
		}
	}
}

func TestEmitRefusalIfJSONReturnsTheErrorWhenTheWriteFails(t *testing.T) {
	in := errors.New("boom")
	if got := emitRefusalIfJSON(true, closedRefusalWriter{}, "stop", nil, in); got != in {
		t.Fatalf("returned %v, want the same error value", got)
	}
}

type closedRefusalWriter struct{}

func (closedRefusalWriter) Write([]byte) (int, error) { return 0, errors.New("closed") }
