package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// setOverCommand replaces the marked pass fixture's [session.over] table
// with one running command, with timeout when it isn't empty. An empty
// command leaves the workspace with no over command.
func (f markedPass) setOverCommand(t *testing.T, command, timeout string) {
	t.Helper()
	cfgPath := filepath.Join(f.root, config.ConfigDir, config.ConfigFile)
	b, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	body := string(b)
	if i := strings.Index(body, "\n[session.over]\n"); i >= 0 {
		body = body[:i] + "\n"
	}
	if command != "" {
		body += fmt.Sprintf("\n[session.over]\ncommand = %q\n", command)
		if timeout != "" {
			body += fmt.Sprintf("timeout = %q\n", timeout)
		}
	}
	writeTestFile(t, cfgPath, body)
}

// preview runs a verdict-only pass over the fixture's workspace.
func (f markedPass) preview(t *testing.T, instance string) removalpass.PassResult {
	t.Helper()
	res, err := runPass(context.Background(), f.root, removalpass.PassVerdictOnly, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now(), Instance: instance})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// snapshot is every file under the instance's .niwa directory and the
// home's .niwa directory, by path, with its contents. Lock files, which a
// pass takes and leaves, are left out.
func (f markedPass) snapshot(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, dir := range []string{filepath.Join(f.inst, ".niwa"), filepath.Join(f.home, ".niwa"), filepath.Join(f.root, ".niwa")} {
		_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || strings.Contains(filepath.Base(p), "lock") {
				return nil
			}
			b, _ := os.ReadFile(p)
			out[p] = string(b)
			return nil
		})
	}
	return out
}

// assertSnapshotUnchanged fails when a snapshot differs from before.
func assertSnapshotUnchanged(t *testing.T, before, after map[string]string) {
	t.Helper()
	for p, b := range before {
		if a, ok := after[p]; !ok {
			t.Errorf("%s was removed", p)
		} else if a != b {
			t.Errorf("%s changed:\n%s\n->\n%s", p, b, a)
		}
	}
	for p := range after {
		if _, ok := before[p]; !ok {
			t.Errorf("%s was written", p)
		}
	}
}

// onlyVerdict is the one unit verdict a preview returned.
func onlyVerdict(t *testing.T, res removalpass.PassResult) removalpass.UnitVerdict {
	t.Helper()
	if len(res.Verdicts) != 1 {
		t.Fatalf("verdicts %+v; want one", res.Verdicts)
	}
	if !res.Verdicts[0].Reached {
		t.Fatalf("verdict %+v; want it reached", res.Verdicts[0])
	}
	return res.Verdicts[0]
}

func TestVerdictOver_AnOverAnswerShowsTheMarkAndWritesNothing(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	before := f.snapshot(t)

	v := onlyVerdict(t, f.preview(t, ""))
	if f.overAsked() != 1 {
		t.Fatalf("the over command ran %d times; want once", f.overAsked())
	}
	o := v.Over
	if o == nil || o.State != clidoc.OverStateAsked || o.Answer != removal.UnitAnswerOver || o.Exit != 0 || o.Reason != "checked" {
		t.Fatalf("over %+v; want asked, over, exit 0, reason checked", o)
	}
	if o.Mark == nil || o.Mark.InstanceName != filepath.Base(f.inst) || o.Mark.MarkedBy.Writer != removal.WriterOver {
		t.Fatalf("mark %+v; want the mark the over answer would write", o.Mark)
	}
	if len(o.Mark.Basis.Sessions) != 1 || o.Mark.Basis.Sessions[0] != passSessionID {
		t.Fatalf("mark basis sessions %v; want the unit's session", o.Mark.Basis.Sessions)
	}
	// Judged on the mark it would write, the way the next reap judges it.
	if v.Verdict.Kind != removal.Reap {
		t.Fatalf("verdict %s %+v; want reap on the would-be mark", v.Verdict.Kind, v.Verdict.Checks)
	}
	if _, err := os.Lstat(filepath.Join(f.inst, ".niwa", removal.MarkName)); !os.IsNotExist(err) {
		t.Fatalf("a mark was written: %v", err)
	}
	if st := f.mark(); st.Kind != removal.MarkNone {
		t.Fatalf("mark = %s; want none written", st.Kind)
	}
	assertSnapshotUnchanged(t, before, f.snapshot(t))
	if len(f.fake.removed) != 0 || len(*f.removed) != 0 {
		t.Fatalf("the preview acted: claude rm %v, removed %v", f.fake.removed, *f.removed)
	}
}

func TestVerdictOver_ANotOverAnswerKeepsTheUnitAsStopped(t *testing.T) {
	f := newMarkedPass(t, 1, true)
	before := f.snapshot(t)

	v := onlyVerdict(t, f.preview(t, ""))
	o := v.Over
	if o == nil || o.State != clidoc.OverStateAsked || o.Answer != removal.UnitAnswerNotOver || o.Exit != 1 || o.Mark != nil {
		t.Fatalf("over %+v; want asked, not_over, exit 1, no mark", o)
	}
	if v.Verdict.Kind != removal.Keep || len(v.Verdict.Checks) == 0 || v.Verdict.Checks[0].Name != removal.CheckLiveness {
		t.Fatalf("verdict %s %+v; want kept by its liveness", v.Verdict.Kind, v.Verdict.Checks)
	}
	assertSnapshotUnchanged(t, before, f.snapshot(t))
}

func TestVerdictOver_AnotherExitIsUnknown(t *testing.T) {
	f := newMarkedPass(t, 2, true)
	v := onlyVerdict(t, f.preview(t, ""))
	o := v.Over
	if o == nil || o.Answer != removal.UnitAnswerUnknown || o.Exit != 2 || !strings.Contains(o.Note, "status 2") || o.Mark != nil {
		t.Fatalf("over %+v; want unknown, exit 2, a note naming the status", o)
	}
	if v.Verdict.Kind != removal.Keep {
		t.Fatalf("verdict %s; want keep", v.Verdict.Kind)
	}
}

func TestVerdictOver_NoCommandAsksNothing(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	f.setOverCommand(t, "", "")
	v := onlyVerdict(t, f.preview(t, ""))
	o := v.Over
	if o == nil || o.State != clidoc.OverStateNoCommand || o.Answer != removal.UnitAnswerNoCommand || o.Exit != -1 {
		t.Fatalf("over %+v; want no-command", o)
	}
	if f.overAsked() != 0 {
		t.Fatalf("the over command ran %d times; want none", f.overAsked())
	}
	if v.Verdict.Kind != removal.Keep {
		t.Fatalf("verdict %s; want keep", v.Verdict.Kind)
	}
}

func TestVerdictOver_AWorkingSessionIsNotAsked(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	state := filepath.Join(f.jobsDir, passSessionID[:8], "state.json")
	writeTestFile(t, state, fmt.Sprintf(`{"sessionId":%q,"template":"bg","state":"working","tempo":"active"}`, passSessionID))

	v := onlyVerdict(t, f.preview(t, ""))
	if o := v.Over; o == nil || o.State != clidoc.OverStateWorking || o.Mark != nil {
		t.Fatalf("over %+v; want working", o)
	}
	if f.overAsked() != 0 {
		t.Fatalf("the over command ran %d times; want none", f.overAsked())
	}
}

func TestVerdictOver_AMarkedUnitShowsItsMarkUnasked(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	f.appendConfig(t, "\n[session.before_remove]\ncommand = \"exit 1\"\n")
	f.run(t)
	if st := f.mark(); st.Kind != removal.MarkValid {
		t.Fatalf("mark = %s %q", st.Kind, st.Reason)
	}
	asked := f.overAsked()
	before := f.snapshot(t)

	v := onlyVerdict(t, f.preview(t, ""))
	o := v.Over
	if o == nil || o.State != clidoc.OverStateMarked || o.Mark == nil || o.Mark.InstanceName != filepath.Base(f.inst) {
		t.Fatalf("over %+v; want marked with its mark", o)
	}
	if f.overAsked() != asked {
		t.Fatalf("the over command ran again: %d -> %d", asked, f.overAsked())
	}
	assertSnapshotUnchanged(t, before, f.snapshot(t))
}

func TestVerdictOver_AMarkTheCommandWritesIsRemoved(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	mark := filepath.Join(f.inst, ".niwa", removal.MarkName)
	body := fmt.Sprintf(`{"schema":"niwa.retire/v1","instance_name":%q,"marked_at":%q}`,
		filepath.Base(f.inst), time.Now().Add(time.Minute).UTC().Format(time.RFC3339))
	f.setOverCommand(t, fmt.Sprintf(`printf '%%s' '%s' > '%s'; exit 0`, body, mark), "")
	before := f.snapshot(t)

	v := onlyVerdict(t, f.preview(t, ""))
	o := v.Over
	if o == nil || o.Answer != removal.UnitAnswerOver || !strings.Contains(o.Note, "mark the command wrote") {
		t.Fatalf("over %+v; want over with the removed mark noted", o)
	}
	if o.Mark == nil || o.Mark.MarkedBy.Writer != removal.WriterOver || o.Mark.InstanceName != filepath.Base(f.inst) {
		t.Fatalf("mark %+v; want the mark niwa would write", o.Mark)
	}
	if _, err := os.Lstat(mark); !os.IsNotExist(err) {
		t.Fatalf("the command's mark is still there: %v", err)
	}
	assertSnapshotUnchanged(t, before, f.snapshot(t))
}

func TestVerdictOver_TheInstanceArgumentLimitsTheAsks(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	other := f.addKeptUnit(t, "test-ws-other", "side")

	res := f.preview(t, filepath.Base(other))
	if len(res.Verdicts) != 1 || res.Verdicts[0].Name != filepath.Base(other) {
		t.Fatalf("verdicts %+v; want only %s", res.Verdicts, filepath.Base(other))
	}
	if f.overAsked() != 0 {
		t.Fatalf("the over command ran %d times for an instance the preview wasn't asked about", f.overAsked())
	}

	f.preview(t, filepath.Base(f.inst))
	if f.overAsked() != 1 {
		t.Fatalf("the over command ran %d times; want once for the named instance", f.overAsked())
	}
}

func TestVerdictOver_ATimedOutCommandLeavesNoProcess(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	pidFile := filepath.Join(t.TempDir(), "pid")
	f.setOverCommand(t, fmt.Sprintf(`sleep 60 & echo $! > '%s'; wait`, pidFile), "300ms")

	v := onlyVerdict(t, f.preview(t, ""))
	if o := v.Over; o == nil || o.Answer != removal.UnitAnswerUnknown || o.Exit != -1 || !strings.Contains(o.Note, "timed out") {
		t.Fatalf("over %+v; want unknown with a timeout note", o)
	}
	b, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	var pid int
	if _, err := fmt.Sscanf(strings.TrimSpace(string(b)), "%d", &pid); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			t.Fatalf("the over command's child %d is still running", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestVerdictOver_TheCommandsTextIsScrubbed(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	f.setOverCommand(t, `printf 'done AKIAABCDEFGHIJKLMNOP xoxb-1234-5678-abcdefgh \033[31mred\n'; exit 1`, "")

	res := f.preview(t, "")
	var text bytes.Buffer
	printVerdictsText(&text, res.Verdicts)
	var doc bytes.Buffer
	if err := removalpass.PrintVerdictsJSON(&doc, res.Verdicts); err != nil {
		t.Fatal(err)
	}
	for name, out := range map[string]string{"text": text.String(), "json": doc.String()} {
		for _, secret := range []string{"AKIAABCDEFGHIJKLMNOP", "xoxb-1234-5678-abcdefgh", "\x1b[31m", `\u001b`} {
			if strings.Contains(out, secret) {
				t.Errorf("the %s form carries %q:\n%s", name, secret, out)
			}
		}
	}
	if !strings.Contains(text.String(), "  over command: not over (exit 1): done ") {
		t.Errorf("text form has no over line:\n%s", text.String())
	}
}

func TestVerdictOver_TheJSONFormDecodesStrictly(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	res := f.preview(t, "")
	var buf bytes.Buffer
	if err := removalpass.PrintVerdictsJSON(&buf, res.Verdicts); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Schema   string   `json:"schema"`
		Judgment []string `json:"judgment"`
		Units    []struct {
			Instance string              `json:"instance"`
			Verdict  string              `json:"verdict"`
			Reached  bool                `json:"reached"`
			Answer   string              `json:"removal_answer"`
			Checks   json.RawMessage     `json:"checks"`
			Paths    json.RawMessage     `json:"paths"`
			Trim     json.RawMessage     `json:"trim"`
			TrimKept json.RawMessage     `json:"trim_kept"`
			Over     *clidoc.VerdictOver `json:"over"`
		} `json:"units"`
	}
	dec := json.NewDecoder(&buf)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(doc.Units) != 1 || doc.Units[0].Over == nil {
		t.Fatalf("units %+v; want one with an over object", doc.Units)
	}
	o := doc.Units[0].Over
	if o.State != clidoc.OverStateAsked || o.Answer != removal.UnitAnswerOver || o.Exit == nil || *o.Exit != 0 || o.Mark == nil {
		t.Fatalf("over %+v; want asked, over, exit 0 and a mark", o)
	}
	if o.Mark.Schema == "" || o.Mark.MarkedAt == "" || o.Mark.MarkedBy.Writer != string(removal.WriterOver) {
		t.Fatalf("mark %+v; want its fields", o.Mark)
	}
}
