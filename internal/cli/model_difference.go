package cli

import (
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/observe/sources"
)

// A wake starts a worker on the model saved with its job (retask) or held in
// its launch record (resume), which isn't always the one its session last ran
// on. The result names both when they differ. It only ever reports: nothing
// here refuses a wake, delays it past a bounded read or changes an exit code.

// The comparison words of a modelDifference.
const (
	modelsDifferent = "different"
	// modelsUnknown is two names niwa can't tell apart or together, such as
	// an alias it doesn't know. Both are given and no difference is claimed.
	modelsUnknown = "unknown"
)

// modelDifference is the models object of a niwa.retask/v1 or niwa.resume/v1
// document: the model the worker was started on and the one its session last
// ran on before that. There is none when niwa can tell no difference, or
// knows only one of the two.
type modelDifference struct {
	StartedOn  string `json:"started_on"`
	LastRanOn  string `json:"last_ran_on"`
	Comparison string `json:"comparison"`
}

// readModelDifference compares started, the model the worker is about to be
// started on, with the one the transcript at path last names. families are
// the agent's short model names. It has to run before the start, since the
// started worker writes to the same transcript. A transcript that can't be
// read, or names no model near its end, gives nil. So does a name without the
// shape of a model: the transcript's text is untrusted, and a name that
// passes can be printed as it is.
func readModelDifference(started, path string, families []string) *modelDifference {
	if !printableModel(started) {
		return nil
	}
	last, err := sources.ReadLastModel(path)
	if err != nil || !printableModel(last) {
		return nil
	}
	comparison := compareModels(started, last, families)
	if comparison == "" {
		return nil
	}
	return &modelDifference{StartedOn: started, LastRanOn: last, Comparison: comparison}
}

// printableModel reports whether m has the shape and length a launch record's
// model must have.
func printableModel(m string) bool {
	return len(m) <= launchplan.MaxRecordTokenLen && launchplan.RecordModelRe.MatchString(m)
}

// printModelDifference prints the plain output's one line about d, or nothing
// for nil.
func printModelDifference(out io.Writer, d *modelDifference) {
	if d == nil {
		return
	}
	note := ""
	if d.Comparison == modelsUnknown {
		note = " (niwa can't tell whether they are the same model)"
	}
	fmt.Fprintf(out, "  model: started on %s; the session last ran on %s%s\n", d.StartedOn, d.LastRanOn, note)
}

// compareModels says whether two model names differ: "" when niwa can tell no
// difference, modelsDifferent, or modelsUnknown. It compares models, not
// spellings. Case and a trailing context suffix ("[1m]") are ignored, and a
// short name ("opus") is the same as any version in its family, since niwa
// doesn't know which version the agent resolves it to. Two full ids differ by
// family or version; a snapshot date on only one of them says nothing.
func compareModels(a, b string, families []string) string {
	a, b = plainModelName(a), plainModelName(b)
	if a == b {
		return ""
	}
	ma, okA := parseModel(a, families)
	mb, okB := parseModel(b, families)
	switch {
	case !okA || !okB:
		return modelsUnknown
	case ma.family != mb.family:
		return modelsDifferent
	case ma.version == "" || mb.version == "":
		return ""
	case ma.version != mb.version:
		return modelsDifferent
	case ma.date != "" && mb.date != "" && ma.date != mb.date:
		return modelsUnknown
	}
	return ""
}

// modelSuffixRe is the context suffix a model name can end with.
var modelSuffixRe = regexp.MustCompile(`\[[^\[\]]*\]$`)

func plainModelName(m string) string {
	return modelSuffixRe.ReplaceAllString(strings.ToLower(m), "")
}

// fullModelRe is a full Claude model id: a family, a major version, and
// optionally a minor version and a snapshot date.
var fullModelRe = regexp.MustCompile(`^claude-([a-z]+)-([0-9]{1,2})(?:-([0-9]{1,2}))?(?:-([0-9]{8}))?$`)

// parsedModel is a model name niwa understands. A short name has no version.
type parsedModel struct {
	family, version, date string
}

// parseModel reads a short name in families, or a full id of one of them.
func parseModel(m string, families []string) (parsedModel, bool) {
	if slices.Contains(families, m) {
		return parsedModel{family: m}, true
	}
	p := fullModelRe.FindStringSubmatch(m)
	if p == nil || !slices.Contains(families, p[1]) {
		return parsedModel{}, false
	}
	minor := p[3]
	if minor == "" {
		minor = "0"
	}
	return parsedModel{family: p[1], version: p[2] + "." + minor, date: p[4]}, true
}
