package functional

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/cucumber/godog"
)

// The steps of session-watcher-orphan.feature: an idle worker whose
// coordinator's session is deleted, named by the dispatches the lineage tree
// steps keep, and the decision lines the orphan path writes for it.

func registerObserveOrphanSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^the runner lists the session of "([^"]*)" as idle$`, theRunnerListsTheSessionOfAsIdle)
	ctx.Step(`^the session of "([^"]*)" is deleted from the Agent View$`, theSessionOfIsDeleted)
	ctx.Step(`^the session watcher's next pass decides "([^"]*)" with reason "([^"]*)" for the session of "([^"]*)" on "([^"]*)"$`, theNextPassDecidesForTheSessionOf)
	ctx.Step(`^the session watcher is restarted with (\d+) minutes passed since the parent of "([^"]*)" was first seen gone$`, theWatcherRestartsWithTheParentGoneLonger)
	ctx.Step(`^the newest decision for the session of "([^"]*)" names the session of "([^"]*)" as its parent$`, theNewestDecisionNamesTheParent)
	ctx.Step(`^the newest decision for the session of "([^"]*)" carries the message "([^"]*)" and the identity "([^"]*)"$`, theNewestDecisionCarriesTheMessage)
	ctx.Step(`^the newest decision for the session of "([^"]*)" names the owner "([^"]*)"$`, theNewestDecisionNamesTheOwner)
	ctx.Step(`^the session watcher's next pass writes no decision for the session of "([^"]*)"$`, theNextPassWritesNoDecisionFor)
}

// keptSession is the session id of the dispatch kept as name.
func keptSession(ctx context.Context, name string) (string, error) {
	s := getState(ctx)
	if s == nil {
		return "", fmt.Errorf("no test state")
	}
	k, err := kept(s, name)
	if err != nil {
		return "", err
	}
	if k.session == "" {
		return "", fmt.Errorf("the dispatch kept as %q has no session", name)
	}
	return k.session, nil
}

// theRunnerListsTheSessionOfAsIdle lists the kept dispatch's session as a
// live process whose turn ended: idle, with a pid. Its job state, which the
// fake claude wrote, holds no question for a person, so the watcher classes
// it "turn ended waiting on someone, idle".
func theRunnerListsTheSessionOfAsIdle(ctx context.Context, name string) error {
	id, err := keptSession(ctx, name)
	if err != nil {
		return err
	}
	return listRow(ctx, id, map[string]any{"state": "working", "pid": 4242, "status": "idle"})
}

func theSessionOfIsDeleted(ctx context.Context, name string) (context.Context, error) {
	id, err := keptSession(ctx, name)
	if err != nil {
		return ctx, err
	}
	return theDispatchSessionIsDeleted(ctx, id)
}

func theNextPassDecidesForTheSessionOf(ctx context.Context, decision, reason, name, class string) error {
	id, err := keptSession(ctx, name)
	if err != nil {
		return err
	}
	return theNextPassDecides(ctx, decision, reason, id, class)
}

// theWatcherRestartsWithTheParentGoneLonger stops the scenario's watcher,
// moves the worker's kept parent_gone_since back by minutes, the same as that
// much time passing on the observer's clock while it was down, and starts the
// watcher again.
func theWatcherRestartsWithTheParentGoneLonger(ctx context.Context, minutes int, name string) error {
	id, err := keptSession(ctx, name)
	if err != nil {
		return err
	}
	s, o, err := observeState(ctx)
	if err != nil {
		return err
	}
	if err := killSettledWatcher(s); err != nil {
		return err
	}
	path := filepath.Join(s.homeDir, ".niwa", "observer", "unstick", id+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("no unstick state for session %s: %w", id, err)
	}
	var st map[string]any
	if err := json.Unmarshal(data, &st); err != nil {
		return fmt.Errorf("the unstick state %s doesn't parse: %w", path, err)
	}
	note, _ := st["orphan"].(map[string]any)
	raw, _ := note["parent_gone_since"].(string)
	since, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return fmt.Errorf("the unstick state's orphan note has no parent_gone_since (%q): %s", raw, data)
	}
	note["parent_gone_since"] = since.Add(-time.Duration(minutes) * time.Minute).Format(time.RFC3339Nano)
	if data, err = json.Marshal(st); err != nil {
		return err
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return err
	}
	passes, err := passesOnDisk(s)
	if err != nil {
		return err
	}
	o.passesBefore = passes
	if err := runNiwa(s, s.workspaceRoot, "niwa observe log"); err != nil {
		return err
	}
	if s.exitCode != 0 {
		return fmt.Errorf("niwa observe log exited %d: %s", s.exitCode, s.stderr)
	}
	return nil
}

// newestDecisionFor is the newest decision line a pass after the last restart
// wrote for the kept dispatch's session.
func newestDecisionFor(ctx context.Context, name string) (map[string]any, string, error) {
	id, err := keptSession(ctx, name)
	if err != nil {
		return nil, "", err
	}
	s, o, err := observeState(ctx)
	if err != nil {
		return nil, "", err
	}
	d, _, out, err := sessionDecisions(s, o, id)
	if err != nil {
		return nil, "", err
	}
	if d == nil {
		return nil, "", fmt.Errorf("no decision for session %s since the restart:\n%s", id, out)
	}
	return d, out, nil
}

func theNewestDecisionNamesTheParent(ctx context.Context, name, parent string) error {
	d, _, err := newestDecisionFor(ctx, name)
	if err != nil {
		return err
	}
	want, err := keptSession(ctx, parent)
	if err != nil {
		return err
	}
	if d["parent"] != want {
		return fmt.Errorf("the decision names parent %v, want %s: %v", d["parent"], want, d)
	}
	return nil
}

// theNewestDecisionCarriesTheMessage checks the line carries the message's
// name and the identity, with {parent} standing for the parent's session id,
// and that the message's text is nowhere on the line.
func theNewestDecisionCarriesTheMessage(ctx context.Context, name, message, identity string) error {
	d, _, err := newestDecisionFor(ctx, name)
	if err != nil {
		return err
	}
	if d["message"] != message {
		return fmt.Errorf("the decision carries message %v, want %s: %v", d["message"], message, d)
	}
	parent, _ := d["parent"].(string)
	want := parent + identity[len("{parent}"):]
	var got []string
	ids, _ := d["identities"].([]any)
	for _, i := range ids {
		got = append(got, fmt.Sprint(i))
	}
	if !slices.Equal(got, []string{want}) {
		return fmt.Errorf("the decision's identities are %v, want [%s]", got, want)
	}
	return nil
}

func theNewestDecisionNamesTheOwner(ctx context.Context, name, owner string) error {
	d, _, err := newestDecisionFor(ctx, name)
	if err != nil {
		return err
	}
	owners, _ := d["owners"].([]any)
	if len(owners) != 1 || owners[0] != owner {
		return fmt.Errorf("the decision names owners %v, want [%s]: %v", d["owners"], owner, d)
	}
	return nil
}

// theNextPassWritesNoDecisionFor waits for the first pass after the last
// restart and checks it wrote no decision line for the kept dispatch's
// session.
func theNextPassWritesNoDecisionFor(ctx context.Context, name string) error {
	id, err := keptSession(ctx, name)
	if err != nil {
		return err
	}
	s, o, err := observeState(ctx)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		passes, err := passesOnDisk(s)
		if err != nil {
			return err
		}
		if passes > o.passesBefore {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the session watcher made no pass after the restart within thirty seconds")
		}
		time.Sleep(300 * time.Millisecond)
	}
	d, _, out, err := sessionDecisions(s, o, id)
	if err != nil {
		return err
	}
	if d != nil {
		return fmt.Errorf("a pass wrote a decision for session %s: %v\n%s", id, d, out)
	}
	return nil
}
