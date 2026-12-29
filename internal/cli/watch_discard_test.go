package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// niwa watch discard over records whole passes staged, with Claude Code's
// listing, stop and rm replaced by a fake over the pass harness's job
// directories. The tests mutate package globals and the working directory, so
// none runs in parallel.

// discardClaude stands in for Claude Code: it lists the harness's job
// directories, and stop and rm act on them as Claude Code would.
type discardClaude struct {
	jobsDir string
	stops   []string
	rms     []string
	// rmSessions is the full session id each rm's context named.
	rmSessions []string
	stopErr    map[string]error
	rmErr      map[string]error
	// pid is the process id a running row gives, 4242 when it is zero.
	pid int
}

func (c *discardClaude) list(context.Context) ([]removalpass.ClaudeSessionRow, error) {
	entries, err := os.ReadDir(c.jobsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var rows []removalpass.ClaudeSessionRow
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(c.jobsDir, e.Name(), "state.json"))
		if err != nil {
			continue
		}
		var st struct {
			SessionID string `json:"sessionId"`
			Cwd       string `json:"cwd"`
			State     string `json:"state"`
		}
		if json.Unmarshal(data, &st) != nil {
			continue
		}
		row := removalpass.ClaudeSessionRow{ID: e.Name(), SessionID: st.SessionID, Cwd: st.Cwd}
		if st.State == "running" {
			row.PID, row.Status = cmp.Or(c.pid, 4242), "busy"
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func (c *discardClaude) setState(t *testing.T, short, state string) {
	t.Helper()
	path := filepath.Join(c.jobsDir, short, "state.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	m["state"] = state
	data, _ = json.Marshal(m)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// install points the three Claude Code seams at c for the test.
func (c *discardClaude) install(t *testing.T) {
	t.Helper()
	prevList, prevStop, prevRm := removalpass.ListClaudeSessionsFunc, stopSessionFunc, removalpass.RemoveClaudeSessionFunc
	prevPoll, prevBound := retaskSettlePoll, retaskSettleBound
	t.Cleanup(func() {
		removalpass.ListClaudeSessionsFunc, stopSessionFunc, removalpass.RemoveClaudeSessionFunc = prevList, prevStop, prevRm
		retaskSettlePoll, retaskSettleBound = prevPoll, prevBound
	})
	retaskSettlePoll, retaskSettleBound = time.Millisecond, time.Second
	removalpass.ListClaudeSessionsFunc = c.list
	stopSessionFunc = func(_ context.Context, short string) error {
		c.stops = append(c.stops, short)
		if err := c.stopErr[short]; err != nil {
			return err
		}
		path := filepath.Join(c.jobsDir, short, "state.json")
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(path, []byte(strings.Replace(string(data), `"state":"running"`, `"state":"done"`, 1)), 0o644)
	}
	removalpass.RemoveClaudeSessionFunc = func(ctx context.Context, short string) (string, error) {
		c.rms = append(c.rms, short)
		c.rmSessions = append(c.rmSessions, removalpass.RemovalSessionFrom(ctx))
		if err := c.rmErr[short]; err != nil {
			return "", err
		}
		return "removed " + short, os.RemoveAll(filepath.Join(c.jobsDir, short))
	}
}

// discardEnv is a staged-pass harness whose records carry the session ids of
// the jobs the fake launch wrote, as a pass whose capture hit would save them,
// with Claude Code faked over those jobs. Its PR clone holds no commit of its
// own and the review drafts are removed, so the removal rule lets each
// instance go: it keeps an instance holding a draft, a file outside every
// repository.
type discardEnv struct {
	*capPassEnv
	g         *stagedPassGitHub
	claude    *discardClaude
	destroyed *[]string
}

func newDiscardEnv(t *testing.T, prs []stagedPassPR) *discardEnv {
	t.Helper()
	e, g := newStagedPassEnv(t, prs)
	fetchPRHeadFunc = func(_ context.Context, _, _, checkoutDir, _ string) error {
		passGit(t, filepath.Dir(checkoutDir), "init", "-q", checkoutDir)
		return nil
	}
	d := &discardEnv{capPassEnv: e, g: g, claude: &discardClaude{jobsDir: e.jobsDir}}
	d.destroyed = stubDestroyAll(t)
	d.claude.install(t)
	e.pass(t)
	d.captureSessions(t)
	// Only standard input is left off a terminal, so a test that puts it on
	// one is asked.
	prevTTY, prevErrTTY := IsStdinTTY, IsStderrTTY
	IsStdinTTY = func() bool { return false }
	IsStderrTTY = func() bool { return true }
	t.Cleanup(func() { IsStdinTTY, IsStderrTTY = prevTTY, prevErrTTY })
	return d
}

// captureSessions writes each staged record's session id and short id from
// the job rooted at its instance.
func (d *discardEnv) captureSessions(t *testing.T) {
	t.Helper()
	rows, err := d.claude.list(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	handles, _ := watch.ListStagedHandles(d.root)
	for _, h := range handles {
		rec, err := watch.LoadStagedRecord(d.root, h)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			if r.Cwd == rec.InstancePath {
				rec.SessionID, rec.ShortID = r.SessionID, r.ID
			}
		}
		if rec.ShortID == "" {
			t.Fatalf("no job rooted at %s", rec.InstancePath)
		}
		if err := os.Remove(filepath.Join(rec.InstancePath, watch.DefaultDraftRelPath)); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if err := watch.SaveStagedRecord(d.root, rec); err != nil {
			t.Fatal(err)
		}
	}
}

func runDiscard(t *testing.T, source string, yes bool, stdin string) (string, error) {
	t.Helper()
	prevSource, prevYes := watchDiscardSource, watchDiscardYes
	watchDiscardSource, watchDiscardYes = source, yes
	t.Cleanup(func() { watchDiscardSource, watchDiscardYes = prevSource, prevYes })
	cmd, out, errOut := newWatchCharCmd()
	cmd.SetIn(strings.NewReader(stdin))
	err := runWatchDiscard(cmd, nil)
	return out.String() + errOut.String(), err
}

// discardedInOrder returns the PR numbers out reports discarding, in order.
func discardedInOrder(out string) []int {
	var nums []int
	for _, line := range strings.Split(out, "\n") {
		var n int
		if _, err := fmt.Sscanf(line, "niwa watch: discarding staged review for acme/widget#%d ", &n); err == nil {
			nums = append(nums, n)
		}
	}
	return nums
}

// listedForDiscard returns the PR numbers of discard's list, in order.
func listedForDiscard(out string) []int {
	var nums []int
	for _, line := range strings.Split(out, "\n") {
		var n int
		if _, err := fmt.Sscanf(line, "  acme/widget#%d ", &n); err == nil {
			nums = append(nums, n)
		}
	}
	return nums
}

func threeStagedPRs() []stagedPassPR {
	return []stagedPassPR{
		{number: 1, createdAt: passT0, draft: true},
		{number: 2, createdAt: passT1},
		{number: 3, createdAt: passT2},
	}
}

func TestWatchDiscard_RemovesEveryReviewOfTheSourceInOrder(t *testing.T) {
	d := newDiscardEnv(t, threeStagedPRs())
	shorts := map[int]string{}
	instances := map[int]string{}
	for _, n := range []int{1, 2, 3} {
		rec := d.recordFor(t, n)
		shorts[n], instances[n] = rec.ShortID, rec.InstancePath
	}
	launches := d.launches

	out, err := runDiscard(t, "github", true, "")
	if err != nil {
		t.Fatalf("discard: %v\n%s", err, out)
	}
	want := []int{2, 3, 1}
	if got := listedForDiscard(out); !slices.Equal(got, want) {
		t.Fatalf("listed %v, want %v\n%s", got, want, out)
	}
	if got := discardedInOrder(out); !slices.Equal(got, want) {
		t.Fatalf("discarded %v, want %v\n%s", got, want, out)
	}
	wantShorts := []string{shorts[2], shorts[3], shorts[1]}
	if !slices.Equal(d.claude.stops, wantShorts) || !slices.Equal(d.claude.rms, wantShorts) {
		t.Fatalf("stops %v, rms %v, want %v", d.claude.stops, d.claude.rms, wantShorts)
	}
	for i, short := range d.claude.rms {
		if rec := d.claude.rmSessions[i]; !workspace.ValidSessionID(rec) {
			t.Errorf("claude rm %s named no full session id (%q)", short, rec)
		}
	}
	for _, n := range want {
		if !slices.Contains(*d.destroyed, instances[n]) {
			t.Errorf("instance of #%d wasn't destroyed: %v", n, *d.destroyed)
		}
	}
	if got := d.stagedNumbers(t); len(got) != 0 {
		t.Fatalf("records left: %v", got)
	}
	if !strings.Contains(out, "discarded 3 of 3 staged reviews from github") {
		t.Errorf("no summary line:\n%s", out)
	}
	if text, _ := runStagedList(t, false); !strings.Contains(text, "nothing staged") {
		t.Fatalf("staged after discard:\n%s", text)
	}
	if got := d.handledNumbers(t); !slices.Equal(got, []int{1, 2, 3}) {
		t.Fatalf("handled after discard %v, want [1 2 3]", got)
	}
	d.pass(t)
	if d.launches != launches || len(d.stagedNumbers(t)) != 0 {
		t.Fatalf("the next pass staged again at the same heads: launches %d -> %d", launches, d.launches)
	}
}

func TestWatchDiscard_UnknownSourceNamesTheRegisteredOnes(t *testing.T) {
	d := newDiscardEnv(t, threeStagedPRs())
	out, err := runDiscard(t, "gitlab", true, "")
	if err == nil || !strings.Contains(err.Error(), `"gitlab"`) || !strings.Contains(err.Error(), "github") {
		t.Fatalf("unknown source: %v\n%s", err, out)
	}
	if got := d.stagedNumbers(t); len(got) != 3 || len(d.claude.stops) != 0 {
		t.Fatalf("unknown source changed something: staged %v, stops %v", got, d.claude.stops)
	}
}

func TestWatchDiscard_AsksAtATerminalAndRefusesWithoutOne(t *testing.T) {
	d := newDiscardEnv(t, threeStagedPRs())

	// Each of the two has to be a terminal.
	var out string
	var err error
	for _, tty := range []struct{ in, err bool }{{false, true}, {true, false}, {false, false}} {
		IsStdinTTY = func() bool { return tty.in }
		IsStderrTTY = func() bool { return tty.err }
		out, err = runDiscard(t, "github", false, "yes\n")
		if err == nil || !strings.Contains(err.Error(), "--yes") || discardExit(err) != 2 {
			t.Fatalf("stdin terminal %v, stderr terminal %v, no --yes: exit %d, %v\n%s", tty.in, tty.err, discardExit(err), err, out)
		}
		if got := d.stagedNumbers(t); len(got) != 3 || len(d.claude.stops) != 0 {
			t.Fatalf("the refusal changed something: staged %v, stops %v", got, d.claude.stops)
		}
	}

	IsStdinTTY = func() bool { return true }
	IsStderrTTY = func() bool { return true }
	for _, answer := range []string{"no\n", "y\n", ""} {
		out, err = runDiscard(t, "github", false, answer)
		if err != nil || !strings.Contains(out, "Discard these 3 staged reviews?") || !strings.Contains(out, "nothing was discarded") {
			t.Fatalf("answer %q: %v\n%s", answer, err, out)
		}
	}
	if got := d.stagedNumbers(t); len(got) != 3 || len(d.claude.stops) != 0 {
		t.Fatalf("an answer other than yes changed something: staged %v, stops %v", got, d.claude.stops)
	}

	out, err = runDiscard(t, "github", false, "yes\n")
	if err != nil || len(d.stagedNumbers(t)) != 0 {
		t.Fatalf("yes: %v\n%s", err, out)
	}
	if strings.Count(out, "Discard these") != 1 {
		t.Errorf("asked more than once:\n%s", out)
	}
}

func TestWatchDiscard_ListNamesDraftsAndWaitingSessions(t *testing.T) {
	d := newDiscardEnv(t, threeStagedPRs())
	rec2 := d.recordFor(t, 2)
	writeTestFile(t, filepath.Join(rec2.InstancePath, watch.DefaultDraftRelPath), keptRestageDraft)
	// A session waiting on a person, in a job directory named by its id's
	// leading slice as Claude Code names it, so the job state reads.
	if err := os.RemoveAll(filepath.Join(d.jobsDir, rec2.ShortID)); err != nil {
		t.Fatal(err)
	}
	rec2.SessionID, rec2.ShortID = "abcd1234-0000-4000-8000-000000000002", "abcd1234"
	writeJobStateFile(t, d.jobsDir, rec2.ShortID, rec2.SessionID, rec2.InstancePath, map[string]any{"state": "blocked", "needs": "an answer"})
	if err := watch.SaveStagedRecord(d.root, rec2); err != nil {
		t.Fatal(err)
	}

	IsStdinTTY = func() bool { return true }
	out, err := runDiscard(t, "github", false, "no\n")
	if err != nil {
		t.Fatal(err)
	}
	lines := map[int]string{}
	for _, line := range strings.Split(out, "\n") {
		var n int
		if _, err := fmt.Sscanf(line, "  acme/widget#%d ", &n); err == nil {
			lines[n] = line
		}
	}
	if !strings.Contains(lines[2], "unsubmitted review draft") || !strings.Contains(lines[2], "waiting on a person") {
		t.Errorf("#2 line: %q", lines[2])
	}
	if strings.Contains(lines[3], "draft;") || strings.Contains(lines[3], "unsubmitted") || strings.Contains(lines[3], "waiting") {
		t.Errorf("#3 line: %q", lines[3])
	}
}

func TestWatchDiscard_RefusesARecordOutsideTheWorkspaceInstances(t *testing.T) {
	d := newDiscardEnv(t, threeStagedPRs())
	rec := d.recordFor(t, 2)
	elsewhere := t.TempDir()
	rec.InstancePath = elsewhere
	if err := watch.SaveStagedRecord(d.root, rec); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(d.root, ".niwa", "watch", "bad handle.json")
	if err := os.WriteFile(bad, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}

	out, err := runDiscard(t, "github", true, "")
	if err == nil {
		t.Fatalf("discard exited 0 with a refused record\n%s", out)
	}
	if !strings.Contains(out, "acme/widget#2 (handle "+rec.Handle+"): held: its instance path isn't one of this workspace's instances") {
		t.Errorf("no refusal for #2:\n%s", out)
	}
	if !strings.Contains(out, "kept staged record bad handle: held: its handle isn't one niwa will use") {
		t.Errorf("no refusal for the unsafe handle:\n%s", out)
	}
	if slices.Contains(d.claude.stops, rec.ShortID) || slices.Contains(*d.destroyed, elsewhere) {
		t.Fatalf("the refused record was acted on: stops %v, destroyed %v", d.claude.stops, *d.destroyed)
	}
	if _, err := os.Stat(bad); err != nil {
		t.Fatal("the unsafe record was removed")
	}
	if err := os.Remove(bad); err != nil {
		t.Fatal(err)
	}
	if got := d.stagedNumbers(t); !slices.Equal(got, []int{2}) {
		t.Fatalf("staged after discard %v, want [2]", got)
	}
}

func TestWatchDiscard_KeepsEachRecordThatARemovalStepRefuses(t *testing.T) {
	d := newDiscardEnv(t, []stagedPassPR{
		{number: 1, createdAt: passT0},
		{number: 2, createdAt: passT1},
		{number: 3, createdAt: passT2},
		{number: 4, createdAt: "2026-12-04T09:00:00Z"},
		{number: 5, createdAt: "2026-12-05T09:00:00Z"},
	})
	// A pass stages three; a second stages the other two.
	d.pass(t)
	d.captureSessions(t)
	if got := d.stagedNumbers(t); len(got) != 5 {
		t.Fatalf("staged %v, want five", got)
	}
	r1, r2, r3, r4 := d.recordFor(t, 1), d.recordFor(t, 2), d.recordFor(t, 3), d.recordFor(t, 4)
	d.claude.stopErr = map[string]error{r1.ShortID: errors.New("exit status 1")}
	d.claude.rmErr = map[string]error{r2.ShortID: errors.New("claude rm: the session has unpushed work")}
	r3.SessionID, r3.ShortID = "", ""
	if err := watch.SaveStagedRecord(d.root, r3); err != nil {
		t.Fatal(err)
	}
	appendBeforeRemoveConfig(t, d.root, fmt.Sprintf("command = %q",
		fmt.Sprintf(`[ "$NIWA_REMOVE_PATH" = %q ] && { echo "review in use"; exit 3; }; exit 0`, r4.InstancePath)))

	out, err := runDiscard(t, "github", true, "")
	if err == nil {
		t.Fatalf("discard exited 0 with kept records\n%s", out)
	}
	for _, want := range []string{
		"acme/widget#1 (handle " + r1.Handle + "): could not check: Claude Code's stop of " + r1.ShortID + " failed",
		"acme/widget#2 (handle " + r2.Handle + "): held: Claude Code's removal refused it: ",
		"acme/widget#3 (handle " + r3.Handle + "): held: its record holds no session id",
		"acme/widget#4 (handle " + r4.Handle + "): held: reason from before_remove: \"review in use\"",
		"discarded 1 of 5 staged reviews from github",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q\n%s", want, out)
		}
	}
	if got := d.stagedNumbers(t); !slices.Equal(got, []int{1, 2, 3, 4}) {
		t.Fatalf("staged after discard %v, want [1 2 3 4]", got)
	}
	if slices.Contains(d.claude.stops, r4.ShortID) {
		t.Error("the pre-removal check's refusal didn't come before claude stop")
	}
}

func TestWatchDiscard_KeepsARecordWhoseInstanceAnotherCommandHolds(t *testing.T) {
	d := newDiscardEnv(t, threeStagedPRs())
	r2 := d.recordFor(t, 2)
	prevLock := instancelock.TryFunc
	instancelock.TryFunc = func(path, holder string) (func(), error) {
		if path == r2.InstancePath {
			return nil, fmt.Errorf("%w by niwa resume", workspace.ErrLockHeld)
		}
		return prevLock(path, holder)
	}
	t.Cleanup(func() { instancelock.TryFunc = prevLock })

	out, err := runDiscard(t, "github", true, "")
	if err == nil || !strings.Contains(out, "acme/widget#2 (handle "+r2.Handle+"): could not check: another command or program is acting on it") {
		t.Fatalf("held instance: %v\n%s", err, out)
	}
	if got := d.stagedNumbers(t); !slices.Equal(got, []int{2}) || slices.Contains(d.claude.stops, r2.ShortID) {
		t.Fatalf("staged %v, stops %v", got, d.claude.stops)
	}
}

// A review the removal rule keeps is left whole, and discard goes on to the
// rest.
func TestWatchDiscard_AReviewTheRuleKeepsIsLeftWhole(t *testing.T) {
	d := newDiscardEnv(t, threeStagedPRs())
	rec := d.recordFor(t, 2)
	// A file the session wrote outside every repository, which the removal
	// rule keeps the instance for.
	writeTestFile(t, filepath.Join(rec.InstancePath, "agent-notes.txt"), keptRestageDraft)

	out, err := runDiscard(t, "github", true, "")
	if err == nil {
		t.Fatalf("discard exited 0 with a kept review:\n%s", out)
	}
	if !strings.Contains(out, "held: outside check: ") || !strings.Contains(out, "agent-notes.txt") || !strings.Contains(out, "discarded 2 of 3") {
		t.Fatalf("output:\n%s", out)
	}
	if slices.Contains(*d.destroyed, rec.InstancePath) {
		t.Fatal("the rule-kept instance was destroyed")
	}
	if got := d.stagedNumbers(t); !slices.Equal(got, []int{2}) {
		t.Errorf("staged %v, want [2]", got)
	}
	if slices.Contains(d.claude.stops, rec.ShortID) || slices.Contains(d.claude.rms, rec.ShortID) {
		t.Errorf("the kept review's session was touched: stops %v, rms %v", d.claude.stops, d.claude.rms)
	}
}

func TestWatchDiscard_PassLockHeldPastTheWait(t *testing.T) {
	d := newDiscardEnv(t, threeStagedPRs())
	prev := scheduleLockWait
	scheduleLockWait = time.Nanosecond
	t.Cleanup(func() { scheduleLockWait = prev })
	release, err := watch.TakePassLock(watchPassHome(t), d.root, 4121, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	out, err := runDiscard(t, "github", true, "")
	if err == nil || !strings.Contains(err.Error(), "pid 4121") || !strings.Contains(err.Error(), "nothing was discarded") {
		t.Fatalf("discard under a held lock: %v\n%s", err, out)
	}
	if got := d.stagedNumbers(t); len(got) != 3 || len(d.claude.stops) != 0 {
		t.Fatalf("discard under a held lock changed something: staged %v, stops %v", got, d.claude.stops)
	}
}

func TestWatchDiscard_NothingStaged(t *testing.T) {
	newDiscardEnv(t, nil)
	out, err := runDiscard(t, "github", false, "")
	if err != nil || !strings.Contains(out, "nothing staged from github") {
		t.Fatalf("nothing staged: %v\n%s", err, out)
	}
}

// TestWatchDiscard_APRCloneHoldingThePRHeadDoesNotKeepTheInstance: the
// review's pr-clone, fetched with no remote, holds the PR head as a commit no
// clone URL shows. niwa destroy leaves it out of its unpushed-work scan in a
// review instance, and discard's removal rule leaves it out the same way, so
// the instance is destroyed rather than kept on "clone URL unreachable".
func TestWatchDiscard_APRCloneHoldingThePRHeadDoesNotKeepTheInstance(t *testing.T) {
	d := newDiscardEnv(t, []stagedPassPR{{number: 1, createdAt: passT0}})
	rec := d.recordFor(t, 1)
	if !workspace.IsReviewInstance(rec.InstancePath) {
		t.Fatal("the staged instance isn't marked as a review instance")
	}
	if err := os.RemoveAll(filepath.Join(rec.InstancePath, watch.DefaultCloneRelDir)); err != nil {
		t.Fatal(err)
	}
	writePRClone(t, rec.InstancePath)
	// The clone's commit is the PR head the stage recorded before its fetch.
	head := strings.TrimSpace(passGitOut(t, filepath.Join(rec.InstancePath, watch.DefaultCloneRelDir), "rev-parse", "HEAD"))
	if err := recordReviewHead(d.root, rec.InstancePath, head); err != nil {
		t.Fatal(err)
	}

	out, err := runDiscard(t, "github", true, "")
	if err != nil {
		t.Fatalf("discard: %v\n%s", err, out)
	}
	if strings.Contains(out, "the removal rule kept its instance") || strings.Contains(out, watch.DefaultCloneRelDir) {
		t.Fatalf("the rule kept the instance on its pr-clone:\n%s", out)
	}
	if !slices.Contains(*d.destroyed, rec.InstancePath) {
		t.Fatalf("instance wasn't destroyed: %v\n%s", *d.destroyed, out)
	}
}

// TestWatchDiscard_AGroupWritableJobDirectoryNamesTheFix: under a Claude
// daemon whose umask is 0002 a review's job directory is mode 775, and
// niwa's own check before claude rm refuses it. Discard says the refusal is
// niwa's check, not claude rm's, names the fix (the one directory's group and
// other write, not recursive), and lists the session it left stopped. It
// changes no directory's mode itself.
func TestWatchDiscard_AGroupWritableJobDirectoryNamesTheFix(t *testing.T) {
	d := newDiscardEnv(t, threeStagedPRs())
	r1, r2 := d.recordFor(t, 1), d.recordFor(t, 2)
	// The harness names job directories apart from their session ids; give
	// #2's the layout Claude Code writes, which the check finds it by.
	jobDir := filepath.Join(d.claude.jobsDir, r2.SessionID)
	if err := os.Rename(filepath.Join(d.claude.jobsDir, r2.ShortID), jobDir); err != nil {
		t.Fatal(err)
	}
	r2.ShortID = r2.SessionID
	if err := watch.SaveStagedRecord(d.root, r2); err != nil {
		t.Fatal(err)
	}
	// Writable by others, not only by the group: a group-writable job
	// directory passes on a Linux host whose group is the person's private
	// group, as a CI runner's is, and others can always reach this one.
	if err := os.Chmod(jobDir, 0o777); err != nil {
		t.Fatal(err)
	}
	// claude rm as niwa makes it for #2: the job-directory check first,
	// then Claude Code's removal.
	fakeRm := removalpass.RemoveClaudeSessionFunc
	removalpass.RemoveClaudeSessionFunc = func(ctx context.Context, short string) (string, error) {
		if short == r2.ShortID {
			if err := removal.VetJobDir(ctx, d.claude.jobsDir, os.Getenv("HOME"), removalpass.RemovalSessionFrom(ctx), short); err != nil {
				return "", err
			}
		}
		return fakeRm(ctx, short)
	}

	out, err := runDiscard(t, "github", true, "")
	if err == nil {
		t.Fatalf("discard exited 0 with a kept review\n%s", out)
	}
	for _, want := range []string{
		// The reason passes the evidence scrub, which can redact a
		// test's temporary directory name, so only its end is matched.
		"acme/widget#2 (handle " + r2.Handle + "): held: niwa's check before Claude Code's removal refused it: ",
		"/.claude/jobs/" + r2.SessionID + " is writable by group or others (mode 777)",
		"chmod go-w " + jobDir,
		"discarded 2 of 3 staged reviews from github",
		"left stopped, still listed in Claude Code's agent view: " + r2.ShortID + " (acme/widget#2)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q\n%s", want, out)
		}
	}
	if strings.Contains(out, "): Claude Code's removal refused it") {
		t.Errorf("the refusal is blamed on Claude Code's removal:\n%s", out)
	}
	if strings.Contains(out, r1.ShortID+" (acme/widget#1)") {
		t.Errorf("a removed session is listed as left stopped:\n%s", out)
	}
	if info, err := os.Lstat(jobDir); err != nil || info.Mode().Perm() != 0o777 {
		t.Errorf("discard changed the job directory's mode: %v (%v)", info.Mode().Perm(), err)
	}
	if got := d.stagedNumbers(t); !slices.Equal(got, []int{2}) {
		t.Fatalf("staged after discard %v, want [2]", got)
	}
}

// A session that still reads as running once claude stop returned and the
// settle bound passed is a running session found: the record keeps as held.
func TestWatchDiscard_ASessionThatDidntStopIsHeld(t *testing.T) {
	d := newDiscardEnv(t, []stagedPassPR{{number: 1, createdAt: passT0}})
	d.pass(t)
	d.captureSessions(t)
	r1 := d.recordFor(t, 1)
	stopSessionFunc = func(context.Context, string) error { return nil }

	out, err := runDiscard(t, "github", true, "")
	if err == nil {
		t.Fatalf("discard exited 0 with a kept record\n%s", out)
	}
	want := "acme/widget#1 (handle " + r1.Handle + "): held: its session didn't stop after Claude Code's stop of " + r1.ShortID
	if !strings.Contains(out, want) {
		t.Errorf("output lacks %q\n%s", want, out)
	}
}
