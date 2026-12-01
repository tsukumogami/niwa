package cli

import (
	"bytes"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
)

// An unpushed-work refusal carries the losses the scan found, in its
// niwa.refusal/v1 document, and prints no records.
func TestEmitRefusalIfJSONCarriesAnUnpushedWorkRefusalsLosses(t *testing.T) {
	losses := []clidoc.Loss{
		{Repo: "tools/app", Kind: "untracked", Detail: "notes.txt"},
		{Repo: "tools/lib", Kind: "unpushed", Detail: "branch main: 2 commits"},
	}
	in := &cleanupRefusal{
		workerRefusal: &workerRefusal{Verb: verbCleanup, Target: "alpha-1111aaaa", State: cleanupUnpushedWork, Detail: "instance alpha-1111aaaa holds work that isn't pushed"},
		losses:        losses,
	}
	var out bytes.Buffer
	got := emitRefusalIfJSON(true, &out, verbCleanup, map[string]string{"target": "alpha-1111aaaa"}, in)
	if got != error(in) {
		t.Fatalf("returned %v, want the same error value", got)
	}
	doc := decodeRefusal(t, out.Bytes())
	if doc.Reason != cleanupUnpushedWork {
		t.Fatalf("reason = %q, want %q", doc.Reason, cleanupUnpushedWork)
	}
	if !reflect.DeepEqual(doc.Losses, losses) {
		t.Fatalf("losses = %+v, want %+v", doc.Losses, losses)
	}
	if doc.Records != nil {
		t.Fatalf("records = %+v, want none", doc.Records)
	}
	if strings.Contains(out.String(), `"records"`) {
		t.Fatalf("the document prints a records member: %s", out.String())
	}
}

// A cleanup-incomplete refusal carries every record's outcome and prints no
// losses.
func TestEmitRefusalIfJSONCarriesACleanupIncompleteRefusalsRecords(t *testing.T) {
	records := []clidoc.RecordOutcome{
		{Name: cleanupRecordAgentEntry, Outcome: cleanupRemoved},
		{Name: cleanupRecordInstance, Outcome: cleanupFailed, Reason: "the instance directory couldn't be removed"},
		{Name: cleanupRecordSession, Outcome: cleanupNotAttempted},
	}
	in := &cleanupRefusal{
		workerRefusal: &workerRefusal{Verb: verbCleanup, Target: "alpha-1111aaaa", State: cleanupIncomplete, Detail: "cleanup stopped at the instance"},
		records:       records,
	}
	var out bytes.Buffer
	_ = emitRefusalIfJSON(true, &out, verbCleanup, map[string]string{"target": "alpha-1111aaaa"}, in)
	doc := decodeRefusal(t, out.Bytes())
	if doc.Reason != cleanupIncomplete {
		t.Fatalf("reason = %q, want %q", doc.Reason, cleanupIncomplete)
	}
	if doc.Detail != "cleanup stopped at the instance" {
		t.Fatalf("detail = %q", doc.Detail)
	}
	if !reflect.DeepEqual(doc.Records, records) {
		t.Fatalf("records = %+v, want %+v", doc.Records, records)
	}
	if strings.Contains(out.String(), `"losses"`) {
		t.Fatalf("the document prints a losses member: %s", out.String())
	}
}

// A refusal that doesn't implement refusalExtras prints neither member, even
// wrapped.
func TestEmitRefusalIfJSONPrintsNoExtrasForAPlainRefusal(t *testing.T) {
	in := workerRefuse(verbStop, "t", retaskStateUnknown, "no state")
	var out bytes.Buffer
	_ = emitRefusalIfJSON(true, &out, verbStop, map[string]string{"target": "t"}, in)
	for _, member := range []string{`"losses"`, `"records"`} {
		if strings.Contains(out.String(), member) {
			t.Fatalf("a plain refusal printed %s: %s", member, out.String())
		}
	}
}

// The extras are found through a wrapping error, as the reason is.
func TestEmitRefusalIfJSONFindsExtrasThroughAWrap(t *testing.T) {
	inner := &cleanupRefusal{
		workerRefusal: &workerRefusal{Verb: verbCleanup, Target: "t", State: cleanupUnpushedWork, Detail: "unpushed"},
		losses:        []clidoc.Loss{{Repo: "app", Kind: "dirty"}},
	}
	in := errors.Join(inner)
	var out bytes.Buffer
	_ = emitRefusalIfJSON(true, &out, verbCleanup, map[string]string{"target": "t"}, in)
	doc := decodeRefusal(t, out.Bytes())
	if doc.Reason != cleanupUnpushedWork || len(doc.Losses) != 1 || doc.Losses[0].Repo != "app" {
		t.Fatalf("reason %q, losses %+v", doc.Reason, doc.Losses)
	}
}
