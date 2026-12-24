package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

func handRefusalFixture() *handRefusal {
	scan := workspace.InstanceScan{
		InstanceName: "alpha",
		Repos: []workspace.RepoScan{{
			Name:   "app",
			Losses: []workspace.Loss{{Kind: workspace.LossStash, Detail: "1 stash entry"}},
		}},
	}
	v := removal.Verdict{Checks: []removal.Check{
		{Name: removal.CheckRepository, Paths: []string{"app"}, Evidence: "app: local tags no proof remote lists at the same object: tag v1"},
		{Name: removal.CheckOutside, Paths: []string{"results.csv"}, Evidence: "files outside every repository: results.csv"},
	}}
	return newHandRefusal("alpha", scan, v).withWaiver("--force destroys the instance anyway and deletes this work")
}

// A check's line is byte for byte what reap's kept line prints after the
// instance's name, because both come from removalpass.KeptCheckLine.
func TestHandRefusalCheckLinesAreReapsKeptLines(t *testing.T) {
	r := handRefusalFixture()
	text := r.Text(false)
	for _, c := range r.verdict.Checks {
		var kept bytes.Buffer
		reportKeptUnit(&kept, removalpass.KeptUnit{Name: "alpha", Check: c})
		want := strings.TrimSuffix(strings.TrimPrefix(kept.String(), "niwa: kept alpha: "), "\n")
		if !strings.Contains("\n"+text+"\n", "\n"+want+"\n") {
			t.Errorf("refusal has no line %q:\n%s", want, text)
		}
	}
}

func TestHandRefusalNamesTheWaiverOnlyAtATerminal(t *testing.T) {
	r := handRefusalFixture()
	if text := r.Text(false); strings.Contains(text, "--force") {
		t.Errorf("a refusal with no terminal names --force:\n%s", text)
	}
	text := r.Text(true)
	if !strings.HasSuffix(text, "--force destroys the instance anyway and deletes this work") {
		t.Errorf("at a terminal the waiver isn't the last line:\n%s", text)
	}
	// The next steps never name it.
	steps := text[strings.Index(text, "next steps:"):strings.LastIndex(text, "\n")]
	if strings.Contains(steps, "--force") {
		t.Errorf("a next step names --force:\n%s", steps)
	}
	for _, want := range []string{"niwa release add", "stash:"} {
		if !strings.Contains(steps, want) {
			t.Errorf("next steps don't hold %q:\n%s", want, steps)
		}
	}
}

func TestHandRefusalJSONCarriesAHeldLossPerCheck(t *testing.T) {
	r := handRefusalFixture()
	err := &handRefusalError{refusal: r}
	var out bytes.Buffer
	emitRefusalIfJSON(true, &out, "destroy", map[string]string{"instance": "alpha"}, err)
	var doc struct {
		Reason string `json:"reason"`
		Losses []struct {
			Kind     string   `json:"kind"`
			Check    string   `json:"check"`
			Evidence string   `json:"evidence"`
			Paths    []string `json:"paths"`
		} `json:"losses"`
	}
	if e := json.Unmarshal(out.Bytes(), &doc); e != nil {
		t.Fatalf("%v\n%s", e, out.String())
	}
	if doc.Reason != "unpushed-work" {
		t.Errorf("reason %q, want unpushed-work", doc.Reason)
	}
	var held int
	for _, l := range doc.Losses {
		if l.Kind != string(workspace.LossHeld) {
			continue
		}
		held++
		if l.Check == "" || l.Evidence == "" || len(l.Paths) == 0 {
			t.Errorf("held loss %+v lacks check, evidence or paths", l)
		}
	}
	if held != 2 {
		t.Errorf("%d held losses in %s; want 2", held, out.String())
	}
	if len(doc.Losses) != 3 || doc.Losses[0].Kind != "stash" {
		t.Errorf("losses %+v; want the scan's stash first, then the two held ones", doc.Losses)
	}
}

func TestHandRefusalEmptyWhenNothingKeepsTheInstance(t *testing.T) {
	r := newHandRefusal("alpha", workspace.InstanceScan{InstanceName: "alpha"}, removal.Verdict{Kind: removal.Reap})
	if !r.empty() {
		t.Fatal("a scan with no loss and a verdict with no check is not empty")
	}
	if handRefusalFixture().empty() {
		t.Fatal("a refusal with findings is empty")
	}
}

// A worktree whose status couldn't be read is a check that couldn't run, not
// a held item: the refusal answers could-not-check, names the worktree under
// its checks, and offers neither the way out nor the waiver. A worktree whose
// status listed changes is held.
func TestHandRefusalUnreadWorktreeIsCouldNotCheck(t *testing.T) {
	scan := workspace.InstanceScan{InstanceName: "alpha"}
	unread := []workspace.RepoScan{{Name: "app/wt", Skipped: "the worktree's status can't be read (exit 128); it goes with the instance directory"}}
	r := newHandRefusal("alpha", scan, removal.Verdict{}).
		withWorktrees(unread, map[string][]string{}).
		withWaiver("--force destroys the instance anyway and deletes this work").
		withWayOut("nothing was removed", cleanupWayOut("alpha"))
	if got := r.answer(); got != "could-not-check" {
		t.Errorf("answer = %q, want could-not-check", got)
	}
	checks := r.failedChecks()
	if len(checks) != 1 || !strings.Contains(checks[0].Attempted, "app/wt") {
		t.Errorf("failed checks = %+v, want one naming the worktree", checks)
	}
	text := r.Text(true)
	for _, forbidden := range []string{"--force", "discard", "destroy counted:"} {
		if strings.Contains(text, forbidden) {
			t.Errorf("refusal text has %q:\n%s", forbidden, text)
		}
	}
	if !strings.Contains(text, "a check couldn't run") {
		t.Errorf("headline doesn't say a check couldn't run:\n%s", text)
	}
	e := &handRefusalError{refusal: r}
	if e.RefusalReason() != "check-failed" || strings.Contains(e.RefusalDetail(), "discard") {
		t.Errorf("reason %q detail %q, want check-failed with no discard", e.RefusalReason(), e.RefusalDetail())
	}

	dirty := []workspace.RepoScan{{Name: "app/wt", Skipped: "the worktree has changes: modified a.txt"}}
	r = newHandRefusal("alpha", scan, removal.Verdict{}).
		withWorktrees(dirty, map[string][]string{"app/wt": {"modified a.txt"}})
	if got := r.answer(); got != "held" {
		t.Errorf("answer for a dirty worktree = %q, want held", got)
	}
	if text := r.Text(false); !strings.Contains(text, "app/wt: the worktree has changes") || !strings.Contains(text, "dirty or untracked files:") {
		t.Errorf("a dirty worktree isn't named with its next step:\n%s", text)
	}
}

// A directory with no instance record that is kept only because a check
// couldn't run says so, and its next step is the retry, not copying out work
// it was never found to hold.
func TestHandRefusalUnlistedCheckFailedOnlyIsCouldNotCheck(t *testing.T) {
	scan := workspace.InstanceScan{InstanceName: "stray"}
	v := removal.Verdict{Checks: []removal.Check{{Name: removal.CheckOutside, Class: removal.KeepCouldNotCheck, Evidence: "the walk couldn't read stray/x"}}}
	r := newHandRefusal("stray", scan, v).asUnlisted()
	text := r.Text(false)
	if strings.Contains(text, "holds work") || !strings.Contains(text, "directory stray was kept because a check couldn't run") {
		t.Errorf("headline is wrong:\n%s", text)
	}
	if steps := r.nextSteps(); len(steps) != 1 || steps[0] != retryStep {
		t.Errorf("next steps = %q, want the retry alone", steps)
	}
}

// The --force line names the instance directory, as it always has, not the
// name the state file inside the instance records. The two differ only when
// someone renamed the directory.
func TestDestroyInstance_TheForceLineNamesTheDirectory(t *testing.T) {
	root := resetPair(t)
	held := filepath.Join(root, "held")
	commitUnpushed(t, filepath.Join(held, "app"))
	state, err := workspace.LoadState(held)
	if err != nil {
		t.Fatal(err)
	}
	state.InstanceName = "elsewhere"
	if err := workspace.SaveState(held, state); err != nil {
		t.Fatal(err)
	}
	worktrees := removalpass.NewDestroyWorktrees(context.Background(), root, held, false)
	defer worktrees.Close()
	_, err = judgeInstanceWork(context.Background(), io.Discard, removalpass.VerbDestroy, root, held, worktrees, nil, false)
	var refused *handRefusalError
	if !errors.As(err, &refused) {
		t.Fatalf("judgeInstanceWork = %v, want a refusal", err)
	}
	if got := refused.refusal.waiver; !strings.Contains(got, "niwa destroy --force held") || strings.Contains(got, "elsewhere") {
		t.Errorf("the force line = %q, want it to name held", got)
	}
}

// Every next step names the command the refusal is worded for.
func TestHandRefusal_NextStepsNameTheCommand(t *testing.T) {
	v := removal.Verdict{Checks: []removal.Check{{Name: removal.CheckRecords, Paths: []string{".niwa"}, Evidence: "unreadable"}}}
	for _, verb := range []removalpass.InstanceVerb{removalpass.VerbDestroy, verbReset} {
		r := newHandRefusal("alpha", workspace.InstanceScan{InstanceName: "alpha"}, v).forVerb(verb, "alpha")
		steps := strings.Join(r.nextSteps(), "\n")
		if !strings.Contains(steps, "run "+verb.Cmd+" again") || strings.Contains(steps, stepVerb) {
			t.Errorf("%s: next steps = %q", verb.Cmd, steps)
		}
	}
}
