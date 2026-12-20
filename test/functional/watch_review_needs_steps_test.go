package functional

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/cucumber/godog"

	"github.com/tsukumogami/niwa/internal/testutil/claudestub"
)

// Steps for a review's need and wait against the koto stand-in: what a pass
// raises and records, what a turn ends, and what a person's answer and a
// withdrawal outside niwa leave for the next pass.

func registerReviewNeedSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^a koto stand-in that keeps review needs is first on PATH$`, aKotoStandInIsFirstOnPath)
	ctx.Step(`^the koto stand-in refuses every "([^"]*)"$`, theKotoStandInRefusesEvery)
	ctx.Step(`^the koto stand-in takes the next "([^"]*)" and refuses every one after it$`, theKotoStandInTakesTheNextAndRefuses)
	ctx.Step(`^the koto stand-in refuses nothing$`, theKotoStandInRefusesNothing)
	ctx.Step(`^the koto stand-in counts the transcript of the staged review of "([^"]*)"$`, theKotoStandInCountsTheTranscript)
	ctx.Step(`^a person settles need (\d+) of the staged review of "([^"]*)" with "([^"]*)"$`, aPersonSettlesNeed)
	ctx.Step(`^need (\d+) of the staged review of "([^"]*)" is withdrawn outside niwa$`, needIsWithdrawnOutsideNiwa)
	ctx.Step(`^koto's wait for the staged review of "([^"]*)" names needs? "([^"]*)"$`, kotosWaitNames)
	ctx.Step(`^koto's wait for the staged review of "([^"]*)" is signalled$`, kotosWaitIsSignalled)
	ctx.Step(`^koto holds no wait for the staged review of "([^"]*)"$`, kotoHoldsNoWait)
	ctx.Step(`^koto lists need (\d+) of the staged review of "([^"]*)" as "([^"]*)"$`, kotoListsNeedAs)
	ctx.Step(`^koto lists (\d+) needs? for the staged review of "([^"]*)"$`, kotoListsNeeds)
	ctx.Step(`^the koto stand-in took (\d+) "([^"]*)" calls? for the staged review of "([^"]*)"$`, theKotoStandInTookCalls)
	ctx.Step(`^the waits niwa set for the staged review of "([^"]*)" were "([^"]*)"$`, theWaitsNiwaSetWere)
	ctx.Step(`^koto's last wait clear for the staged review of "([^"]*)" came before its last turn$`, theLastClearCameBeforeTheLastTurn)
	ctx.Step(`^koto's last withdrawal for the staged review of "([^"]*)" came before its last wait clear$`, theLastWithdrawalCameBeforeTheLastClear)
	ctx.Step(`^I note the claude stub's calls$`, iNoteTheClaudeStubsCalls)
	ctx.Step(`^no session was woken since the note$`, noSessionWasWokenSinceTheNote)
	ctx.Step(`^the staged review of "([^"]*)" has written the draft "([^"]*)"$`, theStagedReviewHasWrittenTheDraft)
	ctx.Step(`^no file under the sandbox but the draft of the staged review of "([^"]*)" holds "([^"]*)"$`, noFileButTheDraftHolds)
	ctx.Step(`^I snapshot the sandbox as "([^"]*)"$`, iSnapshotTheSandboxAs)
	ctx.Step(`^the pass between "([^"]*)" and "([^"]*)" changed the files the pass between "([^"]*)" and "([^"]*)" did, but the staged record of "([^"]*)" and the koto stand-in's store$`, thePassesChangedTheSameFiles)
	ctx.Step(`^the pass between "([^"]*)" and "([^"]*)" started no process the pass between "([^"]*)" and "([^"]*)" didn't, apart from koto$`, thePassStartedNoOtherProcess)
}

// needScenario is what the need steps keep across one scenario: each
// review's anchor, read while its staged record was there, so a check still
// works after a discard removes it, and the named snapshots.
type needScenario struct {
	anchors map[string]string
	snaps   map[string]sandboxSnap
}

// sandboxSnap is the regular files under the scenario's HOME and workspace
// root, each with its SHA-256, and how far the process logs ran.
type sandboxSnap struct {
	files    map[string]string
	argLines int
	claude   int
}

var needScenarios sync.Map // *testState -> *needScenario

func needState(s *testState) *needScenario {
	v, _ := needScenarios.LoadOrStore(s, &needScenario{anchors: map[string]string{}, snaps: map[string]sandboxSnap{}})
	return v.(*needScenario)
}

// reviewAnchorOf is the koto anchor of request's review.
func reviewAnchorOf(s *testState, request string) (string, error) {
	ns := needState(s)
	if a, ok := ns.anchors[request]; ok {
		return a, nil
	}
	rec, err := findStagedReview(s, request)
	if err != nil {
		return "", err
	}
	if rec.SessionID == "" {
		return "", fmt.Errorf("the staged record of %s holds no session id", request)
	}
	a := "anchor-" + rec.SessionID
	ns.anchors[request] = a
	return a, nil
}

func aKotoStandInIsFirstOnPath(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	dir := filepath.Join(s.sandbox, "koto-standin-bin")
	if err := installKotoStandIn(dir, s.homeDir); err != nil {
		return err
	}
	if s.pathPrefix == "" {
		s.pathPrefix = dir
	} else {
		s.pathPrefix = dir + string(os.PathListSeparator) + s.pathPrefix
	}
	return nil
}

func theKotoStandInRefusesEvery(ctx context.Context, verb string) error {
	s := getState(ctx)
	return setStandInPlan(s.homeDir, verb, standInPlan{Refuse: true})
}

func theKotoStandInTakesTheNextAndRefuses(ctx context.Context, verb string) error {
	s := getState(ctx)
	return setStandInPlan(s.homeDir, verb, standInPlan{Allow: 1, Refuse: true})
}

func theKotoStandInRefusesNothing(ctx context.Context) error {
	return clearStandInPlans(getState(ctx).homeDir)
}

func theKotoStandInCountsTheTranscript(ctx context.Context, request string) error {
	s := getState(ctx)
	rec, err := findStagedReview(s, request)
	if err != nil {
		return err
	}
	anchor, err := reviewAnchorOf(s, request)
	if err != nil {
		return err
	}
	return setStandInProbe(s.homeDir, anchor, s.transcriptPath(rec.InstancePath, rec.SessionID))
}

func aPersonSettlesNeed(ctx context.Context, n int, request, option string) error {
	s := getState(ctx)
	anchor, err := reviewAnchorOf(s, request)
	if err != nil {
		return err
	}
	return settleStandInNeed(s.homeDir, anchor, n-1, option)
}

func needIsWithdrawnOutsideNiwa(ctx context.Context, n int, request string) error {
	s := getState(ctx)
	anchor, err := reviewAnchorOf(s, request)
	if err != nil {
		return err
	}
	return withdrawStandInNeed(s.homeDir, anchor, n-1)
}

// standInStore reads the stand-in's store for request's review.
func standInStore(ctx context.Context, request string) (*testState, *standInAnchor, error) {
	s := getState(ctx)
	if s == nil {
		return nil, nil, fmt.Errorf("no test state")
	}
	anchor, err := reviewAnchorOf(s, request)
	if err != nil {
		return nil, nil, err
	}
	var a *standInAnchor
	err = withStandInLock(s.homeDir, func() error {
		var ok bool
		var err error
		a, ok, err = readStandInAnchor(s.homeDir, anchor)
		if err == nil && !ok {
			err = fmt.Errorf("koto holds no session %s", anchor)
		}
		return err
	})
	return s, a, err
}

// needNumbers renders the identities as need numbers, 1 for the first need
// raised on the anchor.
func needNumbers(a *standInAnchor, ids []string) string {
	var out []string
	for _, id := range ids {
		num := "?" + id
		for i, n := range a.Needs {
			if a.identity(n) == id {
				num = strconv.Itoa(i + 1)
			}
		}
		out = append(out, num)
	}
	return strings.Join(out, ",")
}

func flatNames(items [][]string) []string {
	var out []string
	for _, it := range items {
		for _, id := range it {
			if !slices.Contains(out, id) {
				out = append(out, id)
			}
		}
	}
	return out
}

func describeStore(a *standInAnchor) string {
	var b strings.Builder
	for i, n := range a.Needs {
		fmt.Fprintf(&b, "need %d: %s\n", i+1, n.State)
	}
	if a.Wait == nil {
		b.WriteString("no wait\n")
	} else {
		fmt.Fprintf(&b, "wait %s names %s\n", a.Wait.ID, needNumbers(a, flatNames(a.Wait.Items)))
	}
	return b.String()
}

// kotosWaitNames checks the one wait koto holds for the review: niwa ends it
// (the host end-mode) and it names exactly the listed needs, in order.
func kotosWaitNames(ctx context.Context, request, want string) error {
	_, a, err := standInStore(ctx, request)
	if err != nil {
		return err
	}
	if a.Wait == nil {
		return fmt.Errorf("koto holds no wait for %s:\n%s", request, describeStore(a))
	}
	if a.Wait.EndedBy != "niwa" {
		return fmt.Errorf("the wait is ended by %q, not niwa", a.Wait.EndedBy)
	}
	if got := needNumbers(a, flatNames(a.Wait.Items)); got != want {
		return fmt.Errorf("the wait names needs %q, want %q:\n%s", got, want, describeStore(a))
	}
	return nil
}

// kotosWaitIsSignalled checks every item of the wait is met: each need it
// names is closed.
func kotosWaitIsSignalled(ctx context.Context, request string) error {
	_, a, err := standInStore(ctx, request)
	if err != nil {
		return err
	}
	if a.Wait == nil {
		return fmt.Errorf("koto holds no wait for %s", request)
	}
	for _, it := range a.Wait.Items {
		for _, id := range it {
			if n := a.find(id); n == nil || n.State == "open" {
				return fmt.Errorf("the wait isn't signalled:\n%s", describeStore(a))
			}
		}
	}
	return nil
}

func kotoHoldsNoWait(ctx context.Context, request string) error {
	_, a, err := standInStore(ctx, request)
	if err != nil {
		return err
	}
	if a.Wait != nil {
		return fmt.Errorf("koto holds a wait for %s:\n%s", request, describeStore(a))
	}
	return nil
}

func kotoListsNeedAs(ctx context.Context, n int, request, state string) error {
	_, a, err := standInStore(ctx, request)
	if err != nil {
		return err
	}
	if n < 1 || n > len(a.Needs) || a.Needs[n-1].State != state {
		return fmt.Errorf("need %d isn't %s:\n%s", n, state, describeStore(a))
	}
	return nil
}

func kotoListsNeeds(ctx context.Context, n int, request string) error {
	_, a, err := standInStore(ctx, request)
	if err != nil {
		return err
	}
	if len(a.Needs) != n {
		return fmt.Errorf("koto lists %d needs, want %d:\n%s", len(a.Needs), n, describeStore(a))
	}
	return nil
}

// takenCalls are the calls on request's anchor the stand-in didn't refuse.
func takenCalls(s *testState, request string) ([]standInCall, error) {
	anchor, err := reviewAnchorOf(s, request)
	if err != nil {
		return nil, err
	}
	calls, err := readStandInCalls(s.homeDir, anchor)
	if err != nil {
		return nil, err
	}
	var out []standInCall
	for _, c := range calls {
		if !c.Refused {
			out = append(out, c)
		}
	}
	return out, nil
}

func verbs(calls []standInCall) []string {
	var out []string
	for _, c := range calls {
		out = append(out, c.Verb)
	}
	return out
}

func theKotoStandInTookCalls(ctx context.Context, n int, verb, request string) error {
	s := getState(ctx)
	calls, err := takenCalls(s, request)
	if err != nil {
		return err
	}
	got := 0
	for _, c := range calls {
		if c.Verb == verb {
			got++
		}
	}
	if got != n {
		return fmt.Errorf("the stand-in took %d %q calls, want %d; calls: %q", got, verb, n, verbs(calls))
	}
	return nil
}

// theWaitsNiwaSetWere checks every wait koto took for the review, in order,
// written as "1 then 1,2 then 2" or "none".
func theWaitsNiwaSetWere(ctx context.Context, request, want string) error {
	_, a, err := standInStore(ctx, request)
	if err != nil {
		return err
	}
	var got []string
	for _, set := range a.Sets {
		got = append(got, needNumbers(a, flatNames(set)))
	}
	gotS := strings.Join(got, " then ")
	if len(got) == 0 {
		gotS = "none"
	}
	if gotS != want {
		return fmt.Errorf("niwa set the waits %q, want %q", gotS, want)
	}
	return nil
}

// theLastClearCameBeforeTheLastTurn checks the clear koto last took for the
// review ran while the transcript held every prompt but the last one: the
// wait ended before the turn's first transcript event.
func theLastClearCameBeforeTheLastTurn(ctx context.Context, request string) error {
	s := getState(ctx)
	rec, err := findStagedReview(s, request)
	if err != nil {
		return err
	}
	prompts, err := claudestub.TranscriptPrompts(s.transcriptPath(rec.InstancePath, rec.SessionID))
	if err != nil {
		return err
	}
	calls, err := takenCalls(s, request)
	if err != nil {
		return err
	}
	for i := len(calls) - 1; i >= 0; i-- {
		if calls[i].Verb != "wait clear" {
			continue
		}
		if calls[i].Prompts < 0 {
			return fmt.Errorf("the stand-in wasn't counting the review's transcript")
		}
		if len(prompts) == 0 || calls[i].Prompts != len(prompts)-1 {
			return fmt.Errorf("the last clear ran with %d prompts in the transcript, which holds %d now", calls[i].Prompts, len(prompts))
		}
		return nil
	}
	return fmt.Errorf("koto took no wait clear for %s; calls: %q", request, verbs(calls))
}

func theLastWithdrawalCameBeforeTheLastClear(ctx context.Context, request string) error {
	s := getState(ctx)
	calls, err := takenCalls(s, request)
	if err != nil {
		return err
	}
	answer, clear := -1, -1
	for i, c := range calls {
		switch c.Verb {
		case "decisions answer":
			answer = i
		case "wait clear":
			clear = i
		}
	}
	if answer < 0 || clear < 0 || answer > clear {
		return fmt.Errorf("the last withdrawal (%d) didn't come before the last clear (%d); calls: %q", answer, clear, verbs(calls))
	}
	return nil
}

func iNoteTheClaudeStubsCalls(ctx context.Context) error {
	_, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	calls, err := rs.stub.Calls()
	if err != nil {
		return err
	}
	rs.mark = len(calls)
	return nil
}

func noSessionWasWokenSinceTheNote(ctx context.Context) error {
	_, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	calls, err := rs.stub.Calls()
	if err != nil {
		return err
	}
	since := calls[rs.mark:]
	if n := claudestub.Count(since, "--bg"); n != 0 {
		return fmt.Errorf("a session was woken %d times:\n%s", n, claudestub.Quote(since))
	}
	return nil
}

func draftPathOf(rec stagedReviewRecord) string {
	if rec.DraftPath != "" {
		return rec.DraftPath
	}
	return filepath.Join(rec.InstancePath, "watch-review-draft.md")
}

func theStagedReviewHasWrittenTheDraft(ctx context.Context, request, text string) error {
	s := getState(ctx)
	rec, err := findStagedReview(s, request)
	if err != nil {
		return err
	}
	return os.WriteFile(draftPathOf(rec), []byte(text+"\n"), 0o644)
}

// noFileButTheDraftHolds walks every regular file under the scenario's
// sandbox: niwa's staged records and state, the instance and its settings
// files, Claude Code's job entries and transcripts, the koto stand-in's store
// and its call log, and the logs of every claude call and every process the
// argument-logging stand-ins saw. Only the draft itself may hold sentinel.
func noFileButTheDraftHolds(ctx context.Context, request, sentinel string) error {
	s := getState(ctx)
	rec, err := findStagedReview(s, request)
	if err != nil {
		return err
	}
	draft := draftPathOf(rec)
	var found []string
	walked := 0
	err = filepath.WalkDir(s.sandbox, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !d.Type().IsRegular() || path == draft {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		walked++
		if strings.Contains(string(data), sentinel) {
			found = append(found, path)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(found) != 0 {
		return fmt.Errorf("%q reached %q", sentinel, found)
	}
	if walked == 0 {
		return fmt.Errorf("no file was read under %s", s.sandbox)
	}
	return nil
}

// snapRoots are the trees a snapshot reads.
func snapRoots(s *testState) []string { return []string{s.homeDir, s.workspaceRoot} }

func iSnapshotTheSandboxAs(ctx context.Context, name string) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	snap := sandboxSnap{files: map[string]string{}}
	for _, root := range snapRoots(s) {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if !d.Type().IsRegular() {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return nil
			}
			sum := sha256.Sum256(data)
			snap.files[path] = hex.EncodeToString(sum[:])
			return nil
		})
		if err != nil {
			return err
		}
	}
	lines, err := argLogLines(s)
	if err != nil {
		return err
	}
	snap.argLines = len(lines)
	calls, err := rs.stub.Calls()
	if err != nil {
		return err
	}
	snap.claude = len(calls)
	needState(s).snaps[name] = snap
	return nil
}

func argLogLines(s *testState) ([]string, error) {
	data, err := os.ReadFile(filepath.Join(s.sandbox, standInLogName))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, l := range strings.Split(string(data), "\n") {
		if l != "" {
			out = append(out, l)
		}
	}
	return out, nil
}

func snapPair(s *testState, a, b string) (sandboxSnap, sandboxSnap, error) {
	ns := needState(s)
	x, ok := ns.snaps[a]
	if !ok {
		return x, x, fmt.Errorf("no snapshot %q", a)
	}
	y, ok := ns.snaps[b]
	if !ok {
		return x, y, fmt.Errorf("no snapshot %q", b)
	}
	return x, y, nil
}

// changedFiles are the paths added, removed or changed between two snapshots.
func changedFiles(x, y sandboxSnap) map[string]bool {
	out := map[string]bool{}
	for p, h := range y.files {
		if x.files[p] != h {
			out[p] = true
		}
	}
	for p := range x.files {
		if _, ok := y.files[p]; !ok {
			out[p] = true
		}
	}
	return out
}

// thePassesChangedTheSameFiles compares the paths one pass changed with the
// paths the other did. Each pass's own lock, log and outcome record change in
// both, so only the staged record of request and the stand-in's store may
// differ.
func thePassesChangedTheSameFiles(ctx context.Context, a, b, c, d, request string) error {
	s := getState(ctx)
	x1, y1, err := snapPair(s, a, b)
	if err != nil {
		return err
	}
	x2, y2, err := snapPair(s, c, d)
	if err != nil {
		return err
	}
	rec, err := findStagedReview(s, request)
	if err != nil {
		return err
	}
	allowed := func(p string) bool {
		return p == stagedRecordPath(s, rec.Handle) || strings.HasPrefix(p, standInDir(s.homeDir)+string(filepath.Separator))
	}
	one, two := changedFiles(x1, y1), changedFiles(x2, y2)
	var diff []string
	for p := range one {
		if !two[p] && !allowed(p) {
			diff = append(diff, "only the first pass changed "+p)
		}
	}
	for p := range two {
		if !one[p] && !allowed(p) {
			diff = append(diff, "only the second pass changed "+p)
		}
	}
	if len(diff) != 0 {
		slices.Sort(diff)
		return fmt.Errorf("the passes differ outside the staged record and koto's store:\n%s", strings.Join(diff, "\n"))
	}
	return nil
}

var digitRun = regexp.MustCompile(`[0-9]+`)

// passProcesses are the process lines a pass logged between two snapshots:
// the argument-logging stand-ins' lines and the claude stub's calls, digit
// runs made one so ids and times don't count.
func passProcesses(s *testState, rs *retaskScenario, x, y sandboxSnap) ([]string, error) {
	lines, err := argLogLines(s)
	if err != nil {
		return nil, err
	}
	calls, err := rs.stub.Calls()
	if err != nil {
		return nil, err
	}
	if y.argLines > len(lines) || y.claude > len(calls) {
		return nil, fmt.Errorf("the process logs are shorter than a snapshot says")
	}
	var out []string
	for _, l := range lines[x.argLines:y.argLines] {
		if name, _, _ := strings.Cut(l, "\037"); name == "koto" {
			continue
		}
		out = append(out, digitRun.ReplaceAllString(l, "0"))
	}
	for _, c := range calls[x.claude:y.claude] {
		out = append(out, digitRun.ReplaceAllString("claude\037"+strings.Join(c, "\037"), "0"))
	}
	return out, nil
}

func thePassStartedNoOtherProcess(ctx context.Context, a, b, c, d string) error {
	s, rs, err := retaskState(ctx)
	if err != nil {
		return err
	}
	x1, y1, err := snapPair(s, a, b)
	if err != nil {
		return err
	}
	x2, y2, err := snapPair(s, c, d)
	if err != nil {
		return err
	}
	first, err := passProcesses(s, rs, x1, y1)
	if err != nil {
		return err
	}
	second, err := passProcesses(s, rs, x2, y2)
	if err != nil {
		return err
	}
	// The logs must have seen the pass, koto included: a pass over a draft
	// may start nothing but koto, whose lines the comparison leaves out.
	if y1.argLines == x1.argLines && y1.claude == x1.claude {
		return fmt.Errorf("the pass between %q and %q started no process the logs saw", a, b)
	}
	var extra []string
	for _, l := range first {
		if !slices.Contains(second, l) {
			extra = append(extra, strings.ReplaceAll(l, "\037", " "))
		}
	}
	if len(extra) != 0 {
		return fmt.Errorf("the pass between %q and %q started processes the other didn't:\n%s", a, b, strings.Join(extra, "\n"))
	}
	return nil
}
