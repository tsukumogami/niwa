package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/removal"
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
// instance's name, because both come from keptCheckLine.
func TestHandRefusalCheckLinesAreReapsKeptLines(t *testing.T) {
	r := handRefusalFixture()
	text := r.Text(false)
	for _, c := range r.verdict.Checks {
		var kept bytes.Buffer
		reportKeptUnit(&kept, keptUnit{Name: "alpha", Check: c})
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
