//go:build live

package cli

// modefallback_live_test.go checks that niwa copes when koto goes away. A
// workspace's mode command ([session.answers.mode]) may answer from koto, and
// answers own-record when koto isn't on its PATH, so niwa's own mode record
// decides with no error. The probe removes koto between two passes of the
// real session watcher and reads niwa's view before and after.
//
// What is real: niwa, its watcher, the Claude Code sessions, and the mode
// command. testdata/mode_answer/mode.sh is an unchanged copy of
// .niwa/answers/mode.sh in https://github.com/tsukumogami/dot-niwa, pinned by
// mfModeScriptSHA256. A change there doesn't show up here until the copy and
// the hash are updated.
//
// What isn't: the koto here is a STAND-IN, a small script the probe writes
// (mfStandInKoto), so nothing here tests koto itself. The model is livegate's
// scripted stand-in too (liveprobe_live_test.go).
//
// The stand-in koto lives in a directory inside the probe's own temp root,
// named by the mode table's path key, and it is the only koto the probe ever
// deletes. niwa gives the mode command the account's real HOME, and mode.sh
// looks for koto there first, so the probe refuses to start when a koto is
// installed in any other place mode.sh looks.
//
// The host stays unarmed: the watcher records what it would do and acts on
// nothing. Run it inside the probes' VM:
//
//	NIWA_LIVE_DISPOSABLE=1 go test -tags live -count=1 -timeout 40m \
//	  -run TestModeFallsBackWhenKotoIsRemoved -v ./internal/cli/

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/testutil/livegate"
)

const (
	// mfModeScript is the copy of the workspace's mode command, and
	// mfModeScriptSHA256 the hash of the original it was copied from.
	mfModeScript       = "testdata/mode_answer/mode.sh"
	mfModeScriptSHA256 = "15c88024a5a5c27c9b499a2edff591e1f95a10a32cf93fcf1cd5933e6c300495"
	// mfModeCommand is the command the scratch workspace's mode table names.
	mfModeCommand = "sh .niwa/answers/mode.sh"
	// mfPresentBudget is how long both sessions may take to reach their
	// dialog and be decided about with koto there, and mfRemovedBudget how
	// long the next pass may take once it is gone. A pass runs every 2m.
	mfPresentBudget = 10 * time.Minute
	mfRemovedBudget = 6 * time.Minute
	// mfTestBudget is the least go test -timeout the probe starts under.
	mfTestBudget = 25 * time.Minute
)

// mfStandInKoto stands in for koto. It answers `koto session mode get` with
// the opposite of the mode niwa's own record holds, which mode.sh passes as
// --caller-mode, as if a person had set it by hand in koto. So while it is
// there, a decision that follows it can't be mistaken for one that follows
// niwa's record. It holds only the fields mode.sh reads.
const mfStandInKoto = `#!/bin/sh
[ "$1 $2 $3" = "session mode get" ] || exit 2
shift 4
mode= at=
while [ $# -gt 1 ]; do
  case $1 in
    --caller-mode) mode=$2 ;;
    --caller-at) at=$2 ;;
  esac
  shift 2
done
case $mode in
  auto) interactive=true set=interactive ;;
  interactive) interactive=false set=auto ;;
  *) exit 2 ;;
esac
printf '{"interactive":%s,"because":"hand","record":{"mode":"%s","set_at":"%s"},"leases":[]}\n' "$interactive" "$set" "$at"
`

// mfSession is one dispatched session. mode is what niwa's own record says.
type mfSession struct {
	name, mode string

	sessionID, short, token string
}

// opposite is the mode the stand-in koto answers for the session.
func (s *mfSession) opposite() string {
	if s.mode == observe.ModeAuto {
		return observe.ModeInteractive
	}
	return observe.ModeAuto
}

// mfProbe is the live probe and the scratch workspace it makes in its root.
type mfProbe struct {
	*liveProbe
	root    string // the workspace root
	repos   string
	kotoDir string // holds the stand-in koto and nothing else
}

func TestModeFallsBackWhenKotoIsRemoved(t *testing.T) {
	if err := newLiveSeedGuard().machine(); err != nil {
		t.Fatalf("refusing to start: the probe runs only in the probes' throwaway VM: %v. Nothing was started and nothing was written", err)
	}
	elsewhere, err := mfKotoPath("")
	if err != nil {
		t.Fatalf("refusing to start: %v; nothing was started", err)
	}
	if bin := lookPathIn("koto", elsewhere); bin != "" {
		t.Fatalf("refusing to start: a koto is installed at %s, where the mode command would find it, and the probe removes only its own stand-in; nothing was started", bin)
	}
	p := &mfProbe{liveProbe: startLiveProbe(t, mfTestBudget, livegate.BypassPermissions)}
	if p.run.StandIn == nil {
		t.Fatal("refusing to start: the probe needs the scripted model; no session was started")
	}
	p.setUp(t)

	sessions := []*mfSession{
		{name: "auto", mode: observe.ModeAuto},
		{name: "interactive", mode: observe.ModeInteractive},
	}
	t.Cleanup(func() { p.cleanup(t, sessions) })
	for _, s := range sessions {
		if err := p.dispatch(s); err != nil {
			t.Fatalf("not observed: %s: the dispatch failed: %v", s.name, err)
		}
		t.Logf("%s: dispatched as %s", s.name, s.sessionID)
	}

	// With koto there, its answer decides.
	present := p.waitForDecisions(t, sessions, time.Time{}, mfPresentBudget)
	for _, s := range sessions {
		line := present[s.name][len(present[s.name])-1]
		t.Logf("koto present, %s: %s", s.name, line)
		for _, f := range mfJudgePresent(s, line) {
			t.Errorf("koto present: %s: %s", s.name, f)
		}
	}
	if t.Failed() {
		t.Fatal("the mode command didn't decide while koto was there, so removing it would show nothing")
	}

	// Remove it. Only a pass that began after this moment is judged: one
	// under way may have found koto and then failed to start it.
	if err := os.Remove(filepath.Join(p.kotoDir, "koto")); err != nil {
		t.Fatalf("removing the stand-in koto: %v", err)
	}
	everywhere, err := mfKotoPath(p.kotoDir)
	if err != nil {
		t.Fatal(err)
	}
	if bin := lookPathIn("koto", everywhere); bin != "" {
		t.Fatalf("not observed: a koto is still at %s after the removal", bin)
	}
	removed := time.Now()
	t.Logf("stand-in koto removed at %s", removed.UTC().Format(time.RFC3339Nano))

	after := p.waitForDecisions(t, sessions, removed, mfRemovedBudget)
	for _, s := range sessions {
		for _, line := range after[s.name] {
			t.Logf("koto removed, %s: %s", s.name, line)
			for _, f := range mfJudgeRemoved(s, line, removed) {
				t.Errorf("koto removed: %s: %s", s.name, f)
			}
		}
		facts, raw, err := p.facts(s)
		if err != nil {
			t.Errorf("koto removed: %s: %v", s.name, err)
			continue
		}
		t.Logf("koto removed, %s: niwa sessions --json mode: %s", s.name, raw)
		last := after[s.name][len(after[s.name])-1]
		for _, f := range mfJudgeFacts(s, facts, last.T) {
			t.Errorf("koto removed: %s: %s", s.name, f)
		}
	}
}

// mfKotoPath is every directory mode.sh looks for koto in, as a PATH: the two
// it adds under the HOME niwa gives it, which is the account's, then dir (when
// not empty) and niwa's default for an answering command.
func mfKotoPath(dir string) (string, error) {
	u, err := user.Current()
	if err != nil || u.HomeDir == "" {
		return "", fmt.Errorf("the account's home can't be read (%v)", err)
	}
	list := []string{filepath.Join(u.HomeDir, ".tsuku", "tools", "current"), filepath.Join(u.HomeDir, ".tsuku", "bin")}
	if dir != "" {
		list = append(list, dir)
	}
	return strings.Join(append(list, config.DefaultAnswerPath), ":"), nil
}

// mfLine is the part of a decision line the probe reads, as niwa observe log
// prints it.
type mfLine struct {
	T          time.Time `json:"t"`
	Kind       string    `json:"kind"`
	Session    string    `json:"session"`
	Class      string    `json:"class"`
	Decision   string    `json:"decision"`
	Reason     string    `json:"reason"`
	Question   string    `json:"question"`
	Command    string    `json:"command"`
	Detail     string    `json:"detail"`
	Answers    []string  `json:"answers"`
	Basis      string    `json:"basis"`
	ModeSource string    `json:"mode_source"`
}

func (l mfLine) String() string {
	data, err := json.Marshal(l)
	if err != nil {
		return err.Error()
	}
	return string(data)
}

// mfJudgePresent says what is wrong with s's decision line while the stand-in
// koto is there: its answer, the opposite of niwa's record, must decide.
func mfJudgePresent(s *mfSession, l mfLine) []string {
	var bad []string
	if l.Decision == string(observe.DecisionCantTell) {
		bad = append(bad, fmt.Sprintf("the decision is can't tell (%s: %s)", l.Reason, l.Detail))
	}
	if l.ModeSource != observe.ModeSourceWorkspace {
		bad = append(bad, fmt.Sprintf("mode_source is %q, want %q", l.ModeSource, observe.ModeSourceWorkspace))
	}
	if want := "mode=" + s.opposite(); !slices.Contains(l.Answers, want) {
		bad = append(bad, fmt.Sprintf("answers are %v, want %s among them", l.Answers, want))
	}
	if l.Basis != observe.ModeBasisHand {
		bad = append(bad, fmt.Sprintf("basis is %q, want %q", l.Basis, observe.ModeBasisHand))
	}
	// The command that decided names itself whichever way it answered.
	if l.Command != mfModeCommand || l.Question != observe.QuestionMode {
		bad = append(bad, fmt.Sprintf("the line names question %q and command %q, want the mode command", l.Question, l.Command))
	}
	return append(bad, mfJudgeMode(s.opposite(), l)...)
}

// mfJudgeRemoved says what is wrong with s's decision line once koto is gone:
// it must come from a pass that began after the removal, be no can't tell of
// any kind, and follow niwa's own record.
func mfJudgeRemoved(s *mfSession, l mfLine, removed time.Time) []string {
	var bad []string
	if !l.T.After(removed) {
		bad = append(bad, fmt.Sprintf("the pass ran at %s, not after the removal at %s", l.T, removed))
	}
	if l.Decision == string(observe.DecisionCantTell) {
		bad = append(bad, fmt.Sprintf("the decision is can't tell (%s: %s)", l.Reason, l.Detail))
	}
	if l.ModeSource != observe.ModeSourceNiwa {
		bad = append(bad, fmt.Sprintf("mode_source is %q, want %q", l.ModeSource, observe.ModeSourceNiwa))
	}
	if want := "mode=" + observe.ModeOwnRecord; !slices.Contains(l.Answers, want) {
		bad = append(bad, fmt.Sprintf("answers are %v, want %s among them", l.Answers, want))
	}
	if l.Command != mfModeCommand || l.Question != observe.QuestionMode {
		bad = append(bad, fmt.Sprintf("the line names question %q and command %q, want the mode command", l.Question, l.Command))
	}
	return append(bad, mfJudgeMode(s.mode, l)...)
}

// mfJudgeMode checks that the decision is the one mode leads to: an
// interactive session is left as interactive, and an auto one gets past that
// row, whatever row it then stops at.
func mfJudgeMode(mode string, l mfLine) []string {
	left := l.Decision == string(observe.DecisionLeave) && l.Reason == string(observe.WhyInteractive)
	if left != (mode == observe.ModeInteractive) {
		return []string{fmt.Sprintf("the decision is %s (%s), which isn't what mode %s leads to", l.Decision, l.Reason, mode)}
	}
	return nil
}

// mfFacts is the part of niwa sessions <session> --json the probe reads.
type mfFacts struct {
	Schema string `json:"schema"`
	Mode   struct {
		Value    string `json:"value"`
		Answered *struct {
			Answer string `json:"answer"`
			Source string `json:"source"`
			At     string `json:"at"`
			// A pointer, so a key that is there but empty isn't missed.
			CantTell *string `json:"cant_tell"`
			Detail   string  `json:"detail"`
		} `json:"answered"`
	} `json:"mode"`
}

// mfJudgeFacts says what is wrong with niwa's view of s once koto is gone.
// pass is the time of the decision line read before it; the view's time has
// whole seconds only.
func mfJudgeFacts(s *mfSession, f mfFacts, pass time.Time) []string {
	var bad []string
	if f.Mode.Value != s.mode {
		bad = append(bad, fmt.Sprintf("niwa's own record reads %q, want %q", f.Mode.Value, s.mode))
	}
	a := f.Mode.Answered
	if a == nil {
		return append(bad, "mode.answered is missing")
	}
	if a.Answer != observe.ModeOwnRecord {
		bad = append(bad, fmt.Sprintf("mode.answered.answer is %q, want %q", a.Answer, observe.ModeOwnRecord))
	}
	if a.CantTell != nil {
		bad = append(bad, fmt.Sprintf("mode.answered.cant_tell is %q (%s), want none", *a.CantTell, a.Detail))
	}
	if a.Source != mfModeCommand {
		bad = append(bad, fmt.Sprintf("mode.answered.source is %q, want %q", a.Source, mfModeCommand))
	}
	at, err := time.Parse(time.RFC3339, a.At)
	if err != nil || at.Before(pass.Truncate(time.Second)) {
		bad = append(bad, fmt.Sprintf("mode.answered.at is %q, older than the pass at %s", a.At, pass))
	}
	return bad
}

// niwaCmd runs the niwa the probe built, from the workspace root, with its
// directory first on PATH so the hooks a launch carries find the same niwa.
func (p *mfProbe) niwaCmd(args ...string) *exec.Cmd {
	cmd := exec.Command(p.niwa, args...)
	cmd.Dir = p.root
	for _, kv := range p.env {
		if path, ok := strings.CutPrefix(kv, "PATH="); ok {
			kv = "PATH=" + filepath.Dir(p.niwa) + string(os.PathListSeparator) + path
		}
		cmd.Env = append(cmd.Env, kv)
	}
	return cmd
}

// niwaOut runs niwa and returns its standard output, with standard error in
// the error when it fails.
func (p *mfProbe) niwaOut(args ...string) ([]byte, error) {
	cmd := p.niwaCmd(args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("niwa %s: %v\n%s", args[0], err, stderr.Bytes())
	}
	return out, nil
}

// setUp writes the stand-in koto and makes the scratch workspace, whose
// config repository carries the mode command at the path a real one does.
func (p *mfProbe) setUp(t *testing.T) {
	t.Helper()
	script := mfReadModeScript(t)
	scratch := filepath.Join(p.run.Root.Path, "mf")
	p.root, p.repos, p.kotoDir = filepath.Join(scratch, "ws"), filepath.Join(scratch, "repos"), filepath.Join(scratch, "koto-bin")
	for _, d := range []string{p.root, p.repos, p.kotoDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(p.kotoDir, "koto"), []byte(mfStandInKoto), 0o755); err != nil {
		t.Fatal(err)
	}
	app, err := p.bareRepo("app", map[string]string{"README.md": "probe repository\n"})
	if err != nil {
		t.Fatalf("making the code repository: %v", err)
	}
	cfg, err := p.bareRepo("config", map[string]string{
		".niwa/workspace.toml":  mfWorkspaceConfig(app, p.kotoDir),
		".niwa/answers/mode.sh": string(script),
	})
	if err != nil {
		t.Fatalf("making the config repository: %v", err)
	}
	if _, err := p.niwaOut("init", "--from", cfg); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(p.root, ".niwa", "answers", "mode.sh"))
	if err != nil || !bytes.Equal(got, script) {
		t.Fatalf("the workspace doesn't hold the mode command as it was copied (%v)", err)
	}
}

// mfReadModeScript reads the mode command's copy and checks its hash.
func mfReadModeScript(t *testing.T) []byte {
	t.Helper()
	script, err := os.ReadFile(mfModeScript)
	if err != nil {
		t.Fatal(err)
	}
	if sum := fmt.Sprintf("%x", sha256.Sum256(script)); sum != mfModeScriptSHA256 {
		t.Fatalf("%s has SHA-256 %s, not the original's %s", mfModeScript, sum, mfModeScriptSHA256)
	}
	return script
}

// mfWorkspaceConfig is the scratch workspace's config. Its mode table is the
// original's but for the env and secrets lists, which name koto's cloud store
// settings, and the added path, which holds the stand-in koto.
func mfWorkspaceConfig(appURL, kotoDir string) string {
	return fmt.Sprintf(`[workspace]
name = "mfprobe"

[groups.tools]

[repos.app]
url = %q
group = "tools"

[claude]
trust_instances = true

[claude.settings]
permissions = "bypass"

[session.answers.mode]
command = %q
timeout = "10s"
final_say = true
path = %q
`, appURL, mfModeCommand, kotoDir+":"+config.DefaultAnswerPath)
}

// bareRepo makes a bare repository holding files in one commit, and returns
// its file:// URL.
func (p *mfProbe) bareRepo(name string, files map[string]string) (string, error) {
	bare, work := filepath.Join(p.repos, name+".git"), filepath.Join(p.repos, name+"-work")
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
	for _, args := range [][]string{{"init", "--bare", bare}, {"init"}, {"add", "-A"}, {"commit", "-m", "initial"}, {"push", url, "HEAD:refs/heads/main"}} {
		cmd := exec.Command(filepath.Join(p.run.Root.Bin(), "git"), append([]string{"-c", "user.name=mode fallback probe", "-c", "user.email=probe@localhost", "-c", "init.defaultBranch=main", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir, cmd.Env = work, p.env
		if out, err := cmd.CombinedOutput(); err != nil {
			return "", fmt.Errorf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	return url, nil
}

// dispatch launches s with a script of one AskUserQuestion call, which leaves
// it standing on a question dialog.
func (p *mfProbe) dispatch(s *mfSession) error {
	prompt, token := p.script("This is a test of a tool flow. Use the AskUserQuestion tool exactly once, then wait for the answer.",
		livegate.Call{Tool: "AskUserQuestion", Input: map[string]any{"questions": []any{map[string]any{
			"question": "Which colour should the build use?", "header": "Colour", "multiSelect": false,
			"options": []any{
				map[string]any{"label": "red", "description": "Use red"},
				map[string]any{"label": "blue", "description": "Use blue"},
			},
		}}}})
	s.token = token
	args := []string{"dispatch", "--detach", "--json", "--skip-admission", "--name", "mf-" + s.name}
	if s.mode == observe.ModeInteractive {
		args = append(args, "--interactive")
	}
	out, err := p.niwaOut(append(args, prompt)...)
	if err != nil {
		return err
	}
	var doc struct {
		Schema  string `json:"schema"`
		Session struct {
			SessionID string `json:"session_id"`
			ShortID   string `json:"short_id"`
		} `json:"session"`
	}
	if err := json.Unmarshal(out, &doc); err != nil || doc.Schema != "niwa.dispatch/v1" {
		return fmt.Errorf("niwa dispatch printed no niwa.dispatch/v1 document (%v)", err)
	}
	s.sessionID, s.short = doc.Session.SessionID, doc.Session.ShortID
	if s.sessionID == "" || s.short == "" {
		return errors.New("the dispatch document names no session or handle")
	}
	return nil
}

// decisions reads the decision lines niwa observe log prints for s, from
// passes that began after the given time, oldest first.
func (p *mfProbe) decisions(s *mfSession, after time.Time) ([]mfLine, error) {
	out, err := p.niwaOut("observe", "log", "--session", s.sessionID)
	if err != nil {
		return nil, err
	}
	return mfDecisions(out, s.sessionID, after)
}

// mfDecisions picks session's decision lines later than after from log.
func mfDecisions(log []byte, session string, after time.Time) ([]mfLine, error) {
	var lines []mfLine
	for _, raw := range bytes.Split(log, []byte("\n")) {
		if len(bytes.TrimSpace(raw)) == 0 {
			continue
		}
		var l mfLine
		if err := json.Unmarshal(raw, &l); err != nil {
			return nil, fmt.Errorf("a line of niwa observe log doesn't parse: %v", err)
		}
		if l.Kind == "decision" && l.Session == session && l.T.After(after) {
			lines = append(lines, l)
		}
	}
	return lines, nil
}

// waitForDecisions waits until the watcher has decided about every session
// on its question dialog, in a pass that began after the given time, and
// returns each session's lines by name. Before the dialog is up a pass may
// write a line that decides nothing, so it waits for one on the dialog.
func (p *mfProbe) waitForDecisions(t *testing.T, sessions []*mfSession, after time.Time, budget time.Duration) map[string][]mfLine {
	t.Helper()
	deadline := time.Now().Add(budget)
	for {
		got, missing := map[string][]mfLine{}, []string{}
		for _, s := range sessions {
			if err := p.scriptProblem(s.token); err != nil {
				t.Fatalf("not observed: %s: %v", s.name, err)
			}
			lines, err := p.decisions(s, after)
			if err != nil {
				t.Fatalf("not observed: %s: %v", s.name, err)
			}
			got[s.name] = lines
			if n := len(lines); n == 0 || lines[n-1].Class != string(observe.ClassQuestionDialog) || lines[n-1].Reason == string(observe.WhyTranscriptUndecided) {
				missing = append(missing, fmt.Sprintf("%s: %v", s.name, lines))
			}
		}
		if len(missing) == 0 {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("not observed: no decision about a question dialog within %s for %s", budget, strings.Join(missing, "; "))
		}
		time.Sleep(5 * time.Second)
	}
}

// facts reads niwa sessions <session> --json, and returns its mode object as
// printed beside the parsed document.
func (p *mfProbe) facts(s *mfSession) (mfFacts, string, error) {
	var f mfFacts
	var raw struct {
		Mode json.RawMessage `json:"mode"`
	}
	out, err := p.niwaOut("sessions", s.sessionID, "--json")
	if err != nil {
		return f, "", err
	}
	if err := errors.Join(json.Unmarshal(out, &f), json.Unmarshal(out, &raw)); err != nil || f.Schema != "niwa.session.facts/v1" {
		return f, "", fmt.Errorf("niwa sessions printed no niwa.session.facts/v1 document (%v)", err)
	}
	var mode bytes.Buffer
	if err := json.Compact(&mode, raw.Mode); err != nil {
		return f, "", err
	}
	return f, mode.String(), nil
}

// cleanup stops the sessions and takes them off the listing. It doesn't run
// niwa destroy: the probe is neither a person at a terminal nor a dispatched
// session, so destroy refuses it, as it should. Nothing is left behind.
// livegate's own teardown comes after this one, stops every process under the
// temp root, the watcher among them, and removes the root, which holds the
// workspace, both instances and niwa's state. It fails the test when a process
// survives or the root can't be removed.
func (p *mfProbe) cleanup(t *testing.T, sessions []*mfSession) {
	for _, s := range sessions {
		if s.short == "" {
			continue
		}
		for _, verb := range []string{"stop", "rm"} {
			if out, err := p.claudeCmd(verb, s.short).CombinedOutput(); err != nil {
				t.Logf("%s: claude %s reported %v (tolerated)\n%s", s.name, verb, err, out)
			}
		}
	}
}

// TestModeFallbackScript runs the copied mode command against the stand-in
// koto and without it, and the probe's checks on lines of each kind. It starts
// no session and needs no VM: the script's HOME is a temp directory, so it
// never sees a koto installed on this machine under the account's home.
func TestModeFallbackScript(t *testing.T) {
	if lookPathIn("jq", config.DefaultAnswerPath) == "" {
		t.Skip("the mode command needs jq")
	}
	if bin := lookPathIn("koto", config.DefaultAnswerPath); bin != "" {
		t.Skipf("a koto is installed at %s", bin)
	}
	script := filepath.Join(t.TempDir(), "mode.sh")
	if err := os.WriteFile(script, mfReadModeScript(t), 0o644); err != nil {
		t.Fatal(err)
	}
	kotoDir, home := t.TempDir(), t.TempDir()
	koto := filepath.Join(kotoDir, "koto")
	if err := os.WriteFile(koto, []byte(mfStandInKoto), 0o755); err != nil {
		t.Fatal(err)
	}
	ask := func(mode string) map[string]string {
		t.Helper()
		cmd := exec.Command("/bin/sh", script)
		cmd.Env = []string{"HOME=" + home, "PATH=" + kotoDir + ":" + config.DefaultAnswerPath}
		cmd.Stdin = strings.NewReader(`{"session_id":"s1","dialog":{"call_id":"c1"},"record":{"mode":"` + mode +
			`","origin":"launch","set_by":"unknown","set_at":"2026-01-02T03:04:05Z","label":"dispatch"},"activity":null}`)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil || stderr.Len() > 0 {
			t.Fatalf("mode.sh for %s: %v, stderr %q", mode, err, stderr.String())
		}
		var a map[string]string
		if err := json.Unmarshal(out, &a); err != nil {
			t.Fatalf("mode.sh printed %s: %v", out, err)
		}
		return a
	}
	if a := ask("auto"); a["answer"] != "interactive" || a["basis"] != "hand" {
		t.Errorf("with koto, over auto: %v", a)
	}
	if a := ask("interactive"); a["answer"] != "auto" || a["basis"] != "hand" || a["since"] != "2026-01-02T03:04:05Z" {
		t.Errorf("with koto, over interactive: %v", a)
	}
	if err := os.Remove(koto); err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	for _, mode := range []string{"auto", "interactive"} {
		if a := ask(mode); a["answer"] != "own-record" || a["basis"] != "" || a["session_id"] != "s1" || a["call_id"] != "c1" {
			t.Errorf("without koto, over %s: %v", mode, a)
		}
	}
}

// TestModeFallbackConfig checks that the scratch workspace's config loads with
// the mode table the probe means: the command, final_say, and a PATH that
// starts with the stand-in's directory.
func TestModeFallbackConfig(t *testing.T) {
	res, err := config.Parse([]byte(mfWorkspaceConfig("file:///app.git", "/stand-in")))
	if err != nil {
		t.Fatal(err)
	}
	c := res.Config.Session.Answers.Mode
	if c.Command != mfModeCommand || !c.FinalSay || c.PathValue() != "/stand-in:"+config.DefaultAnswerPath {
		t.Errorf("the mode table reads %+v", c)
	}
}

// TestModeFallbackJudge checks that the probe's checks pass the lines they
// should and catch an old pass, a can't tell and a wrong source.
func TestModeFallbackJudge(t *testing.T) {
	removed := time.Date(2026, 1, 2, 3, 4, 5, 500, time.UTC)
	later := removed.Add(time.Minute)
	auto, inter := &mfSession{mode: "auto"}, &mfSession{mode: "interactive"}
	own := mfLine{T: later, Decision: "leave", Reason: "too-soon", Question: "mode", Command: mfModeCommand, Answers: []string{"mode=own-record"}, ModeSource: "niwa"}
	with := func(l mfLine, change func(*mfLine)) mfLine { change(&l); return l }
	left := with(own, func(l *mfLine) { l.Reason = "interactive" })
	for name, c := range map[string]struct {
		s    *mfSession
		l    mfLine
		good bool
	}{
		"auto":              {auto, own, true},
		"interactive":       {inter, left, true},
		"auto left":         {auto, left, false},
		"interactive moved": {inter, own, false},
		"an old pass":       {auto, with(own, func(l *mfLine) { l.T = removed }), false},
		"koto decided":      {auto, with(own, func(l *mfLine) { l.ModeSource = "workspace" }), false},
		"another answer":    {auto, with(own, func(l *mfLine) { l.Answers = []string{"mode=auto"} }), false},
		"can't tell":        {auto, with(own, func(l *mfLine) { l.Decision, l.Reason = "cant-tell", "answer-failed" }), false},
	} {
		if bad := mfJudgeRemoved(c.s, c.l, removed); (len(bad) == 0) != c.good {
			t.Errorf("%s: %v, want good %t", name, bad, c.good)
		}
	}

	koto := with(left, func(l *mfLine) { l.Answers, l.ModeSource, l.Basis = []string{"mode=interactive"}, "workspace", "hand" })
	if bad := mfJudgePresent(auto, koto); len(bad) != 0 {
		t.Errorf("koto's answer over auto: %v", bad)
	}
	if bad := mfJudgePresent(auto, own); len(bad) == 0 {
		t.Error("an own-record line passes as koto's answer")
	}

	for doc, good := range map[string]bool{
		`{"mode":{"value":"auto","answered":{"answer":"own-record","source":"sh .niwa/answers/mode.sh","at":"2026-01-02T03:05:05Z"}}}`:                             true,
		`{"mode":{"value":"auto","answered":{"answer":"own-record","source":"sh .niwa/answers/mode.sh","at":"2026-01-02T03:04:05Z"}}}`:                             false,
		`{"mode":{"value":"auto","answered":{"answer":"own-record","source":"sh .niwa/answers/mode.sh","at":"2026-01-02T03:05:05Z","cant_tell":"answer-failed"}}}`: false,
		`{"mode":{"value":"auto","answered":{"answer":"auto","source":"sh .niwa/answers/mode.sh","at":"2026-01-02T03:05:05Z"}}}`:                                   false,
		`{"mode":{"value":"auto"}}`: false,
	} {
		var f mfFacts
		if err := json.Unmarshal([]byte(doc), &f); err != nil {
			t.Fatal(err)
		}
		if bad := mfJudgeFacts(auto, f, later); (len(bad) == 0) != good {
			t.Errorf("%s: %v, want good %t", doc, bad, good)
		}
	}
}
