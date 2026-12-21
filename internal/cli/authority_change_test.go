package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// changeFixture is the mode fixture's dispatched session with an authority
// record in both copies: merge-pr held, close-issue under the ceiling.
type changeFixture struct {
	*modeFixture
	instance string
	wakes    int
}

func newChangeFixture(t *testing.T) *changeFixture {
	t.Helper()
	f := &changeFixture{modeFixture: newModeFixture(t, "auto")}
	f.instance = filepath.Join(f.root, "inst-mode")
	if err := writeMinimalInstanceState(f.instance); err != nil {
		t.Fatal(err)
	}
	doc := strings.Replace(noticeRecordDoc, resumeTestDispatchID, modeTestDispatch, 1)
	rec, err := authority.ParseRecord([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	if err := workspace.WriteAuthorityRecord(f.instance, rec); err != nil {
		t.Fatal(err)
	}
	if err := workspace.WriteAuthorityCopy(f.root, rec); err != nil {
		t.Fatal(err)
	}
	// The workspace declares the ceiling the record was dispatched under,
	// and the lineage store holds the dispatch with no dispatcher, so the
	// root share bounds what a change adds.
	probeWriteFile(t, filepath.Join(f.root, ".niwa", "workspace.toml"), "[workspace]\nname = \"ws\"\n\n[authority]\nceiling = [\"merge-pr\", \"close-issue\"]\n")
	writeEntry(t, f.root, modeTestDispatch, "inst-mode", noLink, noLink)
	prevNow := authorityChangeNow
	authorityChangeNow = func() time.Time { return time.Date(2026, 12, 15, 18, 0, 0, 500, time.UTC) }
	prevWake := authorityChangeWake
	f.setWake(t, nil)
	t.Cleanup(func() { authorityChangeNow, authorityChangeWake = prevNow, prevWake })
	return f
}

// setWake makes the wake answer err, counting calls.
func (f *changeFixture) setWake(t *testing.T, err error) {
	t.Helper()
	authorityChangeWake = func(_ context.Context, root, sessionID string) (workerView, error) {
		f.wakes++
		if sessionID != modeTestSession {
			t.Errorf("the wake named session %s, want %s", sessionID, modeTestSession)
		}
		return workerView{Root: root, SessionID: sessionID}, err
	}
}

func (f *changeFixture) recordFiles(t *testing.T) (string, string) {
	t.Helper()
	cp, err := os.ReadFile(workspace.AuthorityCopyPath(f.root, modeTestDispatch))
	if err != nil {
		t.Fatal(err)
	}
	inst, err := os.ReadFile(workspace.AuthorityRecordPath(f.instance))
	if err != nil {
		t.Fatal(err)
	}
	return string(cp), string(inst)
}

func runChangeCommand(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	cmd := newAuthorityChangeCmd()
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs(args)
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	cmd.SetContext(context.Background())
	err := cmd.Execute()
	return out.String(), errOut.String(), err
}

func TestAuthorityChange_PersonAddsAndTheSessionIsTold(t *testing.T) {
	f := newChangeFixture(t)
	out, _, err := runChangeCommand(t, "--session", modeTestSession, "--add", "close-issue", "-w", f.root)
	if err != nil {
		t.Fatalf("change: %v", err)
	}
	if out != "added close-issue\nnotice delivered\n" {
		t.Errorf("output = %q", out)
	}
	if f.wakes != 1 {
		t.Errorf("woke %d times, want 1", f.wakes)
	}
	cp, inst := f.recordFiles(t)
	if cp != inst {
		t.Errorf("the two copies differ:\n%s\n%s", cp, inst)
	}
	rec, err := authority.ParseRecord([]byte(cp))
	if err != nil {
		t.Fatal(err)
	}
	if rec.Change == nil || len(rec.Change.History) != 1 {
		t.Fatalf("change = %+v, want one history entry", rec.Change)
	}
	e := rec.Change.History[0]
	if e.By.Kind != authority.ActorPerson || e.By.Via != authority.ViaTerminal ||
		len(e.Added) != 1 || e.Added[0] != "close-issue" || !e.At.Equal(time.Date(2026, 12, 15, 18, 0, 0, 0, time.UTC)) {
		t.Errorf("entry = %+v", e)
	}
}

// A caller niwa can place neither as a person nor as a session its caller
// key identifies is refused before anything is read or written.
func TestAuthorityChange_RefusesAnUnplacedCaller(t *testing.T) {
	for name, a := range map[string]attribution.Attribution{
		"unknown":           {Kind: attribution.Unknown},
		"agent without key": {Kind: attribution.Agent},
	} {
		t.Run(name, func(t *testing.T) {
			f := newChangeFixture(t)
			prev := sessionCallerPlace
			sessionCallerPlace = func(string) attribution.Attribution { return a }
			t.Cleanup(func() { sessionCallerPlace = prev })
			cp0, inst0 := f.recordFiles(t)
			out, _, err := runChangeCommand(t, "--session", modeTestSession, "--add", "close-issue", "-w", f.root, "--json")
			var wr *waitRefusal
			if !errors.As(err, &wr) || wr.word != clidoc.ReasonCallerUnplaced {
				t.Fatalf("err = %v, want caller-unplaced", err)
			}
			if !strings.Contains(out, `"reason":"caller-unplaced"`) {
				t.Errorf("refusal document = %s", out)
			}
			if cp, inst := f.recordFiles(t); cp != cp0 || inst != inst0 {
				t.Error("a refused change wrote the record")
			}
			if f.wakes != 0 {
				t.Error("a refused change woke the session")
			}
		})
	}
}

// A change that lands while the session can't be told exits 9, apart from a
// told change's 0 and a refusal's 1, and says the change stands, why the
// session wasn't told and what tells it, with no error line and nothing
// saying the notice isn't kept (#1168).
func TestAuthorityChange_APendingNoticeStillChanges(t *testing.T) {
	f := newChangeFixture(t)
	f.setWake(t, workerRefuse(verbRetask, modeTestSession, retaskBusy, "session is in the middle of a turn; retask hands a worker its next task once it is idle and doesn't queue one"))
	out, stderr, err := runChangeCommand(t, "--session", modeTestSession, "--add", "close-issue", "-w", f.root)
	if code := exitCode(t, err); code != 9 {
		t.Fatalf("exit %d (%v), want 9", code, err)
	}
	if out != "added close-issue\nnotice pending: busy\n" {
		t.Errorf("output = %q", out)
	}
	msg := err.Error()
	for _, want := range []string{"the change stands", "busy", "in the middle of a turn", "next wake", "niwa retask --interrupt " + modeTestSession} {
		if !strings.Contains(msg, want) {
			t.Errorf("message %q doesn't say %q", msg, want)
		}
	}
	for _, bad := range []string{"niwa: error:", "doesn't queue", "cannot retask"} {
		if strings.Contains(msg+stderr, bad) {
			t.Errorf("message %q or stderr %q says %q", msg, stderr, bad)
		}
	}
	if strings.Count(msg, "\n") != 0 {
		t.Errorf("message %q is more than one line", msg)
	}
	cp, _ := f.recordFiles(t)
	if !strings.Contains(cp, `"added": [`) {
		t.Error("the change wasn't written")
	}
}

// Under --json a pending notice still prints the document, and still exits 9.
// The change document is the only thing on standard output: no refusal
// follows it, since nothing was refused.
func TestAuthorityChange_APendingNoticeInTheDocument(t *testing.T) {
	f := newChangeFixture(t)
	f.setWake(t, workerRefuse(verbRetask, modeTestSession, retaskBusy, "mid-turn"))
	out, _, err := runChangeCommand(t, "--session", modeTestSession, "--add", "close-issue", "-w", f.root, "--json")
	if code := exitCode(t, err); code != 9 {
		t.Fatalf("exit %d (%v), want 9", code, err)
	}
	dec := json.NewDecoder(strings.NewReader(out))
	var doc struct {
		Schema string `json:"schema"`
	}
	if err := dec.Decode(&doc); err != nil || doc.Schema != clidoc.KindAuthorityChange {
		t.Fatalf("first document = %+v (%v), want %s:\n%s", doc, err, clidoc.KindAuthorityChange, out)
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		t.Errorf("standard output holds more than the change document (%v):\n%s", err, out)
	}
	if !strings.Contains(out, `"notice":{"state":"pending","reason":"busy"}`) {
		t.Errorf("document = %s", out)
	}
}

// A retask detail that ends in a period doesn't put two periods in the line.
func TestAuthorityChange_APendingNoticeLineReadsOnce(t *testing.T) {
	f := newChangeFixture(t)
	f.setWake(t, workerRefuse(verbRetask, modeTestSession, retaskTranscriptGone, "the transcript is gone, so there is nothing to retask."))
	_, _, err := runChangeCommand(t, "--session", modeTestSession, "--add", "close-issue", "-w", f.root)
	if code := exitCode(t, err); code != 9 {
		t.Fatalf("exit %d (%v), want 9", code, err)
	}
	if msg := err.Error(); strings.Contains(msg, "..") || !strings.Contains(msg, "nothing to retask. Its next wake") {
		t.Errorf("message = %q", msg)
	}
}

func TestAuthorityChange_AnotherWakeToldItFirst(t *testing.T) {
	f := newChangeFixture(t)
	f.setWake(t, workerRefuse(verbRetask, modeTestSession, retaskNoticeDelivered, "told"))
	out, _, err := runChangeCommand(t, "--session", modeTestSession, "--add", "close-issue", "-w", f.root)
	if err != nil || out != "added close-issue\nnotice delivered\n" {
		t.Errorf("output = %q, err = %v", out, err)
	}
}

func TestAuthorityChange_JSON(t *testing.T) {
	f := newChangeFixture(t)
	out, _, err := runChangeCommand(t, "--session", modeTestSession, "--add", "close-issue", "-w", f.root, "--json", "--reason", "needs to close #12")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Schema     string          `json:"schema"`
		Session    clidoc.Session  `json:"session"`
		DispatchID string          `json:"dispatch_id"`
		Changed    json.RawMessage `json:"changed"`
		Entry      json.RawMessage `json:"entry"`
		Notice     json.RawMessage `json:"notice"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if doc.Schema != clidoc.KindAuthorityChange || doc.Session.SessionID != modeTestSession || doc.DispatchID != modeTestDispatch {
		t.Errorf("doc = %s", out)
	}
	if string(doc.Changed) != `{"added":["close-issue"],"removed":[]}` {
		t.Errorf("changed = %s", doc.Changed)
	}
	if string(doc.Entry) != `{"at":"2026-12-15T18:00:00Z","by":{"kind":"person"},"via":"terminal","added":["close-issue"],"removed":[],"reason":"needs to close #12"}` {
		t.Errorf("entry = %s", doc.Entry)
	}
	if string(doc.Notice) != `{"state":"delivered"}` {
		t.Errorf("notice = %s", doc.Notice)
	}
}

func TestAuthorityChange_NoChange(t *testing.T) {
	f := newChangeFixture(t)
	cp0, inst0 := f.recordFiles(t)
	out, _, err := runChangeCommand(t, "--session", modeTestSession, "--add", "merge-pr", "-w", f.root)
	if err != nil || out != "no change\n" {
		t.Errorf("output = %q, err = %v", out, err)
	}
	if cp, inst := f.recordFiles(t); cp != cp0 || inst != inst0 {
		t.Error("a no-op wrote the record")
	}
	if f.wakes != 0 {
		t.Error("a no-op woke the session")
	}
	out, _, _ = runChangeCommand(t, "--session", modeTestSession, "--add", "merge-pr", "-w", f.root, "--json")
	if !strings.Contains(out, `"changed":null,"entry":null,"notice":{"state":"none"}`) {
		t.Errorf("no-op document = %s", out)
	}
}

// blockInstanceCopy puts a directory where the instance's copy of the record
// goes, which no rename replaces whoever runs the test, the way a target that
// controls its own .niwa could stop the instance write. The returned func
// takes it away again.
func (f *changeFixture) blockInstanceCopy(t *testing.T) func() {
	t.Helper()
	p := workspace.AuthorityRecordPath(f.instance)
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(p, "held"), 0o700); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := os.RemoveAll(p); err != nil {
			t.Fatal(err)
		}
	}
}

// A change whose root copy was written and whose instance copy wasn't
// stands: the output says what changed and names the failed write, the
// session is woken, and a retry is neither reported as a fresh change nor
// as a silent no-op over the stale copy. Once the instance copy can be
// written again, a retry repairs it, and the one after that is a plain no
// change.
func TestAuthorityChange_AFailedInstanceWriteStillStands(t *testing.T) {
	f := newChangeFixture(t)
	unblock := f.blockInstanceCopy(t)

	out, _, err := runChangeCommand(t, "--session", modeTestSession, "--remove", "merge-pr", "-w", f.root)
	if err != nil {
		t.Fatalf("change: %v", err)
	}
	if !strings.HasPrefix(out, "removed merge-pr\n") || !strings.Contains(out, "\ninstance copy not written (") ||
		!strings.HasSuffix(out, "\nnotice delivered\n") {
		t.Errorf("output = %q", out)
	}
	if f.wakes != 1 {
		t.Errorf("woke %d times, want 1", f.wakes)
	}
	cp, found, err := workspace.ReadAuthorityCopy(f.root, modeTestDispatch)
	if err != nil || !found {
		t.Fatalf("root copy: found %v, %v", found, err)
	}
	if cp.Change == nil || len(cp.Change.History) != 1 || len(cp.Change.History[0].Removed) != 1 ||
		cp.Change.History[0].Removed[0] != "merge-pr" {
		t.Fatalf("root copy's change = %+v, want the removal", cp.Change)
	}

	// The same request again changes nothing in the root copy and can't
	// write the instance copy either: it says both, and wakes nothing.
	out, _, err = runChangeCommand(t, "--session", modeTestSession, "--remove", "merge-pr", "-w", f.root, "--json")
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	if !strings.Contains(out, `"changed":null,"entry":null,"notice":{"state":"none"},"instance_copy":{"state":"unwritten","problem":"`) {
		t.Errorf("retry document = %s", out)
	}
	if f.wakes != 1 {
		t.Errorf("a retry woke the session (%d wakes)", f.wakes)
	}

	unblock()
	out, _, err = runChangeCommand(t, "--session", modeTestSession, "--remove", "merge-pr", "-w", f.root)
	if err != nil || out != "no change\ninstance copy repaired from the workspace root's copy\n" {
		t.Errorf("repairing retry: output = %q, err = %v", out, err)
	}
	if rootBytes, instBytes := f.recordFiles(t); rootBytes != instBytes {
		t.Errorf("the repair left the copies different:\n%s\n%s", rootBytes, instBytes)
	}
	out, _, err = runChangeCommand(t, "--session", modeTestSession, "--remove", "merge-pr", "-w", f.root)
	if err != nil || out != "no change\n" {
		t.Errorf("retry after the repair: output = %q, err = %v", out, err)
	}
}

// A change that adds, with the instance write failing, stands the same way
// in the document a program reads.
func TestAuthorityChange_AFailedInstanceWriteInTheDocument(t *testing.T) {
	f := newChangeFixture(t)
	f.blockInstanceCopy(t)
	out, _, err := runChangeCommand(t, "--session", modeTestSession, "--add", "close-issue", "-w", f.root, "--json")
	if err != nil {
		t.Fatalf("change: %v", err)
	}
	var doc struct {
		Changed      *authorityChangedDoc `json:"changed"`
		Notice       noticeDoc            `json:"notice"`
		InstanceCopy *instanceCopyDoc     `json:"instance_copy"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if doc.Changed == nil || len(doc.Changed.Added) != 1 || doc.Notice.State != noticeStateDelivered ||
		doc.InstanceCopy == nil || doc.InstanceCopy.State != instanceCopyUnwritten || doc.InstanceCopy.Problem == "" {
		t.Errorf("document = %s", out)
	}
}

func TestAuthorityChange_Usage(t *testing.T) {
	f := newChangeFixture(t)
	for name, args := range map[string][]string{
		"no session":       {"--add", "close-issue"},
		"nothing asked":    {"--session", modeTestSession},
		"unknown":          {"--session", modeTestSession, "--add", "rewrite-history"},
		"empty entry":      {"--session", modeTestSession, "--add", "close-issue,"},
		"reason with line": {"--session", modeTestSession, "--add", "close-issue", "--reason", "a\nb"},
		"unknown flag":     {"--session", modeTestSession, "--add", "close-issue", "--grant", "strict"},
		"unknown level":    {"--session", modeTestSession, "--level", "lax"},
		"empty level":      {"--session", modeTestSession, "--level", ""},
		"add and remove":   {"--session", modeTestSession, "--add", "close-issue", "--remove", "merge-pr,close-issue"},
		"positional":       {"x", "--session", modeTestSession, "--add", "close-issue"},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := runChangeCommand(t, append(args, "-w", f.root)...)
			var ec *exitCodeError
			if !errors.As(err, &ec) || ec.code != 2 {
				t.Errorf("err = %v, want a usage error (exit 2)", err)
			}
		})
	}
	if f.wakes != 0 {
		t.Error("a usage error woke the session")
	}
}

func TestAuthorityChange_UnusableRecord(t *testing.T) {
	f := newChangeFixture(t)
	if err := os.Remove(workspace.AuthorityCopyPath(f.root, modeTestDispatch)); err != nil {
		t.Fatal(err)
	}
	_, _, err := runChangeCommand(t, "--session", modeTestSession, "--add", "close-issue", "-w", f.root)
	var wr *waitRefusal
	if !errors.As(err, &wr) || wr.word != clidoc.ReasonTargetUnusable {
		t.Fatalf("err = %v, want target-unusable", err)
	}
	if f.wakes != 0 {
		t.Error("an unusable record woke the session")
	}
}

// A change that would take the record past the size limit every reader
// enforces is refused before anything is written. The record carries a
// member padded by hand to within a few hundred bytes of the limit, which
// every reader still accepts; the change member the addition would write
// doesn't fit beside it.
func TestAuthorityChange_RefusesAChangePastTheSizeLimit(t *testing.T) {
	f := newChangeFixture(t)
	cp, _ := f.recordFiles(t)
	head := strings.TrimSuffix(cp, "}\n")
	member := ",\n  \"x_padding\": \"\""
	pad := authority.MaxRecordBytes - len(head) - len(member) - len("\n}\n") - 300
	padded := head + strings.Replace(member, `""`, `"`+strings.Repeat("p", pad)+`"`, 1) + "\n}\n"
	if len(padded) > authority.MaxRecordBytes || len(padded) < authority.MaxRecordBytes-400 {
		t.Fatalf("the padded record is %d bytes", len(padded))
	}
	if _, err := authority.ParseRecord([]byte(padded)); err != nil {
		t.Fatalf("the padded record doesn't read: %v", err)
	}
	for _, p := range []string{workspace.AuthorityCopyPath(f.root, modeTestDispatch), workspace.AuthorityRecordPath(f.instance)} {
		if err := os.WriteFile(p, []byte(padded), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	out, _, err := runChangeCommand(t, "--session", modeTestSession, "--add", "close-issue", "--reason", "past the limit", "-w", f.root, "--json")
	var wr *waitRefusal
	if !errors.As(err, &wr) || wr.word != clidoc.ReasonTargetUnusable {
		t.Fatalf("err = %v, want target-unusable", err)
	}
	if exitCodeOf(err) != 1 {
		t.Errorf("exit code %d, want 1", exitCodeOf(err))
	}
	if !strings.Contains(wr.detail, "larger than the limit") {
		t.Errorf("detail = %q, want it to name the size limit", wr.detail)
	}
	if !strings.Contains(out, `"reason":"target-unusable"`) {
		t.Errorf("refusal document = %s", out)
	}
	if c, inst := f.recordFiles(t); c != padded || inst != padded {
		t.Error("a change past the size limit wrote the record")
	}
	if strings.Contains(padded, `"change"`) {
		t.Fatal("the padded record already had a change member")
	}
	if f.wakes != 0 {
		t.Error("a change past the size limit woke the session")
	}
}

// widestChangedRecord is rec after MaxHistory+8 changes, each as wide as a
// history entry gets: a dispatcher session with the longest id, every
// authority added or removed, a level move, and a reason of the most
// characters, each one that JSON writes as six bytes.
func widestChangedRecord(t *testing.T, rec authority.Record) authority.Record {
	t.Helper()
	reason := strings.Repeat(" ", authority.MaxReasonRunes)
	by := authority.Actor{Kind: authority.ActorSession, SessionID: strings.Repeat("s", authority.MaxSessionIDLen), DispatchID: showDispatchB, Via: authority.ViaCallerKey}
	all := authority.Authorities()
	at := time.Date(2026, 12, 15, 18, 0, 0, 0, time.UTC)
	for i := 0; i < authority.MaxHistory+8; i++ {
		req := authority.ChangeRequest{Add: all, Level: new(authority.Autonomous), Reason: reason}
		if i%2 == 1 {
			req = authority.ChangeRequest{Remove: all, Level: new(authority.Supervised), Reason: reason}
		}
		if _, err := authority.Apply(&rec, req, at.Add(time.Duration(i)*time.Minute), by); err != nil {
			t.Fatalf("change %d: %v", i, err)
		}
	}
	return rec
}

// A record holding the widest history there is stays under the size limit,
// and niwa authority show --json and check read it.
func TestAuthorityChange_TheWidestHistoryIsReadable(t *testing.T) {
	w := newShowWorkspace(t, checkPolicy)
	inst := w.instance(t, "ws-1")
	rec := widestChangedRecord(t, showRecord(showDispatchA, authority.Strict, authority.LayerWorkspace))
	writeShowRecord(t, inst, rec)
	data, err := os.ReadFile(workspace.AuthorityRecordPath(inst))
	if err != nil {
		t.Fatal(err)
	}
	if len(data) > authority.MaxRecordBytes {
		t.Fatalf("the record is %d bytes, past the limit", len(data))
	}
	checkMapping(t, w.root, showSessionA, inst, "dispatch", showDispatchA)

	shown := runAuthorityCmd(t, inst, "show", "--json").mustSucceed(t)
	var doc struct {
		Change struct {
			History []json.RawMessage `json:"history"`
			Dropped int               `json:"dropped"`
		} `json:"change"`
	}
	if err := json.Unmarshal([]byte(shown.stdout), &doc); err != nil {
		t.Fatalf("show --json: %v\n%s", err, shown.stdout)
	}
	if len(doc.Change.History) != authority.MaxHistory || doc.Change.Dropped != 8 {
		t.Errorf("show --json lists %d entries, dropped %d", len(doc.Change.History), doc.Change.Dropped)
	}
	checked := runAuthorityCmd(t, inst, "check", "--json", "--session", showSessionA, "-C", inst, "--point", "merge-pr").mustSucceed(t)
	if !strings.Contains(checked.stdout, `"point": "merge-pr"`) {
		t.Errorf("check --json =\n%s", checked.stdout)
	}
}
