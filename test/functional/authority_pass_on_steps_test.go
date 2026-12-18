package functional

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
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
	ctx.Step(`^I note the last dispatch's authority record files$`, iNoteTheLastDispatchsAuthorityRecordFiles)
	ctx.Step(`^the last dispatch's authority record files are unchanged$`, theLastDispatchsAuthorityRecordFilesAreUnchanged)
	ctx.Step(`^the shown history is a person giving the pass-on right "([^"]*)" and then taking it away$`, theShownHistoryGivesAndTakesAwayTheRight)
	ctx.Step(`^the pass-on right "([^"]*)" is written into the first dispatch's instance copy only$`, thePassOnRightIsWrittenIntoTheInstanceCopyOnly)
	ctx.Step(`^the first dispatch's root copy loses its pass-on right$`, theFirstDispatchsRootCopyLosesItsPassOnRight)
	ctx.Step(`^the last dispatch's lineage entry can't be read$`, theLastDispatchsLineageEntryCantBeRead)
	ctx.Step(`^I run the dispatch "([^"]*)" at a terminal$`, iRunTheDispatchAtATerminal)
	ctx.Step(`^the check may pass on exactly "([^"]*)" with point "([^"]*)" marked$`, theCheckMayPassOnExactly)
	ctx.Step(`^the check may pass on nothing and marks no point$`, theCheckMayPassOnNothing)
	ctx.Step(`^I run the check "([^"]*)" naming kept dispatches$`, iRunTheCheckNamingKeptDispatches)
	ctx.Step(`^I run the dispatch "([^"]*)" naming kept instances as the session of "([^"]*)"$`, iRunTheDispatchNamingKeptInstancesAsTheSessionOf)
	ctx.Step(`^I note the authority records of "([^"]*)" and "([^"]*)"$`, iNoteTheAuthorityRecordsOfBoth)
	ctx.Step(`^the noted authority records are unchanged$`, theNotedAuthorityRecordsAreUnchanged)
	ctx.Step(`^the check carries no right to pass anything on$`, theCheckCarriesNoRight)
}

// iRunTheDispatchAtATerminal runs a dispatch from the workspace root at a
// terminal, where niwa places its caller as a person, the one caller that
// may give the pass-on right, and notes the instance it created.
func iRunTheDispatchAtATerminal(ctx context.Context, command string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	ctx, err := runAtATerminalTypingTheCode(ctx, command, "", nil)
	if err != nil {
		return ctx, err
	}
	recordDispatchInstance(s, command)
	return ctx, nil
}

// passOnCheckDoc is the part of a niwa.authority.check/v1 document the
// pass-on scenarios read.
type passOnCheckDoc struct {
	State string `json:"state"`
	Grant []struct {
		Authority string   `json:"authority"`
		Sources   []string `json:"sources"`
	} `json:"grant"`
	PassOn *[]string `json:"pass_on"`
	Points []struct {
		Point           string `json:"point"`
		Decider         string `json:"decider"`
		AuthorExclusion string `json:"author_exclusion"`
		Source          string `json:"source"`
		MayPassOn       bool   `json:"may_pass_on"`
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

// theCheckMayPassOnExactly checks that the last check's pass_on member is
// exactly the comma-separated list given and that the point named is
// marked may_pass_on.
func theCheckMayPassOnExactly(ctx context.Context, list, point string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	doc, err := lastCheckDoc(s)
	if err != nil {
		return err
	}
	if doc.PassOn == nil || !slices.Equal(*doc.PassOn, strings.Split(list, ",")) {
		return fmt.Errorf("want pass_on exactly %s\n%s", list, s.stdout)
	}
	for _, p := range doc.Points {
		if p.Point == point && p.MayPassOn {
			return nil
		}
	}
	return fmt.Errorf("want point %s marked may_pass_on\n%s", point, s.stdout)
}

// theCheckMayPassOnNothing checks that the last check carries an empty
// pass_on member and no point marked may_pass_on.
func theCheckMayPassOnNothing(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	doc, err := lastCheckDoc(s)
	if err != nil {
		return err
	}
	if doc.PassOn == nil || len(*doc.PassOn) != 0 {
		return fmt.Errorf("want an empty pass_on member\n%s", s.stdout)
	}
	for _, p := range doc.Points {
		if p.MayPassOn {
			return fmt.Errorf("point %s is marked may_pass_on\n%s", p.Point, s.stdout)
		}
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

// lastDispatchRecordFiles are the last dispatch's two record copies: the
// instance's and the workspace root's.
func lastDispatchRecordFiles(s *testState) ([]string, error) {
	id, err := lastDispatchID(s)
	if err != nil {
		return nil, err
	}
	return []string{
		filepath.Join(s.lastDispatchInstancePath, ".niwa", "authority.json"),
		filepath.Join(s.workspaceRoot, ".niwa-lineage-authority", id+".json"),
	}, nil
}

func iNoteTheLastDispatchsAuthorityRecordFiles(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	paths, err := lastDispatchRecordFiles(s)
	if err != nil {
		return err
	}
	s.authorityChangeNoted = map[string][]byte{}
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		s.authorityChangeNoted[p] = data
	}
	return nil
}

func theLastDispatchsAuthorityRecordFilesAreUnchanged(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	if len(s.authorityChangeNoted) == 0 {
		return fmt.Errorf("no record files were noted")
	}
	for p, before := range s.authorityChangeNoted {
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if !bytes.Equal(data, before) {
			return fmt.Errorf("%s changed:\n%s\nwas\n%s", p, data, before)
		}
	}
	return nil
}

// theShownHistoryGivesAndTakesAwayTheRight reads the last niwa authority
// show --json document: two history entries, both a person's at a
// terminal with a time, the first giving the right and the second taking
// it away.
func theShownHistoryGivesAndTakesAwayTheRight(ctx context.Context, authority string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	if s.exitCode != 0 {
		return fmt.Errorf("show exited %d\n%s%s", s.exitCode, s.stdout, s.stderr)
	}
	var doc struct {
		Change *struct {
			History []struct {
				At string `json:"at"`
				By struct {
					Kind string `json:"kind"`
				} `json:"by"`
				Via           string   `json:"via"`
				PassOnAdded   []string `json:"pass_on_added"`
				PassOnRemoved []string `json:"pass_on_removed"`
			} `json:"history"`
		} `json:"change"`
	}
	if err := json.Unmarshal([]byte(s.stdout), &doc); err != nil || doc.Change == nil {
		return fmt.Errorf("show printed no change member (%v)\n%s", err, s.stdout)
	}
	h := doc.Change.History
	if len(h) != 2 {
		return fmt.Errorf("want 2 history entries\n%s", s.stdout)
	}
	for _, e := range h {
		if e.By.Kind != "person" || e.Via != "terminal" || e.At == "" {
			return fmt.Errorf("want each entry a person's at a terminal with a time\n%s", s.stdout)
		}
	}
	want := []string{authority}
	if !slices.Equal(h[0].PassOnAdded, want) || len(h[0].PassOnRemoved) != 0 ||
		!slices.Equal(h[1].PassOnRemoved, want) || len(h[1].PassOnAdded) != 0 {
		return fmt.Errorf("want the right to %s given then taken away\n%s", authority, s.stdout)
	}
	return nil
}

// firstDispatchRecordFiles are the first dispatch's instance copy and root
// copy.
func firstDispatchRecordFiles(s *testState) (string, string, error) {
	if s.authority.firstInstance == "" {
		return "", "", fmt.Errorf("no first dispatch is kept")
	}
	inst := filepath.Join(s.authority.firstInstance, ".niwa", "authority.json")
	data, err := os.ReadFile(inst)
	if err != nil {
		return "", "", err
	}
	var rec struct {
		DispatchID string `json:"dispatch_id"`
	}
	if err := json.Unmarshal(data, &rec); err != nil || rec.DispatchID == "" {
		return "", "", fmt.Errorf("no dispatch id in the first dispatch's record (%v)", err)
	}
	return inst, filepath.Join(s.workspaceRoot, ".niwa-lineage-authority", rec.DispatchID+".json"), nil
}

// rewriteFile replaces path's content, keeping its mode.
func rewriteFile(path string, data []byte) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, info.Mode().Perm())
}

// thePassOnRightIsWrittenIntoTheInstanceCopyOnly adds a pass_on member to
// the first dispatch's instance copy, the way the session it holds could,
// leaving the workspace root's copy without one.
func thePassOnRightIsWrittenIntoTheInstanceCopyOnly(ctx context.Context, authority string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	inst, root, err := firstDispatchRecordFiles(s)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(inst)
	if err != nil {
		return err
	}
	if bytes.Contains(data, []byte(`"pass_on"`)) {
		return fmt.Errorf("the instance copy already carries a pass_on member\n%s", data)
	}
	i := bytes.IndexByte(data, '{')
	if i < 0 {
		return fmt.Errorf("the instance copy isn't an object\n%s", data)
	}
	member := fmt.Sprintf(`"pass_on": [{"authority": %q, "since": "2026-12-16T00:00:00Z"}],`, authority)
	edited := append(append(append([]byte{}, data[:i+1]...), member...), data[i+1:]...)
	if err := rewriteFile(inst, edited); err != nil {
		return err
	}
	rootData, err := os.ReadFile(root)
	if err != nil {
		return err
	}
	if bytes.Contains(rootData, []byte(`"pass_on"`)) {
		return fmt.Errorf("the root copy carries a pass_on member\n%s", rootData)
	}
	return nil
}

var passOnMember = regexp.MustCompile(`"pass_on":\s*\[[^\]]*\]`)

// theFirstDispatchsRootCopyLosesItsPassOnRight empties the pass_on member
// of the first dispatch's workspace-root copy, leaving its instance copy
// still carrying the right.
func theFirstDispatchsRootCopyLosesItsPassOnRight(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	inst, root, err := firstDispatchRecordFiles(s)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(root)
	if err != nil {
		return err
	}
	if !passOnMember.Match(data) {
		return fmt.Errorf("the root copy carries no pass_on member\n%s", data)
	}
	if err := rewriteFile(root, passOnMember.ReplaceAll(data, []byte(`"pass_on": []`))); err != nil {
		return err
	}
	instData, err := os.ReadFile(inst)
	if err != nil {
		return err
	}
	if m := passOnMember.Find(instData); m == nil || bytes.Equal(bytes.Join(bytes.Fields(m), nil), []byte(`"pass_on":[]`)) {
		return fmt.Errorf("the instance copy no longer carries the right\n%s", instData)
	}
	return nil
}

// theLastDispatchsLineageEntryCantBeRead overwrites the last dispatch's
// lineage entry with bytes that aren't an entry, so its dispatchers can't
// be established.
func theLastDispatchsLineageEntryCantBeRead(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	path, err := lastLineageEntryPath(s)
	if err != nil {
		return err
	}
	return rewriteFile(path, []byte("not a lineage entry\n"))
}

// expandKeptPaths fills {<name>.path} with a kept dispatch's instance path,
// for a flag such as -C or --parent-from that takes one; expandKept fills
// the rest.
func expandKeptPaths(s *testState, text string) string {
	for name, k := range treeState(s).kept {
		text = strings.ReplaceAll(text, "{"+name+".path}", k.instance)
	}
	return expandKept(s, text)
}

// iRunTheCheckNamingKeptDispatches runs a check the way "I run the check"
// does, with kept dispatches' {<name>.session} and {<name>.path} filled.
func iRunTheCheckNamingKeptDispatches(ctx context.Context, command string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	return iRunTheCheck(ctx, expandKeptPaths(s, command))
}

// iRunTheDispatchNamingKeptInstancesAsTheSessionOf runs a dispatch from the
// workspace root as the session of a kept dispatch, its caller key set,
// with {<name>.path} filled, so --parent-from can name another kept
// dispatch's instance: the child then has two dispatchers.
func iRunTheDispatchNamingKeptInstancesAsTheSessionOf(ctx context.Context, command, name string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	return iRunTheChangeAsTheSessionOf(ctx, expandKeptPaths(s, command), name)
}

// iNoteTheAuthorityRecordsOfBoth notes both copies of two kept dispatches'
// records, for theNotedAuthorityRecordsAreUnchanged.
func iNoteTheAuthorityRecordsOfBoth(ctx context.Context, first, second string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	noted := map[string][]byte{}
	for _, name := range []string{first, second} {
		k, err := kept(s, name)
		if err != nil {
			return err
		}
		for _, p := range keptRecordPaths(s, k) {
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			noted[p] = data
		}
	}
	s.authorityChangeNoted = noted
	return nil
}

// theNotedAuthorityRecordsAreUnchanged compares the noted record files
// byte for byte. Unlike the refusal step, it doesn't ask that nothing was
// woken: a change to another session may wake that session.
func theNotedAuthorityRecordsAreUnchanged(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	if len(s.authorityChangeNoted) == 0 {
		return fmt.Errorf("no records were noted")
	}
	for p, before := range s.authorityChangeNoted {
		after, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if !bytes.Equal(before, after) {
			return fmt.Errorf("%s changed:\nbefore %s\nafter  %s", p, before, after)
		}
	}
	return nil
}

// theCheckCarriesNoRight checks that the last check says its session may
// pass nothing on: no pass_on member, or an empty one, and no point marked
// may_pass_on. A session no person gave the right reads this way, whatever
// it holds through someone else's right.
func theCheckCarriesNoRight(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	doc, err := lastCheckDoc(s)
	if err != nil {
		return err
	}
	if doc.PassOn != nil && len(*doc.PassOn) != 0 {
		return fmt.Errorf("want no pass_on member, or an empty one\n%s", s.stdout)
	}
	for _, p := range doc.Points {
		if p.MayPassOn {
			return fmt.Errorf("point %s is marked may_pass_on\n%s", p.Point, s.stdout)
		}
	}
	return nil
}
