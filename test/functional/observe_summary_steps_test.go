package functional

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"

	"github.com/cucumber/godog"
)

// The steps that plant known cases and read the accuracy summary. A class
// has spaces in it, and `I run` splits its command on spaces, so these run
// niwa with the class as one argument.

func registerObserveSummarySteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^the next dispatch's session is "([^"]*)"$`, theNextDispatchsSessionIs)
	ctx.Step(`^session "([^"]*)" is planted as "([^"]*)"$`, sessionIsPlantedAs)
	ctx.Step(`^the accuracy summary scores session "([^"]*)" as planted "([^"]*)", (right|not judged)$`, theSummaryScoresThePlantedCase)
	ctx.Step(`^the accuracy summary's planted condition (passes|fails)$`, theSummarysPlantedConditionIs)
	ctx.Step(`^the planted case of session "([^"]*)" is retired because "([^"]*)"$`, thePlantedCaseIsRetired)
	ctx.Step(`^the accuracy summary lists session "([^"]*)" as retired because "([^"]*)"$`, theSummaryListsTheRetiredCase)
}

// runNiwaArgs runs niwa from the workspace root with args as given, never
// split again.
func runNiwaArgs(s *testState, args ...string) (string, error) {
	cmd := exec.Command(s.binPath, args...)
	cmd.Dir = s.workspaceRoot
	cmd.Env = s.buildEnv()
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("niwa %s: %v: %s", strings.Join(args, " "), err, stderr.String())
	}
	return stdout.String(), nil
}

// theNextDispatchsSessionIs pins the session id the installed fake claude
// records at its next launch, leaving the fake and any wrapper in front of it
// as they are.
func theNextDispatchsSessionIs(ctx context.Context, sessionID string) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	if s.pathPrefix == "" {
		return fmt.Errorf("no fake claude is installed")
	}
	s.envOverrides["FAKE_CLAUDE_SESSION_ID"] = sessionID
	return nil
}

func sessionIsPlantedAs(ctx context.Context, sessionID, class string) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	_, err = runNiwaArgs(s, "observe", "plant", sessionID, "--class", class)
	return err
}

// plantedSummary is the part of `niwa observe summary --json` these steps
// read.
type plantedSummary struct {
	Planted []struct {
		Session string `json:"session"`
		Want    string `json:"want"`
		Got     string `json:"got"`
		Judged  bool   `json:"judged"`
		Right   bool   `json:"right"`
	} `json:"planted"`
	Retired []struct {
		Session string `json:"session"`
		Reason  string `json:"reason"`
	} `json:"retired"`
	Conditions []struct {
		Name string `json:"name"`
		Pass bool   `json:"pass"`
	} `json:"conditions"`
}

func readPlantedSummary(ctx context.Context) (plantedSummary, string, error) {
	var sum plantedSummary
	s, _, err := observeState(ctx)
	if err != nil {
		return sum, "", err
	}
	out, err := runNiwaArgs(s, "observe", "summary", "--json")
	if err != nil {
		return sum, "", err
	}
	if err := json.Unmarshal([]byte(out), &sum); err != nil {
		return sum, out, fmt.Errorf("niwa observe summary --json printed no summary: %v:\n%s", err, out)
	}
	return sum, out, nil
}

func theSummaryScoresThePlantedCase(ctx context.Context, sessionID, class, verdict string) error {
	sum, out, err := readPlantedSummary(ctx)
	if err != nil {
		return err
	}
	for _, p := range sum.Planted {
		if p.Session != sessionID {
			continue
		}
		switch {
		case p.Want != class:
			return fmt.Errorf("session %s is planted as %q, want %q:\n%s", sessionID, p.Want, class, out)
		case verdict == "right" && (!p.Judged || !p.Right || p.Got != class):
			return fmt.Errorf("planted session %s got %q (judged %v, right %v), want %q:\n%s", sessionID, p.Got, p.Judged, p.Right, class, out)
		case verdict == "not judged" && (p.Judged || p.Right || p.Got != ""):
			return fmt.Errorf("planted session %s was judged (got %q, right %v) with no stop recorded:\n%s", sessionID, p.Got, p.Right, out)
		}
		return nil
	}
	return fmt.Errorf("the summary lists no planted case for session %s:\n%s", sessionID, out)
}

func theSummarysPlantedConditionIs(ctx context.Context, want string) error {
	sum, out, err := readPlantedSummary(ctx)
	if err != nil {
		return err
	}
	for _, c := range sum.Conditions {
		if c.Name != "every planted case classed as planted" {
			continue
		}
		if c.Pass != (want == "passes") {
			return fmt.Errorf("the planted condition reads pass %v, want it to %s:\n%s", c.Pass, want, out)
		}
		return nil
	}
	return fmt.Errorf("the summary has no planted condition:\n%s", out)
}

func thePlantedCaseIsRetired(ctx context.Context, sessionID, reason string) error {
	s, _, err := observeState(ctx)
	if err != nil {
		return err
	}
	_, err = runNiwaArgs(s, "observe", "plant", "--retire", sessionID, "--reason", reason)
	return err
}

// theSummaryListsTheRetiredCase checks session is listed as retired with
// reason and is no longer among the scored planted cases.
func theSummaryListsTheRetiredCase(ctx context.Context, sessionID, reason string) error {
	sum, out, err := readPlantedSummary(ctx)
	if err != nil {
		return err
	}
	for _, p := range sum.Planted {
		if p.Session == sessionID {
			return fmt.Errorf("retired session %s is still scored as a planted case:\n%s", sessionID, out)
		}
	}
	for _, r := range sum.Retired {
		if r.Session == sessionID {
			if r.Reason != reason {
				return fmt.Errorf("retired session %s has reason %q, want %q:\n%s", sessionID, r.Reason, reason, out)
			}
			return nil
		}
	}
	return fmt.Errorf("the summary lists no retired case for session %s:\n%s", sessionID, out)
}
