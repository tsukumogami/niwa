package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/tsukumogami/niwa/internal/authcheck"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
	"github.com/tsukumogami/niwa/internal/gaterecord"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// runGateRecord runs `niwa gate record <args>`.
func runGateRecord(t *testing.T, args ...string) gateRun {
	t.Helper()
	cmd := newGateRecordCmd()
	var out, errb bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	cmd.SetArgs(args)
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	err := cmd.Execute()
	return gateRun{stdout: out.String(), stderr: errb.String(), code: exitCode(t, err)}
}

// recordOf is what home's record holds for session.
func recordOf(t *testing.T, home, session string) gaterecord.Record {
	t.Helper()
	r, err := gaterecord.ReadSession(context.Background(), gaterecord.Dir(home), session)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// noEntry fails when home holds any record at all.
func noEntry(t *testing.T, home, what string) {
	t.Helper()
	if files, err := os.ReadDir(gaterecord.Dir(home)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s left a record: %v, %v", what, files, err)
	}
}

func check(t *testing.T, inst, session string) authorityRun {
	t.Helper()
	return runAuthorityCmd(t, inst, "check", "--json", "--session", session, "-C", inst)
}

// A guarded step that passed, a refused one and an answer of the check are
// shown together in time order, as text and as JSON, and a step that read
// another grant than the last answer did is marked.
func TestGateRecordShowsStepsBesideAnswers(t *testing.T) {
	home := gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	before := time.Now().Add(-time.Second)
	check(t, inst, showSessionA).mustSucceed(t)
	wantVerdict(t, "held", bash(t, inst, showSessionA, "gh pr merge 12", "default"), gate.VerdictNone)
	writeShowRecord(t, inst, showRecord(showDispatchA, authority.Autonomous, authority.LayerWorkspace))
	wantVerdict(t, "taken away", bash(t, inst, showSessionA, "gh pr merge 12", "default"), gate.VerdictDeny)

	entries := recordOf(t, home, showSessionA).Entries
	if len(entries) != 3 {
		t.Fatalf("entries %+v, want three", entries)
	}
	a, passed, denied := entries[0], entries[1], entries[2]
	if a.Kind != gaterecord.KindAnswer || a.State != "bound" || a.Level != "autonomous" || !slices.Equal(a.Authorities, []string{"merge-pr"}) {
		t.Errorf("answer %+v", a.Entry)
	}
	if passed.Kind != gaterecord.KindStep || passed.Verdict != gate.VerdictNone || len(passed.Steps) != 1 ||
		passed.Steps[0].Operation != "pr-merge" || passed.Steps[0].Reason != "holds merge-pr" || len(passed.Disagrees) != 0 {
		t.Errorf("passed step %+v, disagrees %v", passed.Entry, passed.Disagrees)
	}
	if denied.Verdict != gate.VerdictDeny || !slices.Equal(denied.Disagrees, []string{gaterecord.DisagreesAuthority}) {
		t.Errorf("denied step %+v, disagrees %v", denied.Entry, denied.Disagrees)
	}
	for _, e := range entries {
		if e.Session != showSessionA || e.Dispatch != showDispatchA || e.Instance != "ws-1" || e.Time.Before(before) || e.Time.After(time.Now()) {
			t.Errorf("entry %+v lacks its session, dispatch, instance or time", e.Entry)
		}
	}

	text := runGateRecord(t, "--session", showSessionA)
	lines := strings.Split(text.stdout, "\n")
	if text.code != 0 || len(lines) < 5 {
		t.Fatalf("exit %d, printed %q", text.code, text.stdout)
	}
	for i, has := range [][]string{
		{"answered for this session: bound, autonomous; holds merge-pr"},
		{"pr-merge", "passed the gate", "holds merge-pr"},
		{"pr-merge", "denied", "holds none; needs merge-pr", "<< disagrees: authority"},
	} {
		for _, h := range has {
			if !strings.Contains(lines[i], h) {
				t.Errorf("line %d is %q, want %q in it", i+1, lines[i], h)
			}
		}
	}
	if !strings.Contains(text.stdout, gaterecord.GapNote) {
		t.Errorf("the output doesn't say the record can have gaps:\n%s", text.stdout)
	}

	j := runGateRecord(t, "--session", showSessionA, "--json")
	var doc struct {
		Schema  string
		Entries []struct {
			Entry     string
			Verdict   string
			Disagrees []string
		}
	}
	if err := json.Unmarshal([]byte(j.stdout), &doc); err != nil || j.code != 0 {
		t.Fatalf("exit %d, %v: %s", j.code, err, j.stdout)
	}
	if doc.Schema != "niwa.gate.record/v1" || len(doc.Entries) != 3 || doc.Entries[0].Entry != "answer" ||
		doc.Entries[1].Verdict != "none" || !slices.Equal(doc.Entries[2].Disagrees, []string{"authority"}) {
		t.Errorf("document %+v", doc)
	}
}

// A session with nothing recorded is no error, and what the command can't
// use or read has an exit code of its own.
func TestGateRecordExitCodes(t *testing.T) {
	home := gateTestEnv(t)
	r := runGateRecord(t, "--session", showSessionA)
	if r.code != 0 || !strings.Contains(r.stdout, "no step recorded") || !strings.Contains(r.stdout, gaterecord.GapNote) {
		t.Errorf("no record: exit %d, printed %q", r.code, r.stdout)
	}
	noEntry(t, home, "reading")
	for _, args := range [][]string{nil, {"--session", ""}, {"--session", "x"}, {"--session", strings.ToUpper(showSessionA)}, {"--session", showSessionA, "more"}, {"--no-such"}} {
		if r := runGateRecord(t, args...); r.code != 2 || r.stdout != "" {
			t.Errorf("%q: exit %d, printed %q, want 2 and nothing", args, r.code, r.stdout)
		}
	}
	dir := gaterecord.Dir(home)
	appendGateRecord(gaterecord.Entry{Time: time.Now(), Session: showSessionA, Kind: gaterecord.KindAnswer, State: "bound"})
	if err := os.Chmod(filepath.Join(dir, showSessionA+".jsonl"), 0); err != nil {
		t.Fatal(err)
	}
	if r := runGateRecord(t, "--session", showSessionA); r.code != 1 || r.stdout != "" {
		t.Errorf("an unreadable record: exit %d, printed %q, want 1 and nothing", r.code, r.stdout)
	}
}

// A call with no guarded step, one niwa couldn't decide for want of a policy
// or a payload, and an explain leave no entry.
func TestGateHookRecordsOnlyGuardedSteps(t *testing.T) {
	home := gateTestEnv(t)
	w, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	for _, c := range []string{"ls", "git status", "gh pr view 12"} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "default"), gate.VerdictNone)
	}
	noEntry(t, home, "an unguarded command")
	if doc := bash(t, inst, "not-a-session", "gh pr merge 12", "default"); doc.Failure != gate.FailureBind {
		t.Errorf("failure %q, want bind", doc.Failure)
	}
	noEntry(t, home, "a session id that is none")
	if doc := hookDoc(t, inst, `{"session_id":`); doc.Failure != gate.FailurePayload {
		t.Errorf("failure %q, want payload", doc.Failure)
	}
	noEntry(t, home, "an unreadable payload")
	if r := runGate(t, "", "explain", "--json", "--session", showSessionA, "-C", inst, "--command", "gh pr merge 12"); r.code != 0 {
		t.Fatalf("explain: exit %d: %s", r.code, r.stderr)
	}
	noEntry(t, home, "explain")
	writeShowFile(t, filepath.Join(w.root, ".niwa", "workspace.toml"), "[workspace]\nname = \"ws\"\n[gate]\nno_such_key = 1\n", 0o644)
	if doc := bash(t, inst, showSessionA, "gh pr merge 12", "default"); doc.Failure != gate.FailurePolicy {
		t.Errorf("failure %q, want policy", doc.Failure)
	}
	noEntry(t, home, "a policy failure")
}

// The hook says which agent a call came from in agent_id. Whatever it holds,
// the call is decided as before.
func TestGateHookRecordsSubagent(t *testing.T) {
	home := gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	base := gatePayloadJSON(t, showSessionA, "Bash", map[string]any{"command": "gh pr merge 12"}, "default", inst)
	for i, tc := range []struct {
		id   string
		want bool
	}{{`"a1"`, true}, {`""`, false}, {`null`, false}, {`7`, false}, {`{"a":1}`, false}} {
		wantVerdict(t, tc.id, hookDoc(t, inst, `{"agent_id":`+tc.id+`,`+base[1:]), gate.VerdictNone)
		if e := recordOf(t, home, showSessionA).Entries; len(e) != i+1 || e[i].Subagent != tc.want {
			t.Errorf("agent_id %s: entries %+v, want subagent %t in the last", tc.id, e, tc.want)
		}
	}
}

// A session judged by its dispatch marker has a step that says so.
func TestGateHookRecordsTheMarker(t *testing.T) {
	home := gateTestEnv(t)
	inst := newShowWorkspace(t, checkPolicy).instance(t, "ws-1")
	for i, marker := range []bool{false, true} {
		if marker {
			t.Setenv("NIWA_DISPATCH_MODE", "auto")
		}
		bash(t, inst, showSessionB, "gh pr merge 12", "default")
		if e := recordOf(t, home, showSessionB).Entries; len(e) != i+1 || e[i].State != string(authority.StateNotDispatched) || e[i].JudgedByMarker != marker {
			t.Errorf("marker %t: entries %+v", marker, e)
		}
	}
}

// Each answer of the check is recorded with its state, and one that couldn't
// be given is recorded as unknown.
func TestAuthorityCheckRecordsEachAnswer(t *testing.T) {
	home := gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Supervised, authority.MergePR, authority.CloseIssue)
	last := func(session string) gaterecord.Entry {
		t.Helper()
		e := recordOf(t, home, session).Entries
		if len(e) == 0 {
			t.Fatal("no entry")
		}
		return e[len(e)-1].Entry
	}
	check(t, inst, showSessionA).mustSucceed(t)
	if e := last(showSessionA); e.State != "bound" || e.Level != "supervised" || !slices.Equal(e.Authorities, []string{"merge-pr", "close-issue"}) || e.ReasonCode != "" {
		t.Errorf("bound: %+v", e)
	}
	check(t, inst, showSessionB).mustSucceed(t)
	if e := last(showSessionB); e.State != "not-dispatched" || e.ReasonCode != authority.ReasonNoMapping || e.Level != "" || e.Authorities != nil {
		t.Errorf("not dispatched: %+v", e)
	}

	prev := authcheck.Check
	t.Cleanup(func() { authcheck.Check = prev })
	authcheck.Check = func(context.Context, string, workspace.FoundInstance, []string, authcheck.Finder) (authority.CheckDoc, error) {
		return authority.CheckDoc{}, errors.New("/secret/path is broken")
	}
	check(t, inst, showSessionA).mustFail(t, 1)
	if e := last(showSessionA); e.State != gaterecord.StateUnknown || e.ReasonCode != "" || e.Dispatch != "" || e.Instance != "ws-1" {
		t.Errorf("failed: %+v", e)
	}
	// The mark passes over it: the gate agrees with the answer before.
	authcheck.Check = prev
	bash(t, inst, showSessionA, "gh pr merge 12", "default")
	if e := recordOf(t, home, showSessionA).Entries; len(e) != 3 || len(e[2].Disagrees) != 0 {
		t.Errorf("entries %+v, want no mark", e)
	}
}

// A check that gave up waiting is recorded as unknown, even when its work
// went on and read an answer.
func TestAuthorityCheckRecordsATimeout(t *testing.T) {
	home := gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	work := trackWatchdogWork(t)
	release := make(chan struct{})
	prev, limit := authcheck.Check, authorityWatchdog
	authorityWatchdog = 50 * time.Millisecond
	authcheck.Check = func(ctx context.Context, id string, found workspace.FoundInstance, points []string, find authcheck.Finder) (authority.CheckDoc, error) {
		<-release
		return prev(ctx, id, found, points, find)
	}
	check(t, inst, showSessionA).mustFail(t, 1)
	close(release)
	work.wait()
	authcheck.Check, authorityWatchdog = prev, limit
	if e := recordOf(t, home, showSessionA).Entries; len(e) != 1 || e[0].State != gaterecord.StateUnknown {
		t.Errorf("entries %+v, want one unknown", e)
	}
}

// No entry the hook writes holds command text, an argument or a path, for a
// refusal whose own message names the path too.
func TestGateHookRecordHoldsNoCommandText(t *testing.T) {
	home := gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	const secret = "SECRETTOKEN9q2"
	for _, c := range []string{
		"gh pr merge " + secret + " --subject " + secret,
		"gh issue close 34 --comment " + secret,
		"mywrap gh pr merge " + secret,
		"curl https://" + secret + ".example.com",
		"echo " + secret + " > .niwa/instance.json",
		`eval "$` + secret + `"`,
	} {
		for _, session := range []string{showSessionA, showSessionB} {
			bash(t, inst, session, c, "bypassPermissions")
		}
	}
	doc := bash(t, inst, showSessionA, "echo x > .niwa/instance.json", "default")
	if !strings.Contains(doc.Reason, "instance.json") {
		t.Fatalf("the refusal %q no longer names its path; the test needs another", doc.Reason)
	}
	for _, session := range []string{showSessionA, showSessionB} {
		raw, err := os.ReadFile(filepath.Join(gaterecord.Dir(home), session+".jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		for _, word := range []string{secret, "mywrap", "example.com", "instance.json", ".niwa", inst} {
			if bytes.Contains(raw, []byte(word)) {
				t.Errorf("the record of %s holds %q:\n%s", session, word, raw)
			}
		}
	}
}

// A record that can't be written changes nothing the hook or the check
// prints, and holds neither up.
func TestUnwritableRecordChangesNothing(t *testing.T) {
	home := gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	commands := []string{"gh pr merge 12", "gh issue close 34", "gh release create v1", "echo x > .niwa/instance.json", "ls"}
	outputs := func() []string {
		var out []string
		for _, c := range commands {
			r := runGate(t, gatePayloadJSON(t, showSessionA, "Bash", map[string]any{"command": c}, "default", inst), "hook", "-C", inst)
			out = append(out, r.stdout, r.stderr)
		}
		r := check(t, inst, showSessionA).mustSucceed(t)
		return append(out, r.stdout, r.stderr)
	}
	want := outputs()
	dir := gaterecord.Dir(home)
	file := filepath.Join(dir, showSessionA+".jsonl")
	n := len(recordOf(t, home, showSessionA).Entries)
	if n != 5 {
		t.Fatalf("%d entries, want one for each guarded command and the check", n)
	}

	same := func(t *testing.T) {
		t.Helper()
		start := time.Now()
		if got := outputs(); !slices.Equal(got, want) {
			t.Errorf("printed\n%q\nwant\n%q", got, want)
		}
		// Five of the six wait for the record, each at most its limit.
		// The limit is a number here, so raising the constant fails.
		if gateRecordLimit > 100*time.Millisecond {
			t.Fatalf("the hook and the check wait %s for the record, want 100ms at most", gateRecordLimit)
		}
		if d := time.Since(start); d > 5*gateRecordLimit+5*time.Second {
			t.Errorf("took %v", d)
		}
	}
	t.Run("held lock", func(t *testing.T) {
		f, err := os.Open(file)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := unix.Flock(int(f.Fd()), unix.LOCK_EX); err != nil {
			t.Fatal(err)
		}
		same(t)
	})
	t.Run("unwritable file and folder", func(t *testing.T) {
		if err := errors.Join(os.Chmod(file, 0o400), os.Chmod(dir, 0o500)); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = errors.Join(os.Chmod(dir, 0o700), os.Chmod(file, 0o600)) }()
		same(t)
	})
	if got := len(recordOf(t, home, showSessionA).Entries); got != n {
		t.Errorf("%d entries after the failed writes, want %d", got, n)
	}
	t.Run("a file where the folder should be", func(t *testing.T) {
		if err := errors.Join(os.RemoveAll(dir), os.WriteFile(dir, nil, 0o600)); err != nil {
			t.Fatal(err)
		}
		same(t)
	})
}

// A fault while an entry is built, which happens before the verdict or the
// answer is printed, changes neither, and leaves no entry.
func TestRecordFaultChangesNothing(t *testing.T) {
	home := gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	outputs := func() []string {
		var out []string
		for _, c := range []string{"gh pr merge 12", "gh issue close 34", "ls"} {
			r := runGate(t, gatePayloadJSON(t, showSessionA, "Bash", map[string]any{"command": c}, "default", inst), "hook", "-C", inst)
			out = append(out, r.stdout, r.stderr, strconv.Itoa(r.code))
		}
		r := check(t, inst, showSessionA).mustSucceed(t)
		return append(out, r.stdout, r.stderr)
	}
	want := outputs()
	n := len(recordOf(t, home, showSessionA).Entries)
	if n != 3 {
		t.Fatalf("%d entries, want one for each guarded command and the check", n)
	}

	calls := 0
	oldStep, oldAnswer := stepEntry, answerEntry
	t.Cleanup(func() { stepEntry, answerEntry = oldStep, oldAnswer })
	stepEntry = func(*gateContext, gate.Verdict, bool) *gaterecord.Entry {
		calls++
		panic("the step's entry")
	}
	answerEntry = func(gaterecord.Entry, authority.CheckDoc) gaterecord.Entry {
		calls++
		panic("the answer's entry")
	}
	if got := outputs(); !slices.Equal(got, want) {
		t.Errorf("printed\n%q\nwant\n%q", got, want)
	}
	if calls != 4 {
		t.Errorf("%d faults, want one for each hook call and the check", calls)
	}
	if got := len(recordOf(t, home, showSessionA).Entries); got != n {
		t.Errorf("%d entries after the faults, want %d", got, n)
	}
}

// The entries of a session resumed under a new id are shown with those of
// the id it was dispatched with, whichever is asked for.
func TestGateRecordOfAResumedSession(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous, authority.MergePR)
	resumedRecordDir(t, showSessionA, resumedSessionID, inst)
	check(t, inst, showSessionA).mustSucceed(t)
	wantVerdict(t, "resumed", bash(t, inst, resumedSessionID, "gh pr merge 12", "default"), gate.VerdictNone)
	for _, id := range []string{showSessionA, resumedSessionID} {
		r := runGateRecord(t, "--session", id)
		for _, has := range []string{"sessions of one dispatch: " + id, "answered for this session", "passed the gate"} {
			if !strings.Contains(r.stdout, has) {
				t.Errorf("%s: printed %q, want %q in it", id, r.stdout, has)
			}
		}
	}
}

// The help and the guides write the record's limits out, so a changed constant
// has to change them.
func TestGateRecordLimitsInTheTexts(t *testing.T) {
	steps := fmt.Sprintf("at most %d different steps", gaterecord.MaxSteps)
	days := fmt.Sprintf("%d days", gaterecord.Keep/(24*time.Hour))
	size := fmt.Sprintf("newest %d KiB", gaterecord.MaxFileSize>>10)
	texts := map[string][]string{"the help": {steps, days, size}}
	bodies := map[string]string{"the help": newGateRecordCmd().Long}
	for guide, limits := range map[string][]string{"gate-policy.md": {steps, days, size}, "program-results.md": {fmt.Sprintf("guarded steps, at most %d,", gaterecord.MaxSteps)}} {
		b, err := os.ReadFile(filepath.Join("..", "..", "docs", "guides", guide))
		if err != nil {
			t.Fatal(err)
		}
		texts[guide], bodies[guide] = limits, string(b)
	}
	for name, limits := range texts {
		// A line may break inside a limit.
		body := strings.Join(strings.Fields(bodies[name]), " ")
		for _, limit := range limits {
			if !strings.Contains(body, limit) {
				t.Errorf("%s doesn't say %q", name, limit)
			}
		}
	}
}

// What a step's line adds: a session judged by its dispatch marker, an agent
// inside the session, the whole line's verdict, the steps left out and a
// step that is only possible. An entry of a later niwa is named, no more.
func TestGateRecordText(t *testing.T) {
	home := gateTestEnv(t)
	at := time.Date(2026, 5, 4, 3, 2, 1, 0, time.UTC)
	var steps []gaterecord.Step
	for i := range gaterecord.MaxSteps + 2 {
		steps = append(steps, gaterecord.Step{Operation: "op-" + string(rune('a'+i)), Verdict: gate.VerdictAsk, Possible: true, Reason: "why"})
	}
	e := gaterecord.Entry{Time: at, Session: showSessionA, Kind: gaterecord.KindStep, Verdict: gate.VerdictDeny, State: "not-dispatched", JudgedByMarker: true, Subagent: true}
	e.SetSteps(steps)
	appendGateRecord(e)
	appendGateRecord(gaterecord.Entry{Time: at.Add(time.Second), Session: showSessionA, Kind: "later-kind"})
	appendGateRecord(gaterecord.Entry{Time: at.Add(2 * time.Second), Session: showSessionA, Kind: gaterecord.KindAnswer, State: gaterecord.StateUnknown})
	appendGateRecord(gaterecord.Entry{Time: at.Add(3 * time.Second), Session: showSessionA, Kind: gaterecord.KindAnswer, State: "not-dispatched", ReasonCode: "no-mapping"})
	f, err := os.OpenFile(filepath.Join(gaterecord.Dir(home), showSessionA+".jsonl"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("\n{\"cut"); err != nil || f.Close() != nil {
		t.Fatal(err)
	}
	r := runGateRecord(t, "--session", showSessionA)
	for _, has := range []string{
		"2026-05-04 03:02:01  op-a?", "asks a person", "why   [judged as record-unusable: the session carries a dispatch marker; from an agent inside the session; the whole line: denied; 2 more steps]",
		"later-kind: an entry this niwa doesn't know; --json shows it",
		"answered for this session: unknown; the check gave no answer",
		"answered for this session: not-dispatched (no-mapping)",
		"lines that can't be read: 1",
	} {
		if !strings.Contains(r.stdout, has) {
			t.Errorf("printed\n%s\nwant %q in it", r.stdout, has)
		}
	}
}
