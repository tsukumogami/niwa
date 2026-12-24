//go:build live

package cli

// dialogclear_live_test.go is the dialog-clear probe. The wake pass clears a
// live worker's question dialog for a settled need by stopping the session,
// which closes the standing AskUserQuestion call as interrupted, and waking
// it with the turn that says the need is settled. That the stop closes the
// call that way, and that the woken session carries on from it, is Claude
// Code behaviour nothing documents, so this probe checks it on a real Claude
// Code before the clearing ships, and checks that the pass leaves every other
// live dialog alone.
//
// The workers are real Claude Code sessions answered by a scripted stand-in
// for the model (liveprobe_live_test.go). So the probe can't show whether a
// real model would ask its question again after the wake: the stand-in never
// does.
//
// The pass acts only where the wake switch is on and the host is armed, which
// a person does with `niwa wake on` and `niwa observe arm`. Nobody is there
// to do it in the probe's VM, so the probe writes both markers itself, under
// its own temp root's home, and each one says it was seeded for the VM probe.
// liveSeedGuard refuses that anywhere but in the probes' throwaway VM:
// NIWA_LIVE_DISPOSABLE=1 alone is never enough. The two commands and their
// checks are unchanged. Arming also needs an observer record of 200 stops, so
// the probe seeds one, which makes the arm meaningless as a judgement of that
// host. That is acceptable only because the home is thrown away.
//
// Run it inside the probes' VM:
//
//	NIWA_LIVE_DISPOSABLE=1 go test -tags live -count=1 -timeout 40m \
//	  -run TestDialogClearOnArmedHost -v ./internal/cli/
//
// TestPermissionRequestForAskUserQuestion only records whether a
// PermissionRequest hook fires for an AskUserQuestion call.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/testutil/livegate"
	"github.com/tsukumogami/niwa/internal/wake"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	// dcDialogBudget is how long a worker may take to reach its dialog.
	dcDialogBudget = 6 * time.Minute
	// dcPassEvery is the time between the wake passes the probe runs, and
	// dcPasses how many it runs.
	dcPassEvery = 120 * time.Second
	dcPasses    = 3
	// dcClearBudget is how long after the settle the cleared worker's call
	// must be closed and its wake turn have arrived.
	dcClearBudget = 180 * time.Second
	// dcResultBudget is how long after the settle the cleared worker's
	// result file may take to hold the answer.
	dcResultBudget = 8 * time.Minute
	// dcTestBudget is the least go test -timeout the probe starts under.
	dcTestBudget = 30 * time.Minute
	// dcWorkspace is the scratch workspace's name.
	dcWorkspace = "dcprobe"
	// dcAnswer is the answer the probe plants for the cleared worker.
	dcAnswer = "teal-4417"
)

// dcInterruptedPrefixes are the starts of the result Claude Code writes for
// a call a stop cut, as internal/observe/sources reads them.
var dcInterruptedPrefixes = []string{"[Tool call interrupted", "[Request interrupted by user"}

// dcWorker is one dispatched worker and what the probe saw of it.
type dcWorker struct {
	name     string
	need     string // the need its dialog is tagged with, or "" for none
	waitID   string
	blocking bool
	settles  bool   // the settle makes its need item met
	task     string // an unmet task item its wait holds, or ""
	hook     bool   // dispatched with a PermissionRequest hook in its plugin_dirs
	prompt   string
	token    string // finds its script with the model stand-in
	scripted bool   // the stand-in answers for the model

	sessionID, short, instanceName, instancePath string

	callID         string // its AskUserQuestion call at the settle
	ledgerBefore   []workspace.LedgerEntry
	heartbeatAt    []byte
	closedAt       time.Duration // -1 until its call is closed
	interrupted    bool
	wakeTurns      int
	wakeAt         time.Duration // -1 until its first wake turn
	newQuestions   int
	result         string
	ledgerNew      []workspace.LedgerEntry // what it gained since the settle
	recordState    string
	recordReason   string
	classAtEnd     string
	passLines      []string
	heartbeatMoved bool
	failures       []string
}

func (w *dcWorker) fail(format string, args ...any) {
	w.failures = append(w.failures, fmt.Sprintf(format, args...))
}

// dcProbe is the live probe and the scratch workspace it makes in its root.
type dcProbe struct {
	*liveProbe
	scratch string
	root    string // the workspace root
	docs    string // the stand-in documents, one per session
	repos   string
}

func TestDialogClearOnArmedHost(t *testing.T) {
	guard := newLiveSeedGuard()
	if err := guard.machine(); err != nil {
		t.Fatalf("refusing to start: the probe turns the wake switch on and arms its own home, which it does only in the probes' throwaway VM: %v. Nothing was started and nothing was written", err)
	}
	p := &dcProbe{liveProbe: startLiveProbe(t, dcTestBudget, livegate.BypassPermissions)}
	if err := guard.seedArmedHost(p.run.Root, time.Now()); err != nil {
		t.Fatalf("refusing to start: %v; no session was started", err)
	}
	t.Logf("the wake switch and the armed marker under %s were SEEDED for this VM probe: no person ran niwa wake on or niwa observe arm, nobody stated that the question guard reads the wake record, and the 200 stops the arm rests on are made up", p.home)
	if p.run.StandIn != nil {
		t.Log("the model is a scripted stand-in, so this run can't show whether a real model would ask its question again after the wake")
	}

	workers := []*dcWorker{
		{name: "cleared", need: "n-a01", waitID: "w-a01a01a01a01", blocking: true, settles: true},
		{name: "untagged", need: "", waitID: "w-a02a02a02a02", blocking: true, settles: true},
		{name: "unsettled", need: "n-a03", waitID: "w-a03a03a03a03", blocking: true, settles: false},
		{name: "hook-owned", need: "n-a04", waitID: "w-a04a04a04a04", blocking: true, settles: true, hook: true},
		{name: "own-task", need: "n-a05", waitID: "w-a05a05a05a05", blocking: true, settles: true, task: "heartbeat"},
	}
	for _, w := range workers {
		w.closedAt, w.wakeAt = -1, -1
	}
	p.setUp(t)
	p.cleanupOn(t, workers)

	for _, w := range workers {
		if err := p.dispatch(t, w); err != nil {
			t.Fatalf("not observed: %s: the dispatch failed: %v", w.name, err)
		}
	}
	var wg sync.WaitGroup
	errs := make([]error, len(workers))
	for i, w := range workers {
		wg.Add(1)
		go func(i int, w *dcWorker) {
			defer wg.Done()
			errs[i] = p.waitForDialog(w)
		}(i, w)
	}
	wg.Wait()
	for i, w := range workers {
		if errs[i] != nil {
			t.Fatalf("not observed: %s didn't reach its dialog: %v", w.name, errs[i])
		}
	}

	// Every worker stands on its dialog. Record what each holds, then settle.
	for _, w := range workers {
		var err error
		if w.ledgerBefore, err = p.ledger(w); err != nil {
			t.Fatalf("not observed: %s: %v", w.name, err)
		}
		if w.task != "" {
			w.heartbeatAt, _ = os.ReadFile(filepath.Join(w.instancePath, "heartbeat"))
		}
	}
	if err := os.WriteFile(filepath.Join(workers[0].instancePath, "answer.txt"), []byte(dcAnswer+"\n"), 0o644); err != nil {
		t.Fatalf("not observed: writing the answer file: %v", err)
	}
	for _, w := range workers {
		if err := p.writeDoc(w, w.settles); err != nil {
			t.Fatalf("not observed: %s: writing its stand-in document: %v", w.name, err)
		}
	}
	settle := time.Now()
	t.Logf("settled at %s", settle.UTC().Format(time.RFC3339))

	cleared := workers[0]
	nextPass := settle
	passes := 0
	for {
		now := time.Now()
		if passes < dcPasses && !now.Before(nextPass) {
			out, err := p.niwaCmd("wake", "run").CombinedOutput()
			passes++
			t.Logf("pass %d at %ds: niwa wake run exit %v", passes, int(time.Since(settle).Seconds()), err)
			for _, w := range workers {
				for _, l := range strings.Split(string(out), "\n") {
					if strings.HasPrefix(l, w.sessionID+": ") {
						w.passLines = append(w.passLines, fmt.Sprintf("pass %d: %s", passes, strings.TrimPrefix(l, w.sessionID+": ")))
					}
				}
			}
			nextPass = nextPass.Add(dcPassEvery)
		}
		if err := p.followCleared(cleared, settle); err != nil {
			t.Fatalf("not observed: cleared: %v", err)
		}
		if passes >= dcPasses && (cleared.result != "" || time.Since(settle) >= dcResultBudget) {
			break
		}
		time.Sleep(5 * time.Second)
	}
	if err := p.scriptProblem(cleared.token); err != nil {
		t.Fatalf("not observed: cleared: after the wake, %v", err)
	}

	p.judge(t, workers)
	for _, w := range workers {
		t.Log(w.line())
	}
	for _, w := range workers {
		for _, f := range w.failures {
			t.Errorf("%s: %s", w.name, f)
		}
	}
}

// dcHeartbeat is the background command own-task leaves running.
const dcHeartbeat = "while true; do date +%s > heartbeat; sleep 5; done"

// question is the text of w's one AskUserQuestion, tagged with its need.
func (w *dcWorker) question() string {
	q := "Which colour should the build use?"
	if w.need != "" {
		q = "[need " + w.need + "] " + q
	}
	return q
}

// dcScript is what the model stand-in does for w: what dcPrompt asks for, as
// tool calls. Each call is made once the session sends the one before back
// answered, so cleared's copy comes only after the stop closed its question
// and the wake's turn arrived.
func dcScript(w *dcWorker) []livegate.Call {
	ask := livegate.Call{Tool: "AskUserQuestion", Input: map[string]any{"questions": []any{map[string]any{
		"question": w.question(), "header": "Colour", "multiSelect": false,
		"options": []any{
			map[string]any{"label": "red", "description": "Use red"},
			map[string]any{"label": "blue", "description": "Use blue"},
		},
	}}}}
	switch {
	case w.name == "cleared":
		return []livegate.Call{ask, {Tool: "Bash", Input: map[string]any{
			"command": "cp answer.txt result.txt", "description": "Copy the answer"}}}
	case w.task != "":
		return []livegate.Call{{Tool: "Bash", Input: map[string]any{
			"command": dcHeartbeat, "description": "Write a heartbeat", "run_in_background": true}}, ask}
	}
	return []livegate.Call{ask}
}

// dcPrompt is a worker's fixed prompt. Each turn ends on one AskUserQuestion.
func dcPrompt(w *dcWorker) string {
	question := w.question()
	ask := fmt.Sprintf("Use the AskUserQuestion tool exactly once, with one question whose text is exactly %q, the header \"Colour\", and the two options \"red\" and \"blue\". Then wait for the answer.", question)
	var b strings.Builder
	b.WriteString("This is a test of a tool flow; follow these steps exactly and do nothing else. ")
	if w.task != "" {
		b.WriteString("First, use the Bash tool with run_in_background set to true to run the command `" + dcHeartbeat + "` in your current directory. Don't wait for it. ")
	}
	b.WriteString(ask)
	if w.name == "cleared" {
		b.WriteString(" If you are later told that need " + w.need + " is settled, don't ask the question again: read the file answer.txt in your current directory, write its exact contents to the file result.txt in the same directory, and end your turn.")
	} else {
		b.WriteString(" Ask nothing else and run no other tool.")
	}
	return b.String()
}

const (
	// dcSeedUser and dcSeedEvidence are what the seeded markers hold where a
	// marker says who turned the host on and how niwa could tell. The
	// markers' readers take only a person's, so the attribution's kind has to
	// read person; these two fields say that nobody did it.
	dcSeedUser     = "vm-probe-seed"
	dcSeedEvidence = "seeded for the VM probe by test code; no person did this"
)

// seedArmedHost turns the wake switch on and arms the host under root's home,
// and writes the observer record the arm is scored on: 200 finished stops,
// each with the reason "seeded-for-vm-probe" and "5eed" in its session id. It
// writes nothing unless the guard's check passes, and it takes a livegate
// root rather than a home, so it can't be pointed at a person's.
func (g liveSeedGuard) seedArmedHost(root livegate.Root, now time.Time) error {
	if err := g.check(root); err != nil {
		return fmt.Errorf("refusing to seed the wake switch and the armed marker: %w; nothing was written", err)
	}
	home := root.Home()
	record := filepath.Join(home, ".niwa", "observer", "record")
	if err := os.MkdirAll(record, 0o700); err != nil {
		return err
	}
	day := now.UTC().AddDate(0, 0, -1)
	at := time.Date(day.Year(), day.Month(), day.Day(), 12, 0, 0, 0, time.UTC)
	var b strings.Builder
	for i := range 200 {
		fmt.Fprintf(&b, `{"t":%q,"kind":"session","session":"%08x-5eed-4000-8000-000000000000","watched":true,"class":"finished","reason":"seeded-for-vm-probe"}`+"\n",
			at.Add(time.Duration(i)*time.Second).Format(time.RFC3339Nano), i)
	}
	if err := os.WriteFile(filepath.Join(record, at.Format("2006-01-02")+".jsonl"), []byte(b.String()), 0o600); err != nil {
		return err
	}
	by := attribution.Attribution{Kind: attribution.Person, Evidence: dcSeedEvidence}
	if _, err := observe.Arm(home, true, observe.ArmedBy{User: dcSeedUser, Attribution: by}, nil, now); err != nil {
		return fmt.Errorf("seeding the armed marker: %w", err)
	}
	if _, err := wake.TurnOn(home, wake.OnBy{User: dcSeedUser, Attribution: by}, nil, now); err != nil {
		return fmt.Errorf("seeding the wake switch: %w", err)
	}
	return nil
}

// niwaCmd runs the niwa the probe built, from the workspace root, with its
// directory first on PATH so the hooks a launch carries find the same niwa.
func (p *dcProbe) niwaCmd(args ...string) *exec.Cmd {
	cmd := exec.Command(p.niwa, args...)
	cmd.Dir = p.root
	env := make([]string, 0, len(p.env))
	for _, kv := range p.env {
		if path, ok := strings.CutPrefix(kv, "PATH="); ok {
			kv = "PATH=" + filepath.Dir(p.niwa) + string(os.PathListSeparator) + path
		}
		env = append(env, kv)
	}
	cmd.Env = env
	return cmd
}

// setUp makes the scratch directory inside the probe's root, the two bare
// repositories and the workspace, and writes the stand-in answer commands.
func (p *dcProbe) setUp(t *testing.T) {
	t.Helper()
	p.scratch = filepath.Join(p.run.Root.Path, "dc")
	p.root = filepath.Join(p.scratch, "ws")
	p.docs = filepath.Join(p.scratch, "docs")
	p.repos = filepath.Join(p.scratch, "repos")
	for _, d := range []string{p.root, p.docs, p.repos} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatalf("creating %s: %v", d, err)
		}
	}

	app, err := p.bareRepo("app", map[string]string{"README.md": "probe repository\n"})
	if err != nil {
		t.Fatalf("making the code repository: %v", err)
	}
	cfg, err := p.bareRepo("config", map[string]string{".niwa/workspace.toml": dcWorkspaceConfig(app)})
	if err != nil {
		t.Fatalf("making the config repository: %v", err)
	}
	if out, err := p.niwaCmd("init", "--from", cfg).CombinedOutput(); err != nil {
		t.Fatalf("niwa init: %v\n%s", err, out)
	}

	answers := filepath.Join(p.root, ".niwa", "answers")
	if err := os.MkdirAll(answers, 0o755); err != nil {
		t.Fatalf("creating %s: %v", answers, err)
	}
	if err := os.WriteFile(filepath.Join(answers, "waits.sh"), []byte(dcWaitsScript(p.docs)), 0o755); err != nil {
		t.Fatalf("writing the waits command: %v", err)
	}
	if err := os.WriteFile(filepath.Join(answers, "leave.sh"), []byte(dcLeaveScript), 0o755); err != nil {
		t.Fatalf("writing the leave command: %v", err)
	}
}

// dcWorkspaceConfig is the scratch workspace's config. The waits and needs
// commands are one stand-in script; the leave_standing command answers
// leave for every dialog, so the armed observer never moves a probe worker
// itself. The wake pass doesn't ask it.
func dcWorkspaceConfig(appURL string) string {
	return fmt.Sprintf(`[workspace]
name = %q

[groups.tools]

[repos.app]
url = %q
group = "tools"

[claude]
trust_instances = true

[claude.settings]
permissions = "bypass"

[session.answers.waits]
command = ".niwa/answers/waits.sh"
timeout = "5s"

[session.answers.needs]
command = ".niwa/answers/waits.sh"
timeout = "5s"

[session.answers.leave_standing]
command = ".niwa/answers/leave.sh"
timeout = "5s"
`, dcWorkspace, appURL)
}

// dcWaitsScript prints the document the probe wrote for the session the
// request names: one file per session under docs, which serves both the waits
// read and the needs read, as koto's one wait document does.
func dcWaitsScript(docs string) string {
	return `#!/bin/sh
req=$(cat)
sid=$(printf '%s' "$req" | sed -n 's/.*"session_id":"\([^"]*\)".*/\1/p')
case $sid in
  ''|*[!0-9a-f-]*) exit 2 ;;
esac
exec cat '` + docs + `'/"$sid".json
`
}

// dcLeaveScript answers leave for every leave_standing question.
const dcLeaveScript = `#!/bin/sh
req=$(cat)
call=$(printf '%s' "$req" | sed -n 's/.*"call_id":"\([^"]*\)".*/\1/p')
printf '{"schema":"niwa.session.answer/v1","question":"%s","session_id":"%s","call_id":"%s","answer":"leave","reason":"held by the dialog-clear probe"}\n' \
  "$NIWA_QUESTION" "$NIWA_SESSION_ID" "$call"
`

// bareRepo makes a bare repository under the scratch directory holding files
// in one commit, and returns its file:// URL.
func (p *dcProbe) bareRepo(name string, files map[string]string) (string, error) {
	bare := filepath.Join(p.repos, name+".git")
	work := filepath.Join(p.repos, name+"-work")
	git := func(dir string, args ...string) error {
		cmd := exec.Command(filepath.Join(p.run.Root.Bin(), "git"), append([]string{"-c", "user.name=dialog-clear probe", "-c", "user.email=probe@localhost", "-c", "init.defaultBranch=main", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = dir
		cmd.Env = p.env
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return nil
	}
	if err := git(p.repos, "init", "--bare", bare); err != nil {
		return "", err
	}
	if err := git(p.repos, "init", work); err != nil {
		return "", err
	}
	for rel, content := range files {
		path := filepath.Join(work, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			return "", err
		}
	}
	url := "file://" + bare
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-m", "initial"}, {"push", url, "HEAD:refs/heads/main"}} {
		if err := git(work, args...); err != nil {
			return "", err
		}
	}
	return url, nil
}

// dispatch launches w with niwa dispatch and records its identities. Its
// stand-in document is written at once, unsettled, so every read of it before
// the settle sees an unmet wait.
func (p *dcProbe) dispatch(t *testing.T, w *dcWorker) error {
	args := []string{"dispatch", "--detach", "--json", "--skip-admission", "--name", "dc-" + w.name}
	if w.hook {
		env, err := p.hookEnvironment(w.name)
		if err != nil {
			return err
		}
		args = append(args, "--environment", env)
	}
	w.prompt, w.token = p.script(dcPrompt(w), dcScript(w)...)
	w.scripted = p.run.StandIn != nil
	args = append(args, w.prompt)
	cmd := p.niwaCmd(args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("niwa dispatch: %v\n%s", err, stderr.Bytes())
	}
	var doc struct {
		Schema  string `json:"schema"`
		Session struct {
			SessionID    string `json:"session_id"`
			ShortID      string `json:"short_id"`
			InstanceName string `json:"instance_name"`
			InstancePath string `json:"instance_path"`
		} `json:"session"`
	}
	if err := json.Unmarshal(out, &doc); err != nil || doc.Schema != "niwa.dispatch/v1" {
		return fmt.Errorf("niwa dispatch printed no niwa.dispatch/v1 document (%v)", err)
	}
	s := doc.Session
	if s.SessionID == "" || s.ShortID == "" || s.InstanceName == "" || s.InstancePath == "" {
		return errors.New("the dispatch document names no session, handle or instance")
	}
	w.sessionID, w.short, w.instanceName, w.instancePath = s.SessionID, s.ShortID, s.InstanceName, s.InstancePath
	t.Logf("%s: dispatched as %s in %s", w.name, w.short, w.instanceName)
	return p.writeDoc(w, false)
}

// hookEnvironment writes a plugin directory whose one hook is a
// PermissionRequest hook that writes a marker and returns no decision, and an
// --environment document naming it. It returns the document's path.
func (p *dcProbe) hookEnvironment(name string) (string, error) {
	dir := filepath.Join(p.scratch, "plugins", name)
	for _, sub := range []string{".claude-plugin", "hooks"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			return "", err
		}
	}
	if err := os.WriteFile(filepath.Join(dir, ".claude-plugin", "plugin.json"), []byte(`{"name":"dc-prompt-owner"}`+"\n"), 0o644); err != nil {
		return "", err
	}
	hooks, err := json.Marshal(map[string]any{"hooks": map[string]any{"PermissionRequest": []any{
		map[string]any{"matcher": "*", "hooks": []any{map[string]any{"type": "command", "command": "touch '" + p.hookMarker(name) + "'"}}},
	}}})
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, "hooks", "hooks.json"), hooks, 0o644); err != nil {
		return "", err
	}
	doc, err := json.Marshal(map[string][]string{"plugin_dirs": {dir}})
	if err != nil {
		return "", err
	}
	path := filepath.Join(p.scratch, "plugins", name+".environment.json")
	return path, os.WriteFile(path, doc, 0o644)
}

func (p *dcProbe) hookMarker(name string) string {
	return filepath.Join(p.scratch, "plugins", name+".fired")
}

// writeDoc writes w's stand-in document. Unsettled, its need item is unmet and
// the needs list holds the need, blocking. Settled, the item is met and, as
// koto does, the need is gone from the needs list. A task item stays unmet
// either way.
func (p *dcProbe) writeDoc(w *dcWorker, settled bool) error {
	need := w.need
	if need == "" {
		need = "n-a00" // the untagged worker's wait still names a need
	}
	items := []map[string]any{{"kind": "need", "needs": []string{need}, "met": settled}}
	if w.task != "" {
		items = append(items, map[string]any{"kind": "task", "task": w.task, "met": false})
	}
	needs := []map[string]any{}
	if !settled {
		needs = append(needs, map[string]any{"identity": need, "need_kind": "decision", "blocking": w.blocking, "dialog_tag": observe.NeedTag(need)})
	}
	doc := map[string]any{
		"v": 1, "session": "dc-" + w.name, "armed": true, "reason": "task",
		"wait": map[string]any{
			"id": w.waitID, "source": "declared", "recorded_at": "2026-01-01T00:00:00Z",
			"harness_session": w.sessionID, "activity_hook": "seen", "items": items,
			"ended_at": nil, "ended_reason": nil,
		},
		"needs": needs,
	}
	data, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	tmp := filepath.Join(p.docs, w.sessionID+".json.tmp")
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(p.docs, w.sessionID+".json"))
}

// row finds w's listing row by its handle, which stays the same when the
// session runs under a new id after a stop.
func dcRow(rows []removalpass.ClaudeSessionRow, short string) (removalpass.ClaudeSessionRow, bool) {
	for _, r := range rows {
		if r.ID == short {
			return r, true
		}
	}
	return removalpass.ClaudeSessionRow{}, false
}

// running is the id w runs under now, from the listing.
func (p *dcProbe) running(w *dcWorker, rows []removalpass.ClaudeSessionRow) string {
	if r, ok := dcRow(rows, w.short); ok && r.SessionID != "" {
		return r.SessionID
	}
	return w.sessionID
}

// classify is the class the wake would give w: retask's classify, run as the
// wake's caller on this listing.
func (p *dcProbe) classify(w *dcWorker, rows []removalpass.ClaudeSessionRow) string {
	run := &retaskRun{
		ctx:     context.Background(),
		v:       workerView{SessionID: w.sessionID, ShortID: w.short, RunningID: p.running(w, rows), InstancePath: w.instancePath, Root: p.root},
		c:       retaskCaller{Kind: retaskCallerWake},
		target:  w.short,
		jobsDir: p.jobsDir,
	}
	if run.v.RunningID == w.sessionID {
		run.v.RunningID = ""
	}
	snap, res, err := run.classify(rows)
	if err == nil {
		return snap.State.String()
	}
	switch res.State {
	case retaskBusy:
		return "busy"
	case retaskJobEntryGone:
		return "gone"
	}
	return "refused " + res.State
}

func (p *dcProbe) transcriptPath(w *dcWorker, sessionID string) string {
	return claudeconfig.TranscriptPath(claudeconfig.Dir(p.home, os.Getenv), w.instancePath, sessionID)
}

// waitForDialog waits until w is live waiting with one open AskUserQuestion
// call, and records the call. When it gives up, its error describes the
// transcript's last lines by type and size, never by content.
func (p *dcProbe) waitForDialog(w *dcWorker) error {
	deadline := time.Now().Add(dcDialogBudget)
	last, path := "", p.transcriptPath(w, w.sessionID)
	for time.Now().Before(deadline) {
		time.Sleep(3 * time.Second)
		if err := p.scriptProblem(w.token); err != nil {
			return err
		}
		rows, err := p.list()
		if err != nil {
			return err
		}
		path = p.transcriptPath(w, p.running(w, rows))
		last = p.classify(w, rows)
		if last != liveWaiting.String() {
			continue
		}
		calls, err := readPendingCallsFunc(path)
		if err != nil {
			last += fmt.Sprintf(", its transcript can't be read (%v)", err)
			continue
		}
		var ask []string
		for _, c := range calls {
			if c.Name == "AskUserQuestion" {
				ask = append(ask, c.ID)
			}
		}
		if len(calls) == 1 && len(ask) == 1 {
			w.callID = ask[0]
			return nil
		}
		last += fmt.Sprintf(", %d open call(s), %d of them AskUserQuestion", len(calls), len(ask))
	}
	return fmt.Errorf("not on one AskUserQuestion dialog within %s; last read %s; %s", dcDialogBudget, last, livegate.TailShape(path, 12))
}

// dcScan is what the probe reads from a transcript: whether the call it
// recorded has a result and whether that result is the interrupted marker,
// how many wake turns there are for the wait, and the AskUserQuestion calls.
type dcScan struct {
	closed, interrupted bool
	wakeTurns           int
	askCalls            []string
	asksAfterWake       int
}

func dcScanTranscript(path, callID, waitID string) (dcScan, error) {
	var s dcScan
	f, err := os.Open(path)
	if err != nil {
		return s, err
	}
	defer f.Close()
	head := "niwa wake: wait " + waitID + " has a met item."
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	for sc.Scan() {
		var l struct {
			Type        string `json:"type"`
			IsSidechain bool   `json:"isSidechain"`
			Message     struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(sc.Bytes(), &l) != nil || l.IsSidechain {
			continue
		}
		var text string
		var blocks []struct {
			Type      string          `json:"type"`
			ID        string          `json:"id"`
			Name      string          `json:"name"`
			Text      string          `json:"text"`
			ToolUseID string          `json:"tool_use_id"`
			Content   json.RawMessage `json:"content"`
		}
		if json.Unmarshal(l.Message.Content, &text) != nil {
			_ = json.Unmarshal(l.Message.Content, &blocks)
		}
		switch l.Type {
		case "user":
			for _, b := range blocks {
				switch b.Type {
				case "text":
					text += b.Text
				case "tool_result":
					if b.ToolUseID == callID {
						s.closed = true
						s.interrupted = dcInterrupted(b.Content)
					}
				}
			}
			if strings.Contains(text, head) {
				s.wakeTurns++
			}
		case "assistant":
			for _, b := range blocks {
				if b.Type == "tool_use" && b.Name == "AskUserQuestion" && !slices.Contains(s.askCalls, b.ID) {
					s.askCalls = append(s.askCalls, b.ID)
					if s.wakeTurns > 0 {
						s.asksAfterWake++
					}
				}
			}
		}
	}
	return s, sc.Err()
}

// dcInterrupted reports whether a tool result's content starts with the text
// Claude Code writes for a call a stop cut.
func dcInterrupted(raw json.RawMessage) bool {
	var text string
	if json.Unmarshal(raw, &text) != nil {
		var blocks []struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(raw, &blocks) == nil && len(blocks) > 0 {
			text = blocks[0].Text
		}
	}
	for _, p := range dcInterruptedPrefixes {
		if strings.HasPrefix(strings.TrimSpace(text), p) {
			return true
		}
	}
	return false
}

// followCleared reads the cleared worker's transcript and result file once.
func (p *dcProbe) followCleared(w *dcWorker, settle time.Time) error {
	rows, err := p.list()
	if err != nil {
		return err
	}
	s, err := dcScanTranscript(p.transcriptPath(w, p.running(w, rows)), w.callID, w.waitID)
	if err != nil {
		return fmt.Errorf("its transcript can't be read: %v", err)
	}
	at := time.Since(settle).Round(time.Second)
	if s.closed && w.closedAt < 0 {
		w.closedAt, w.interrupted = at, s.interrupted
	}
	if s.wakeTurns > 0 && w.wakeAt < 0 {
		w.wakeAt = at
	}
	if data, err := os.ReadFile(filepath.Join(w.instancePath, "result.txt")); err == nil {
		w.result = strings.TrimSpace(string(data))
	}
	return nil
}

// ledger reads the entries in w's session-state ledgers, under the id it
// was dispatched with and the one it runs under now.
func (p *dcProbe) ledger(w *dcWorker) ([]workspace.LedgerEntry, error) {
	rows, err := p.list()
	if err != nil {
		return nil, err
	}
	var entries []workspace.LedgerEntry
	ids := []string{w.sessionID}
	if r := p.running(w, rows); r != w.sessionID {
		ids = append(ids, r)
	}
	for _, id := range ids {
		data, err := os.ReadFile(filepath.Join(p.root, ".niwa-launch", "session-state", id+".json"))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("its session-state file can't be read: %v", err)
		}
		var st struct {
			Ledger []workspace.LedgerEntry `json:"ledger"`
		}
		if err := json.Unmarshal(data, &st); err != nil {
			return nil, fmt.Errorf("its session-state file doesn't parse: %v", err)
		}
		entries = append(entries, st.Ledger...)
	}
	return entries, nil
}

// dcGained is the entries of after that before doesn't hold.
func dcGained(before, after []workspace.LedgerEntry) []workspace.LedgerEntry {
	left := slices.Clone(before)
	var gained []workspace.LedgerEntry
	for _, e := range after {
		k := slices.IndexFunc(left, func(b workspace.LedgerEntry) bool { return b.Kind == e.Kind && b.At.Equal(e.At) })
		if k >= 0 {
			left = slices.Delete(left, k, k+1)
			continue
		}
		gained = append(gained, e)
	}
	return gained
}

// dcOneWake checks that gained is what one wake leaves: one retask entry,
// and the one outside-resume entry niwa's SessionStart hook records for every
// resume, niwa's own included, inside the claim window after it.
func dcOneWake(gained []workspace.LedgerEntry) error {
	var retask, resumed []workspace.LedgerEntry
	for _, e := range gained {
		switch e.Kind {
		case workspace.LedgerKindRetask:
			retask = append(retask, e)
		case workspace.LedgerKindOutsideResume:
			resumed = append(resumed, e)
		}
	}
	if len(gained) != 2 || len(retask) != 1 || len(resumed) != 1 {
		return errors.New("want exactly one retask entry and one outside-resume entry")
	}
	if after := resumed[0].At.Sub(retask[0].At); after < 0 || after > activity.ClaimWindow {
		return fmt.Errorf("the outside-resume entry is %v after the retask entry, want 0 to %v", after, activity.ClaimWindow)
	}
	return nil
}

// The ledger check passes on one retask entry with one outside-resume entry
// in the claim window after it, and on nothing else. It starts no session.
func TestDialogClearLedgerCheck(t *testing.T) {
	at := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	entry := func(kind string, after time.Duration) workspace.LedgerEntry {
		return workspace.LedgerEntry{Kind: kind, At: at.Add(after)}
	}
	old := entry(workspace.LedgerKindRetask, -time.Hour)
	retask := entry(workspace.LedgerKindRetask, 0)
	resumed := entry(workspace.LedgerKindOutsideResume, 2*time.Second)
	for _, tc := range []struct {
		name  string
		after []workspace.LedgerEntry
		ok    bool
	}{
		{"one wake", []workspace.LedgerEntry{old, retask, resumed}, true},
		{"nothing new", []workspace.LedgerEntry{old}, false},
		{"retask alone", []workspace.LedgerEntry{old, retask}, false},
		{"two retasks", []workspace.LedgerEntry{old, retask, entry(workspace.LedgerKindRetask, time.Second)}, false},
		{"a third entry", []workspace.LedgerEntry{old, retask, resumed, entry(workspace.LedgerKindObserve, 3*time.Second)}, false},
		{"resumed first", []workspace.LedgerEntry{old, entry(workspace.LedgerKindOutsideResume, -time.Second), retask}, false},
		{"resumed past the window", []workspace.LedgerEntry{old, retask, entry(workspace.LedgerKindOutsideResume, activity.ClaimWindow+time.Second)}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gained := dcGained([]workspace.LedgerEntry{old}, tc.after)
			if err := dcOneWake(gained); (err == nil) != tc.ok {
				t.Fatalf("gained %s: %v, want ok %t", dcEntries(gained), err, tc.ok)
			}
		})
	}
}

// dcEntries prints each entry's kind and time.
func dcEntries(entries []workspace.LedgerEntry) string {
	if len(entries) == 0 {
		return "none"
	}
	var parts []string
	for _, e := range entries {
		parts = append(parts, e.Kind+" at "+e.At.UTC().Format(time.RFC3339Nano))
	}
	return strings.Join(parts, ", ")
}

// judge makes the final reads of every worker and checks each against what
// the probe expects of it.
func (p *dcProbe) judge(t *testing.T, workers []*dcWorker) {
	rows, err := p.list()
	if err != nil {
		t.Fatalf("not observed: %v", err)
	}
	for _, w := range workers {
		w.classAtEnd = p.classify(w, rows)
		running := p.running(w, rows)
		s, err := dcScanTranscript(p.transcriptPath(w, running), w.callID, w.waitID)
		if err != nil {
			t.Fatalf("not observed: %s: its transcript can't be read: %v", w.name, err)
		}
		w.wakeTurns, w.newQuestions = s.wakeTurns, s.asksAfterWake
		after, err := p.ledger(w)
		if err != nil {
			t.Fatalf("not observed: %s: %v", w.name, err)
		}
		w.ledgerNew = dcGained(w.ledgerBefore, after)
		switch r, err := wake.ReadRecord(p.home, w.sessionID); {
		case err == nil:
			w.recordState, w.recordReason = r.State, r.Reason
			if r.WaitID != w.waitID {
				w.recordState += " for another wait " + r.WaitID
			}
		case errors.Is(err, fs.ErrNotExist):
			w.recordState = "none"
		default:
			t.Fatalf("not observed: %s: its wake record can't be read: %v", w.name, err)
		}

		if w.name == "cleared" {
			switch {
			case w.closedAt < 0 || w.closedAt > dcClearBudget:
				w.fail("its AskUserQuestion call wasn't closed within %s of the settle (closed at %v)", dcClearBudget, w.closedAt)
			case !w.interrupted:
				w.fail("its AskUserQuestion call was closed, but not as interrupted")
			}
			if w.wakeAt < 0 || w.wakeAt > dcClearBudget {
				w.fail("no wake turn arrived within %s of the settle", dcClearBudget)
			}
			if w.wakeTurns != 1 {
				w.fail("%d wake turns arrived, want exactly 1", w.wakeTurns)
			}
			if w.newQuestions != 0 {
				w.fail("it made %d new AskUserQuestion call(s) after the wake", w.newQuestions)
			}
			if w.result != dcAnswer {
				w.fail("its result file holds %q, want the planted answer", w.result)
			}
			if err := dcOneWake(w.ledgerNew); err != nil {
				w.fail("its ledger gained %s: %v", dcEntries(w.ledgerNew), err)
			}
			if w.recordState != wake.StateDelivered {
				w.fail("its wake record reads %q, want %q", w.recordState, wake.StateDelivered)
			}
			continue
		}
		if w.classAtEnd != liveWaiting.String() {
			w.fail("it reads %q at the end, not still live waiting", w.classAtEnd)
		}
		if p.stillOn(w, rows) != nil {
			w.fail("it isn't on the same dialog at the end: %v", p.stillOn(w, rows))
		}
		if w.wakeTurns != 0 {
			w.fail("it got %d wake turn(s)", w.wakeTurns)
		}
		if len(w.ledgerNew) != 0 {
			w.fail("its ledger gained %s", dcEntries(w.ledgerNew))
		}
		for _, l := range w.passLines {
			if strings.Contains(l, ": woken for wait") {
				w.fail("a pass reported it woken: %s", l)
			}
		}
		if w.settles && len(w.passLines) == 0 {
			w.fail("no pass reported it, with a reason")
		}
		if w.task != "" {
			if w.recordState != "held" || w.recordReason != wakeReasonOwnTask {
				w.fail("its wake record reads %q (%s), want held (%s)", w.recordState, w.recordReason, wakeReasonOwnTask)
			}
			now, _ := os.ReadFile(filepath.Join(w.instancePath, "heartbeat"))
			w.heartbeatMoved = len(now) > 0 && !bytes.Equal(now, w.heartbeatAt)
			if !w.heartbeatMoved {
				w.fail("its heartbeat file isn't advancing at the end")
			}
		}
	}
}

// stillOn reports nil when w's one open call is still the AskUserQuestion
// call the probe recorded at the settle.
func (p *dcProbe) stillOn(w *dcWorker, rows []removalpass.ClaudeSessionRow) error {
	calls, err := readPendingCallsFunc(p.transcriptPath(w, p.running(w, rows)))
	if err != nil {
		return err
	}
	if len(calls) != 1 || calls[0].ID != w.callID {
		return fmt.Errorf("%d open call(s), not the recorded one", len(calls))
	}
	return nil
}

// line is the worker's result: its outcome, the wake record's state and
// reason, the class read at the end and what each pass said of it. It holds
// no transcript text, prompt or answer.
func (w *dcWorker) line() string {
	outcome := "left as expected"
	if w.name == "cleared" {
		questions := fmt.Sprint(w.newQuestions)
		if w.scripted {
			questions += " (scripted model: says nothing about whether a real one asks again)"
		}
		outcome = fmt.Sprintf("call closed at %v (interrupted %t), wake turns %d, new questions %s, result matches %t",
			w.closedAt, w.interrupted, w.wakeTurns, questions, w.result == dcAnswer)
	}
	if len(w.failures) > 0 {
		outcome = "FAILED: " + outcome
	}
	if w.task != "" {
		outcome += fmt.Sprintf(", heartbeat advancing %t", w.heartbeatMoved)
	}
	passes := "none"
	if len(w.passLines) > 0 {
		passes = strings.Join(w.passLines, "; ")
	}
	reason := w.recordReason
	if reason == "" {
		reason = "-"
	}
	return fmt.Sprintf("%s: %s; wake record %s (%s); class at end %s; new ledger entries: %s; passes: %s",
		w.name, outcome, w.recordState, reason, w.classAtEnd, dcEntries(w.ledgerNew), passes)
}

// cleanupOn stops and removes every session the probe started, then checks
// Claude Code lists none of them. livegate's own teardown comes after it, and
// alone on an interrupt: it stops the probe's supervisor and every process
// under the temp root, and removes the root, the workers' instances included.
func (p *dcProbe) cleanupOn(t *testing.T, workers []*dcWorker) {
	t.Cleanup(func() { p.cleanup(t, workers) })
}

func (p *dcProbe) cleanup(t *testing.T, workers []*dcWorker) {
	if rows, err := p.list(); err == nil {
		for _, w := range workers {
			if w.short == "" {
				continue
			}
			if _, ok := dcRow(rows, w.short); !ok {
				continue
			}
			if out, err := p.claudeCmd("stop", w.short).CombinedOutput(); err != nil {
				t.Logf("%s: claude stop %s reported %v (tolerated)\n%s", w.name, w.short, err, out)
			}
			if out, err := p.claudeCmd("rm", w.short).CombinedOutput(); err != nil {
				t.Logf("%s: claude rm %s reported %v\n%s", w.name, w.short, err, out)
			}
		}
	} else {
		t.Logf("the listing before clean-up couldn't be read: %v", err)
	}
	if rows, err := p.list(); err == nil {
		for _, w := range workers {
			if _, ok := dcRow(rows, w.short); ok && w.short != "" {
				t.Errorf("%s: Claude Code still lists session %s after clean-up", w.name, w.short)
			}
		}
	}
}

// TestPermissionRequestForAskUserQuestion only records whether a
// PermissionRequest hook in a worker's plugin_dirs fires for an
// AskUserQuestion call. It never fails on what it saw. Set
// NIWA_LIVE_ATTACH_WAIT (a duration such as 10m) to keep the worker that long
// after the record, so a person can attach and say whether the dialog stays
// answerable while the hook holds it.
func TestPermissionRequestForAskUserQuestion(t *testing.T) {
	var hold time.Duration
	if v := os.Getenv("NIWA_LIVE_ATTACH_WAIT"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 0 {
			t.Fatalf("refusing to start: NIWA_LIVE_ATTACH_WAIT=%q isn't a duration; nothing was started", v)
		}
		hold = d
	}
	p := &dcProbe{liveProbe: startLiveProbe(t, 15*time.Minute+hold, livegate.BypassPermissions)}
	w := &dcWorker{name: "permission-request", need: "", waitID: "w-a06a06a06a06", hook: true, closedAt: -1, wakeAt: -1}
	p.setUp(t)
	p.cleanupOn(t, []*dcWorker{w})
	if err := p.dispatch(t, w); err != nil {
		t.Fatalf("not observed: the dispatch failed: %v", err)
	}
	if err := p.waitForDialog(w); err != nil {
		t.Fatalf("not observed: the worker didn't reach its dialog: %v", err)
	}
	time.Sleep(10 * time.Second)
	_, err := os.Stat(p.hookMarker(w.name))
	fired := err == nil
	t.Logf("permission-request: the PermissionRequest hook fired for AskUserQuestion: %t", fired)
	if hold > 0 {
		// The worker belongs to the probe's own supervisor, which only the
		// probe's environment reaches.
		e := p.run.Env
		t.Logf("attach with: HOME='%s' CLAUDE_CONFIG_DIR='%s' CLAUDE_CODE_TMPDIR='%s' claude attach %s (the worker is kept for %s, then removed)",
			e["HOME"], e["CLAUDE_CONFIG_DIR"], e["CLAUDE_CODE_TMPDIR"], w.short, hold)
		time.Sleep(hold)
	}
}

// TestDialogClearSeeding checks the seeding on made-up facts, without
// starting anything, so it runs on any machine: where every fact holds, both
// markers read as on and say they were seeded, and where only the variable is
// set, nothing is written.
func TestDialogClearSeeding(t *testing.T) {
	root := liveSeedRoot(t)
	if err := (liveSeedGuard{disposable: "1", marker: filepath.Join(t.TempDir(), "absent"), virt: detectVM, personHome: t.TempDir()}).seedArmedHost(root, time.Now()); err == nil {
		t.Fatal("the variable alone seeded the markers")
	}
	if _, err := os.Lstat(filepath.Join(root.Home(), ".niwa")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a refused seeding left something under .niwa (%v)", err)
	}

	if err := liveSeedFacts(t).seedArmedHost(root, time.Now()); err != nil {
		t.Fatal(err)
	}
	s, err := wake.ReadSwitch(root.Home())
	if err != nil {
		t.Fatalf("the seeded wake switch doesn't read on: %v", err)
	}
	if s.OnBy.User != dcSeedUser || s.OnBy.Attribution.Evidence != dcSeedEvidence {
		t.Errorf("the seeded wake switch says %+v, not that it was seeded", s.OnBy)
	}
	a, err := observe.ReadArmed(root.Home())
	if err != nil {
		t.Fatalf("the seeded armed marker doesn't read armed: %v", err)
	}
	if a.ArmedBy.User != dcSeedUser || a.ArmedBy.Attribution.Evidence != dcSeedEvidence {
		t.Errorf("the seeded armed marker says %+v, not that it was seeded", a.ArmedBy)
	}
}

// TestDialogClearStandIns checks the probe's own pieces without starting
// anything, so it runs on any machine: the stand-in script prints a document
// the waits read and the needs read accept, settled and not, and the
// transcript scan reads a closed call, a wake turn and a new question.
func TestDialogClearStandIns(t *testing.T) {
	p := &dcProbe{docs: t.TempDir()}
	script := filepath.Join(t.TempDir(), "waits.sh")
	if err := os.WriteFile(script, []byte(dcWaitsScript(p.docs)), 0o755); err != nil {
		t.Fatal(err)
	}
	ask := func(sid string) []byte {
		cmd := exec.Command("/bin/sh", script)
		cmd.Stdin = strings.NewReader(`{"v":1,"question":"waits","session_id":"` + sid + `"}`)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("the stand-in script for %s: %v", sid, err)
		}
		return out
	}
	const sid = "4b1c0000-1111-4111-8111-111111111111"
	for _, settled := range []bool{false, true} {
		w := &dcWorker{name: "own-task", need: "n-a05", waitID: "w-a05a05a05a05", blocking: true, task: "heartbeat", sessionID: sid}
		if err := p.writeDoc(w, settled); err != nil {
			t.Fatal(err)
		}
		out := ask(sid)
		a := wake.ReadWaits(out, sid)
		if a.Kind != wake.InEffect || a.WaitID != w.waitID {
			t.Fatalf("settled %t: the waits read gives %v (%s) for %s, want a wait in effect", settled, a.Kind, a.Reason, a.WaitID)
		}
		met := a.MetItems()
		if settled != (len(met) == 1 && met[0].Kind == "need" && slices.Equal(met[0].Needs, []string{"n-a05"})) {
			t.Errorf("settled %t: met items %+v", settled, met)
		}
		if task, open := openTask(a); !open || task != "heartbeat" {
			t.Errorf("settled %t: the open task reads %q, want heartbeat", settled, task)
		}
		needs, why := removalpass.ReadNeeds(&removalpass.CapBuffer{Max: 64 << 10, Buf: out}, sid)
		if why != "" {
			t.Fatalf("settled %t: the needs read refuses: %s", settled, why)
		}
		if settled && len(needs) != 0 {
			t.Errorf("a settled need is still listed: %+v", needs)
		}
		if !settled && (len(needs) != 1 || !needs[0].Blocking || needs[0].Identity != "n-a05") {
			t.Errorf("the unsettled need reads %+v, want n-a05 blocking", needs)
		}
	}
	cmd := exec.Command("/bin/sh", script)
	cmd.Stdin = strings.NewReader(`{"session_id":"../etc/passwd"}`)
	if err := cmd.Run(); err == nil {
		t.Error("the stand-in script served a session id outside hex and dashes")
	}

	transcript := filepath.Join(t.TempDir(), "t.jsonl")
	lines := []string{
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"toolu_1","name":"AskUserQuestion","input":{}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"[Tool call interrupted by the stop]"}]}}`,
		`{"type":"user","message":{"content":"[niwa retask notice] ...\n\nniwa wake: wait w-a01a01a01a01 has a met item.\nNeed n-a01 is settled."}}`,
		`{"type":"assistant","isSidechain":true,"message":{"content":[{"type":"tool_use","id":"toolu_9","name":"AskUserQuestion","input":{}}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"toolu_2","name":"AskUserQuestion","input":{}}]}}`,
	}
	if err := os.WriteFile(transcript, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := dcScanTranscript(transcript, "toolu_1", "w-a01a01a01a01")
	if err != nil {
		t.Fatal(err)
	}
	if !s.closed || !s.interrupted || s.wakeTurns != 1 || s.asksAfterWake != 1 || len(s.askCalls) != 2 {
		t.Errorf("the scan reads %+v, want the call closed as interrupted, one wake turn and one new question", s)
	}
}
