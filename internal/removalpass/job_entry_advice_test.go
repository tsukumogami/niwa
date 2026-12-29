package removalpass

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// jobEntryTerms is when niwa says a job entry it can't use may go, and what to do
// where a person can't tell.
const jobEntryTerms = "only once nobody uses its session, its work is over and niwa owes it no wake, and leave it when unsure (see niwa's guide held-sessions.md)"

// jobEntrySection is what the guide says before a person clears a job entry.
func jobEntrySection(t *testing.T) string {
	t.Helper()
	guide, err := os.ReadFile(filepath.Join("..", "..", "docs", "guides", "held-sessions.md"))
	must(t, err)
	_, section, ok := strings.Cut(string(guide), "\n### Before you clear a job entry\n")
	if !ok {
		t.Fatal("the guide has no section on what to look at before a job entry is cleared")
	}
	section, _, _ = strings.Cut(section, "\n## ")
	return strings.Join(strings.Fields(section), " ")
}

// mayClearJobEntry follows the guide's section for a stopped session that nobody has
// open and whose work somebody takes to be over: it looks for a wake under each id
// the entry at file gives.
func mayClearJobEntry(t *testing.T, home, file string) bool {
	t.Helper()
	section := jobEntrySection(t)
	for _, says := range []string{"`sessionId`", "`resumeSessionId`", "`~/.niwa/observer/unstick/`", "`pending_wake`", "`dropped_wake`", "`in_flight`", "leave the entry"} {
		if !strings.Contains(section, says) {
			t.Fatalf("the guide's section doesn't say %s", says)
		}
	}
	data, err := os.ReadFile(file)
	must(t, err)
	var entry struct{ SessionID, ResumeSessionID string }
	if json.Unmarshal(data, &entry) != nil || entry.SessionID == "" {
		return false
	}
	for _, id := range []string{entry.SessionID, entry.ResumeSessionID} {
		state, err := os.ReadFile(filepath.Join(home, ".niwa", "observer", "unstick", id+".json"))
		if os.IsNotExist(err) {
			continue
		}
		must(t, err)
		for _, field := range []string{"pending_wake", "dropped_wake", "in_flight"} {
			if strings.Contains(string(state), `"`+field+`"`) {
				return false
			}
		}
	}
	return true
}

// The advice on a job entry niwa can't use, followed for a stopped session that is
// still owed a wake, leaves the entry, and niwa still finds the wake. Without the
// entry it wouldn't.
func TestOpenHold_TheAdviceOnAJobEntryKeepsAnOwedWake(t *testing.T) {
	f := newHeldFixture(t)
	home := filepath.Dir(f.claude)
	f.mapSession(t, f.instance, heldSession, heldDispatch)
	f.jobEntry(t, heldSession, f.instance, thirdSession)
	// Another entry has the same session go on under another id.
	other := filepath.Join(f.jobsDir(), "00000000")
	must(t, os.Mkdir(other, 0o700))
	must(t, os.WriteFile(filepath.Join(other, "state.json"), []byte(`{"sessionId":"`+heldSession+`","resumeSessionId":"`+runningSession+`"}`), 0o600))
	must(t, hostdir.EnsureObserverTree(home))
	stopped := f.made.Add(-1)
	must(t, observe.WriteUnstickState(home, thirdSession, observe.UnstickState{
		Updated: stopped, PendingWake: &observe.PendingWake{StoppedAt: stopped, TurnID: "call-1"},
	}))
	owed := func() string {
		mappings, _, err := workspace.ReadSessionStore(f.root)
		must(t, err)
		return itemsWhy(owedWakeItems(f.root, mappings, f.instance, f.instance, false)).Reason
	}
	before := owed()
	if !strings.Contains(before, "niwa stopped it") {
		t.Fatalf("no wake is owed before anybody follows the advice: %q", before)
	}

	why := OpenHold(f.ask(f.instance))
	_, advice, ok := strings.Cut(why.Reason, "clear the job entry ")
	entry, terms, named := strings.Cut(advice, " only once ")
	if !ok || !named || !strings.HasPrefix("only once "+terms, jobEntryTerms) {
		t.Fatalf("the reason doesn't say when the job entry may go: %s", why.Reason)
	}
	if want := filepath.Join(f.jobsDir(), heldSession[:8]); entry != want {
		t.Fatalf("the reason names %s, want %s", entry, want)
	}
	if mayClearJobEntry(t, home, filepath.Join(entry, "state.json")) {
		must(t, os.RemoveAll(entry))
	}
	if after := owed(); after != before {
		t.Errorf("after following the advice niwa says %q, want %q", after, before)
	}
	must(t, os.RemoveAll(entry))
	if after := owed(); after != "" {
		t.Errorf("without the entry niwa still finds the wake, so this test shows nothing: %s", after)
	}
}

// The text on a job entry reads on into what niwa can't tell because of it, and fits a
// reason. For an entry with a name it has its terms within the 200 characters some
// callers keep. For one whose name can't be shown the cut falls among them.
func TestJobEntryStep_FitsAReason(t *testing.T) {
	const jobs = "/home/somebody/.claude/jobs"
	const session = "11111111-1111-4111-8111-111111111111"
	for entry, start := range map[string]string{
		"11111111": "clear the job entry " + jobs + "/11111111 " + jobEntryTerms,
		"":         "a job entry in " + jobs + " can't be used and has a name that can't be shown; clear it " + jobEntryTerms,
	} {
		step := jobEntryStep(jobs, entry)
		if !strings.HasPrefix(step, start) {
			t.Errorf("the text is %q, want it to start with %q", step, start)
		}
		for _, then := range []string{
			", so whether another program has session " + session + " open can't be told",
			", so whether a program holds session " + session + " under another id can't be told",
		} {
			reason := openUntold(step + then).Reason
			if n := utf8.RuneCountInString(reason); n > VerdictEvidenceMax {
				t.Errorf("the reason has %d characters, more than %d: %s", n, VerdictEvidenceMax, reason)
			}
			if entry != "" && !strings.Contains(string([]rune(reason)[:200]), "and leave it when unsure") {
				t.Errorf("cut at 200 characters the reason loses its terms: %s", reason)
			}
		}
	}
}

// The guide shows the text as niwa prints it.
func TestJobEntryStep_IsInTheGuide(t *testing.T) {
	guide, err := os.ReadFile(filepath.Join("..", "..", "docs", "guides", "held-sessions.md"))
	must(t, err)
	want := "| `" + strings.Replace(jobEntryStep("<jobs>", "<entry>"), "<jobs>/<entry>", "<folder>", 1) + "` |"
	if !strings.Contains(string(guide), want) {
		t.Errorf("the guide has no line %s", want)
	}
	if !strings.Contains(want, jobEntryTerms) {
		t.Errorf("the text doesn't say when the entry may go: %s", want)
	}
}
