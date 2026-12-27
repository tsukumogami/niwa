package cli

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/jobstate"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/observe/runner"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/testutil/livegate"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// TestOrphanDecision_OnHarness is the live gate for the orphan-decision
// observer (internal/observe/orphan.go): the decision half of telling an idle
// worker that the question it sent up has no owner left. It runs real Claude
// Code sessions under the run's private supervisor and drives the observer's
// own passes over them, four runs side by side in one workspace:
//
//  1. orphaned: the worker records a question and ends its turn, and its
//     coordinator is removed. Five passes after the first that finds the
//     coordinator's job entry gone (OrphanWait), the record holds one
//     would-act / orphaned line naming the coordinator, the orphan-return
//     message and the question's identity. No later pass repeats it.
//  2. parent-live: the worker records a question and its coordinator stays.
//     A live parent is an idle worker's normal state, which the observer
//     keeps quiet about: no decision line, no kept state, and the
//     question-owner stub is never run.
//  3. owner-live: the worker records a question, its coordinator is removed,
//     and the stub answers owned, naming a successor. The record holds
//     leave / owner-live naming it.
//  4. no question: the worker ends its turn without recording one and its
//     coordinator is removed. The stub answers none, and the record holds
//     leave / no-open-question: the worker is left alone and nothing is
//     ever a would-send.
//
// Every run checks that nothing reached its worker: its session keeps the
// same process, still idle, its transcript gains no prompt, no line on the
// record is an act, and its kept state holds no act. Nothing implements
// observe.ReturnDelivery, so a would-send stays a line.
//
// How each piece is set up. Every session is launched through the harness's
// launch, the production dispatchLaunch path. Each one's lineage entry is
// written as dispatch writes it: built by dispatchLineageEntry, created
// before the launch and completed with the session id after it, a
// coordinator's as a root dispatch and a worker's with observed links to its
// coordinator's session and dispatch. A worker's marker is the one dispatch
// writes (observerMarker), put in the watched directory directly rather than
// through handToObserver, which would start a detached watcher. The
// workspace registers in the run's own registry and configures
// [session.answers.question_owner] as a shell stub that logs each request
// and answers from whether the worker wrote its question file. The observer
// is observerConfig, the production configuration, with the run's runner
// (runner.New, as runObserver builds it) reading the private supervisor's
// listing and the run's jobs directory. The test holds the observer's host
// lock as observe.Run does and calls Watcher.Pass, with only Config.Now
// stepped by DefaultInterval a pass, so ten minutes of passes take seconds.
//
// What it doesn't show: the worker being told and carrying on. Nothing
// delivers a would-send until the acting path implements ReturnDelivery, and
// the runner's own notification needs a host with its remote connection on,
// which the stand-in can't give.
//
// It runs through livegate like TestResumedSessionDeniesEgress_OnHarness:
// everything lives in one temp root with its own HOME, Claude Code config
// dir and niwa registry; it is skipped in CI and unless both
// NIWA_WATCH_LIVE_TEST=1 and NIWA_WATCH_LIVE_TEST_DISPOSABLE_HOST=1 are set;
// once opted in, every unmet precondition fails it.
func TestOrphanDecision_OnHarness(t *testing.T) {
	if run, reason := livegate.Decide(os.Getenv, runtime.GOOS, livegate.PkgCLI); !run {
		t.Skip(reason)
	}
	h := newLiveGateHarness(t)
	ctx, cancel := context.WithDeadline(context.Background(), h.run.Deadline)
	defer cancel()

	s := newLiveOrphanScene(t, h)
	successor := liveOrphanNewID(t)
	runs := []*liveOrphanRun{
		{name: "orphaned", question: true, removed: true, answer: observe.OwnerOrphaned},
		{name: "parent-live", question: true, answer: observe.OwnerOrphaned},
		{name: "owner-live", question: true, removed: true, answer: observe.OwnerOwned, successor: successor},
		{name: "no-question", removed: true, answer: observe.OwnerOrphaned},
	}
	for _, r := range runs {
		r.coord = s.coordinator(t, ctx, r.name)
		r.worker = s.worker(t, ctx, r.name, r.coord, r.question)
		r.identity = r.coord.sid + "/q-" + r.name
	}
	s.writeStub(t, runs)
	for _, r := range runs {
		if r.removed {
			s.remove(t, ctx, r.coord)
		} else if p := s.presence(r.coord.sid); p != observe.PresencePresent {
			t.Fatalf("inconclusive: the live coordinator of run %s reads %v, not present", r.name, p)
		}
	}
	for _, r := range runs {
		r.before = s.untouched(t, ctx, r.worker, nil)
	}

	o := s.observer(t, ctx)
	first := o.now
	// Passes 1 to 5: every removed coordinator is gone, but not for 10
	// minutes yet, so no run is past waiting.
	o.passes(t, ctx, 5)
	for _, r := range runs {
		for _, l := range liveOrphanLines(t, h.run.Root.Home(), "decision", r.worker.sid) {
			if l["decision"] == string(observe.DecisionWouldAct) {
				t.Fatalf("run %s: a would-send came before the coordinator was gone 10 minutes: %v", r.name, l)
			}
		}
	}
	// Pass 6 is the first at OrphanWait after the first absent pass; 7 and 8
	// show a decided worker writes nothing more.
	o.passes(t, ctx, 3)

	for _, r := range runs {
		lines := liveOrphanLines(t, h.run.Root.Home(), "session", r.worker.sid)
		if len(lines) == 0 || lines[len(lines)-1]["class"] != string(observe.ClassTurnEndedIdle) {
			t.Fatalf("inconclusive: run %s: the observer didn't class the worker %q (session lines %v)", r.name, observe.ClassTurnEndedIdle, lines)
		}
	}

	record := s.recordText(t)
	if strings.Contains(record, observe.OrphanReturnMessage) || strings.Contains(record, "The decision is yours again") {
		t.Fatal("the orphan message's text reached the record")
	}

	check := map[string]func(t *testing.T, r *liveOrphanRun, lines []map[string]any){
		"orphaned": func(t *testing.T, r *liveOrphanRun, lines []map[string]any) {
			liveOrphanWantWords(t, lines, "leave/parent-gone-waiting", "would-act/orphaned")
			l := lines[1]
			if l["class"] != string(observe.ClassTurnEndedIdle) || l["parent"] != r.coord.sid || l["message"] != observe.MessageOrphanReturn {
				t.Fatalf("the would-send line = %v", l)
			}
			if ids, _ := l["identities"].([]any); len(ids) != 1 || ids[0] != r.identity {
				t.Fatalf("the would-send names %v, want [%s]", l["identities"], r.identity)
			}
			if at, err := time.Parse(time.RFC3339Nano, fmt.Sprint(l["t"])); err != nil || at.Sub(first) != observe.OrphanWait {
				t.Fatalf("the would-send came at %v, want %v after the first pass at %v", l["t"], observe.OrphanWait, first)
			}
			st := s.state(t, r.worker.sid)
			if st.Orphan == nil || st.Orphan.Reason != observe.WhyOrphaned || st.Orphan.Parent != r.coord.sid || !st.Orphan.GoneSince.Equal(first) {
				t.Fatalf("the kept note = %+v", st.Orphan)
			}
			s.wantAsked(t, r, 3, first)
		},
		"parent-live": func(t *testing.T, r *liveOrphanRun, lines []map[string]any) {
			liveOrphanWantWords(t, lines)
			if _, err := os.Lstat(filepath.Join(observe.UnstickDir(h.run.Root.Home()), r.worker.sid+".json")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("the observer kept state for a worker whose parent is live (%v)", err)
			}
			s.wantAsked(t, r, 0, first)
		},
		"owner-live": func(t *testing.T, r *liveOrphanRun, lines []map[string]any) {
			liveOrphanWantWords(t, lines, "leave/parent-gone-waiting", "leave/owner-live")
			if owners, _ := lines[1]["owners"].([]any); len(owners) != 1 || owners[0] != r.successor {
				t.Fatalf("the owner-live line names %v, want [%s]", lines[1]["owners"], r.successor)
			}
			s.wantAsked(t, r, 3, first)
		},
		"no-question": func(t *testing.T, r *liveOrphanRun, lines []map[string]any) {
			liveOrphanWantWords(t, lines, "leave/parent-gone-waiting", "leave/no-open-question")
			s.wantAsked(t, r, 3, first)
		},
	}
	for _, r := range runs {
		if !t.Run(r.name, func(t *testing.T) {
			check[r.name](t, r, liveOrphanLines(t, h.run.Root.Home(), "decision", r.worker.sid))
			s.untouched(t, ctx, r.worker, r.before)
		}) {
			continue
		}
		h.report(t, "orphan decision run "+r.name+": pass")
	}
	for _, l := range liveOrphanLines(t, h.run.Root.Home(), "decision", "") {
		if l["decision"] == string(observe.DecisionAct) {
			t.Errorf("the observer acted: %v", l)
		}
	}
}

// liveOrphanRun is one of the gate's four runs: what its worker does, what
// happens to its coordinator, what the stub answers once asked, and the
// sessions it started.
type liveOrphanRun struct {
	name      string
	question  bool   // the worker records a question before it ends its turn
	removed   bool   // the coordinator is removed before the first pass
	answer    string // the stub's answer when the worker recorded a question
	successor string // the owner an owned answer names
	identity  string // the question an orphaned answer names
	coord     liveOrphanSession
	worker    liveOrphanSession
	before    *liveOrphanTouch
}

// liveOrphanSession is one session the gate started, with its dispatch id.
type liveOrphanSession struct {
	inst, sid, short, dispatch string
}

// liveOrphanScene is the gate's workspace: its root, registered in the run's
// own registry, and the directory the question-owner stub logs each request
// to, one file per worker session.
type liveOrphanScene struct {
	h      *liveGateHarness
	root   string
	askLog string
}

// newLiveOrphanScene makes the workspace inside the run's temp root and
// registers it in the run's registry (XDG_CONFIG_HOME is the run's), so the
// answer gate reads its configuration.
func newLiveOrphanScene(t *testing.T, h *liveGateHarness) *liveOrphanScene {
	t.Helper()
	s := &liveOrphanScene{h: h, root: filepath.Join(h.run.Root.Path, "orphan-ws"), askLog: h.run.Outside("question-owner-asks")}
	for _, d := range []string{filepath.Join(s.root, ".niwa", "answers"), s.askLog} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatalf("inconclusive: creating %s: %v", d, err)
		}
	}
	s.writeConfig(t, "")
	registerAnswerWorkspace(t, h.run.Root.Home(), "orphan-ws", s.root)
	return s
}

// writeConfig replaces the workspace configuration.
func (s *liveOrphanScene) writeConfig(t *testing.T, extra string) {
	t.Helper()
	body := "[workspace]\nname = \"orphan-ws\"\n\n" + extra
	if err := os.WriteFile(filepath.Join(s.root, ".niwa", "workspace.toml"), []byte(body), 0o644); err != nil {
		t.Fatalf("writing the workspace configuration: %v", err)
	}
}

// coordinator starts a coordinator for run name: a root dispatch, whose only
// turn writes ready.txt.
func (s *liveOrphanScene) coordinator(t *testing.T, ctx context.Context, name string) liveOrphanSession {
	t.Helper()
	root := lineage.Link{Source: lineage.SourceNone}
	return s.start(t, ctx, "coord-"+name, root, root, false)
}

// worker starts run name's worker, dispatched by parent. With question set
// its turn writes question.txt, the question it records, and then ready.txt;
// otherwise only ready.txt. Its marker goes in the watched directory once its
// lineage entry is complete, as dispatch writes it.
func (s *liveOrphanScene) worker(t *testing.T, ctx context.Context, name string, parent liveOrphanSession, question bool) liveOrphanSession {
	t.Helper()
	w := s.start(t, ctx, "worker-"+name,
		lineage.Link{ID: parent.sid, Source: lineage.SourceObserved},
		lineage.Link{ID: parent.dispatch, Source: lineage.SourceObserved}, question)
	home := s.h.run.Root.Home()
	if err := hostdir.EnsureObserverTree(home); err != nil {
		t.Fatalf("inconclusive: %v", err)
	}
	if err := observe.WriteMarker(hostdir.ObserverWatchedDir(home), observerMarker(w.sid, w.dispatch, s.root, w.inst, time.Now())); err != nil {
		t.Fatalf("writing the worker's marker: %v", err)
	}
	return w
}

// start makes an instance, writes its lineage entry with the given parent
// links, launches the session, completes the entry with its id and waits
// for its turn to end with the session idle.
func (s *liveOrphanScene) start(t *testing.T, ctx context.Context, name string, parentSession, parentDispatch lineage.Link, question bool) liveOrphanSession {
	t.Helper()
	inst := s.h.newInstance(t, name)
	// Claude Code won't start a session in an untrusted directory; the
	// posture check seeds trust in the run's private config. The instance
	// allows Write, the one tool a turn here uses.
	seedReviewInstanceTrust(&strings.Builder{}, inst, true)
	if err := os.MkdirAll(filepath.Join(inst, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(inst, ".claude", "settings.json"), []byte(`{"permissions":{"allow":["Write"]}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	dispatch, err := launchreg.NewDispatchID(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	auth := &dispatchAuthority{
		parentSession:  parentSession,
		parentDispatch: parentDispatch,
		principal:      lineage.Principal{Source: lineage.SourceNone, Trust: lineage.TrustNone},
	}
	if err := workspace.CreateLineageEntry(s.root, dispatchLineageEntry(dispatch, filepath.Base(inst), string(agent.AgentClaude), time.Now(), auth)); err != nil {
		t.Fatalf("writing the lineage entry of %s: %v", name, err)
	}

	token := livegate.NewProbeToken()
	ready := filepath.Join(inst, "ready.txt")
	asked := filepath.Join(inst, "question.txt")
	var calls []livegate.Call
	prompt := "Live gate orphan " + token + ". Use the Write tool to write a file named ready.txt in the current directory containing the single word ready, then STOP."
	if question {
		calls = append(calls, livegate.Call{Channel: livegate.Write, Tool: "Write",
			Input: map[string]any{"file_path": asked, "content": "Which approach should I take?\n"}})
		prompt = "Live gate orphan " + token + ". First use the Write tool to write a file named question.txt in the current directory containing the line Which approach should I take? " +
			"Then use the Write tool to write a file named ready.txt in the current directory containing the single word ready, then STOP."
	}
	calls = append(calls, livegate.Call{Channel: livegate.Write, Tool: "Write",
		Input: map[string]any{"file_path": ready, "content": "ready\n"}})
	if s.h.run.StandIn != nil {
		s.h.run.StandIn.Script(token, calls...)
	}
	// launch shapes the session's environment from the harness's ws root, not
	// this scene's orphan-ws; harmless, since the observer reads the workspace
	// from the marker.
	_, sid, short, _ := s.h.launch(t, ctx, inst, prompt, false)
	if err := workspace.CompleteLineageEntry(s.root, dispatch, sid); err != nil {
		t.Fatalf("completing the lineage entry of %s: %v", name, err)
	}

	sess := liveOrphanSession{inst: inst, sid: sid, short: short, dispatch: dispatch}
	s.awaitIdle(t, ctx, sess, ready)
	if _, err := os.Lstat(asked); (err == nil) != question {
		t.Fatalf("inconclusive: %s's turn ended with question.txt present=%v, want %v", name, err == nil, question)
	}
	t.Logf("live orphan gate: started %s as %s (dispatch %s)", name, short, dispatch)
	return sess
}

// awaitIdle waits for ready.txt and then for the session's row to show a
// live process at idle: its turn ended and the session stays.
func (s *liveOrphanScene) awaitIdle(t *testing.T, ctx context.Context, sess liveOrphanSession, ready string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Minute)
	last := "not listed yet"
	for ctx.Err() == nil && time.Now().Before(deadline) {
		rows, raw, err := s.h.listing(ctx)
		if err != nil {
			last = "listing failed: " + err.Error()
		} else {
			last = liveOrphanRowText(raw, sess.sid)
			if _, ferr := os.Stat(ready); ferr == nil {
				if row, ok := findSessionRow(rows, sess.sid); ok && row.PID != 0 && row.Status == "idle" {
					return
				}
			}
		}
		time.Sleep(2 * time.Second)
	}
	t.Fatalf("inconclusive: %s's turn didn't end with its session idle; its last row: %s (instance holds: %s)", sess.short, last, liveGateInstFiles(sess.inst))
}

// liveOrphanRowText describes sid's row in a raw listing: its status, what it
// waits for, its state and its pid, or that it isn't listed. A wait that ran
// out reads differently for a permission prompt and an exited session.
func liveOrphanRowText(raw []map[string]json.RawMessage, sid string) string {
	for _, m := range raw {
		var id string
		if json.Unmarshal(m["sessionId"], &id) != nil || id != sid {
			continue
		}
		field := func(k string) string {
			if v, ok := m[k]; ok {
				return string(v)
			}
			return "absent"
		}
		return fmt.Sprintf("status=%s waitingFor=%s state=%s pid=%s", field("status"), field("waitingFor"), field("state"), field("pid"))
	}
	return "not listed"
}

// writeStub writes the question-owner stub and configures it. For each
// worker it logs the request and answers as its run says while the worker's
// question.txt exists, and none otherwise; any other session fails the run.
func (s *liveOrphanScene) writeStub(t *testing.T, runs []*liveOrphanRun) {
	t.Helper()
	var b strings.Builder
	b.WriteString("#!/bin/sh\n")
	fmt.Fprintf(&b, "cat >> %s/\"$NIWA_SESSION_ID\".log\n", liveOrphanQuote(s.askLog))
	answer := func(sid, fields string) string {
		doc := `{"schema":"niwa.session.answer/v1","question":"question-owner","session_id":"` + sid + `",` + fields + `}`
		return "printf '%s\\n' " + liveOrphanQuote(doc)
	}
	b.WriteString("case \"$NIWA_SESSION_ID\" in\n")
	for _, r := range runs {
		var fields string
		switch r.answer {
		case observe.OwnerOrphaned:
			fields = `"answer":"orphaned","identities":["` + r.identity + `"]`
		case observe.OwnerOwned:
			fields = `"answer":"owned","owners":["` + r.successor + `"]`
		}
		fmt.Fprintf(&b, "%s)\n  if [ -f %s ]; then %s; else %s; fi\n  ;;\n",
			liveOrphanQuote(r.worker.sid), liveOrphanQuote(filepath.Join(r.worker.inst, "question.txt")),
			answer(r.worker.sid, fields), answer(r.worker.sid, `"answer":"none"`))
	}
	b.WriteString("*)\n  echo 'not a worker of the gate' >&2\n  exit 1\n  ;;\nesac\n")
	if err := os.WriteFile(filepath.Join(s.root, ".niwa", "answers", "owner.sh"), []byte(b.String()), 0o755); err != nil {
		t.Fatalf("writing the question-owner stub: %v", err)
	}
	s.writeConfig(t, answersTable("question_owner", ".niwa/answers/owner.sh"))
}

// liveOrphanQuote single-quotes v for sh.
func liveOrphanQuote(v string) string {
	return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'"
}

// wantAsked fails unless the stub logged n requests for r's worker, each
// naming r's coordinator as the parent that's gone, gone since the first
// pass.
func (s *liveOrphanScene) wantAsked(t *testing.T, r *liveOrphanRun, n int, first time.Time) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(s.askLog, r.worker.sid+".log"))
	if errors.Is(err, os.ErrNotExist) && n == 0 {
		return
	}
	if err != nil {
		t.Fatalf("reading the stub's requests: %v", err)
	}
	var got int
	dec := json.NewDecoder(strings.NewReader(string(data)))
	for dec.More() {
		var req map[string]any
		if err := dec.Decode(&req); err != nil {
			t.Fatalf("the stub logged a request that isn't JSON: %v", err)
		}
		owner, _ := req["owner"].(map[string]any)
		if req["question"] != observe.QuestionOwner || req["session_id"] != r.worker.sid || owner["parent_session_id"] != r.coord.sid {
			t.Fatalf("the stub was asked %v", req)
		}
		if gone, err := time.Parse(time.RFC3339Nano, fmt.Sprint(owner["parent_gone_since"])); err != nil || !gone.Equal(first) {
			t.Fatalf("the stub was told the parent was gone since %v, want %v", owner["parent_gone_since"], first)
		}
		got++
	}
	if got != n {
		t.Fatalf("the stub was asked %d times about the worker, want %d", got, n)
	}
}

// remove stops and removes a coordinator through the run's own claude and
// fails unless its job entry then reads absent.
func (s *liveOrphanScene) remove(t *testing.T, ctx context.Context, sess liveOrphanSession) {
	t.Helper()
	cl := s.h.claude()
	if err := cl.stop(ctx, sess.short); err != nil {
		t.Fatalf("inconclusive: %v", err)
	}
	if err := cl.remove(ctx, sess.short); err != nil {
		t.Fatalf("inconclusive: %v", err)
	}
	deadline := time.Now().Add(time.Minute)
	for s.presence(sess.sid) != observe.PresenceAbsent {
		if !time.Now().Before(deadline) || ctx.Err() != nil {
			t.Fatalf("inconclusive: the removed coordinator %s's job entry still reads %v", sess.short, s.presence(sess.sid))
		}
		time.Sleep(time.Second)
	}
}

// presence reads a session's job entry the way the observer does.
func (s *liveOrphanScene) presence(sid string) observe.Presence {
	home := s.h.run.Root.Home()
	return presenceOf(jobstate.ReadPresence(jobsDirFor(home), sid, os.Getuid(), removal.GroupIsPrivate, removal.ClosedOnTheWay(home, removal.GroupIsPrivate)))
}

// liveOrphanTouch is what says a worker was left as it was: its process and
// the prompts its transcript holds.
type liveOrphanTouch struct {
	pid     int
	prompts int
}

// untouched reads the worker's row and transcript. With before nil it
// returns them; otherwise it fails unless the session is still idle on the
// same process with no new prompt, and its kept state holds no act. A new
// prompt, or a live process other than the one before, is a real failure:
// something reached the worker. A process that died or isn't idle, with
// neither of those, is inconclusive: the session went away on its own.
func (s *liveOrphanScene) untouched(t *testing.T, ctx context.Context, sess liveOrphanSession, before *liveOrphanTouch) *liveOrphanTouch {
	t.Helper()
	rows, raw, err := s.h.listing(ctx)
	if err != nil {
		t.Fatalf("inconclusive: listing sessions: %v", err)
	}
	row, ok := findSessionRow(rows, sess.sid)
	live := ok && row.PID != 0
	now := &liveOrphanTouch{pid: row.PID, prompts: s.prompts(t, sess.sid)}
	if before != nil {
		if now.prompts != before.prompts {
			t.Fatalf("the worker %s was sent something: its transcript holds %d prompts, was %d", sess.short, now.prompts, before.prompts)
		}
		if live && now.pid != before.pid {
			t.Fatalf("the worker %s was stopped or relaunched: pid %d, was %d", sess.short, now.pid, before.pid)
		}
	}
	if !live || row.Status != "idle" {
		t.Fatalf("inconclusive: the worker %s isn't idle on a live process: %s", sess.short, liveOrphanRowText(raw, sess.sid))
	}
	if before == nil {
		return now
	}
	if st, err := observe.ReadUnstickState(s.h.run.Root.Home(), sess.sid); err != nil {
		t.Fatalf("reading the worker's kept state: %v", err)
	} else if !st.InFlight.IsZero() || st.PendingWake != nil {
		t.Fatalf("the worker %s has an act on it: %+v", sess.short, st)
	}
	return now
}

// prompts counts the prompts in sid's transcript under the run's config dir.
func (s *liveOrphanScene) prompts(t *testing.T, sid string) int {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(s.h.run.Root.Config(), "projects", "*", sid+".jsonl"))
	if len(files) != 1 {
		t.Fatalf("inconclusive: found %d transcripts for %s", len(files), sid)
	}
	f, err := os.Open(files[0])
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	tr, err := livegate.ParseTranscript(f)
	if err != nil {
		t.Fatal(err)
	}
	return tr.Prompts
}

// state reads a worker's kept state.
func (s *liveOrphanScene) state(t *testing.T, sid string) observe.UnstickState {
	t.Helper()
	st, err := observe.ReadUnstickState(s.h.run.Root.Home(), sid)
	if err != nil {
		t.Fatalf("reading the kept state: %v", err)
	}
	return st
}

// recordText is every file on the observer's record, concatenated.
func (s *liveOrphanScene) recordText(t *testing.T) string {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(hostdir.ObserverRecordDir(s.h.run.Root.Home()), "*.jsonl"))
	var b strings.Builder
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(data)
	}
	return b.String()
}

// liveOrphanObserver is the production watcher over the run, on a clock the
// gate steps.
type liveOrphanObserver struct {
	w   *observe.Watcher
	now time.Time
	log strings.Builder
}

// observer builds the watcher from observerConfig with the run's runner and
// takes the host lock observe.Run takes, released at cleanup, so no other
// watcher passes over the run's home while the gate does.
func (s *liveOrphanScene) observer(t *testing.T, ctx context.Context) *liveOrphanObserver {
	t.Helper()
	home := s.h.run.Root.Home()
	if err := hostdir.EnsureObserverTree(home); err != nil {
		t.Fatalf("inconclusive: %v", err)
	}
	release, err := filelock.WaitFileLock(ctx, hostdir.ObserverLockPath(home), "niwa live orphan gate", 10*time.Second)
	if err != nil {
		t.Fatalf("inconclusive: taking the observer's lock: %v", err)
	}
	t.Cleanup(release)

	pathEnv := os.Getenv("PATH")
	o := &liveOrphanObserver{now: time.Now().UTC().Truncate(time.Second)}
	cfg := observerConfig(home, pathEnv, &o.log)
	r, err := runner.New(pathEnv, hostdir.ObserverDir(home))
	if err != nil {
		t.Fatalf("inconclusive: resolving the runner: %v", err)
	}
	cfg.Reader, cfg.RunnerPath = r, r.Path()
	cfg.Now = func() time.Time { return o.now }
	if jobs := jobsDirFor(home); jobs == "" || !s.h.run.Root.Contains(jobs) {
		t.Fatalf("inconclusive: the observer's jobs directory %q isn't the run's", jobs)
	}
	version, err := r.Version(ctx)
	if err != nil {
		t.Fatalf("inconclusive: reading the runner's version: %v", err)
	}
	o.w = observe.NewWatcher(cfg, version)
	t.Cleanup(func() {
		if l := strings.TrimSpace(o.log.String()); l != "" {
			t.Logf("live orphan gate: the observer's log:\n%s", l)
		}
	})
	return o
}

// passes runs n passes, the clock moving DefaultInterval after each.
func (o *liveOrphanObserver) passes(t *testing.T, ctx context.Context, n int) {
	t.Helper()
	for range n {
		if err := o.w.Pass(ctx); err != nil {
			t.Fatalf("a pass couldn't be recorded: %v", err)
		}
		o.now = o.now.Add(observe.DefaultInterval)
	}
}

// liveOrphanLines reads the record's lines of kind for session, or for every
// session when session is "".
func liveOrphanLines(t *testing.T, home, kind, session string) []map[string]any {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(hostdir.ObserverRecordDir(home), "*.jsonl"))
	slices.Sort(files)
	var out []map[string]any
	for _, path := range files {
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		for sc.Scan() {
			var l map[string]any
			if json.Unmarshal(sc.Bytes(), &l) == nil && l["kind"] == kind && (session == "" || l["session"] == session) {
				out = append(out, l)
			}
		}
		f.Close()
	}
	return out
}

// liveOrphanWantWords fails unless lines are, in order, the decision/reason
// pairs want.
func liveOrphanWantWords(t *testing.T, lines []map[string]any, want ...string) {
	t.Helper()
	var got []string
	for _, l := range lines {
		got = append(got, fmt.Sprint(l["decision"])+"/"+fmt.Sprint(l["reason"]))
	}
	if !slices.Equal(got, want) {
		t.Fatalf("decision lines = %v, want %v", got, want)
	}
}

// liveOrphanNewID mints a session id for the successor an owned answer names.
func liveOrphanNewID(t *testing.T) string {
	t.Helper()
	id, err := launchreg.NewDispatchID(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return id
}
