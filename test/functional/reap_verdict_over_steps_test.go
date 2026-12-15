package functional

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"
)

// registerReapVerdictOverSteps wires the steps the verdict-only over
// scenarios use: the over object of the dispatch instance's unit in a
// niwa.verdicts/v1 document, and whether the instance carries a mark.
func registerReapVerdictOverSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^the verdicts document gives the dispatch instance the verdict "(keep|reap)" with over state "([a-z-]+)", answer "([a-z_]*)" and (a|no) mark$`, theVerdictsDocumentGivesTheOver)
	ctx.Step(`^the dispatch instance carries no retire mark$`, theDispatchInstanceCarriesNoMark)
}

// verdictOverObject mirrors the over object of a niwa.verdicts/v1 unit, so
// a strict decode fails on a field the reference page doesn't name.
type verdictOverObject struct {
	State  string `json:"state"`
	Answer string `json:"answer"`
	Exit   *int   `json:"exit"`
	Reason string `json:"reason"`
	Note   string `json:"note"`
	Mark   *struct {
		Schema          string `json:"schema"`
		InstanceName    string `json:"instance_name"`
		InstanceCreated string `json:"instance_created"`
		MarkedAt        string `json:"marked_at"`
		MarkedBy        struct {
			Niwa   string `json:"niwa"`
			Writer string `json:"writer"`
		} `json:"marked_by"`
		Basis struct {
			Sessions []string `json:"sessions"`
			Branches []struct {
				Repo string `json:"repo"`
				Name string `json:"name"`
				Head string `json:"head"`
			} `json:"branches"`
		} `json:"basis"`
	} `json:"mark"`
}

func theVerdictsDocumentGivesTheOver(ctx context.Context, verdict, state, answer, mark string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	name, err := verdictUnitName(s, "dispatch instance")
	if err != nil {
		return err
	}
	dec := json.NewDecoder(strings.NewReader(s.stdout))
	dec.DisallowUnknownFields()
	var doc verdictsDocument
	if err := dec.Decode(&doc); err != nil {
		return fmt.Errorf("the output is not a niwa.verdicts/v1 document: %v\n%s", err, s.stdout)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return fmt.Errorf("data after the document (%v):\n%s", err, s.stdout)
	}
	for _, u := range doc.Units {
		if u.Instance != name {
			continue
		}
		if !u.Reached || u.Verdict != verdict {
			return fmt.Errorf("unit %s: verdict %q, reached %v; want %q, reached", name, u.Verdict, u.Reached, verdict)
		}
		odec := json.NewDecoder(strings.NewReader(string(u.Over)))
		odec.DisallowUnknownFields()
		var o *verdictOverObject
		if err := odec.Decode(&o); err != nil {
			return fmt.Errorf("unit %s: over %s doesn't decode: %v", name, u.Over, err)
		}
		if o == nil {
			return fmt.Errorf("unit %s: over is null; want state %q", name, state)
		}
		if o.State != state || o.Answer != answer {
			return fmt.Errorf("unit %s: over state %q, answer %q; want %q, %q", name, o.State, o.Answer, state, answer)
		}
		if (mark == "a") != (o.Mark != nil) {
			return fmt.Errorf("unit %s: over mark %+v; want %s mark", name, o.Mark, mark)
		}
		if o.Mark != nil && o.Mark.InstanceName != name {
			return fmt.Errorf("unit %s: the mark names instance %q", name, o.Mark.InstanceName)
		}
		return nil
	}
	return fmt.Errorf("the document has no unit %s:\n%s", name, s.stdout)
}

func theDispatchInstanceCarriesNoMark(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	inst, err := dispatchInstanceForStep(s)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(filepath.Join(inst, ".niwa", "retired.json")); !os.IsNotExist(err) {
		return fmt.Errorf("the dispatch instance carries a retire mark (%v)", err)
	}
	return nil
}
