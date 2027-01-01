package clidoc

import (
	"fmt"
	"os"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/attribution"
)

// pagePath is the reference page the package must agree with.
const pagePath = "../../docs/guides/program-results.md"

// The page's sections the test reads words from. Reason words and row states
// come from separate sections, so a row state such as ok is never read as a
// reason word the package lacks.
const (
	reasonSection      = "## Reason words"
	rowStateSection    = "## Row states"
	stepSection        = "## Steps"
	outcomeSection     = "## Outcomes"
	cloneReasonSection = "## Clone reasons"
	unitStateSection   = "## Unit states"
	overStateSection   = "## Over states"
	itemKindSection    = "## Verdict item kinds"
	exitCodeSection    = "## Exit codes"
	// wakeUnknownSection is read apart from the reason words, since
	// config-unreadable is both a refusal word and an unknown reason.
	wakeUnknownSection = "## Wake unknown reasons"
	wakeHoldSection    = "## Wake hold reasons"
	// The stop sections are read apart: a cause is often its own reason, so
	// some words stand in both.
	stopCauseSection  = "## Stop causes"
	stopReasonSection = "## Stop decision reasons"
)

// pageExitRow matches an exit code table row, whose first cell is the code.
var pageExitRow = regexp.MustCompile("^\\| ([0-9]+) \\|")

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

// The Attribution section's table lists the object's JSON fields, and the
// section names each kind it can carry.
func TestPageDescribesTheAttributionObject(t *testing.T) {
	lines := pageSection(t, readPage(t), "## Attribution")
	var fields []string
	typ := reflect.TypeOf(attribution.Attribution{})
	for i := 0; i < typ.NumField(); i++ {
		name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
		fields = append(fields, name)
	}
	compareSets(t, "attribution field", fields, tableWords(lines))
	section := strings.Join(lines, "\n")
	for _, k := range []attribution.Kind{attribution.Person, attribution.Agent, attribution.Unknown} {
		if !strings.Contains(section, "`"+string(k)+"`") {
			t.Errorf("the Attribution section doesn't name the kind %q", k)
		}
	}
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
		"| `instance-gone` | retask | The `instance` directory is gone |",
	})
	if got := normalizeMeaning(rows["instance-gone"]); got != normalizeMeaning(ReasonMeaning("instance-gone")) {
		t.Errorf("a matching row normalizes to %q, want %q", got, normalizeMeaning(ReasonMeaning("instance-gone")))
	}
	rows = pageRowMeanings([]string{
		"| `instance-gone` | retask | The instance is there |",
	})
	if normalizeMeaning(rows["instance-gone"]) == normalizeMeaning(ReasonMeaning("instance-gone")) {
		t.Error("a differing row normalizes to the package's meaning")
	}
}

// The wake log's unknown reasons are the page's "Wake unknown reasons"
// table, word for word and meaning for meaning.
func TestPageListsEveryWakeUnknownReason(t *testing.T) {
	lines := pageSection(t, readPage(t), wakeUnknownSection)
	var pkg []string
	for _, r := range WakeUnknownReasons() {
		pkg = append(pkg, r.Word)
	}
	compareSets(t, "wake unknown reason", pkg, tableWords(lines))
	if len(pkg) != 15 {
		t.Errorf("%d wake unknown reasons, want the 15 the wake pass gives", len(pkg))
	}
	onPage := pageRowMeanings(lines)
	for _, r := range WakeUnknownReasons() {
		if row, ok := onPage[r.Word]; ok && normalizeMeaning(row) != normalizeMeaning(r.Meaning) {
			t.Errorf("wake unknown reason %q means %q in internal/clidoc but %q on %s", r.Word, normalizeMeaning(r.Meaning), normalizeMeaning(row), pagePath)
		}
	}
}

// The wake hold reasons are the page's "Wake hold reasons" table, word for
// word and meaning for meaning, and none is also a retask refusal word.
func TestPageListsEveryWakeHoldReason(t *testing.T) {
	lines := pageSection(t, readPage(t), wakeHoldSection)
	var pkg []string
	for _, r := range WakeHoldReasons() {
		pkg = append(pkg, r.Word)
	}
	compareSets(t, "wake hold reason", pkg, tableWords(lines))
	if len(pkg) != 33 {
		t.Errorf("%d wake hold reasons, want the 33 a wake record or log line can carry", len(pkg))
	}
	onPage := pageRowMeanings(lines)
	for _, r := range WakeHoldReasons() {
		if row, ok := onPage[r.Word]; ok && normalizeMeaning(row) != normalizeMeaning(r.Meaning) {
			t.Errorf("wake hold reason %q means %q in internal/clidoc but %q on %s", r.Word, normalizeMeaning(r.Meaning), normalizeMeaning(row), pagePath)
		}
	}
	refusal := map[string]bool{}
	for _, r := range Reasons() {
		refusal[r.Word] = true
	}
	for _, w := range pkg {
		if refusal[w] {
			t.Errorf("wake hold reason %q is also a retask refusal word", w)
		}
	}
}

// The words of a stopped session's decision line are the page's two stop
// tables, word for word, in order and meaning for meaning.
func TestPageListsEveryStopWord(t *testing.T) {
	for section, words := range map[string][]Reason{stopCauseSection: StopCauses(), stopReasonSection: StopReasons()} {
		lines := pageSection(t, readPage(t), section)
		var pkg []string
		for _, r := range words {
			pkg = append(pkg, r.Word)
		}
		compareSets(t, section, pkg, tableWords(lines))
		if !reflect.DeepEqual(pkg, tableWords(lines)) {
			t.Errorf("%s: the page's rows aren't in the package's order, or repeat one", section)
		}
		onPage := pageRowMeanings(lines)
		for _, r := range words {
			if row, ok := onPage[r.Word]; ok && normalizeMeaning(row) != normalizeMeaning(r.Meaning) {
				t.Errorf("%s: %q means %q in internal/clidoc but %q on %s", section, r.Word, normalizeMeaning(r.Meaning), normalizeMeaning(row), pagePath)
			}
		}
	}
}

func TestPageListsEveryRowState(t *testing.T) {
	page := readPage(t)
	compareSets(t, "row state", RowStates(), tableWords(pageSection(t, page, rowStateSection)))
}

// The progress stream's three closed sets each have their own section, read
// apart from the reason words, so failed as an outcome is never read as the
// reason word or the other way round.
func TestPageListsEveryStep(t *testing.T) {
	compareSets(t, "step", Steps(), tableWords(pageSection(t, readPage(t), stepSection)))
}

func TestPageListsEveryOutcome(t *testing.T) {
	compareSets(t, "outcome", Outcomes(), tableWords(pageSection(t, readPage(t), outcomeSection)))
}

func TestPageListsEveryCloneReason(t *testing.T) {
	compareSets(t, "clone reason", CloneReasons(), tableWords(pageSection(t, readPage(t), cloneReasonSection)))
}

func TestPageListsEveryUnitState(t *testing.T) {
	compareSets(t, "unit state", UnitStates(), tableWords(pageSection(t, readPage(t), unitStateSection)))
}

func TestPageListsEveryOverState(t *testing.T) {
	compareSets(t, "over state", OverStates(), tableWords(pageSection(t, readPage(t), overStateSection)))
}

func TestPageListsEveryVerdictCheckReason(t *testing.T) {
	compareSets(t, "verdict check reason", VerdictCheckReasons(), tableWords(pageSection(t, readPage(t), "## Verdict check reasons")))
}

func TestPageListsEveryVerdictItemKind(t *testing.T) {
	compareSets(t, "verdict item kind", VerdictItemKinds(), tableWords(pageSection(t, readPage(t), itemKindSection)))
}

// The "Each over object:" table on the page lists the over object's JSON
// fields, no more and no fewer.
func TestPageListsEveryOverField(t *testing.T) {
	page := readPage(t)
	i := strings.Index(page, "\nEach over object:\n")
	if i < 0 {
		t.Fatal("the reference page has no \"Each over object:\" table")
	}
	var onPage []string
	for _, l := range strings.Split(page[i:], "\n")[2:] {
		if !strings.HasPrefix(l, "|") {
			if len(onPage) > 0 {
				break
			}
			continue
		}
		if m := regexp.MustCompile("^\\| `([a-z_]+)` \\|").FindStringSubmatch(l); m != nil {
			onPage = append(onPage, m[1])
		}
	}
	compareSets(t, "over field", jsonFields(reflect.TypeOf(VerdictOver{})), onPage)
}

// The niwa.watch.draft/v1 section's table lists the document's JSON fields,
// no more and no fewer, in the struct's order.
func TestPageListsEveryWatchDraftField(t *testing.T) {
	checkKindFields(t, KindWatchDraft, jsonFields(reflect.TypeOf(WatchDraft{})))
}

// The niwa.watch.discard/v1 section's tables list the document's fields, then
// a review's, and the section names every step and outcome word.
func TestPageListsEveryWatchDiscardFieldAndWord(t *testing.T) {
	section := checkKindFields(t, KindWatchDiscard,
		append(jsonFields(reflect.TypeOf(WatchDiscard{})), jsonFields(reflect.TypeOf(WatchDiscardReview{}))...))
	for _, word := range append(WatchDiscardSteps(), WatchDiscarded, WatchKept) {
		if !strings.Contains(section, "`"+word+"`") {
			t.Errorf("the %s section doesn't name `%s`", KindWatchDiscard, word)
		}
	}
}

// checkKindFields checks that the tables of kind's section list exactly the
// fields want, in that order, and returns the section's text.
func checkKindFields(t *testing.T, kind string, want []string) string {
	t.Helper()
	lines := strings.Split(readPage(t), "\n")
	start := -1
	for i, l := range lines {
		if l == "### "+kind {
			start = i + 1
			break
		}
	}
	if start < 0 {
		t.Fatalf("the reference page has no %s section", kind)
	}
	var onPage, section []string
	for _, l := range lines[start:] {
		if strings.HasPrefix(l, "#") {
			break
		}
		section = append(section, l)
		if m := regexp.MustCompile("^\\| `([a-z_]+)` \\|").FindStringSubmatch(l); m != nil {
			onPage = append(onPage, m[1])
		}
	}
	compareSets(t, kind+" field", want, onPage)
	if strings.Join(want, " ") != strings.Join(onPage, " ") {
		t.Errorf("the page lists the fields as %v, want the document's order %v", onPage, want)
	}
	return strings.Join(section, "\n")
}

// The niwa.watch.review/v1 section does the same for its document, and names
// every field of a comment.
func TestPageListsEveryWatchReviewField(t *testing.T) {
	section := pageSection(t, readPage(t), "### "+KindWatchReview)
	row := regexp.MustCompile("^\\| `([a-z_]+)` \\|")
	var onPage []string
	comments := ""
	for _, l := range section {
		if strings.HasPrefix(l, "### ") {
			break // pageSection runs on to the next "## " heading
		}
		if m := row.FindStringSubmatch(l); m != nil {
			onPage = append(onPage, m[1])
			if m[1] == "comments" {
				comments = l
			}
		}
	}
	want := jsonFields(reflect.TypeOf(WatchReview{}))
	compareSets(t, "watch review field", want, onPage)
	if strings.Join(want, " ") != strings.Join(onPage, " ") {
		t.Errorf("the page lists the fields as %v, want the document's order %v", onPage, want)
	}
	for _, f := range jsonFields(reflect.TypeOf(ReviewComment{})) {
		if !strings.Contains(comments, "`"+f+"`") {
			t.Errorf("the comments row doesn't name a comment's %s", f)
		}
	}
}

// jsonFields is the JSON name of every field of the struct type t.
func jsonFields(t reflect.Type) []string {
	var out []string
	for i := 0; i < t.NumField(); i++ {
		name := strings.Split(t.Field(i).Tag.Get("json"), ",")[0]
		if name != "" && name != "-" {
			out = append(out, name)
		}
	}
	return out
}

func TestPageListsEveryExitStatus(t *testing.T) {
	var pkg []string
	for _, code := range ExitStatuses() {
		pkg = append(pkg, fmt.Sprint(code))
	}
	var onPage []string
	for _, l := range pageSection(t, readPage(t), exitCodeSection) {
		if m := pageExitRow.FindStringSubmatch(l); m != nil {
			onPage = append(onPage, m[1])
		}
	}
	compareSets(t, "exit status", pkg, onPage)
}

// The new sets go through the same check as the reason words: a word added to
// the package without the page, or dropped from it, is reported.
func TestTheStreamSetChecksReportADifference(t *testing.T) {
	page := readPage(t)
	for _, c := range []struct {
		what    string
		section string
		pkg     []string
	}{
		{"step", stepSection, Steps()},
		{"outcome", outcomeSection, Outcomes()},
		{"clone reason", cloneReasonSection, CloneReasons()},
	} {
		onPage := tableWords(pageSection(t, page, c.section))
		if added := setDifferences(c.what, append(append([]string(nil), c.pkg...), "brand-new-word"), onPage); len(added) != 1 {
			t.Errorf("%s: a package-only word reported as %q", c.what, added)
		}
		if dropped := setDifferences(c.what, c.pkg[1:], onPage); len(dropped) != 1 {
			t.Errorf("%s: a page-only word reported as %q", c.what, dropped)
		}
	}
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

// refusalSection is the refusal kind's section, which holds the command list
// and the request keys.
const refusalSection = "### niwa.refusal/v1"

// makeReasons are the reasons niwa workspace make refuses with before it
// writes anything.
var makeReasons = []string{
	ReasonReposEmpty, ReasonNameInvalid, ReasonRepoNameInvalid, ReasonDerivedNameInvalid,
	ReasonGroupNameInvalid, ReasonRepoNameDuplicate, ReasonDerivedNameDuplicate, ReasonURLEmpty,
	ReasonURLCredentials, ReasonURLInvalid, ReasonFolderInvalid, ReasonFolderNotEmpty,
	ReasonFolderInWorkspace, ReasonFolderInInstance, ReasonNameRegistered,
}

// makeRefusalGaps describes what the page lacks for workspace make's
// refusals: the command in the refusal's command row, its request-keys row
// naming name and folder, and a reason row for each of makeReasons that names
// the command. refusal is the refusal section's lines, reasons the reason
// section's.
func makeRefusalGaps(refusal, reasons []string) []string {
	var gaps []string
	commandRow, keysRow := false, false
	for _, l := range refusal {
		if strings.HasPrefix(l, "| `command` |") && strings.Contains(l, "`workspace make`") {
			commandRow = true
		}
		if strings.HasPrefix(l, "| `workspace make` |") && strings.Contains(l, "`name`") && strings.Contains(l, "`folder`") {
			keysRow = true
		}
	}
	if !commandRow {
		gaps = append(gaps, "the refusal's command row doesn't list `workspace make`")
	}
	if !keysRow {
		gaps = append(gaps, "the request keys have no `workspace make` row naming `name` and `folder`")
	}
	for _, r := range makeReasons {
		found := false
		for _, l := range reasons {
			if strings.HasPrefix(l, "| `"+r+"` |") && strings.Contains(l, "workspace make") {
				found = true
			}
		}
		if !found {
			gaps = append(gaps, fmt.Sprintf("no reason row for %s names workspace make", r))
		}
	}
	return gaps
}

func TestPageDocumentsWorkspaceMakeRefusals(t *testing.T) {
	page := readPage(t)
	for _, gap := range makeRefusalGaps(pageSection(t, page, refusalSection), pageSection(t, page, reasonSection)) {
		t.Error(gap)
	}
}

// The check reports a removed command entry, request-keys row or reason row.
func TestTheMakeRefusalCheckReportsAMissingRow(t *testing.T) {
	page := readPage(t)
	refusal := pageSection(t, page, refusalSection)
	reasons := pageSection(t, page, reasonSection)
	without := func(lines []string, prefix string) []string {
		var out []string
		for _, l := range lines {
			if !strings.HasPrefix(l, prefix) {
				out = append(out, l)
			}
		}
		return out
	}
	for _, c := range []struct {
		label            string
		refusal, reasons []string
	}{
		{"command row", without(refusal, "| `command` |"), reasons},
		{"request keys row", without(refusal, "| `workspace make` |"), reasons},
		{"reason row", refusal, without(reasons, "| `"+ReasonFolderInInstance+"` |")},
	} {
		if gaps := makeRefusalGaps(c.refusal, c.reasons); len(gaps) != 1 {
			t.Errorf("%s removed: reported %q, want one gap", c.label, gaps)
		}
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

// pageRowStarting is the page's table row whose first cell is the backticked
// word, among those that also contain with.
func pageRowStarting(page, word, with string) (string, bool) {
	for _, l := range strings.Split(page, "\n") {
		if strings.HasPrefix(l, "| `"+word+"` |") && strings.Contains(l, with) {
			return l, true
		}
	}
	return "", false
}

// The held loss's check, evidence and paths are each documented in a row that
// says they appear only on a held loss.
func TestPageDocumentsTheHeldLossFields(t *testing.T) {
	page := readPage(t)
	loss := reflect.TypeOf(Loss{})
	for _, name := range []string{"Check", "Evidence", "Paths"} {
		f, ok := loss.FieldByName(name)
		if !ok {
			t.Fatalf("Loss has no field %s", name)
		}
		word := strings.Split(f.Tag.Get("json"), ",")[0]
		if _, ok := pageRowStarting(page, word, "Only on a `held` loss"); !ok {
			t.Errorf("the page has no row for `%s` saying it is only on a `held` loss", word)
		}
	}
	if !strings.Contains(page, "| `held` |") {
		t.Error("the page's loss kinds don't list `held`")
	}
}

// The removal record's waived member is documented, with each field of a
// waived item named in its row.
func TestPageDocumentsTheRemovalRecordsWaivedField(t *testing.T) {
	page := readPage(t)
	row, ok := pageRowStarting(page, "waived", "")
	if !ok {
		t.Fatal("the page has no row for the removal record's `waived` member")
	}
	for _, word := range jsonFields(reflect.TypeOf(Waived{})) {
		if !strings.Contains(row, "`"+word+"`") {
			t.Errorf("the `waived` row doesn't name its `%s` field:\n%s", word, row)
		}
	}
}

// answerSection is the page's table of the answer each reason that keeps
// an instance stands for.
const answerSection = "## Removal answers by reason"

// pageAnswerText is how the page words an answer: the caller-supplied one
// lists both.
func pageAnswerText(answer string) string {
	if answer == AnswerByCaller {
		return "`" + AnswerHeld + "` or `" + AnswerCouldNotCheck + "`"
	}
	return "`" + answer + "`"
}

// Every reason the code's table maps to an answer is a row of the page's
// answer table with the same answer, and the page has no other.
func TestPageListsEveryReasonAnswer(t *testing.T) {
	lines := pageSection(t, readPage(t), answerSection)
	var pkg []string
	for _, r := range ReasonAnswers() {
		pkg = append(pkg, r.Reason)
	}
	compareSets(t, "reason answer", pkg, tableWords(lines))
	onPage := pageRowMeanings(lines)
	for _, r := range ReasonAnswers() {
		if row, ok := onPage[r.Reason]; ok && strings.TrimSpace(row) != pageAnswerText(r.Answer) {
			t.Errorf("reason %q answers %s in internal/clidoc but %s on %s", r.Reason, pageAnswerText(r.Answer), strings.TrimSpace(row), pagePath)
		}
	}
}

// reasonsThatKeepNothing are the reasons of the commands that remove an
// instance (cleanup and destroy) that don't keep one: adding a reason to the
// page's cleanup or destroy rows without an answer or a place here fails
// TestEveryKeepingReasonHasAnAnswer.
var reasonsThatKeepNothing = map[string]bool{
	"usage":             true,
	ReasonFailed:        true,
	"agent-unsupported": true,
	"workspace-unknown": true,
	"unknown-target":    true,
	"ambiguous-target":  true,
	ReasonNotDispatched: true,
	"invalid-record":    true,
	"instance-gone":     true,
	"instance-occupied": true,
	"transcript-gone":   true,
	"job-entry-gone":    true,
	// A wake that can't start.
	"transcript-dir-gone": true,
	"hooks-missing":       true,
	"dir-not-trusted":     true,
	// A folder or workspace the command couldn't start in.
	ReasonFolderMissing:    true,
	ReasonMidRefresh:       true,
	ReasonNotWorkspaceRoot: true,
	ReasonNotInWorkspace:   true,
	ReasonConfigUnreadable: true,
	ReasonConfigSyntax:     true,
	ReasonConfigInvalid:    true,
	// Who the caller is, decided before the instance is looked at.
	ReasonUnboundSession: true,
	ReasonSessionContext: true,
	ReasonCallerUnplaced: true,
	// A flag that needs a person at a terminal and didn't get one, or a
	// confirmation that was asked for and not given. What it was asked for has
	// an answer of its own.
	ReasonNoTerminal:   true,
	ReasonNotConfirmed: true,
	// Reasons of commands that don't remove an instance but list cleanup
	// among their commands for the session checks.
	"held-for-person": true,
}

// Every reason the page gives to cleanup or destroy has an answer in the
// code's table, or is named as keeping nothing: a reason added for either
// command can't skip the decision.
func TestEveryKeepingReasonHasAnAnswer(t *testing.T) {
	for _, l := range pageSection(t, readPage(t), reasonSection) {
		m := pageRowWord.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		cells := strings.Split(strings.Trim(strings.TrimSpace(l), "|"), "|")
		if len(cells) < 3 {
			continue
		}
		cmds := cells[1]
		if !strings.Contains(cmds, "cleanup") && !strings.Contains(cmds, "destroy") && !strings.Contains(cmds, "every command") {
			continue
		}
		word := m[1]
		if _, ok := AnswerOfReason(word); ok {
			continue
		}
		if a, _ := AnswerOfReason(word); a == AnswerByCaller {
			continue
		}
		if !reasonsThatKeepNothing[word] {
			t.Errorf("reason %q is given to cleanup or destroy on %s but has no answer in internal/clidoc's reason table; add it there and to the %q table, or to reasonsThatKeepNothing", word, pagePath, answerSection)
		}
	}
}

// A reason removed from the code's table, or a row removed from the page,
// is reported.
func TestTheAnswerCheckReportsAMissingRow(t *testing.T) {
	msgs := setDifferences("reason answer", []string{"unpushed-work", "check-failed"}, []string{"unpushed-work"})
	if len(msgs) != 1 || !strings.Contains(msgs[0], "check-failed") {
		t.Errorf("a row missing from the page was reported as %v", msgs)
	}
	msgs = setDifferences("reason answer", []string{"unpushed-work"}, []string{"unpushed-work", "check-failed"})
	if len(msgs) != 1 || !strings.Contains(msgs[0], "check-failed") {
		t.Errorf("a word missing from the code was reported as %v", msgs)
	}
	if a, decided := AnswerOfReason("unpushed-work"); a != AnswerHeld || !decided {
		t.Errorf("unpushed-work answers %q (decided %v), want held", a, decided)
	}
	if a, decided := AnswerOfReason("removal-gate"); a != AnswerByCaller || decided {
		t.Errorf("removal-gate answers %q (decided %v), want the caller's", a, decided)
	}
	// A mount in the instance is held under a word whose other cases are
	// could-not-check.
	if a, decided := AnswerOfReason("cleanup-incomplete"); a != AnswerByCaller || decided {
		t.Errorf("cleanup-incomplete answers %q (decided %v), want the caller's", a, decided)
	}
	if _, decided := AnswerOfReason("usage"); decided {
		t.Error("usage keeps no instance but has an answer")
	}
}

// The session listing's dispatch_role row names every word the field takes,
// and no other.
func TestPageListsEveryDispatchRole(t *testing.T) {
	var row string
	for _, l := range pageSection(t, readPage(t), "## Kinds") {
		if strings.HasPrefix(l, "| `dispatch_role` |") {
			row = l
			break
		}
	}
	if row == "" {
		t.Fatalf("%s has no dispatch_role row", pagePath)
	}
	// The code spans in the value cell: every odd piece of a split on
	// backticks.
	parts := strings.Split(strings.TrimPrefix(row, "| `dispatch_role` |"), "`")
	var words []string
	for i := 1; i < len(parts); i += 2 {
		words = append(words, parts[i])
	}
	compareSets(t, "dispatch role", DispatchRoles(), words)
}

// The session listing's session_role row names every word the field takes,
// and no other.
func TestPageListsEverySessionRole(t *testing.T) {
	var row string
	for _, l := range pageSection(t, readPage(t), "## Kinds") {
		if strings.HasPrefix(l, "| `session_role` |") {
			row = l
			break
		}
	}
	if row == "" {
		t.Fatalf("%s has no session_role row", pagePath)
	}
	parts := strings.Split(strings.TrimPrefix(row, "| `session_role` |"), "`")
	var words []string
	for i := 1; i < len(parts); i += 2 {
		words = append(words, parts[i])
	}
	compareSets(t, "session role", SessionRoles(), words)
}

// The review object's need and need_reason rows name every word each field
// takes, and no other.
func TestPageListsEveryReviewNeedWord(t *testing.T) {
	rows := map[string]string{}
	for _, l := range pageSection(t, readPage(t), "## Kinds") {
		for _, f := range []string{"need", "need_reason"} {
			if p := "| `" + f + "` |"; strings.HasPrefix(l, p) {
				rows[f] = strings.TrimPrefix(l, p)
			}
		}
	}
	for f, want := range map[string][]string{"need": ReviewNeeds(), "need_reason": ReviewNeedReasons()} {
		row, ok := rows[f]
		if !ok {
			t.Fatalf("%s has no %s row", pagePath, f)
		}
		parts := strings.Split(row, "`")
		var words []string
		for i := 1; i < len(parts); i += 2 {
			if f == "need_reason" && parts[i] == ReviewNeedUnavailable {
				continue // the row says which need it goes with
			}
			words = append(words, parts[i])
		}
		compareSets(t, f, want, words)
	}
}

// The page documents --session-role and its two words, and holds neither
// stale passage, whatever its line breaks.
func TestPageSessionRoleFilter(t *testing.T) {
	page := strings.Join(strings.Fields(readPage(t)), " ")
	for _, p := range StalePassagesAboutReviews {
		if strings.Contains(page, p) {
			t.Errorf("%s still holds %q", pagePath, p)
		}
	}
	for _, w := range SessionRoles() {
		if !strings.Contains(page, "`--session-role "+w+"`") {
			t.Errorf("%s doesn't document --session-role %s", pagePath, w)
		}
	}
}
