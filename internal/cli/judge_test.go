package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

func checksNamed(v removal.Verdict, name removal.CheckName) []removal.Check {
	var out []removal.Check
	for _, c := range v.Checks {
		if c.Name == name {
			out = append(out, c)
		}
	}
	return out
}

// treeHashes lists every entry under dir, with a content hash for files.
func treeHashes(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		if d.IsDir() {
			out[rel] = "dir"
			return nil
		}
		b, rerr := os.ReadFile(p)
		if rerr != nil {
			return rerr
		}
		out[rel] = string(sha256.New().Sum(b))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func sameHashes(t *testing.T, before, after map[string]string) {
	t.Helper()
	for k, v := range before {
		if after[k] != v {
			t.Errorf("%s changed or vanished", k)
		}
	}
	for k := range after {
		if _, ok := before[k]; !ok {
			t.Errorf("%s appeared", k)
		}
	}
}

// TestQuestionNamesEveryReasonAsAnItem pins that the question lists a
// repository's unpushed branch as a named scan item with its own answer, and
// that a clean instance is removable.
func TestQuestionNamesEveryReasonAsAnItem(t *testing.T) {
	f := newPassFixture(t)
	t.Setenv("HOME", t.TempDir())
	f.addKeptUnit(t, "test-ws-kept", "unpushed-work")

	res := runVerdictPass(t, f, "")
	clean := verdictByName(t, res.Verdicts, "test-ws-pass")
	if !clean.Reached || clean.Verdict.Kind != removal.Reap || removalpass.VerdictAnswer(clean.Verdict) != clidoc.AnswerRemoved {
		t.Fatalf("clean unit %+v; want removable", clean)
	}
	kept := verdictByName(t, res.Verdicts, "test-ws-kept")
	if kept.Verdict.Kind != removal.Keep || len(checksNamed(kept.Verdict, removal.CheckRepository)) == 0 {
		t.Fatalf("kept unit checks %s; want a repository keep", describeItems(kept.Verdict.Checks))
	}
	if len(checksNamed(kept.Verdict, removal.CheckScan)) == 0 {
		t.Errorf("kept unit checks %s; want a scan item for the unpushed branch", describeItems(kept.Verdict.Checks))
	}
	if removalpass.VerdictAnswer(kept.Verdict) != clidoc.AnswerHeld {
		t.Errorf("answer %s; want held", removalpass.VerdictAnswer(kept.Verdict))
	}
}

// TestQuestionGateIsAskedOnceAndItsFailuresAreItems pins stage 1: the
// before_remove command runs once for the unit, and each way it can fail to
// answer is a gate item of its own class.
func TestQuestionGateIsAskedOnceAndItsFailuresAreItems(t *testing.T) {
	cases := []struct {
		name    string
		command string
		timeout string
		held    bool
		want    string
	}{
		{"refusal", "echo 'no thanks'; exit 1", "", true, "no thanks"},
		{"timeout", "sleep 5", `timeout = "1s"`, false, "timed out"},
		{"crash", "kill -9 $$", "", false, "signal"},
		{"missing", "/no/such/program-niwa-test", "", false, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newPassFixture(t)
			t.Setenv("HOME", t.TempDir())
			counter := filepath.Join(t.TempDir(), "runs")
			cmd := "echo x >> " + counter + "; " + c.command
			f.appendConfig(t, "\n[session.before_remove]\ncommand = \""+strings.ReplaceAll(cmd, `"`, `\"`)+"\"\n"+c.timeout+"\n")
			res := runVerdictPass(t, f, "")
			u := verdictByName(t, res.Verdicts, "test-ws-pass")
			items := checksNamed(u.Verdict, removal.CheckGate)
			if len(items) != 1 {
				t.Fatalf("checks %s; want one gate item", describeItems(u.Verdict.Checks))
			}
			if items[0].Held() != c.held {
				t.Errorf("held = %t, want %t (%s)", items[0].Held(), c.held, items[0].Evidence)
			}
			if c.want != "" && !strings.Contains(items[0].Evidence, c.want) {
				t.Errorf("evidence %q lacks %q", items[0].Evidence, c.want)
			}
			if u.Verdict.Kind != removal.Keep {
				t.Errorf("verdict %v; a gate that didn't allow is never removable", u.Verdict.Kind)
			}
			b, _ := os.ReadFile(counter)
			if n := strings.Count(string(b), "x"); n != 1 {
				t.Errorf("the gate ran %d times; want once", n)
			}
		})
	}
}

// TestQuestionReadsTheLockAndNeverTakesIt pins that a lock another process
// holds is a could-not-check item, and that the question leaves the lock
// file and everything under the instance as it was.
func TestQuestionReadsTheLockAndNeverTakesIt(t *testing.T) {
	f := newPassFixture(t)
	home := t.TempDir()
	t.Setenv("HOME", home)

	// A free lock: nothing is created by the question. The first pass
	// makes the claude scratch directory every pass makes; the lock file and
	// everything else is what the second compares.
	runVerdictPass(t, f, "")
	snapHome := treeHashes(t, home)
	snapInst := treeHashes(t, f.inst)
	res := runVerdictPass(t, f, "")
	u := verdictByName(t, res.Verdicts, "test-ws-pass")
	if len(checksNamed(u.Verdict, removal.CheckLock)) != 0 || u.Verdict.Kind != removal.Reap {
		t.Fatalf("free lock: checks %s; want removable", describeItems(u.Verdict.Checks))
	}
	sameHashes(t, snapHome, treeHashes(t, home))

	// A held lock: a could-not-check item, files unchanged.
	release, err := instancelock.Take(f.inst, "other")
	if err != nil {
		t.Fatal(err)
	}
	snapHome = treeHashes(t, home)
	res = runVerdictPass(t, f, "")
	afterHeld := treeHashes(t, home)
	release()
	u = verdictByName(t, res.Verdicts, "test-ws-pass")
	items := checksNamed(u.Verdict, removal.CheckLock)
	if len(items) != 1 || items[0].Held() || !strings.Contains(items[0].Evidence, "the instance is being changed") {
		t.Fatalf("held lock: checks %s; want one could-not-check lock item", describeItems(u.Verdict.Checks))
	}
	if removalpass.VerdictAnswer(u.Verdict) != clidoc.AnswerCouldNotCheck {
		t.Errorf("answer %s; want could-not-check", removalpass.VerdictAnswer(u.Verdict))
	}
	sameHashes(t, snapHome, afterHeld)
	sameHashes(t, snapInst, treeHashes(t, f.inst))
}

// TestQuestionCutByTheDeadlineIsNeverRemovable pins that a unit the deadline
// cut short answers could-not-check in the document.
func TestQuestionCutByTheDeadlineIsNeverRemovable(t *testing.T) {
	f := newPassFixture(t)
	t.Setenv("HOME", t.TempDir())
	prev := removalpass.PassDeadline
	removalpass.PassDeadline = 0
	t.Cleanup(func() { removalpass.PassDeadline = prev })
	res := runVerdictPass(t, f, "")
	var out bytes.Buffer
	if err := removalpass.PrintVerdictsJSON(&out, res.Verdicts); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Units []struct {
			Reached       bool   `json:"reached"`
			Verdict       string `json:"verdict"`
			RemovalAnswer string `json:"removal_answer"`
		} `json:"units"`
	}
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Units) != 1 || doc.Units[0].Reached || doc.Units[0].Verdict != "keep" || doc.Units[0].RemovalAnswer != clidoc.AnswerCouldNotCheck {
		t.Fatalf("units %+v; want one unreached keep answering could-not-check", doc.Units)
	}
}

// TestVerdictsDocumentCarriesAnswersAndJudgment pins the document's new
// members and that a reader written for the old document still reads it.
func TestVerdictsDocumentCarriesAnswersAndJudgment(t *testing.T) {
	f := newPassFixture(t)
	t.Setenv("HOME", t.TempDir())
	f.addKeptUnit(t, "test-ws-kept", "unpushed-work")
	f.appendConfig(t, "\n[session.before_remove]\ncommand = \"/no/such/program-niwa-test\"\n")
	res := runVerdictPass(t, f, "test-ws-kept")
	var out bytes.Buffer
	if err := removalpass.PrintVerdictsJSON(&out, res.Verdicts); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Schema   string   `json:"schema"`
		Judgment []string `json:"judgment"`
		Units    []struct {
			Instance      string `json:"instance"`
			Verdict       string `json:"verdict"`
			RemovalAnswer string `json:"removal_answer"`
			Checks        []struct {
				Check  string `json:"check"`
				Answer string `json:"answer"`
			} `json:"checks"`
		} `json:"units"`
	}
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Schema != "niwa.verdicts/v1" {
		t.Errorf("schema %q", doc.Schema)
	}
	if strings.Join(doc.Judgment, ",") != "scan,hand,gate,session,liveness" {
		t.Errorf("judgment %v", doc.Judgment)
	}
	if len(doc.Units) != 1 {
		t.Fatalf("units %+v", doc.Units)
	}
	answers := map[string]string{}
	for _, c := range doc.Units[0].Checks {
		if c.Answer != clidoc.AnswerHeld && c.Answer != clidoc.AnswerCouldNotCheck {
			t.Errorf("check %s answer %q", c.Check, c.Answer)
		}
		answers[c.Check] = c.Answer
	}
	if answers["gate"] != clidoc.AnswerCouldNotCheck || answers["repository"] != clidoc.AnswerHeld {
		t.Errorf("answers %v; want gate could-not-check and repository held", answers)
	}
	// held beats could-not-check
	if doc.Units[0].RemovalAnswer != clidoc.AnswerHeld {
		t.Errorf("removal_answer %q; want held for a unit with both", doc.Units[0].RemovalAnswer)
	}

	// An old reader knows only these members and ignores the rest.
	var old struct {
		Schema string `json:"schema"`
		Units  []struct {
			Instance string `json:"instance"`
			Verdict  string `json:"verdict"`
			Reached  bool   `json:"reached"`
		} `json:"units"`
	}
	if err := json.Unmarshal(out.Bytes(), &old); err != nil || len(old.Units) != 1 || old.Units[0].Verdict != "keep" {
		t.Errorf("old reader: %v %+v", err, old)
	}
}

// TestReapVerdictOnlyExitCodes pins the exit-code contract: 0 for any
// printed document, the no-document code when none could be produced, and
// the usage code for a usage error.
func TestReapVerdictOnlyExitCodes(t *testing.T) {
	f := newPassFixture(t)
	t.Setenv("HOME", filepath.Dir(f.jobsDir))
	f.addKeptUnit(t, "test-ws-kept", "unpushed-work")

	// A document with a keep in it is still exit 0.
	out, _, err := runReapCommand(t, f.root, "--verdict-only", "--json")
	if err != nil || out == "" {
		t.Fatalf("a printed document: err %v, out %q; want exit 0", err, out)
	}

	// A usage error keeps the usage code.
	_, _, err = runReapCommand(t, f.root, "--verdict-only", "no/such")
	var ece *sessionattach.ExitCodeError
	if err == nil || errors.As(err, &ece) {
		t.Errorf("usage error %v; want a plain error (exit %d)", err, reapVerdictsUsageExit)
	}

	// No document: invalid settings.
	f.appendConfig(t, "build_trees = [\"x\"]\n")
	out, _, err = runReapCommand(t, f.root, "--verdict-only")
	if !errors.As(err, &ece) || ece.Code != reapVerdictsNoDocumentExit || out != "" {
		t.Errorf("invalid settings: err %v, out %q; want exit %d and no document", err, out, reapVerdictsNoDocumentExit)
	}
}

// TestQuestionKeepsGateWithinTheDeadline pins that the gate's wait is bounded
// by the pass's remaining time: a pass given little time leaves the unit
// could-not-check, never removable.
func TestQuestionKeepsGateWithinTheDeadline(t *testing.T) {
	f := newPassFixture(t)
	t.Setenv("HOME", t.TempDir())
	f.appendConfig(t, "\n[session.before_remove]\ncommand = \"sleep 20\"\ntimeout = \"60s\"\n")
	prev := removalpass.PassDeadline
	removalpass.PassDeadline = 2 * time.Second
	t.Cleanup(func() { removalpass.PassDeadline = prev })
	start := time.Now()
	res, err := runPass(context.Background(), f.root, removalpass.PassVerdictOnly, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 10*time.Second {
		t.Errorf("the pass took %s past its 2s deadline", time.Since(start))
	}
	u := verdictByName(t, res.Verdicts, "test-ws-pass")
	if u.Verdict.Kind == removal.Reap && u.Reached {
		t.Fatalf("a unit whose gate was cut off was answered removable")
	}
	if removalpass.VerdictAnswer(u.Verdict) == clidoc.AnswerRemoved && u.Reached {
		t.Fatalf("answered removed")
	}
}

func questionOver(t *testing.T, root string) []removalpass.UnitVerdict {
	t.Helper()
	res, err := runPass(context.Background(), root, removalpass.PassVerdictOnly, removalpass.PassScope{JobsDir: emptyJobsRoot(t), Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	return res.Verdicts
}

// TestQuestionAndDestroyNameTheSameReasons runs an unforced destroy and the
// question on one instance a running session and the gate both keep: each
// reason destroy refuses with is an item of the question, under its check's
// name, in the same words.
func TestQuestionAndDestroyNameTheSameReasons(t *testing.T) {
	root := destroyTestSetup(t, []string{"alpha"})
	t.Setenv("HOME", t.TempDir())
	instance := filepath.Join(root, "alpha")
	mapNamedSession(t, root, ownerSID, instance, "fix-thing")
	declareLoggingGate(t, root, "/alpha")
	fake := fakeClaudeSessions{rows: []removalpass.ClaudeSessionRow{runningRow(ownerSID)}}
	installFakeClaudeSessions(t, &fake)
	chdirTo(t, root)
	stderr := quietDestroyCmd()
	setDestroyFlags(t, false, false, "")
	if err := runDestroy(destroyCmd, []string{"alpha"}); err == nil {
		t.Fatal("destroy succeeded")
	}
	refusal := stderr.String()

	u := verdictByName(t, questionOver(t, root), "alpha")
	if u.Verdict.Kind != removal.Keep {
		t.Fatalf("the question let go what destroy refused: %s", describeItems(u.Verdict.Checks))
	}
	for name, want := range map[removal.CheckName]string{
		removal.CheckSession: "Claude session 11111111 (fix-thing) is still running",
		removal.CheckGate:    `reason from before_remove: "kept by test"`,
	} {
		items := checksNamed(u.Verdict, name)
		if len(items) != 1 || !strings.Contains(items[0].Evidence, want) {
			t.Errorf("%s items %+v; want one naming %q", name, items, want)
		}
		if !strings.Contains(refusal, want) {
			t.Errorf("destroy's refusal lacks %q", want)
		}
	}
}

// TestQuestionAgreesWithDestroyOnAnUnmappedInstance pins that the question
// judges an instance no session is mapped to the way an unforced destroy
// does: removed when clean, and held, naming the file, when it holds an
// untracked one.
func TestQuestionAgreesWithDestroyOnAnUnmappedInstance(t *testing.T) {
	t.Run("clean", func(t *testing.T) {
		root := destroyTestSetup(t, []string{"beta"})
		t.Setenv("HOME", t.TempDir())
		u := verdictByName(t, questionOver(t, root), "beta")
		if u.Verdict.Kind != removal.Reap || len(u.Verdict.Checks) != 0 {
			t.Fatalf("question checks %s; want removed", describeItems(u.Verdict.Checks))
		}
		chdirTo(t, root)
		quietDestroyCmd()
		setDestroyFlags(t, false, false, "")
		if err := runDestroy(destroyCmd, []string{"beta"}); err != nil {
			t.Fatalf("unforced destroy refused an instance the question removes: %v", err)
		}
		if _, err := os.Stat(filepath.Join(root, "beta")); err == nil {
			t.Error("beta is still there")
		}
	})
	t.Run("untracked file", func(t *testing.T) {
		root := destroyTestSetup(t, []string{"beta"})
		t.Setenv("HOME", t.TempDir())
		repo := filepath.Join(root, "beta", "myrepo")
		scanInitGitRepoForCLITest(t, repo)
		writeTestFile(t, filepath.Join(repo, "notes.txt"), "x\n")
		u := verdictByName(t, questionOver(t, root), "beta")
		if u.Verdict.Kind != removal.Keep || !strings.Contains(describeEvidence(u.Verdict.Checks), "notes.txt") {
			t.Fatalf("question: %s %q; want held naming notes.txt", describeItems(u.Verdict.Checks), describeEvidence(u.Verdict.Checks))
		}
		if len(checksNamed(u.Verdict, removal.CheckLiveness)) != 0 {
			t.Errorf("question checks %s; the missing mapping alone must not keep", describeItems(u.Verdict.Checks))
		}
		chdirTo(t, root)
		quietDestroyCmd()
		setDestroyFlags(t, false, false, "")
		if err := runDestroy(destroyCmd, []string{"beta"}); err == nil {
			t.Fatal("unforced destroy removed an instance the question holds")
		}
		if _, err := os.Stat(filepath.Join(root, "beta")); err != nil {
			t.Fatalf("destroy refused but the instance is gone: %v", err)
		}
	})
}

// A mapped instance that isn't ephemeral is judged by the question as an
// unforced destroy judges it: removed when its session isn't running, held
// by the session item when it is. The selection class decides neither.
func TestQuestionAgreesWithDestroyOnAMappedNonEphemeralInstance(t *testing.T) {
	setup := func(t *testing.T, running bool) string {
		root := destroyTestSetup(t, []string{"beta"})
		t.Setenv("HOME", t.TempDir())
		instance := filepath.Join(root, "beta")
		if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{
			SessionID: ownerSID, InstanceName: "beta", InstancePath: instance,
			Created: time.Now(), Ephemeral: false, Agent: "claude", SessionName: "fix-thing",
		}); err != nil {
			t.Fatal(err)
		}
		fake := fakeClaudeSessions{}
		if running {
			fake.rows = []removalpass.ClaudeSessionRow{runningRow(ownerSID)}
		}
		installFakeClaudeSessions(t, &fake)
		return root
	}
	t.Run("session not running", func(t *testing.T) {
		root := setup(t, false)
		u := verdictByName(t, questionOver(t, root), "beta")
		if u.Verdict.Kind != removal.Reap || len(u.Verdict.Checks) != 0 {
			t.Fatalf("question checks %s; want removed", describeItems(u.Verdict.Checks))
		}
		chdirTo(t, root)
		quietDestroyCmd()
		setDestroyFlags(t, false, false, "")
		if err := runDestroy(destroyCmd, []string{"beta"}); err != nil {
			t.Fatalf("unforced destroy refused an instance the question removes: %v", err)
		}
		if _, err := os.Stat(filepath.Join(root, "beta")); err == nil {
			t.Error("beta is still there")
		}
	})
	t.Run("session running", func(t *testing.T) {
		root := setup(t, true)
		u := verdictByName(t, questionOver(t, root), "beta")
		if u.Verdict.Kind != removal.Keep || len(checksNamed(u.Verdict, removal.CheckSession)) == 0 {
			t.Fatalf("question checks %s; want a session item", describeItems(u.Verdict.Checks))
		}
		if len(checksNamed(u.Verdict, removal.CheckLiveness)) != 0 {
			t.Errorf("question checks %s; the selection class alone must not keep", describeItems(u.Verdict.Checks))
		}
		var doc bytes.Buffer
		if err := removalpass.PrintVerdictsJSON(&doc, []removalpass.UnitVerdict{u}); err != nil {
			t.Fatal(err)
		}
		var parsed struct {
			Units []struct {
				Checks []struct {
					Check    string   `json:"check"`
					Sessions []string `json:"sessions"`
				} `json:"checks"`
			} `json:"units"`
		}
		if err := json.Unmarshal(doc.Bytes(), &parsed); err != nil {
			t.Fatal(err)
		}
		held := ""
		for _, c := range parsed.Units[0].Checks {
			if c.Check == "session" {
				held = strings.Join(c.Sessions, ",")
			}
		}
		if held != ownerSID {
			t.Errorf("the session check's sessions = %q, want the holding session %q", held, ownerSID)
		}
		chdirTo(t, root)
		quietDestroyCmd()
		setDestroyFlags(t, false, false, "")
		if err := runDestroy(destroyCmd, []string{"beta"}); err == nil {
			t.Fatal("unforced destroy removed an instance the question holds")
		}
		if _, err := os.Stat(filepath.Join(root, "beta")); err != nil {
			t.Fatalf("destroy refused but the instance is gone: %v", err)
		}
	})
}

// A live process working inside an unmapped instance still keeps it under
// the question: only the missing mapping stopped counting. (The session
// listing is read through session mappings in destroy and the question
// alike, so an instance with none has no session item either way.)
func TestQuestionKeepsAnUnmappedInstanceWithALiveProcessInIt(t *testing.T) {
	root := destroyTestSetup(t, []string{"beta"})
	t.Setenv("HOME", t.TempDir())
	cmd := exec.Command("sleep", "30")
	cmd.Dir = filepath.Join(root, "beta")
	if err := cmd.Start(); err != nil {
		t.Skipf("can't start a process: %v", err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _, _ = cmd.Process.Wait() })

	u := verdictByName(t, questionOver(t, root), "beta")
	if u.Verdict.Kind != removal.Keep || len(checksNamed(u.Verdict, removal.CheckLiveness)) == 0 {
		t.Fatalf("question checks %s; want a liveness item for the live process", describeItems(u.Verdict.Checks))
	}
	if !strings.Contains(describeEvidence(u.Verdict.Checks), "working directory") {
		t.Errorf("evidence %q; want the live process named", describeEvidence(u.Verdict.Checks))
	}
}

// TestIgnoredFilesSettingFlipsTheQuestionAndDestroyTogether pins that the one
// removal setting that decides an ignored file reaches both: with the
// default the file is disposable and the instance is removable, with
// ignored_files = "unique" both hold it, naming the file.
func TestIgnoredFilesSettingFlipsTheQuestionAndDestroyTogether(t *testing.T) {
	f := newPassFixture(t)
	t.Setenv("HOME", filepath.Dir(f.jobsDir))
	passGit(t, f.clone, "config", "core.excludesFile", "/dev/null")
	writeTestFile(t, filepath.Join(f.clone, ".git", "info", "exclude"), "*.cache\n")
	writeTestFile(t, filepath.Join(f.clone, "scratch.cache"), "x\n")

	u := verdictByName(t, runVerdictPass(t, f, "").Verdicts, "test-ws-pass")
	if u.Verdict.Kind != removal.Reap {
		t.Fatalf("default setting: %s; want removable", describeItems(u.Verdict.Checks))
	}

	f.appendConfig(t, "\n[session.removal]\nignored_files = \"unique\"\n")
	u = verdictByName(t, runVerdictPass(t, f, "").Verdicts, "test-ws-pass")
	if u.Verdict.Kind != removal.Keep || !strings.Contains(describeEvidence(u.Verdict.Checks), "scratch.cache") {
		t.Fatalf("unique setting: %s %q; want held naming scratch.cache", describeItems(u.Verdict.Checks), describeEvidence(u.Verdict.Checks))
	}

	chdirTo(t, f.root)
	stderr := quietDestroyCmd()
	setDestroyFlags(t, false, false, "")
	if err := runDestroy(destroyCmd, []string{"test-ws-pass"}); err == nil {
		t.Fatalf("unforced destroy removed an instance the setting holds:\n%s", stderr.String())
	}
	if _, err := os.Stat(f.inst); err != nil {
		t.Fatalf("the instance is gone after the refusal: %v", err)
	}
}

func describeEvidence(checks []removal.Check) string {
	var parts []string
	for _, c := range checks {
		parts = append(parts, c.Evidence+" "+strings.Join(c.Paths, " "))
	}
	return strings.Join(parts, "; ")
}

// TestQuestionDestroyAndCleanupAgreeOnTheSameFixtures runs one fixture per
// refusal reason through the verdict pass's question, an unforced destroy and
// cleanup: where the question names the reason as an item, both commands
// refuse and leave the instance, and where it finds nothing, destroy goes
// ahead.
func TestQuestionDestroyAndCleanupAgreeOnTheSameFixtures(t *testing.T) {
	fixtures := []struct {
		name  string
		setup func(t *testing.T, f passFixture)
		want  string // text an item must carry; empty when removable
	}{
		{"modified file", func(t *testing.T, f passFixture) {
			writeTestFile(t, filepath.Join(f.clone, "README"), "changed\n")
		}, "README"},
		{"untracked file", func(t *testing.T, f passFixture) {
			writeTestFile(t, filepath.Join(f.clone, "notes.txt"), "x\n")
		}, "notes.txt"},
		{"stash", func(t *testing.T, f passFixture) {
			writeTestFile(t, filepath.Join(f.clone, "kept.txt"), "x\n")
			passGit(t, f.clone, "add", "kept.txt")
			passGit(t, f.clone, "commit", "-q", "--allow-empty", "-m", "base")
			writeTestFile(t, filepath.Join(f.clone, "kept.txt"), "y\n")
			passGit(t, f.clone, "stash", "push", "-q")
		}, "stash"},
		{"unpushed branch", func(t *testing.T, f passFixture) { f.commitUnpushed(t, "never-pushed") }, "never-pushed"},
		{"linked worktree", func(t *testing.T, f passFixture) {
			passGit(t, f.clone, "commit", "-q", "--allow-empty", "-m", "base")
			passGit(t, f.clone, "worktree", "add", "-q", "-b", "side", filepath.Join(f.inst, "tools", "app-side"))
			writeTestFile(t, filepath.Join(f.inst, "tools", "app-side", "side.txt"), "x\n")
		}, "side.txt"},
		{"clean", func(t *testing.T, f passFixture) {}, ""},
	}
	for _, fx := range fixtures {
		t.Run(fx.name, func(t *testing.T) {
			f := newPassFixture(t)
			t.Setenv("HOME", filepath.Dir(f.jobsDir))
			fx.setup(t, f)

			u := verdictByName(t, runVerdictPass(t, f, "").Verdicts, "test-ws-pass")
			if fx.want == "" {
				if u.Verdict.Kind != removal.Reap {
					t.Fatalf("clean fixture: %s; want removable", describeItems(u.Verdict.Checks))
				}
				chdirTo(t, f.root)
				stderr := quietDestroyCmd()
				setDestroyFlags(t, false, false, "")
				if err := runDestroy(destroyCmd, []string{"test-ws-pass"}); err != nil {
					t.Fatalf("unforced destroy refused what the question calls removable: %v\n%s", err, stderr.String())
				}
				return
			}
			if u.Verdict.Kind != removal.Keep || !strings.Contains(describeEvidence(u.Verdict.Checks), fx.want) {
				t.Fatalf("question: %s %q; want held naming %q", describeItems(u.Verdict.Checks), describeEvidence(u.Verdict.Checks), fx.want)
			}
			for _, c := range u.Verdict.Checks {
				if c.Name == "" {
					t.Errorf("an item has no name: %+v", c)
				}
			}
			chdirTo(t, f.root)
			stderr := quietDestroyCmd()
			setDestroyFlags(t, false, false, "")
			err := runDestroy(destroyCmd, []string{"test-ws-pass"})
			if err == nil {
				t.Fatalf("unforced destroy removed what the question holds:\n%s", stderr.String())
			}
			if !strings.Contains(err.Error(), fx.want) {
				t.Errorf("destroy's refusal does not name %q: %v", fx.want, err)
			}
			if _, err := os.Stat(f.inst); err != nil {
				t.Fatalf("destroy refused but the instance is gone: %v", err)
			}
			if _, _, err := runCleanupCommand(t, "--workspace", f.root, "test-ws-pass"); err == nil {
				t.Errorf("cleanup removed what the question holds")
			}
			if _, err := os.Stat(f.inst); err != nil {
				t.Fatalf("cleanup refused but the instance is gone: %v", err)
			}
		})
	}
}

// A pattern in the ignored-files setting that matches no file changes
// neither answer: the same fixture stays removable for the question and for
// an unforced destroy.
func TestIgnoredFilesSettingThatMatchesNothingChangesNothing(t *testing.T) {
	f := newPassFixture(t)
	t.Setenv("HOME", filepath.Dir(f.jobsDir))
	passGit(t, f.clone, "config", "core.excludesFile", "/dev/null")
	writeTestFile(t, filepath.Join(f.clone, ".git", "info", "exclude"), "*.cache\n")
	f.appendConfig(t, "\n[session.removal]\nignored_files = \"unique\"\n")

	u := verdictByName(t, runVerdictPass(t, f, "").Verdicts, "test-ws-pass")
	if u.Verdict.Kind != removal.Reap {
		t.Fatalf("no ignored file present: %s; want removable", describeItems(u.Verdict.Checks))
	}
	chdirTo(t, f.root)
	stderr := quietDestroyCmd()
	setDestroyFlags(t, false, false, "")
	if err := runDestroy(destroyCmd, []string{"test-ws-pass"}); err != nil {
		t.Fatalf("unforced destroy refused with nothing ignored present: %v\n%s", err, stderr.String())
	}
}

// A loss about a branch's forge state is a forge item, any other loss a scan
// item, and one the scan couldn't verify is could-not-check.
func TestQuestionItemsClassifyForgeAndScanLosses(t *testing.T) {
	scan := workspace.InstanceScan{Repos: []workspace.RepoScan{{Name: "app", Losses: []workspace.Loss{
		{Kind: workspace.LossUnlanded, Detail: "branch a: its pull request closed without landing"},
		{Kind: workspace.LossUnverified, Detail: "branch b: the forge didn't answer"},
		{Kind: workspace.LossUntracked, Detail: "1 untracked file"},
	}}}}
	items := removalpass.QuestionItems(scan, nil)
	var forge, scanItems, couldNot int
	for _, c := range items {
		switch c.Name {
		case removal.CheckForge:
			forge++
		case removal.CheckScan:
			scanItems++
		}
		if !c.Held() {
			couldNot++
		}
	}
	if forge != 2 || scanItems != 1 || couldNot != 1 {
		t.Fatalf("items %s: forge %d scan %d could-not-check %d; want 2, 1, 1", describeItems(items), forge, scanItems, couldNot)
	}
}

// A path a [[session.removal.unique]] pattern matches keeps the unit even
// though git ignores it, and the question, an unforced destroy and cleanup
// all say so, naming the path.
func TestUniqueRemovalPatternHoldsAnIgnoredFileForEveryRoute(t *testing.T) {
	f := newPassFixture(t)
	t.Setenv("HOME", filepath.Dir(f.jobsDir))
	passGit(t, f.clone, "config", "core.excludesFile", "/dev/null")
	writeTestFile(t, filepath.Join(f.clone, ".git", "info", "exclude"), "notes/\n")
	writeTestFile(t, filepath.Join(f.clone, "notes", "plan.md"), "plan\n")

	u := verdictByName(t, runVerdictPass(t, f, "").Verdicts, "test-ws-pass")
	if u.Verdict.Kind != removal.Reap {
		t.Fatalf("default: %s; want removable", describeItems(u.Verdict.Checks))
	}

	f.appendConfig(t, "\n[[session.removal.unique]]\npattern = \"notes/**\"\nreview = \"keep plans\"\n")
	u = verdictByName(t, runVerdictPass(t, f, "").Verdicts, "test-ws-pass")
	if u.Verdict.Kind != removal.Keep || !strings.Contains(describeEvidence(u.Verdict.Checks), "notes/") {
		t.Fatalf("question: %s %q; want held naming notes/", describeItems(u.Verdict.Checks), describeEvidence(u.Verdict.Checks))
	}

	chdirTo(t, f.root)
	stderr := quietDestroyCmd()
	setDestroyFlags(t, false, false, "")
	err := runDestroy(destroyCmd, []string{"test-ws-pass"})
	if err == nil {
		t.Fatalf("unforced destroy removed a unit holding a unique path:\n%s", stderr.String())
	}
	if !strings.Contains(err.Error(), "notes/") {
		t.Errorf("destroy's refusal does not name notes/: %v", err)
	}
	if _, err := os.Stat(f.inst); err != nil {
		t.Fatalf("destroy refused but the instance is gone: %v", err)
	}
	if _, _, err := runCleanupCommand(t, "--workspace", f.root, "test-ws-pass"); err == nil {
		t.Errorf("cleanup removed a unit holding a unique path")
	}
	if _, err := os.Stat(f.inst); err != nil {
		t.Fatalf("cleanup refused but the instance is gone: %v", err)
	}
}

// A branch whose pull request merged without its commits landing is a forge
// item of the question, and an unforced destroy keeps the same instance. The
// forge is faked at the API URL; the repository's origin is a github.com URL
// that insteadOf sends to the local bare repository.
func TestQuestionAndDestroyKeepABranchWhosePullRequestMergedWithoutItsCommits(t *testing.T) {
	f := newPassFixture(t)
	t.Setenv("HOME", filepath.Dir(f.jobsDir))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/acme/widget":
			_, _ = io.WriteString(w, `{"fork": false}`)
		case "/repos/acme/widget/pulls":
			_, _ = io.WriteString(w, `[{"number": 5, "state": "closed", "merged_at": "2026-09-01T00:00:00Z", "head": {"ref": "feat", "sha": "x"}}]`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("NIWA_GITHUB_API_URL", srv.URL)
	t.Setenv("GITHUB_TOKEN", "test-token")
	removalpass.ExtraScanOptions = []workspace.ScanOption{
		workspace.WithGitCommand(plainScanGit), workspace.WithRemoteFetch(plainScanFetch(t)),
	}
	t.Cleanup(func() { removalpass.ExtraScanOptions = nil })

	bare := strings.TrimSpace(passGitOut(t, f.clone, "remote", "get-url", "origin"))
	bare = strings.TrimPrefix(bare, "file://")
	const ghURL = "https://github.com/acme/widget.git"
	passGit(t, f.clone, "config", "url."+bare+".insteadOf", ghURL)
	passGit(t, f.clone, "remote", "set-url", "origin", ghURL)
	passGit(t, f.clone, "checkout", "-q", "-b", "feat")
	writeTestFile(t, filepath.Join(f.clone, "f.txt"), "work\n")
	passGit(t, f.clone, "add", "f.txt")
	passGit(t, f.clone, "commit", "-q", "-m", "work")
	passGit(t, f.clone, "push", "-q", "-u", "origin", "feat")
	passGit(t, f.clone, "checkout", "-q", "main")

	u := verdictByName(t, runVerdictPass(t, f, "").Verdicts, "test-ws-pass")
	forge := checksNamed(u.Verdict, removal.CheckForge)
	if u.Verdict.Kind != removal.Keep || len(forge) == 0 {
		t.Fatalf("question: %s; want a forge item", describeItems(u.Verdict.Checks))
	}
	if !strings.Contains(forge[0].Evidence, "feat") || !strings.Contains(forge[0].Evidence, "merged") || !forge[0].Held() {
		t.Errorf("forge item %+v; want a held item naming feat", forge[0])
	}

	chdirTo(t, f.root)
	stderr := quietDestroyCmd()
	setDestroyFlags(t, false, false, "")
	err := runDestroy(destroyCmd, []string{"test-ws-pass"})
	if err == nil {
		t.Fatalf("unforced destroy removed the instance the question holds:\n%s", stderr.String())
	}
	if !strings.Contains(err.Error(), "feat") {
		t.Errorf("destroy's refusal does not name feat: %v", err)
	}
	if _, err := os.Stat(f.inst); err != nil {
		t.Fatalf("destroy refused but the instance is gone: %v", err)
	}
}

// Every failure that produces no document, other than a usage error, exits 3
// with its reason: instances that can't be listed, and a named instance the
// pass found no unit for.
func TestReapVerdictOnlyNoDocumentFailuresExitThree(t *testing.T) {
	prevOnly, prevJSON := reapVerdictOnly, reapJSON
	reapVerdictOnly, reapJSON = true, true
	t.Cleanup(func() { reapVerdictOnly, reapJSON = prevOnly, prevJSON })

	var ece *sessionattach.ExitCodeError
	var out bytes.Buffer
	reapCmd.SetOut(&out)
	t.Cleanup(func() { reapCmd.SetOut(nil) })

	err := runReapVerdicts(reapCmd, filepath.Join(t.TempDir(), "gone"), "alpha")
	if !errors.As(err, &ece) || ece.Code != reapVerdictsNoDocumentExit || !strings.Contains(ece.Msg, "enumerating instances") {
		t.Errorf("instances unreadable: %v; want exit %d naming the reason", err, reapVerdictsNoDocumentExit)
	}

	root := destroyTestSetup(t, []string{"alpha"})
	prev := removalpass.VerdictPassFunc
	removalpass.VerdictPassFunc = func(context.Context, string, removalpass.PassMode, removalpass.PassScope) (removalpass.PassResult, error) {
		return removalpass.PassResult{}, nil
	}
	t.Cleanup(func() { removalpass.VerdictPassFunc = prev })
	ece = nil
	err = runReapVerdicts(reapCmd, root, "alpha")
	if !errors.As(err, &ece) || ece.Code != reapVerdictsNoDocumentExit || !strings.Contains(ece.Msg, "alpha") {
		t.Errorf("no unit for a named instance: %v; want exit %d naming it", err, reapVerdictsNoDocumentExit)
	}
	if out.Len() != 0 {
		t.Errorf("stdout %q; want no document", out.String())
	}
}

// TestVerdictsDocumentCarriesItemsFromTheScan pins that the document of a
// real verdict-only pass names what the scan found as structured items (the
// repository, the scan's kind word and the branch), built from its findings
// and not from the evidence text.
func TestVerdictsDocumentCarriesItemsFromTheScan(t *testing.T) {
	f := newPassFixture(t)
	t.Setenv("HOME", t.TempDir())
	inst := f.addKeptUnit(t, "test-ws-kept", "unpushed-work")
	clone := filepath.Join(inst, "tools", "app")
	writeTestFile(t, filepath.Join(clone, "new-file.txt"), "untracked\n")
	tracked := "tracked.txt"
	writeTestFile(t, filepath.Join(clone, tracked), "committed\n")
	passGit(t, clone, "add", tracked)
	passGit(t, clone, "commit", "-q", "-m", "tracked file")
	writeTestFile(t, filepath.Join(clone, tracked), "stashed\n")
	passGit(t, clone, "stash", "push", "-q")
	writeTestFile(t, filepath.Join(clone, tracked), "modified\n")

	res := runVerdictPass(t, f, "test-ws-kept")
	var out bytes.Buffer
	if err := removalpass.PrintVerdictsJSON(&out, res.Verdicts); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Units []struct {
			Checks []struct {
				Check string `json:"check"`
				Items []struct {
					Repo   string `json:"repo"`
					Kind   string `json:"kind"`
					Branch string `json:"branch"`
				} `json:"items"`
			} `json:"checks"`
		} `json:"units"`
	}
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, c := range doc.Units[0].Checks {
		for _, it := range c.Items {
			if c.Check != "scan" && c.Check != "forge" {
				t.Errorf("check %s carries items", c.Check)
			}
			got[it.Repo+"|"+it.Kind+"|"+it.Branch] = true
		}
	}
	for _, want := range []string{
		"tools/app|dirty|",
		"tools/app|untracked|",
		"tools/app|stash|",
		"tools/app|local-only|unpushed-work",
	} {
		if !got[want] {
			t.Errorf("no item %q in %v\n%s", want, got, out.String())
		}
	}
	for key := range got {
		kind := strings.Split(key, "|")[1]
		if !slices.Contains(clidoc.VerdictItemKinds(), kind) {
			t.Errorf("item kind %q is not in the documented set", kind)
		}
	}
}
