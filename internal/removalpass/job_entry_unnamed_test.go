package removalpass

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// unnamedEntry is the name of a job entry that can't be shown: it is one character
// that only turns the direction of the text.
const unnamedEntry = "\u202e"

// unnamedText is what niwa says of a job entry whose name it can't show.
const unnamedText = "a job entry in JOBS can't be used and has a name that can't be shown; clear it " + jobEntryTerms

// listJobEntries runs the command the guide gives for telling the job entries apart,
// and returns its lines.
func listJobEntries(t *testing.T) []string {
	t.Helper()
	guide, err := os.ReadFile(filepath.Join("..", "..", "docs", "guides", "held-sessions.md"))
	must(t, err)
	_, section, ok := strings.Cut(string(guide), "\n### Before you clear a job entry\n")
	_, after, found := strings.Cut(section, "\n```sh\n")
	command, _, ends := strings.Cut(after, "\n```\n")
	if !ok || !found || !ends {
		t.Fatal("the guide's section has no command that lists the job entries")
	}
	out, err := exec.Command("sh", "-c", command).CombinedOutput()
	if err != nil {
		t.Fatalf("the guide's command: %v\n%s", err, out)
	}
	return strings.Split(strings.TrimSpace(string(out)), "\n")
}

// The advice on a job entry whose name can't be shown, followed for a stopped session
// that is still owed a wake: the guide's command says which session the entry is of,
// the entry stays, and niwa still finds the wake. Without the entry it wouldn't.
func TestOpenHold_TheAdviceOnAnEntryWithoutANameKeepsAnOwedWake(t *testing.T) {
	f := newHeldFixture(t)
	home := filepath.Dir(f.claude)
	f.mapSession(t, f.instance, heldSession, heldDispatch)
	f.jobEntry(t, heldSession, f.instance, runningSession)
	// Another entry has the same session go on under another id.
	unnamed := filepath.Join(f.jobsDir(), unnamedEntry)
	must(t, os.Mkdir(unnamed, 0o700))
	must(t, os.WriteFile(filepath.Join(unnamed, "state.json"), []byte(`{"sessionId":"`+heldSession+`","resumeSessionId":"`+thirdSession+`"}`), 0o600))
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

	wantUntold(t, OpenHold(f.ask(f.instance)), strings.ReplaceAll(unnamedText, "JOBS", f.jobsDir()))

	// The entry that isn't named like the others is the one niwa means.
	var ids []string
	for _, line := range listJobEntries(t) {
		at, id, ok := strings.Cut(strings.TrimPrefix(line, f.jobsDir()+"/"), "/state.json:")
		if !ok {
			t.Fatalf("the guide's command lists %q", line)
		}
		if at != heldSession[:8] {
			if strings.Contains(at, unnamedEntry) || at == "" {
				t.Errorf("the guide's command doesn't write the name out: %q", line)
			}
			ids = append(ids, id)
		}
	}
	if len(ids) != 2 || !strings.Contains(ids[0], heldSession) || !strings.Contains(ids[1], thirdSession) {
		t.Fatalf("the guide's command gives the entry the ids %q", ids)
	}
	if mayClearJobEntry(t, home, filepath.Join(unnamed, "state.json")) {
		must(t, os.RemoveAll(unnamed))
	}
	if after := owed(); after != before {
		t.Errorf("after following the advice niwa says %q, want %q", after, before)
	}
	must(t, os.RemoveAll(unnamed))
	if after := owed(); after != "" {
		t.Errorf("without the entry niwa still finds the wake, so this test shows nothing: %s", after)
	}
}

// The guide shows this text too, as niwa prints it.
func TestJobEntryStep_WithoutANameIsInTheGuide(t *testing.T) {
	guide, err := os.ReadFile(filepath.Join("..", "..", "docs", "guides", "held-sessions.md"))
	must(t, err)
	if want := "| `" + jobEntryStep("<folder>", "") + "` |"; !strings.Contains(string(guide), want) {
		t.Errorf("the guide has no line %s", want)
	}
}
