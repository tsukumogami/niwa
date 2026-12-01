package clidoc

import (
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// pagePath is the reference page the package must agree with.
const pagePath = "../../docs/guides/program-results.md"

// The page's sections the test reads words from. Reason words and row states
// come from separate sections, so a row state such as ok is never read as a
// reason word the package lacks.
const (
	reasonSection   = "## Reason words"
	rowStateSection = "## Row states"
)

// pageKindPattern matches a document kind anywhere on the page.
var pageKindPattern = regexp.MustCompile("niwa\\.[a-z][a-z.]*/v[0-9]+")

// pageRowWord matches a table row whose first cell is one backticked word.
var pageRowWord = regexp.MustCompile("^\\| `([a-z][a-z0-9-]*)` \\|")

func readPage(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(pagePath)
	if err != nil {
		t.Fatalf("reading the reference page: %v", err)
	}
	return string(raw)
}

// pageSection returns the lines of the section headed exactly heading, up to
// the next heading of the same or a higher level.
func pageSection(t *testing.T, page, heading string) []string {
	t.Helper()
	lines := strings.Split(page, "\n")
	start := -1
	for i, l := range lines {
		if strings.TrimRight(l, " ") == heading {
			start = i + 1
			break
		}
	}
	if start < 0 {
		t.Fatalf("the reference page has no %q section", heading)
	}
	var out []string
	for _, l := range lines[start:] {
		if strings.HasPrefix(l, "# ") || strings.HasPrefix(l, "## ") {
			break
		}
		out = append(out, l)
	}
	return out
}

// tableWords returns the first-cell words of the table rows in lines.
func tableWords(lines []string) []string {
	var words []string
	for _, l := range lines {
		if m := pageRowWord.FindStringSubmatch(l); m != nil {
			words = append(words, m[1])
		}
	}
	return words
}

// compareSets fails the test for every word one side has and the other
// lacks.
func compareSets(t *testing.T, what string, pkg, page []string) {
	t.Helper()
	for _, msg := range setDifferences(what, pkg, page) {
		t.Error(msg)
	}
}

// setDifferences describes every word one side has and the other lacks,
// naming which side lacks it: the package-only words first, then the
// page-only ones, each sorted.
func setDifferences(what string, pkg, page []string) []string {
	inPkg := map[string]bool{}
	for _, w := range pkg {
		inPkg[w] = true
	}
	inPage := map[string]bool{}
	for _, w := range page {
		inPage[w] = true
	}
	var missingFromPage, missingFromPkg []string
	for w := range inPkg {
		if !inPage[w] {
			missingFromPage = append(missingFromPage, w)
		}
	}
	for w := range inPage {
		if !inPkg[w] {
			missingFromPkg = append(missingFromPkg, w)
		}
	}
	sort.Strings(missingFromPage)
	sort.Strings(missingFromPkg)
	var msgs []string
	for _, w := range missingFromPage {
		msgs = append(msgs, fmt.Sprintf("%s %q is in internal/clidoc but missing from %s", what, w, pagePath))
	}
	for _, w := range missingFromPkg {
		msgs = append(msgs, fmt.Sprintf("%s %q is named on %s but internal/clidoc lacks it", what, w, pagePath))
	}
	return msgs
}

func TestPageNamesEveryKind(t *testing.T) {
	page := readPage(t)
	compareSets(t, "kind", Kinds(), pageKindPattern.FindAllString(page, -1))
}

func TestPageListsEveryReasonWord(t *testing.T) {
	page := readPage(t)
	var pkg []string
	for _, r := range Reasons() {
		pkg = append(pkg, r.Word)
	}
	onPage := tableWords(pageSection(t, page, reasonSection))
	compareSets(t, "reason word", pkg, onPage)
	seen := map[string]bool{}
	for _, w := range onPage {
		if seen[w] {
			t.Errorf("reason word %q is listed twice on the page", w)
		}
		seen[w] = true
	}
}

// pageRowMeanings maps each reason word in lines to its row's last cell, the
// meaning.
func pageRowMeanings(lines []string) map[string]string {
	out := map[string]string{}
	for _, l := range lines {
		m := pageRowWord.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		cells := strings.Split(strings.Trim(strings.TrimSpace(l), "|"), "|")
		out[m[1]] = cells[len(cells)-1]
	}
	return out
}

// normalizeMeaning drops backticks, surrounding space and a closing period,
// so a page row and the package's meaning compare as text.
func normalizeMeaning(s string) string {
	s = strings.ReplaceAll(s, "`", "")
	return strings.TrimSuffix(strings.TrimSpace(s), ".")
}

// Every reason's meaning in the package is its page row's text, so the
// fallback detail a document carries says what the page says.
func TestPageRowMeaningsMatchThePackage(t *testing.T) {
	onPage := pageRowMeanings(pageSection(t, readPage(t), reasonSection))
	for _, r := range Reasons() {
		row, ok := onPage[r.Word]
		if !ok {
			// TestPageListsEveryReasonWord reports a word the page lacks.
			continue
		}
		if got, want := normalizeMeaning(r.Meaning), normalizeMeaning(row); got != want {
			t.Errorf("reason %q means %q in internal/clidoc but %q on %s", r.Word, got, want, pagePath)
		}
	}
}

// The meaning check compares text, not just words: a row whose meaning
// differs from the package's is reported.
func TestTheMeaningCheckReportsADifference(t *testing.T) {
	rows := pageRowMeanings([]string{
		"| `busy` | retask | The worker is in the middle of a `turn` |",
	})
	if got := normalizeMeaning(rows["busy"]); got != normalizeMeaning(ReasonMeaning("busy")) {
		t.Errorf("a matching row normalizes to %q, want %q", got, normalizeMeaning(ReasonMeaning("busy")))
	}
	rows = pageRowMeanings([]string{
		"| `busy` | retask | The worker is idle |",
	})
	if normalizeMeaning(rows["busy"]) == normalizeMeaning(ReasonMeaning("busy")) {
		t.Error("a differing row normalizes to the package's meaning")
	}
}

// niwa dispatch has no --json, so the page never documents one: no dispatch
// kind, no dispatch command in a refusal and no dispatch-only reason.
func TestPageDocumentsNoDispatchJSON(t *testing.T) {
	page := readPage(t)
	for _, s := range []string{
		"niwa dispatch --json",
		"niwa.dispatch/",
		"`dispatch`",
		"detach-required",
		"session-unknown",
	} {
		if strings.Contains(page, s) {
			t.Errorf("the reference page mentions %q, but niwa dispatch has no --json", s)
		}
	}
}

func TestPageListsEveryRowState(t *testing.T) {
	page := readPage(t)
	compareSets(t, "row state", RowStates(), tableWords(pageSection(t, page, rowStateSection)))
}

// The sync check itself: a reason word added to the package without the page
// is reported, and so is a word the page names that the package lacks.
func TestTheSyncCheckReportsADifference(t *testing.T) {
	page := readPage(t)
	onPage := tableWords(pageSection(t, page, reasonSection))
	var pkg []string
	for _, r := range Reasons() {
		pkg = append(pkg, r.Word)
	}

	added := setDifferences("reason word", append(pkg, "brand-new-word"), onPage)
	if len(added) != 1 || !strings.Contains(added[0], `"brand-new-word"`) || !strings.Contains(added[0], "missing from") {
		t.Errorf("a package-only word reported as %q", added)
	}

	dropped := setDifferences("reason word", pkg[1:], onPage)
	if len(dropped) != 1 || !strings.Contains(dropped[0], `"`+pkg[0]+`"`) || !strings.Contains(dropped[0], "lacks it") {
		t.Errorf("a page-only word reported as %q", dropped)
	}
}

// The row-state section's words never reach the reason check: ok is on the
// page as a row state and isn't a reason word.
func TestRowStatesAreReadApartFromReasons(t *testing.T) {
	page := readPage(t)
	for _, w := range tableWords(pageSection(t, page, reasonSection)) {
		if w == RowOK {
			t.Fatalf("the reason section lists the row state %q", w)
		}
	}
	found := false
	for _, w := range tableWords(pageSection(t, page, rowStateSection)) {
		if w == RowOK {
			found = true
		}
	}
	if !found {
		t.Fatalf("the row-state section doesn't list %q", RowOK)
	}
}
