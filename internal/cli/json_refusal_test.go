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
	"github.com/tsukumogami/niwa/internal/launchreg"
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

// A copy-left detail lists the commands that remove the copy one per line.
// The document joins the lines with "; " rather than dropping the detail for
// the reason's meaning, so the claude stop and claude rm handles survive; the
// refusal's own text keeps its lines.
func TestEmitRefusalIfJSONKeepsCopyLeftHandles(t *testing.T) {
	const detail = "Claude Code started a copy of session 11111111-2222-4333-8444-555555555555 instead of continuing it, and retask could not remove it (claude rm failed on it). Remove it yourself:\n" +
		"claude stop 9f8e7d6c\nclaude rm 9f8e7d6c\n" +
		"retask stopped the worker first. The wake ran."
	in := workerRefuse(verbRetask, "t", retaskCopyLeft, "%s", detail)
	var out bytes.Buffer
	emitRefusalIfJSON(true, &out, verbRetask, map[string]string{"target": "t"}, in)
	doc := decodeRefusal(t, out.Bytes())
	want := "Claude Code started a copy of session 11111111-2222-4333-8444-555555555555 instead of continuing it, and retask could not remove it (claude rm failed on it). Remove it yourself:" +
		"; claude stop 9f8e7d6c; claude rm 9f8e7d6c; retask stopped the worker first. The wake ran."
	if doc.Detail != want {
		t.Errorf("detail = %q, want %q", doc.Detail, want)
	}
	if doc.Reason != retaskCopyLeft {
		t.Errorf("reason = %q, want %q", doc.Reason, retaskCopyLeft)
	}
	if !strings.Contains(in.Error(), "\nclaude stop 9f8e7d6c\nclaude rm 9f8e7d6c\n") {
		t.Errorf("the refusal's own text lost its lines: %q", in.Error())
	}
}

// An ambiguous-target detail lists the matches one per line, indented. The
// document carries each match, trimmed, joined with "; ".
func TestEmitRefusalIfJSONKeepsAmbiguousMatches(t *testing.T) {
	const detail = "2 launch records match it:\n" +
		"  dispatch 0f1e2d3c-4b5a-4968-8776-655443322110: instance rs+work-0123abcd, session 11111111-2222-4333-8444-555555555555\n" +
		"  dispatch 9b1c2d3e-4f50-4a6b-8c7d-8e9fa0b1c2d3: instance rs+work-89abcdef, session 66666666-7777-4888-8999-aaaaaaaaaaaa"
	in := workerRefuse(verbResume, "work", retaskAmbiguousTarget, "%s", detail)
	var out bytes.Buffer
	emitRefusalIfJSON(true, &out, verbResume, map[string]string{"target": "work"}, in)
	doc := decodeRefusal(t, out.Bytes())
	want := "2 launch records match it:" +
		"; dispatch 0f1e2d3c-4b5a-4968-8776-655443322110: instance rs+work-0123abcd, session 11111111-2222-4333-8444-555555555555" +
		"; dispatch 9b1c2d3e-4f50-4a6b-8c7d-8e9fa0b1c2d3: instance rs+work-89abcdef, session 66666666-7777-4888-8999-aaaaaaaaaaaa"
	if doc.Detail != want {
		t.Errorf("detail = %q, want %q", doc.Detail, want)
	}
	if doc.Reason != retaskAmbiguousTarget {
		t.Errorf("reason = %q, want %q", doc.Reason, retaskAmbiguousTarget)
	}
}

// A documentedError's document carries its named detail, never its text,
// while the error keeps its text and what it wraps.
func TestEmitRefusalIfJSONTakesADocumentedErrorsDetail(t *testing.T) {
	inner := errors.New("launching claude: exit status 7: printed by the agent")
	in := &documentedError{err: fmt.Errorf("niwa: error: launching the resumed worker: %w", inner), detail: "launching the resumed worker failed"}
	var out bytes.Buffer
	if got := emitRefusalIfJSON(true, &out, verbResume, map[string]string{"target": "t"}, in); got != in {
		t.Fatalf("returned %v, want the same error value", got)
	}
	doc := decodeRefusal(t, out.Bytes())
	if doc.Detail != "launching the resumed worker failed" || doc.Reason != clidoc.ReasonFailed {
		t.Errorf("reason %q, detail %q", doc.Reason, doc.Detail)
	}
	if strings.Contains(out.String(), "printed by the agent") {
		t.Errorf("the document carries the error's text: %s", out.String())
	}
	if !errors.Is(in, inner) || !strings.Contains(in.Error(), "printed by the agent") {
		t.Errorf("the error lost its text or what it wraps: %v", in)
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
		id, err := launchreg.NewDispatchID(rand.Reader)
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
