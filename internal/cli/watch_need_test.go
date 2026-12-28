package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/watch"
)

// fakeKotoUUID is the koto session id a fake koto gives the needs it raises.
const fakeKotoUUID = "5e5e5e5e-0000-4000-8000-000000000000"

// fakeNeed is one need a fake koto holds.
type fakeNeed struct {
	id, question, state string
	// option and meaning are a stand-in for a person's answer: what koto
	// lists for a settled need, empty for an answer with no option.
	option, meaning string
}

// fakeKoto is a stand-in for koto over one anchor: the verbs the need client
// runs, with the failures a test asks for. A person's answer can only be made
// here, never in a real store.
type needKoto struct {
	t        *testing.T
	anchor   string
	observed string
	needs    []*fakeNeed
	// wait is the wait in effect, nil for none; each item a list of need
	// identities.
	wait   [][]string
	waitID string
	seq    int
	limit  int
	// calls are the verbs run, as "wait set", "escalate" and so on.
	calls []string
	// sets are the items of every wait set koto took.
	sets [][][]string
	// fail makes the verb named exit 2 that many times.
	fail map[string]int
	// beforeWithdraw runs before a withdrawal is judged: a test settles the
	// need there, as a person's answer just before niwa's withdrawal would.
	beforeWithdraw func(n *fakeNeed)
}

func newFakeKoto(t *testing.T) *needKoto {
	return &needKoto{t: t, anchor: watch.ReviewAnchor(testConvID), limit: watch.MaxOpenPersonNeeds, fail: map[string]int{}}
}

func (f *needKoto) identity(n *fakeNeed) string { return fakeKotoUUID + "/" + n.id }

func (f *needKoto) find(identity string) *fakeNeed {
	for _, n := range f.needs {
		if f.identity(n) == identity {
			return n
		}
	}
	return nil
}

// add puts a need on the anchor as if raised for digest, and returns its
// identity.
func (f *needKoto) add(digest, state string) string {
	f.seq++
	n := &fakeNeed{id: fmt.Sprintf("d%d", f.seq), state: state,
		question: "Is the drafted review watch_acme_widget_7 of acme/widget#7 at " + reviewRowHeadA + " ready? (sha256:" + digest + ")"}
	f.needs = append(f.needs, n)
	return f.identity(n)
}

func (f *needKoto) setWait(items [][]string) {
	f.seq++
	f.wait, f.waitID = items, fmt.Sprintf("w-%d", f.seq)
}

func (f *needKoto) count(verb string) int {
	n := 0
	for _, c := range f.calls {
		if c == verb {
			n++
		}
	}
	return n
}

func flagValue(args []string, name string) string {
	for i, a := range args {
		if a == name && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

func refusal(code, field, msg string) []byte {
	b, _ := json.Marshal(map[string]string{"code": code, "field": field, "error": msg})
	return b
}

func (f *needKoto) run(_ context.Context, args ...string) ([]byte, int, error) {
	verb := strings.Join(args[:min(2, len(args))], " ")
	switch {
	case verb == "decisions record" && flagValue(args, "--kind") == "escalate":
		verb = "escalate"
	case verb == "decisions record":
		verb = "attempt"
	case verb == "session anchor":
		verb = "open"
	}
	f.calls = append(f.calls, verb)
	if f.fail[verb] > 0 {
		f.fail[verb]--
		return refusal("refused", "", "the test refused "+verb), 2, nil
	}
	switch verb {
	case "open":
		if f.observed == "" {
			f.observed = flagValue(args, "--observed-key")
		}
		return []byte("anchor=" + f.anchor + "\n"), 0, nil
	case "context get":
		b, _ := json.Marshal(map[string]any{"v": 1, "key": f.observed})
		return b, 0, nil
	case "decisions raised":
		type need struct {
			Identity string `json:"identity"`
			Session  string `json:"session"`
			ID       string `json:"id"`
			Kind     string `json:"need_kind"`
			Question string `json:"question"`
			State    string `json:"state"`
			Option   string `json:"option,omitempty"`
			Meaning  string `json:"meaning,omitempty"`
		}
		list := []need{}
		for _, n := range f.needs {
			list = append(list, need{f.identity(n), f.anchor, n.id, "review", n.question, n.state, n.option, n.meaning})
		}
		b, _ := json.Marshal(map[string]any{"v": 1, "session": f.anchor, "needs": list})
		return b, 0, nil
	case "wait show":
		doc := map[string]any{"v": 1, "session": f.anchor, "wait": nil}
		if f.wait != nil {
			items := []map[string]any{}
			for _, it := range f.wait {
				items = append(items, map[string]any{"kind": "need", "needs": it})
			}
			doc["wait"] = map[string]any{"id": f.waitID, "harness_session": nil, "activity_hook": "host",
				"ended_by": "niwa", "ended_at": nil, "items": items}
		}
		b, _ := json.Marshal(doc)
		return b, 0, nil
	case "wait set":
		var items []struct {
			Needs []string `json:"needs"`
		}
		if err := json.Unmarshal([]byte(flagValue(args, "--items")), &items); err != nil {
			f.t.Fatalf("wait set items: %v", err)
		}
		var set [][]string
		for _, it := range items {
			for _, id := range it.Needs {
				if n := f.find(id); n == nil || n.state != watch.KotoNeedOpen {
					return []byte(`{"error":{"code":"invalid_items","message":"a need is closed"}}`), 2, nil
				}
			}
			set = append(set, it.Needs)
		}
		f.sets = append(f.sets, set)
		f.setWait(set)
		return []byte(`{"v":1}`), 0, nil
	case "wait clear":
		f.wait, f.waitID = nil, ""
		return []byte(`{"v":1}`), 0, nil
	case "attempt":
		f.seq++
		return []byte(fmt.Sprintf(`{"v":1,"session":%q,"decision":{"id":"a%d","session":{"id":%q}}}`, f.anchor, f.seq, fakeKotoUUID)), 0, nil
	case "escalate":
		open := 0
		for _, n := range f.needs {
			if n.state == watch.KotoNeedOpen {
				open++
			}
		}
		if open >= f.limit {
			return refusal("invalid_decision", "subject.recipient", "the person has too many open needs"), 2, nil
		}
		q := ""
		for i, a := range args {
			if a == "--subject" && strings.HasPrefix(args[i+1], "question=") {
				q = strings.TrimPrefix(args[i+1], "question=")
			}
		}
		f.seq++
		n := &fakeNeed{id: fmt.Sprintf("d%d", f.seq), question: q, state: watch.KotoNeedOpen}
		f.needs = append(f.needs, n)
		return []byte(fmt.Sprintf(`{"v":1,"session":%q,"decision":{"id":%q,"session":{"id":%q}}}`, f.anchor, n.id, fakeKotoUUID)), 0, nil
	case "decisions answer":
		var n *fakeNeed
		for _, x := range f.needs {
			if x.id == args[3] {
				n = x
			}
		}
		if n == nil {
			return refusal("invalid_decision", "id", "no such need"), 2, nil
		}
		if f.beforeWithdraw != nil {
			f.beforeWithdraw(n)
		}
		if n.state != watch.KotoNeedOpen {
			return refusal("invalid_decision", "id", "is already closed ("+n.state+")"), 2, nil
		}
		n.state = watch.KotoNeedWithdrawn
		return []byte(`{"v":1}`), 0, nil
	}
	f.t.Fatalf("the fake koto got a verb it doesn't know: %v", args)
	return nil, -1, nil
}

// stubNeedKoto points the pass's need calls at run, and counts how often the
// pass asked for koto.
func stubNeedKoto(t *testing.T, run watch.KotoRunner) *int {
	t.Helper()
	scratch := t.TempDir()
	asked := 0
	prev := reviewNeedKotoFunc
	reviewNeedKotoFunc = func(context.Context, string) (watch.KotoRunner, string, func(), error) {
		asked++
		return run, scratch, func() {}, nil
	}
	t.Cleanup(func() { reviewNeedKotoFunc = prev })
	return &asked
}

// needPass is one review under test: its workspace, jobs directory and
// instance, and the record a pass left.
type needPass struct {
	t                   *testing.T
	root, jobsDir, inst string
	rec                 watch.StagedRecord
}

func newNeedPass(t *testing.T) *needPass {
	t.Helper()
	stubReviewKoto(t, true)
	stubReviewListing(t, &removal.Listing{Err: os.ErrInvalid})
	np := &needPass{t: t, root: t.TempDir(), jobsDir: t.TempDir(), inst: t.TempDir()}
	np.rec = reviewRowRecord(np.inst)
	np.rec.ReapKey = "reap-1"
	return np
}

// draft writes a finished draft of body and leaves the session idle.
func (np *needPass) draft(body string) {
	writeReviewDraft(np.t, np.inst, body, time.Now())
	writeIdleJob(np.t, np.jobsDir, np.inst)
}

// pass runs one prune's review facts over the record and keeps the result;
// it checks the saved record matches what the pass returned.
func (np *needPass) pass() watch.StagedRecord {
	np.t.Helper()
	np.rec = newReviewFactsPass(context.Background(), np.root, np.jobsDir).apply(np.rec, "")
	return np.rec
}

func (np *needPass) need() (string, string) { return watch.RecordNeed(np.rec) }

func (np *needPass) wantNeed(need, reason string) {
	np.t.Helper()
	if n, r := np.need(); n != need || r != reason {
		np.t.Fatalf("need = %s/%s, want %s/%s (record %+v)", n, r, need, reason, np.rec)
	}
}

func TestReviewNeedRaiseAndItsWait(t *testing.T) {
	np := newNeedPass(t)
	f := newFakeKoto(t)
	stubNeedKoto(t, f.run)
	np.draft("LGTM")
	np.pass()
	np.wantNeed(watch.NeedOpen, "")
	if np.rec.KotoSession != watch.ReviewAnchor(testConvID) || len(np.rec.Needs) != 1 || np.rec.PendingRaise != nil {
		t.Fatalf("record = %+v", np.rec)
	}
	id := np.rec.Needs[0].Identity
	if n := np.rec.Needs[0]; n.Lane != watch.LaneReview || n.Digest != digestOf("LGTM") || n.DraftedCommit != reviewRowHeadA || n.State != watch.KotoNeedOpen {
		t.Fatalf("need = %+v", n)
	}
	if f.observed != "reap-1" {
		t.Errorf("the anchor's observed key = %q, want the reap key", f.observed)
	}
	if len(f.sets) != 1 || !slices.Equal(f.sets[0][0], []string{id}) || np.rec.WaitID != f.waitID || !slices.Equal(np.rec.WaitNames, []string{id}) {
		t.Fatalf("wait sets %v, record wait %s %v", f.sets, np.rec.WaitID, np.rec.WaitNames)
	}
	// The saved record is the one the pass returned.
	saved, err := watch.LoadStagedRecord(np.root, np.rec.Handle)
	if err != nil || saved.KotoSession == "" || len(saved.Needs) != 1 {
		t.Fatalf("saved record = %+v, %v", saved, err)
	}

	// A second pass over the same draft raises nothing and never sets an
	// unchanged wait.
	f.calls = nil
	np.pass()
	if f.count("escalate") != 0 || f.count("wait set") != 0 || f.count("wait clear") != 0 || f.count("open") != 0 {
		t.Fatalf("a quiet pass ran %v", f.calls)
	}
	np.wantNeed(watch.NeedOpen, "")
}

// A review that is working gets its wait cleared and no raise; one niwa can't
// read gets neither, and no koto call.
func TestReviewNeedWhileWorking(t *testing.T) {
	np := newNeedPass(t)
	f := newFakeKoto(t)
	asked := stubNeedKoto(t, f.run)
	np.draft("LGTM")
	np.pass()

	writeBusyJob(t, np.jobsDir, np.inst)
	writeReviewDraft(t, np.inst, "LGTM, more", time.Now())
	f.calls = nil
	np.pass()
	if f.wait != nil || np.rec.WaitID != "" || f.count("escalate") != 0 || f.count("wait set") != 0 {
		t.Fatalf("working: wait %v, record wait %q, calls %v", f.wait, np.rec.WaitID, f.calls)
	}
	if np.rec.NeedNote != nil {
		t.Errorf("a clear of a wait naming an open need wrote a note: %+v", np.rec.NeedNote)
	}
	np.wantNeed(watch.NeedOpen, "")

	// Can't read: no job state at all.
	if err := os.RemoveAll(filepath.Join(np.jobsDir, testConvID[:8])); err != nil {
		t.Fatal(err)
	}
	before := *asked
	np.pass()
	if *asked != before {
		t.Fatal("a review niwa can't read made a koto call")
	}
}

// A review waiting on a permission prompt gets neither the wait nor the
// clear.
func TestReviewNeedOnAPermissionPrompt(t *testing.T) {
	np := newNeedPass(t)
	f := newFakeKoto(t)
	asked := stubNeedKoto(t, f.run)
	np.draft("LGTM")
	np.pass()
	writeJobStateFile(t, np.jobsDir, testConvID[:8], testConvID, np.inst, map[string]any{
		"state": "blocked", "tempo": "blocked", "inFlight": map[string]any{"tasks": 0},
	})
	if a := recordJobActivity(np.jobsDir, np.rec); !a.Readable || watch.ClassifySessionActivity(a) != watch.ActivityAttached {
		t.Fatalf("the job state reads %+v", a)
	}
	before := *asked
	np.pass()
	if *asked != before || f.wait == nil {
		t.Fatalf("a review on a permission prompt: koto asked %d more times, wait %v", *asked-before, f.wait)
	}
}

// A newer draft replaces the open need: the wait holds old and new in one
// item, the old is withdrawn, and the wait is recorded again on the new.
func TestReviewNeedReplacement(t *testing.T) {
	np := newNeedPass(t)
	f := newFakeKoto(t)
	stubNeedKoto(t, f.run)
	np.draft("LGTM")
	np.pass()
	old := np.rec.Needs[0].Identity

	np.draft("LGTM, with a nit")
	np.pass()
	np.wantNeed(watch.NeedOpen, "")
	if len(np.rec.Needs) != 2 {
		t.Fatalf("needs = %+v", np.rec.Needs)
	}
	newID := np.rec.Needs[1].Identity
	if np.rec.Needs[0].State != watch.KotoNeedWithdrawn || np.rec.Needs[1].State != watch.KotoNeedOpen {
		t.Fatalf("needs = %+v", np.rec.Needs)
	}
	want := [][][]string{{{old}}, {{old, newID}}, {{newID}}}
	if fmt.Sprint(f.sets) != fmt.Sprint(want) {
		t.Fatalf("wait sets = %v, want %v", f.sets, want)
	}
	if !slices.Equal(np.rec.WaitNames, []string{newID}) {
		t.Fatalf("record wait names = %v", np.rec.WaitNames)
	}
}

// The two failure orders of a replacement: the shared wait refused, and the
// withdrawal refused. Each leaves the old need open to a person and the
// review unavailable with its reason, and the next pass finishes the job.
func TestReviewNeedReplacementFailures(t *testing.T) {
	for _, tc := range []struct {
		verb, reason string
	}{
		{"wait set", watch.NeedOutcomeWaitFailed},
		{"decisions answer", watch.NeedOutcomeWithdrawFailed},
	} {
		t.Run(tc.verb, func(t *testing.T) {
			np := newNeedPass(t)
			f := newFakeKoto(t)
			stubNeedKoto(t, f.run)
			np.draft("LGTM")
			np.pass()
			old := np.rec.Needs[0].Identity

			np.draft("LGTM, with a nit")
			f.fail[tc.verb] = 1
			np.pass()
			np.wantNeed(watch.NeedUnavailable, tc.reason)
			if len(np.rec.Needs) != 2 || f.find(old).state != watch.KotoNeedOpen {
				t.Fatalf("after the failure: needs %+v, old need %s", np.rec.Needs, f.find(old).state)
			}
			newID := np.rec.Needs[1].Identity
			if tc.verb == "decisions answer" && !slices.Equal(f.wait[0], []string{old, newID}) {
				t.Fatalf("after a refused withdrawal the wait is %v, want old and new in one item", f.wait)
			}

			f.calls = nil
			np.pass()
			np.wantNeed(watch.NeedOpen, "")
			if f.count("escalate") != 0 || f.find(old).state != watch.KotoNeedWithdrawn || !slices.Equal(np.rec.WaitNames, []string{newID}) {
				t.Fatalf("the next pass: calls %v, old %s, wait %v", f.calls, f.find(old).state, np.rec.WaitNames)
			}
		})
	}
}

// The replace race: a person answers the old need just before niwa
// withdraws it. The replace note is written, the shared wait is left, and
// later passes leave it alone and raise nothing.
func TestReviewNeedReplaceRace(t *testing.T) {
	np := newNeedPass(t)
	f := newFakeKoto(t)
	stubNeedKoto(t, f.run)
	np.draft("LGTM")
	np.pass()
	old := np.rec.Needs[0].Identity
	f.beforeWithdraw = func(n *fakeNeed) {
		if f.identity(n) == old {
			n.state = watch.KotoNeedSettled
		}
	}

	np.draft("LGTM, with a nit")
	np.pass()
	newID := np.rec.Needs[1].Identity
	if n := np.rec.NeedNote; n == nil || n.Cause != watch.NoteCauseReplace || n.Need != old || n.WaitID != f.waitID {
		t.Fatalf("note = %+v", np.rec.NeedNote)
	}
	if !slices.Equal(f.wait[0], []string{old, newID}) || len(f.wait) != 1 {
		t.Fatalf("the shared wait = %v, want it left", f.wait)
	}
	np.wantNeed(watch.NeedOpen, "")
	if np.rec.Needs[0].State != watch.KotoNeedSettled {
		t.Fatalf("the old need reads %s", np.rec.Needs[0].State)
	}
	if text := sessionlist.ReviewNeedNoteText(np.rec); !strings.Contains(text, "hasn't been told") || !strings.Contains(text, "niwa retask -- watch_acme_widget_7") {
		t.Fatalf("note text = %q", text)
	}

	// A later pass, even with a newer draft, leaves the wait naming a
	// settled need alone and raises nothing.
	np.draft("LGTM, third time")
	f.calls = nil
	np.pass()
	if f.count("escalate") != 0 || f.count("wait set") != 0 || f.count("wait clear") != 0 || f.count("decisions answer") != 0 {
		t.Fatalf("a pass beside a settled need's wait ran %v", f.calls)
	}
}

// A refused wait leaves the raised need recorded and open, and the next pass
// records the wait.
func TestReviewNeedRefusedWait(t *testing.T) {
	np := newNeedPass(t)
	f := newFakeKoto(t)
	stubNeedKoto(t, f.run)
	np.draft("LGTM")
	f.fail["wait set"] = 1
	np.pass()
	np.wantNeed(watch.NeedUnavailable, watch.NeedOutcomeWaitFailed)
	if len(np.rec.Needs) != 1 || f.wait != nil || np.rec.LastAttempt == nil {
		t.Fatalf("after a refused wait: %+v, koto wait %v", np.rec, f.wait)
	}
	np.pass()
	np.wantNeed(watch.NeedOpen, "")
	if f.count("escalate") != 1 || f.wait == nil || np.rec.LastAttempt != nil {
		t.Fatalf("the next pass: calls %v, wait %v, last attempt %+v", f.calls, f.wait, np.rec.LastAttempt)
	}
}

// A need raised just before a crash is adopted through pending_raise, and no
// second need is raised.
func TestReviewNeedAdoptsAPendingRaise(t *testing.T) {
	np := newNeedPass(t)
	f := newFakeKoto(t)
	stubNeedKoto(t, f.run)
	np.draft("LGTM")
	f.observed = "reap-1"
	id := f.add(digestOf("LGTM"), watch.KotoNeedOpen)
	np.rec.KotoSession = watch.ReviewAnchor(testConvID)
	np.rec.PendingRaise = &watch.PendingRaise{Digest: digestOf("LGTM")}
	np.pass()
	if f.count("escalate") != 0 || f.count("attempt") != 0 {
		t.Fatalf("a second need was raised: %v", f.calls)
	}
	if np.rec.PendingRaise != nil || len(np.rec.Needs) != 1 || np.rec.Needs[0].Identity != id || !slices.Equal(f.wait[0], []string{id}) {
		t.Fatalf("after adoption: %+v, wait %v", np.rec, f.wait)
	}
	np.wantNeed(watch.NeedOpen, "")
}

// A pending raise koto shows no need for was never raised: the pass raises.
func TestReviewNeedPendingRaiseNeverReachedKoto(t *testing.T) {
	np := newNeedPass(t)
	f := newFakeKoto(t)
	stubNeedKoto(t, f.run)
	np.draft("LGTM")
	f.observed = "reap-1"
	np.rec.KotoSession = watch.ReviewAnchor(testConvID)
	np.rec.PendingRaise = &watch.PendingRaise{Digest: digestOf("LGTM")}
	np.pass()
	if f.count("escalate") != 1 || len(np.rec.Needs) != 1 || np.rec.PendingRaise != nil {
		t.Fatalf("calls %v, record %+v", f.calls, np.rec)
	}
}

// An anchor opened with another observed key gives anchor-foreign and no
// raise.
func TestReviewNeedAnchorForeign(t *testing.T) {
	np := newNeedPass(t)
	f := newFakeKoto(t)
	stubNeedKoto(t, f.run)
	f.observed = "someone-else"
	np.draft("LGTM")
	np.pass()
	np.wantNeed(watch.NeedUnavailable, watch.NeedOutcomeAnchorForeign)
	if f.count("escalate") != 0 || f.count("attempt") != 0 || np.rec.KotoSession != "" || np.rec.PendingRaise != nil {
		t.Fatalf("calls %v, record %+v", f.calls, np.rec)
	}
}

// koto refusing the person's 21st open need gives too-many-needs.
func TestReviewNeedTooManyNeeds(t *testing.T) {
	np := newNeedPass(t)
	f := newFakeKoto(t)
	stubNeedKoto(t, f.run)
	f.limit = 0
	np.draft("LGTM")
	np.pass()
	np.wantNeed(watch.NeedUnavailable, watch.NeedOutcomeTooManyNeeds)
	if len(np.rec.Needs) != 0 || np.rec.PendingRaise != nil || f.wait != nil {
		t.Fatalf("record %+v, wait %v", np.rec, f.wait)
	}
}

// A wait naming a need a person answered is left alone on an idle review,
// and nothing is raised beside it.
func TestReviewNeedLeavesAWaitOnASettledNeed(t *testing.T) {
	np := newNeedPass(t)
	f := newFakeKoto(t)
	stubNeedKoto(t, f.run)
	np.draft("LGTM")
	np.pass()
	id := np.rec.Needs[0].Identity
	f.find(id).state = watch.KotoNeedSettled
	np.draft("LGTM, newer")
	f.calls = nil
	np.pass()
	if f.count("escalate") != 0 || f.count("wait set") != 0 || f.count("wait clear") != 0 || f.wait == nil {
		t.Fatalf("calls %v, wait %v", f.calls, f.wait)
	}
	np.wantNeed(watch.NeedNone, "")
}

// Once no need is open, the wait is cleared.
func TestReviewNeedClearsTheWaitWithNoNeedOpen(t *testing.T) {
	np := newNeedPass(t)
	f := newFakeKoto(t)
	stubNeedKoto(t, f.run)
	np.draft("LGTM")
	np.pass()
	f.find(np.rec.Needs[0].Identity).state = watch.KotoNeedWithdrawn
	np.pass()
	if f.wait != nil || np.rec.WaitID != "" || f.count("wait clear") != 1 {
		t.Fatalf("wait %v, record wait %q, calls %v", f.wait, np.rec.WaitID, f.calls)
	}
	np.wantNeed(watch.NeedNone, "")
}

// A working review whose wait names a settled need gets the clear note
// before the clear; niwa sessions shows it once that wait is gone and says
// nothing while it is still in effect.
func TestReviewNeedClearNote(t *testing.T) {
	np := newNeedPass(t)
	f := newFakeKoto(t)
	stubNeedKoto(t, f.run)
	np.draft("LGTM")
	np.pass()
	id := np.rec.Needs[0].Identity
	waitID := f.waitID
	f.find(id).state = watch.KotoNeedSettled
	writeBusyJob(t, np.jobsDir, np.inst)

	// The clear fails: the note is there, but the wait it names is still
	// in effect, so it shows nothing.
	f.fail["wait clear"] = 1
	np.pass()
	np.wantNeed(watch.NeedUnavailable, watch.NeedOutcomeClearFailed)
	if n := np.rec.NeedNote; n == nil || n.Cause != watch.NoteCauseClear || n.Need != id || n.WaitID != waitID {
		t.Fatalf("note = %+v", np.rec.NeedNote)
	}
	saved, err := watch.LoadStagedRecord(np.root, np.rec.Handle)
	if err != nil || saved.NeedNote == nil {
		t.Fatalf("the note wasn't saved before the clear: %+v, %v", saved, err)
	}
	if text := sessionlist.ReviewNeedNoteText(np.rec); text != "" {
		t.Fatalf("a clear note shows while its wait is in effect: %q", text)
	}

	np.pass()
	if f.wait != nil || np.rec.WaitID != "" {
		t.Fatalf("wait %v", f.wait)
	}
	if text := sessionlist.ReviewNeedNoteText(np.rec); !strings.Contains(text, "hasn't been told") || !strings.Contains(text, "follow-up") {
		t.Fatalf("note text = %q", text)
	}
}

// A record whose need fields niwa didn't write is never acted on.
func TestReviewNeedInvalidRecord(t *testing.T) {
	np := newNeedPass(t)
	asked := stubNeedKoto(t, newFakeKoto(t).run)
	np.draft("LGTM")
	np.rec.KotoSession = "anchor-someone-else"
	np.pass()
	np.wantNeed(watch.NeedUnavailable, watch.NeedOutcomeInvalidRecord)
	if *asked != 0 {
		t.Fatal("koto was asked for an invalid record")
	}
	row := sessionlist.ReviewSessionRow(np.root, np.rec, time.Now(), idleGraceWarning)
	if row.Review.Need != clidoc.ReviewNeedUnavailable || row.Review.NeedReason != clidoc.ReviewNeedReasonInvalidRecord {
		t.Fatalf("row need = %s/%s", row.Review.Need, row.Review.NeedReason)
	}
}

// No koto call at all for a review with no anchor and no finished draft.
func TestReviewNeedNoKotoCallWithoutAnchorOrDraft(t *testing.T) {
	np := newNeedPass(t)
	asked := stubNeedKoto(t, newFakeKoto(t).run)
	writeIdleJob(t, np.jobsDir, np.inst)
	np.pass()
	writeBusyJob(t, np.jobsDir, np.inst)
	np.pass()
	if *asked != 0 {
		t.Fatalf("koto was asked %d times", *asked)
	}
	np.wantNeed(watch.NeedNone, "")
}

// The row's need words: a failure reads unavailable with its reason, an open
// review need reads open, and a reason this niwa doesn't know reads unknown.
func TestReviewRowNeedWords(t *testing.T) {
	inst := t.TempDir()
	base := reviewRowRecord(inst)
	base.KotoSession = watch.ReviewAnchor(testConvID)
	base.Needs = []watch.ReviewNeedRecord{{Lane: watch.LaneReview, Digest: digestOf("x"), DraftedCommit: reviewRowHeadA,
		Identity: fakeKotoUUID + "/d1", State: watch.KotoNeedOpen}}
	for name, tc := range map[string]struct {
		need, reason, wantNeed, wantReason string
	}{
		"open":           {watch.NeedOpen, "", clidoc.ReviewNeedOpen, ""},
		"wait failed":    {watch.NeedUnavailable, watch.NeedOutcomeWaitFailed, clidoc.ReviewNeedUnavailable, clidoc.ReviewNeedReasonWaitFailed},
		"anchor foreign": {watch.NeedUnavailable, watch.NeedOutcomeAnchorForeign, clidoc.ReviewNeedUnavailable, clidoc.ReviewNeedReasonAnchorForeign},
		"unknown":        {watch.NeedUnavailable, "made-up", clidoc.ReviewNeedUnavailable, clidoc.ReviewNeedReasonUnknown},
		"koto version":   {watch.NeedUnavailable, watch.NeedReasonKotoVersion, clidoc.ReviewNeedUnavailable, clidoc.ReviewNeedReasonKotoVersion},
	} {
		rec := watch.CloneReviewNeedFields(base)
		rec.Need, rec.NeedReason = tc.need, tc.reason
		r := sessionlist.ReviewSessionRow(t.TempDir(), rec, time.Now(), idleGraceWarning).Review
		if r.Need != tc.wantNeed || r.NeedReason != tc.wantReason {
			t.Errorf("%s: row need %s/%s, want %s/%s", name, r.Need, r.NeedReason, tc.wantNeed, tc.wantReason)
		}
	}
	// Every outcome word the pass records is a reason the row prints.
	for _, w := range watch.NeedOutcomes() {
		if !slices.Contains(clidoc.ReviewNeedReasons(), w) {
			t.Errorf("outcome %s is no row reason", w)
		}
	}
}

// niwa sessions prints a review's note under the table, and the row carries
// it in its review object. A replace note shows though the wait is in
// effect; a clear note on the wait in effect shows nothing. No alert is sent:
// the listing is all there is.
func TestReviewNeedNoteInSessions(t *testing.T) {
	rec := reviewRowRecord(t.TempDir())
	rec.KotoSession = watch.ReviewAnchor(testConvID)
	id := fakeKotoUUID + "/d1"
	rec.Needs = []watch.ReviewNeedRecord{{Lane: watch.LaneReview, Digest: digestOf("x"), DraftedCommit: reviewRowHeadA, Identity: id, State: watch.KotoNeedSettled}}
	rec.WaitID, rec.WaitNames = "w-1", []string{id}
	rec.NeedNote = &watch.NeedNote{Cause: watch.NoteCauseReplace, WaitID: "w-1", Need: id, At: "2026-12-20T10:00:00Z"}
	row := sessionlist.ReviewSessionRow(t.TempDir(), rec, time.Now(), idleGraceWarning)
	if row.Review.Note == "" {
		t.Fatal("a replace note shows nothing while the shared wait is in effect")
	}
	var out bytes.Buffer
	printSessions(&out, sessionlist.Document{Workspaces: []sessionlist.Workspace{{Root: "/w", State: "ok"}}, Sessions: []sessionlist.Row{row}})
	if !strings.Contains(out.String(), "Review watch_acme_widget_7: "+row.Review.Note) {
		t.Fatalf("niwa sessions printed:\n%s", out.String())
	}

	rec.NeedNote.Cause = watch.NoteCauseClear
	if note := sessionlist.ReviewSessionRow(t.TempDir(), rec, time.Now(), idleGraceWarning).Review.Note; note != "" {
		t.Fatalf("a clear note on the wait in effect shows %q", note)
	}
	rec.WaitID, rec.WaitNames = "", nil
	if note := sessionlist.ReviewSessionRow(t.TempDir(), rec, time.Now(), idleGraceWarning).Review.Note; !strings.Contains(note, "no wake will carry it") {
		t.Fatalf("a clear note once the wait is gone shows %q", note)
	}
}

// realNeedKoto is a runner over the koto on PATH with its store in a
// temporary HOME and KOTO_HOME, skipping when koto is missing or older than
// the review need's minimum.
func realNeedKoto(t *testing.T) watch.KotoRunner {
	t.Helper()
	bin, err := exec.LookPath("koto")
	if err != nil {
		t.Skip("koto isn't installed")
	}
	if !watch.KotoMeetsReviewNeedVersion(context.Background()) {
		t.Skipf("the installed koto is older than %s", watch.KotoReviewNeedMinVersion)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("KOTO_HOME", filepath.Join(home, ".koto"))
	env := kotoEnv{Home: home, KotoHome: filepath.Join(home, ".koto"), WorkflowsDir: filepath.Join(home, "workflows")}
	for _, d := range []string{env.KotoHome, env.WorkflowsDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return func(ctx context.Context, args ...string) ([]byte, int, error) {
		out, code, err := runKotoFixed(ctx, bin, env, args...)
		if code != 0 {
			t.Logf("koto %s: exit %d: %s", strings.Join(args, " "), code, bytes.TrimSpace(out))
		}
		return out, code, err
	}
}

// The raise, the wait, a quiet pass, a replacement and the clear, against a
// real koto in a temporary store.
func TestReviewNeedAgainstKoto(t *testing.T) {
	run := realNeedKoto(t)
	for name, homes := range unusedKotoHomes {
		t.Run("first use, "+name, func(t *testing.T) { firstUseAgainstKoto(t, homes) })
	}
	var calls []string
	stubNeedKoto(t, func(ctx context.Context, args ...string) ([]byte, int, error) {
		calls = append(calls, strings.Join(args[:min(2, len(args))], " "))
		return run(ctx, args...)
	})
	np := newNeedPass(t)
	c := watch.NeedClient{Run: run, Anchor: watch.ReviewAnchor(testConvID)}
	ctx := context.Background()

	np.draft("LGTM")
	np.pass()
	np.wantNeed(watch.NeedOpen, "")
	first := np.rec.Needs[0].Identity
	w, err := c.Wait(ctx)
	if err != nil || !w.InEffect || !slices.Equal(w.Names, []string{first}) || w.ID != np.rec.WaitID {
		t.Fatalf("koto's wait = %+v, %v; record %s", w, err, np.rec.WaitID)
	}

	calls = nil
	np.pass()
	if slices.Contains(calls, "wait set") || slices.Contains(calls, "decisions record") {
		t.Fatalf("a quiet pass ran %v", calls)
	}

	np.draft("LGTM, with a nit")
	np.pass()
	np.wantNeed(watch.NeedOpen, "")
	second := np.rec.Needs[1].Identity
	needs, err := c.Raised(ctx)
	if err != nil || len(needs) != 2 || needs[0].State != watch.KotoNeedWithdrawn || needs[1].State != watch.KotoNeedOpen {
		t.Fatalf("koto's needs = %+v, %v", needs, err)
	}
	if w, err := c.Wait(ctx); err != nil || !w.InEffect || !slices.Equal(w.Names, []string{second}) {
		t.Fatalf("koto's wait after the replacement = %+v, %v", w, err)
	}

	writeBusyJob(t, np.jobsDir, np.inst)
	np.pass()
	if w, err := c.Wait(ctx); err != nil || w.InEffect || np.rec.WaitID != "" {
		t.Fatalf("koto's wait while working = %+v, %v", w, err)
	}

	// An anchor opened with another key is refused before any raise.
	other := newNeedPass(t)
	other.rec.ReapKey = "reap-2"
	other.inst = np.inst
	other.jobsDir = np.jobsDir
	writeIdleJob(t, np.jobsDir, np.inst)
	writeReviewDraft(t, np.inst, "a fresh draft", time.Now())
	other.rec.InstancePath = np.inst
	other.pass()
	other.wantNeed(watch.NeedUnavailable, watch.NeedOutcomeAnchorForeign)
	if needs, _ := c.Raised(ctx); len(needs) != 2 {
		t.Fatalf("a foreign anchor got a need: %+v", needs)
	}
}
