package functional

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/tsukumogami/niwa/internal/removal"
)

// registerReapSessionKeepSteps wires the steps the session-keep scenarios
// use: a dispatched session's launch record given a mode and a write time,
// every Codex rollout backdated, the verdict and kept-unit output read for
// one session's unit, and a digest of one session's unit and records.
func registerReapSessionKeepSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^every codex session was last worked in "([^"]*)" ago$`, everyCodexSessionWasLastWorkedInAgo)
	ctx.Step(`^the launch record of session "([^"]*)" has dispatch mode "([^"]*)" and was written "([^"]*)" ago$`, theLaunchRecordHasDispatchMode)
	ctx.Step(`^the launch record of session "([^"]*)" has no dispatch mode$`, theLaunchRecordHasNoDispatchMode)
	ctx.Step(`^the launch record of session "([^"]*)" has dispatch mode "([^"]*)"$`, theLaunchRecordKeepsItsTimeWithDispatchMode)
	ctx.Step(`^the output keeps the unit of session "([^"]*)" for its interactive mode set by dispatch, looking again 14 days after its launch record was written$`, theTextOutputKeepsForTheMode)
	ctx.Step(`^the output gives the unit of session "([^"]*)" the verdict "(keep|reap)"$`, theOutputGivesTheSessionUnitTheVerdict)
	ctx.Step(`^the verdicts document keeps the unit of session "([^"]*)" with a hold check for its interactive mode set by dispatch, review 14 days after its launch record was written and not due$`, theVerdictsDocumentKeepsForTheMode)
	ctx.Step(`^the verdicts document gives the unit of session "([^"]*)" the verdict "reap" with no hold check$`, theVerdictsDocumentReapsWithNoHold)
	ctx.Step(`^the error output has a kept-unit line for the unit of session "([^"]*)" naming its interactive mode and look-again date$`, theErrorOutputHasAKeptUnitLine)
	ctx.Step(`^the unit of session "([^"]*)" still exists$`, theSessionUnitStillExists)
	ctx.Step(`^the unit of session "([^"]*)" no longer exists$`, theSessionUnitNoLongerExists)
	ctx.Step(`^the unit and records of session "([^"]*)" are recorded$`, theSessionUnitAndRecordsAreRecorded)
	ctx.Step(`^the unit and records of session "([^"]*)" are unchanged$`, theSessionUnitAndRecordsAreUnchanged)
	ctx.Step(`^the niwa home directory is recorded$`, theNiwaHomeIsRecorded)
	ctx.Step(`^the niwa home directory is unchanged$`, theNiwaHomeIsUnchanged)
	registerReapSessionWaitSteps(ctx)
	registerReapKotoWaitSteps(ctx)
	registerReapClaudeKeepSteps(ctx)
}

// sessionKeepWrites is the launch record write time each step set, by
// session id, so a later step can work out the date it expects.
type sessionKeepWrites map[string]time.Time

type sessionKeepWritesKey struct{}
type sessionUnitDigestKey struct{ session string }
type niwaHomeDigestKey struct{}

func keepWrites(ctx context.Context) sessionKeepWrites {
	if w, ok := ctx.Value(sessionKeepWritesKey{}).(sessionKeepWrites); ok {
		return w
	}
	return sessionKeepWrites{}
}

// everyCodexSessionWasLastWorkedInAgo backdates every rollout under the
// scenario's CODEX_HOME, as theCodexSessionWasLastWorkedInAgo backdates one.
func everyCodexSessionWasLastWorkedInAgo(ctx context.Context, ago string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	d, err := time.ParseDuration(ago)
	if err != nil {
		return ctx, fmt.Errorf("parsing %q as a duration: %w", ago, err)
	}
	matches, err := filepath.Glob(filepath.Join(s.homeDir, ".codex", "sessions", "*", "*", "*", "rollout-*.jsonl"))
	if err != nil || len(matches) == 0 {
		return ctx, fmt.Errorf("no session records under the scenario's CODEX_HOME (%v)", err)
	}
	when := time.Now().Add(-d)
	for _, path := range matches {
		if err := os.Chtimes(path, when, when); err != nil {
			return ctx, fmt.Errorf("backdating the session record %s: %w", path, err)
		}
	}
	return ctx, nil
}

// sessionMappingFile reads the dispatch mapping niwa wrote for sessionID.
func sessionMappingFile(s *testState, sessionID string) (instancePath, dispatchID string, err error) {
	data, err := os.ReadFile(filepath.Join(s.workspaceRoot, ".niwa", "sessions", sessionID+".json"))
	if err != nil {
		return "", "", fmt.Errorf("reading the mapping for session %s: %w", sessionID, err)
	}
	var m struct {
		InstancePath string `json:"instance_path"`
		DispatchID   string `json:"dispatch_id"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return "", "", fmt.Errorf("parsing the mapping for session %s: %w", sessionID, err)
	}
	if m.InstancePath == "" {
		return "", "", fmt.Errorf("the mapping for session %s names no instance", sessionID)
	}
	return m.InstancePath, m.DispatchID, nil
}

// launchRecordFile is the path of the launch record for sessionID: the one
// its mapping's dispatch id names, or else the one carrying its session id.
func launchRecordFile(s *testState, sessionID string) (string, error) {
	_, dispatchID, err := sessionMappingFile(s, sessionID)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(s.workspaceRoot, ".niwa-launch")
	if dispatchID != "" {
		path := filepath.Join(dir, dispatchID+".json")
		if _, err := os.Stat(path); err == nil {
			return path, nil
		}
	}
	matches, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	for _, path := range matches {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var r struct {
			SessionID string `json:"session_id"`
		}
		if json.Unmarshal(data, &r) == nil && r.SessionID == sessionID {
			return path, nil
		}
	}
	return "", fmt.Errorf("no launch record for session %s under %s", sessionID, dir)
}

// editLaunchRecord rewrites the launch record of sessionID in place, every
// field it doesn't touch kept as written. Writing the existing file keeps its
// 0600 mode, which the record's checked read requires.
func editLaunchRecord(s *testState, sessionID string, edit func(map[string]any)) error {
	path, err := launchRecordFile(s, sessionID)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	rec := map[string]any{}
	if err := json.Unmarshal(data, &rec); err != nil {
		return fmt.Errorf("parsing %s: %w", path, err)
	}
	edit(rec)
	out, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, out, 0o600)
}

func theLaunchRecordHasDispatchMode(ctx context.Context, sessionID, mode, ago string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	d, err := time.ParseDuration(ago)
	if err != nil {
		return ctx, fmt.Errorf("parsing %q as a duration: %w", ago, err)
	}
	written := time.Now().Add(-d).UTC().Truncate(time.Second)
	if err := editLaunchRecord(s, sessionID, func(rec map[string]any) {
		rec["dispatch_mode"] = mode
		rec["written_at"] = written.Format(time.RFC3339)
	}); err != nil {
		return ctx, err
	}
	writes := sessionKeepWrites{}
	for k, v := range keepWrites(ctx) {
		writes[k] = v
	}
	writes[sessionID] = written
	return context.WithValue(ctx, sessionKeepWritesKey{}, writes), nil
}

func theLaunchRecordKeepsItsTimeWithDispatchMode(ctx context.Context, sessionID, mode string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	return editLaunchRecord(s, sessionID, func(rec map[string]any) { rec["dispatch_mode"] = mode })
}

func theLaunchRecordHasNoDispatchMode(ctx context.Context, sessionID string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	return editLaunchRecord(s, sessionID, func(rec map[string]any) { delete(rec, "dispatch_mode") })
}

// sessionUnitName is the name the verdict output gives sessionID's unit.
func sessionUnitName(s *testState, sessionID string) (string, error) {
	inst, _, err := sessionMappingFile(s, sessionID)
	if err != nil {
		return "", err
	}
	return filepath.Base(inst), nil
}

// expectedReview is the look-again date a mode keep for sessionID carries.
func expectedReview(ctx context.Context, sessionID string) (string, error) {
	written, ok := keepWrites(ctx)[sessionID]
	if !ok {
		return "", fmt.Errorf("no launch record write time was set for session %s", sessionID)
	}
	return written.Add(removal.KeepReview).UTC().Format(time.RFC3339), nil
}

func theTextOutputKeepsForTheMode(ctx context.Context, sessionID string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	name, err := sessionUnitName(s, sessionID)
	if err != nil {
		return err
	}
	review, err := expectedReview(ctx, sessionID)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(s.stdout, name+": keep\n") && !strings.Contains(s.stdout, "\n"+name+": keep\n") {
		return fmt.Errorf("output does not keep %s:\n%s", name, s.stdout)
	}
	want := "hold check: held by session " + sessionID + ": mode interactive, set by dispatch; look again " + review + "\n"
	if !strings.Contains(s.stdout, want) {
		return fmt.Errorf("output lacks %q:\n%s", want, s.stdout)
	}
	return nil
}

func theOutputGivesTheSessionUnitTheVerdict(ctx context.Context, sessionID, verdict string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	name, err := sessionUnitName(s, sessionID)
	if err != nil {
		return err
	}
	want := name + ": " + verdict + "\n"
	if !strings.HasPrefix(s.stdout, want) && !strings.Contains(s.stdout, "\n"+want) {
		return fmt.Errorf("output does not give %s the verdict %s:\n%s", name, verdict, s.stdout)
	}
	return nil
}

// verdictsUnit decodes the verdicts document strictly and returns the unit
// for sessionID.
func verdictsUnit(s *testState, sessionID string) (string, int, *verdictsDocument, error) {
	name, err := sessionUnitName(s, sessionID)
	if err != nil {
		return "", 0, nil, err
	}
	dec := json.NewDecoder(strings.NewReader(s.stdout))
	dec.DisallowUnknownFields()
	var doc verdictsDocument
	if err := dec.Decode(&doc); err != nil {
		return "", 0, nil, fmt.Errorf("the output is not a niwa.verdicts/v1 document: %v\n%s", err, s.stdout)
	}
	if doc.Schema != "niwa.verdicts/v1" {
		return "", 0, nil, fmt.Errorf("schema %q, want niwa.verdicts/v1", doc.Schema)
	}
	for i, u := range doc.Units {
		if u.Instance == name {
			return name, i, &doc, nil
		}
	}
	return "", 0, nil, fmt.Errorf("the document has no unit %s:\n%s", name, s.stdout)
}

func theVerdictsDocumentKeepsForTheMode(ctx context.Context, sessionID string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	name, i, doc, err := verdictsUnit(s, sessionID)
	if err != nil {
		return err
	}
	review, err := expectedReview(ctx, sessionID)
	if err != nil {
		return err
	}
	u := doc.Units[i]
	if !u.Reached || u.Verdict != "keep" {
		return fmt.Errorf("unit %s: verdict %q, reached %v; want keep, reached", name, u.Verdict, u.Reached)
	}
	for _, c := range u.Checks {
		if c.Check != "hold" || !strings.Contains(c.Evidence, "held by session "+sessionID+": mode interactive, set by dispatch") {
			continue
		}
		if c.Review != review || c.Due {
			return fmt.Errorf("unit %s's hold: review %q, due %v; want %q, not due", name, c.Review, c.Due, review)
		}
		if strings.Contains(c.Evidence, "due") {
			return fmt.Errorf("unit %s's hold says due before its date: %q", name, c.Evidence)
		}
		return nil
	}
	return fmt.Errorf("unit %s has no hold check for session %s: %+v", name, sessionID, u.Checks)
}

func theVerdictsDocumentReapsWithNoHold(ctx context.Context, sessionID string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	name, i, doc, err := verdictsUnit(s, sessionID)
	if err != nil {
		return err
	}
	u := doc.Units[i]
	if !u.Reached || u.Verdict != "reap" {
		return fmt.Errorf("unit %s: verdict %q, reached %v; want reap, reached", name, u.Verdict, u.Reached)
	}
	for _, c := range u.Checks {
		if c.Check == "hold" {
			return fmt.Errorf("unit %s carries a hold check: %+v", name, c)
		}
	}
	return nil
}

func theErrorOutputHasAKeptUnitLine(ctx context.Context, sessionID string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	name, err := sessionUnitName(s, sessionID)
	if err != nil {
		return err
	}
	review, err := expectedReview(ctx, sessionID)
	if err != nil {
		return err
	}
	want := "niwa: kept " + name + ": held: hold check: held by session " + sessionID + ": mode interactive, set by dispatch; look again " + review + "\n"
	if !strings.Contains(s.stderr, want) {
		return fmt.Errorf("error output lacks %q:\n%s", want, s.stderr)
	}
	return nil
}

func theSessionUnitStillExists(ctx context.Context, sessionID string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	inst, _, err := sessionMappingFile(s, sessionID)
	if err != nil {
		return err
	}
	if _, err := os.Stat(inst); err != nil {
		return fmt.Errorf("the unit of session %s is gone: %w\nstderr:\n%s", sessionID, err, s.stderr)
	}
	return nil
}

// theSessionUnitNoLongerExists reads the unit's path from the digest step's
// record, since the reap that removed the unit removed its mapping too.
func theSessionUnitNoLongerExists(ctx context.Context, sessionID string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	rec, ok := ctx.Value(sessionUnitDigestKey{sessionID}).(sessionUnitRecord)
	if !ok {
		return fmt.Errorf("the unit of session %s was never recorded", sessionID)
	}
	if _, err := os.Lstat(rec.instance); !os.IsNotExist(err) {
		return fmt.Errorf("the unit %s is still there (%v)\nstderr:\n%s", rec.instance, err, s.stderr)
	}
	return nil
}

// sessionUnitRecord is one session's unit path and the digest of its tree,
// mapping and launch record.
type sessionUnitRecord struct {
	instance string
	digest   string
}

func sessionUnitDigest(s *testState, sessionID string) (sessionUnitRecord, error) {
	inst, _, err := sessionMappingFile(s, sessionID)
	if err != nil {
		return sessionUnitRecord{}, err
	}
	tree, err := instanceTreeDigest(inst)
	if err != nil {
		return sessionUnitRecord{}, err
	}
	var b strings.Builder
	b.WriteString("== instance\n" + tree)
	launch, err := launchRecordFile(s, sessionID)
	if err != nil {
		return sessionUnitRecord{}, err
	}
	for _, f := range []string{filepath.Join(s.workspaceRoot, ".niwa", "sessions", sessionID+".json"), launch} {
		data, err := os.ReadFile(f)
		if err != nil {
			return sessionUnitRecord{}, err
		}
		fmt.Fprintf(&b, "== %s\n%s\n", filepath.Base(f), data)
	}
	return sessionUnitRecord{instance: inst, digest: b.String()}, nil
}

func theSessionUnitAndRecordsAreRecorded(ctx context.Context, sessionID string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	rec, err := sessionUnitDigest(s, sessionID)
	if err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, sessionUnitDigestKey{sessionID}, rec), nil
}

func theSessionUnitAndRecordsAreUnchanged(ctx context.Context, sessionID string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	before, ok := ctx.Value(sessionUnitDigestKey{sessionID}).(sessionUnitRecord)
	if !ok {
		return fmt.Errorf("the unit of session %s was never recorded", sessionID)
	}
	after, err := sessionUnitDigest(s, sessionID)
	if err != nil {
		return err
	}
	if after.digest != before.digest {
		return fmt.Errorf("the unit or records of session %s changed:\n%s", sessionID, digestDiff(before.digest, after.digest))
	}
	return nil
}

// niwaHomeDigest is the digest of the scenario's ~/.niwa, or "absent", with
// each entry's modification time left out: taking an instance lock or
// opening the rule's scratch directory touches their times and writes
// nothing, so what is compared is every entry's name, mode and contents.
func niwaHomeDigest(s *testState) (string, error) {
	dir := filepath.Join(s.homeDir, ".niwa")
	if _, err := os.Lstat(dir); os.IsNotExist(err) {
		return "absent\n", nil
	}
	d, err := instanceTreeDigest(dir)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, line := range strings.Split(strings.TrimSuffix(d, "\n"), "\n") {
		f := strings.Fields(line)
		if len(f) >= 3 {
			f = append(f[:2], f[3:]...)
		}
		b.WriteString(strings.Join(f, " ") + "\n")
	}
	return b.String(), nil
}

func theNiwaHomeIsRecorded(ctx context.Context) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	d, err := niwaHomeDigest(s)
	if err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, niwaHomeDigestKey{}, d), nil
}

func theNiwaHomeIsUnchanged(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	before, ok := ctx.Value(niwaHomeDigestKey{}).(string)
	if !ok {
		return fmt.Errorf("the niwa home directory was never recorded")
	}
	after, err := niwaHomeDigest(s)
	if err != nil {
		return err
	}
	if after != before {
		return fmt.Errorf("the niwa home directory changed:\n%s", digestDiff(before, after))
	}
	return nil
}
