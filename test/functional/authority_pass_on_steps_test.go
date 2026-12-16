package functional

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cucumber/godog"
)

// The pass-on scenarios read the right from the workspace-root copy of a
// carrier's authority record, the one copy niwa counts it from.

func registerAuthorityPassOnSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^the first dispatch's root copy carries the pass-on right "([^"]*)" and an empty grant$`, theFirstDispatchsRootCopyCarriesThePassOnRight)
	ctx.Step(`^the check is bound with "([^"]*)" granted from exactly "([^"]*)" and point "([^"]*)" decided by "([^"]*)"$`, theCheckIsBoundWithGrant)
	ctx.Step(`^the check is bound with an empty grant and point "([^"]*)" decided by "([^"]*)" with author exclusion "([^"]*)" and a source ending in "([^"]*)"$`, theCheckIsBoundWithEmptyGrant)
}

// passOnCheckDoc is the part of a niwa.authority.check/v1 document the
// pass-on scenarios read.
type passOnCheckDoc struct {
	State string `json:"state"`
	Grant []struct {
		Authority string   `json:"authority"`
		Sources   []string `json:"sources"`
	} `json:"grant"`
	Points []struct {
		Point           string `json:"point"`
		Decider         string `json:"decider"`
		AuthorExclusion string `json:"author_exclusion"`
		Source          string `json:"source"`
	} `json:"points"`
}

// lastCheckDoc parses the last check's stdout after checking it exited 0
// and answered bound.
func lastCheckDoc(s *testState) (passOnCheckDoc, error) {
	var doc passOnCheckDoc
	if s.exitCode != 0 {
		return doc, fmt.Errorf("the check exited %d\n%s%s", s.exitCode, s.stdout, s.stderr)
	}
	if err := json.Unmarshal([]byte(s.stdout), &doc); err != nil {
		return doc, fmt.Errorf("the check printed no document: %v\n%s", err, s.stdout)
	}
	if doc.State != "bound" {
		return doc, fmt.Errorf("want state bound\n%s", s.stdout)
	}
	return doc, nil
}

func theCheckIsBoundWithGrant(ctx context.Context, authority, sources, point, decider string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	doc, err := lastCheckDoc(s)
	if err != nil {
		return err
	}
	if len(doc.Grant) != 1 || doc.Grant[0].Authority != authority || !slices.Equal(doc.Grant[0].Sources, strings.Split(sources, ",")) {
		return fmt.Errorf("want a grant of only %s from exactly %s\n%s", authority, sources, s.stdout)
	}
	if len(doc.Points) != 1 || doc.Points[0].Point != point || doc.Points[0].Decider != decider {
		return fmt.Errorf("want point %s decided by %s\n%s", point, decider, s.stdout)
	}
	return nil
}

func theCheckIsBoundWithEmptyGrant(ctx context.Context, point, decider, exclusion, sourceSuffix string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	doc, err := lastCheckDoc(s)
	if err != nil {
		return err
	}
	if doc.Grant == nil || len(doc.Grant) != 0 {
		return fmt.Errorf("want an empty grant\n%s", s.stdout)
	}
	if len(doc.Points) != 1 || doc.Points[0].Point != point || doc.Points[0].Decider != decider ||
		doc.Points[0].AuthorExclusion != exclusion || !strings.HasSuffix(doc.Points[0].Source, sourceSuffix) {
		return fmt.Errorf("want point %s decided by %s, author exclusion %s, source ending in %q\n%s", point, decider, exclusion, sourceSuffix, s.stdout)
	}
	return nil
}

// theFirstDispatchsRootCopyCarriesThePassOnRight reads the first dispatch's
// record copy under .niwa-lineage-authority and checks that its pass_on
// member names exactly the authority given, and its grant is empty.
func theFirstDispatchsRootCopyCarriesThePassOnRight(ctx context.Context, authority string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	if s.authority.firstInstance == "" {
		return fmt.Errorf("no first dispatch is kept")
	}
	data, err := os.ReadFile(filepath.Join(s.authority.firstInstance, ".niwa", "authority.json"))
	if err != nil {
		return err
	}
	var inst struct {
		DispatchID string `json:"dispatch_id"`
	}
	if err := json.Unmarshal(data, &inst); err != nil || inst.DispatchID == "" {
		return fmt.Errorf("no dispatch id in the first dispatch's record (%v)", err)
	}
	data, err = os.ReadFile(filepath.Join(s.workspaceRoot, ".niwa-lineage-authority", inst.DispatchID+".json"))
	if err != nil {
		return err
	}
	var rec struct {
		Grant  []json.RawMessage `json:"grant"`
		PassOn []struct {
			Authority string `json:"authority"`
			Since     string `json:"since"`
		} `json:"pass_on"`
	}
	if err := json.Unmarshal(data, &rec); err != nil {
		return fmt.Errorf("the root copy doesn't parse: %v\n%s", err, data)
	}
	if len(rec.PassOn) != 1 || rec.PassOn[0].Authority != authority || rec.PassOn[0].Since == "" {
		return fmt.Errorf("want pass_on naming only %s with a since time, the root copy holds\n%s", authority, data)
	}
	if rec.Grant == nil || len(rec.Grant) != 0 {
		return fmt.Errorf("want an empty grant, the root copy holds\n%s", data)
	}
	return nil
}
