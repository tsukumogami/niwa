package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// twoStores stands in for a program that keeps a session's records in one of two
// stores and goes by its environment alone: the shared one with every setting of
// sharedStoreDecls, else the one on this disk, which holds nothing.
type twoStores struct {
	shared, local string
}

func newTwoStores(t *testing.T) twoStores {
	t.Helper()
	dir := t.TempDir()
	s := twoStores{shared: filepath.Join(dir, "shared"), local: filepath.Join(dir, "local")}
	for _, d := range []string{s.shared, s.local} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

// ask puts an open question in the shared store. The other one never hears of it.
func (s twoStores) ask(t *testing.T) {
	t.Helper()
	writeTestFile(t, filepath.Join(s.shared, "question"), "open\n")
}

func (s twoStores) closed() bool {
	_, err := os.Stat(filepath.Join(s.shared, "closed"))
	return err == nil
}

// tables are both removal commands over the two stores: the first keeps a session
// with an open question, the second closes the session's anchor, which is in the
// shared store.
func (s twoStores) tables() string {
	find := fmt.Sprintf(`store='%s'; if [ "$STORE_BACKEND $STORE_BUCKET $STORE_ENDPOINT" = "shared-kind made-up-bucket https://made-up.example" ]; then store='%s'; fi; `, s.local, s.shared)
	env := quotedList(storeEnvNames)
	return fmt.Sprintf("\n[session.before_remove]\ncommand = %q\nenv = %s\n\n[session.on_reap]\ncommand = %q\nenv = %s\n",
		find+`if [ -e "$store/question" ]; then echo "an open question"; exit 1; fi`, env,
		find+fmt.Sprintf(`if [ "$store" != '%s' ]; then echo "store_mismatch" >&2; exit 3; fi; touch "$store/closed"`, s.shared), env)
}

// madeUpSettings are the values no output may hold.
var madeUpSettings = []string{"made-up-bucket", "made-up.example", "shared-kind", "callers-kind", "callers-bucket", "callers.example"}

func assertNoSettingValue(t *testing.T, texts ...string) {
	t.Helper()
	for _, text := range texts {
		for _, v := range madeUpSettings {
			if strings.Contains(text, v) {
				t.Errorf("the setting %q reached niwa's output:\n%s", v, text)
			}
		}
	}
}

func unsetStore(t *testing.T) {
	t.Helper()
	for _, name := range append([]string{"STORE_REGION"}, storeEnvNames...) {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}
}

// niwa cleanup, started without the store's settings, asks the store the
// workspace gives its sessions: it removes a session nothing there keeps and
// closes its anchor, and keeps one with a question open there.
func TestCleanupAsksTheWorkspacesStoreFromABareStart(t *testing.T) {
	for _, question := range []bool{false, true} {
		t.Run(fmt.Sprintf("question=%v", question), func(t *testing.T) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			unsetStore(t)
			stores := newTwoStores(t)
			appendConfigText(t, f.root, sharedStoreDecls+stores.tables())
			if question {
				stores.ask(t)
			}

			out, errOut, err := f.run(t, "--json", tgtAlpha.sessionID)
			assertNoSettingValue(t, out, errOut)
			if question {
				assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupRemovalGate)
				assertCleanupKeptAll(t, f, tgtAlpha)
				if stores.closed() {
					t.Error("the anchor of a session that stays was closed")
				}
				return
			}
			if err != nil {
				t.Fatalf("cleanup failed: %v\n%s%s", err, out, errOut)
			}
			if _, err := os.Stat(f.inst); err == nil {
				t.Error("the instance is still there")
			}
			if !stores.closed() {
				t.Errorf("the anchor wasn't closed; niwa said:\n%s", errOut)
			}
		})
	}
}

// A session Claude Code continued under a new id gets no other treatment: the
// command hears both ids and asks the workspace's store, and it isn't started when
// niwa's environment names another one.
func TestCleanupOfAContinuedSessionAsksTheWorkspacesStore(t *testing.T) {
	for _, c := range []struct {
		name             string
		question, differ bool
	}{{name: "nothing keeps it"}, {name: "an open question", question: true}, {name: "another store in niwa's environment", differ: true}} {
		t.Run(c.name, func(t *testing.T) {
			f := newContinuedCleanup(t)
			unsetStore(t)
			if c.differ {
				t.Setenv("STORE_BACKEND", "callers-kind")
			}
			stores := newTwoStores(t)
			heard := filepath.Join(t.TempDir(), "heard")
			appendConfigText(t, f.root, sharedStoreDecls+
				strings.Replace(stores.tables(), `command = "`, `command = "echo $NIWA_SESSION_IDS > `+heard+`; `, 1))
			if c.question {
				stores.ask(t)
			}

			out, errOut, err := f.run(t, "--json", tgtAlpha.sessionID)
			assertNoSettingValue(t, out, errOut)
			ids, _ := os.ReadFile(heard)
			if want := tgtAlpha.sessionID + " " + cleanupRunningSID; !c.differ && strings.TrimSpace(string(ids)) != want {
				t.Errorf("the command heard %q, want %q", ids, want)
			}
			if !c.question && !c.differ {
				if err != nil {
					t.Fatalf("cleanup failed: %v\n%s%s", err, out, errOut)
				}
				f.assertGone(t)
				if !stores.closed() {
					t.Errorf("the anchor wasn't closed; niwa said:\n%s", errOut)
				}
				return
			}
			_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupRemovalGate)
			if got := doc.RemovalAnswer == clidoc.AnswerCouldNotCheck; got != c.differ {
				t.Errorf("removal answer = %q", doc.RemovalAnswer)
			}
			if c.differ && (len(ids) != 0 || !strings.Contains(doc.Detail, "STORE_BACKEND")) {
				t.Errorf("the command heard %q, and the reason is:\n%s", ids, doc.Detail)
			}
			f.assertKept(t)
			if stores.closed() {
				t.Error("the anchor of a session that stays was closed")
			}
		})
	}
}

// A pass a bare niwa runs keeps a stopped session whose work [session.over] calls
// over, when the workspace's store has a question open for it.
func TestPassKeepsAnOverSessionTheWorkspacesStoreNeeds(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	unsetStore(t)
	stores := newTwoStores(t)
	stores.ask(t)
	f.appendConfig(t, sharedStoreDecls+stores.tables())
	f.kept(t, f.run(t), "before_remove refused the reap on its mark")
	if stores.closed() {
		t.Error("the anchor of a session that stays was closed")
	}
	assertNoSettingValue(t, f.stderr.String())
}

// settingsRule are the cases of the rule that takes the settings from one side,
// each with what the command sees, "kind|bucket|endpoint|region", or why it isn't
// started.
func settingsRule() []settingsCase {
	const shared = "shared-kind|made-up-bucket|https://made-up.example|"
	same := map[string]string{"STORE_BACKEND": "shared-kind", "STORE_BUCKET": "made-up-bucket", "STORE_ENDPOINT": "https://made-up.example"}
	with := func(name, value string) map[string]string {
		m := map[string]string{}
		for n, v := range same {
			m[n] = v
		}
		m[name] = value
		return m
	}
	const all = "not set: STORE_BACKEND, STORE_BUCKET, STORE_ENDPOINT"
	cases := []settingsCase{
		{name: "1 the caller has none", config: sharedStoreDecls, sees: shared},
		{name: "1 the caller's are blank", config: sharedStoreDecls, caller: map[string]string{"STORE_BACKEND": "", "STORE_BUCKET": " "}, sees: shared},
		{name: "1 the workspace uses the store on this disk", config: "\n[claude.env.vars]\nSTORE_BACKEND = \"disk\"\n", sees: "disk|||"},
		{name: "2 the caller has the same", config: sharedStoreDecls, caller: same, sees: shared},
		{name: "2 and one more", config: sharedStoreDecls, caller: with("STORE_REGION", "nowhere"), sees: shared + "nowhere"},
		{name: "3 the caller has only one the configuration doesn't give", config: sharedStoreDecls, caller: map[string]string{"STORE_REGION": "nowhere"}, why: all},
		{name: "3 the caller has another store", config: sharedStoreDecls,
			caller: map[string]string{"STORE_BACKEND": "callers-kind", "STORE_BUCKET": "callers-bucket", "STORE_ENDPOINT": "https://callers.example"},
			why:    "another value: STORE_BACKEND, STORE_BUCKET, STORE_ENDPOINT"},
		{name: "4 the configuration gives none, the caller has some", caller: map[string]string{"STORE_BACKEND": "callers-kind", "STORE_REGION": "nowhere"}, sees: "callers-kind|||nowhere"},
		{name: "4 nobody has any", sees: "|||"},
		{name: "4 the configuration names them where no session gets them", config: strings.Replace(sharedStoreDecls, "[claude.env.vars]", "[env.vars]", 1), sees: "|||"},
	}
	others := map[string]string{"STORE_BACKEND": "callers-kind", "STORE_BUCKET": "callers-bucket", "STORE_ENDPOINT": "https://callers.example"}
	for _, n := range storeEnvNames {
		var rest []string
		for _, o := range storeEnvNames {
			if o != n {
				rest = append(rest, o)
			}
		}
		cases = append(cases,
			settingsCase{name: "3 the caller's " + n + " differs", config: sharedStoreDecls, caller: with(n, others[n]), why: "another value: " + n},
			settingsCase{name: "3 the caller lacks " + n, config: sharedStoreDecls, caller: with(n, ""), why: "not set: " + n},
			settingsCase{name: "3 the caller has only " + n, config: sharedStoreDecls, caller: map[string]string{n: same[n]}, why: "not set: " + strings.Join(rest, ", ")},
			settingsCase{name: "3 the caller has only another " + n, config: sharedStoreDecls, caller: map[string]string{n: others[n]},
				why: "not set: " + strings.Join(rest, ", ") + "; another value: " + n},
		)
	}
	return cases
}

type settingsCase struct {
	name, config string
	caller       map[string]string
	sees, why    string
}

// apply makes the workspace and niwa's environment c's, and returns the lines of
// a removal command's table and the file the command writes what it sees to.
func (c settingsCase) apply(t *testing.T, root string) (body, log string) {
	t.Helper()
	unsetStore(t)
	for n, v := range c.caller {
		t.Setenv(n, v)
	}
	appendConfigText(t, root, c.config)
	log = filepath.Join(t.TempDir(), "sees")
	return fmt.Sprintf("command = %q\nenv = %s",
		fmt.Sprintf(`echo "$STORE_BACKEND|$STORE_BUCKET|$STORE_ENDPOINT|$STORE_REGION" > '%s'`, log),
		quotedList(append([]string{"STORE_REGION"}, storeEnvNames...))), log
}

// check compares what the command saw, and what niwa said about it, with c.
func (c settingsCase) check(t *testing.T, log, said string) {
	t.Helper()
	assertNoSettingValue(t, said)
	if c.why != "" {
		assertNotStarted(t, log)
		if !strings.Contains(said, "("+c.why+")") {
			t.Errorf("niwa doesn't say %q:\n%s", c.why, said)
		}
		return
	}
	if got := strings.TrimSpace(readCleanupLog(t, log)); got != c.sees {
		t.Errorf("the command sees %q, want %q", got, c.sees)
	}
}

func TestBeforeRemoveTakesItsSettingsFromOneSide(t *testing.T) {
	for _, c := range settingsRule() {
		t.Run(c.name, func(t *testing.T) {
			root := optionalWorkspace(t, "")
			body, log := c.apply(t, root)
			appendBeforeRemoveConfig(t, root, body)
			allowed, reason, out := askGate(t, root)
			c.check(t, log, reason+"\n"+out)
			if allowed != (c.why == "") {
				t.Errorf("allowed = %v (%s)", allowed, reason)
			}
		})
	}
}

func TestOnReapTakesItsSettingsFromOneSide(t *testing.T) {
	for _, c := range settingsRule() {
		t.Run(c.name, func(t *testing.T) {
			root := optionalWorkspace(t, "")
			body, log := c.apply(t, root)
			appendOnReapConfig(t, root, body)
			var buf bytes.Buffer
			outcome := removalpass.NewOnReapStep(root, &buf).Run(removalpass.RemovedSession{
				SessionID: reapDeadSessionID, ReapKey: reapDeadSessionID, InstancePath: root, Mapped: true,
			})
			c.check(t, log, buf.String())
			want := removalpass.OnReapSucceeded
			if c.why != "" {
				want = removalpass.OnReapNotStarted
			}
			if outcome != want {
				t.Errorf("outcome = %v, want %v", outcome, want)
			}
		})
	}
}

// PATH and HOME are niwa's own to set. Listed, and given by the configuration,
// they neither reach the command from there nor keep it from starting.
func TestRemovalCommandsKeepTheirOwnPathAndHome(t *testing.T) {
	prepare := func(t *testing.T) (root, body, log string) {
		root = optionalWorkspace(t, "")
		unsetStore(t)
		appendConfigText(t, root, sharedStoreDecls+"PATH = \"/made-up/bin\"\nHOME = \"/made-up/home\"\n")
		log = filepath.Join(t.TempDir(), "sees")
		return root, fmt.Sprintf("command = %q\nenv = %s",
			fmt.Sprintf(`echo "$STORE_BACKEND|$HOME|$PATH" > '%s'`, log), quotedList([]string{"PATH", "HOME", "STORE_BACKEND"})), log
	}
	check := func(t *testing.T, log string) {
		t.Helper()
		got := strings.TrimSpace(readCleanupLog(t, log))
		if !strings.HasPrefix(got, "shared-kind|"+os.Getenv("HOME")+"|") || strings.Contains(got, "/made-up/") {
			t.Errorf("the command sees %q, want the store's kind with niwa's own HOME and PATH", got)
		}
	}
	t.Run("before_remove", func(t *testing.T) {
		root, body, log := prepare(t)
		appendBeforeRemoveConfig(t, root, body)
		if allowed, reason, _ := askGate(t, root); !allowed {
			t.Fatalf("the command didn't run: %s", reason)
		}
		check(t, log)
	})
	t.Run("on_reap", func(t *testing.T) {
		root, body, log := prepare(t)
		appendOnReapConfig(t, root, body)
		var buf bytes.Buffer
		if got := removalpass.NewOnReapStep(root, &buf).Run(removedFrom(root, true)); got != removalpass.OnReapSucceeded {
			t.Fatalf("outcome = %v, want %v\n%s", got, removalpass.OnReapSucceeded, buf.String())
		}
		check(t, log)
	})
}

// An on-reap command its settings keep from starting hasn't failed: the record
// stays with its count as it was, and a later reap whose settings are whole runs
// the command and drops the record.
func TestReapKeepsTheRecordOfACommandWithoutItsSettings(t *testing.T) {
	root := optionalWorkspace(t, "")
	stubDestroyRemoving(t)
	stderr := captureReapStderr(t)
	unsetStore(t)
	t.Setenv("STORE_BUCKET", "callers-bucket")
	command, closed := closeAnchorCommand(t)
	appendConfigText(t, root, sharedStoreDecls)
	appendOnReapConfig(t, root, fmt.Sprintf("command = %q\nenv = %s", command, quotedList(storeEnvNames)))
	mapEphemeral(t, root, reapDeadSessionID, makeReapInstance(t, root, "test-ws-dead"), true)
	jobsDir := emptyJobsRoot(t)

	for range 2 {
		stderr.Reset()
		if _, err := reapWorkspace(root, jobsDir, time.Now()); err != nil {
			t.Fatal(err)
		}
		w := onReapWarnings(stderr.String())
		if len(w) != 1 || !strings.Contains(w[0], "the command was not started: ") || !strings.HasSuffix(w[0], "; a later reap runs it") {
			t.Errorf("warnings = %q", w)
		}
		assertNoSettingValue(t, stderr.String())
		m, err := workspace.ReadSessionMapping(root, reapDeadSessionID)
		if err != nil {
			t.Fatalf("the record is gone: %v", err)
		}
		if m.OnReapFailures != 0 {
			t.Errorf("failure count = %d, want 0", m.OnReapFailures)
		}
	}

	unsetStore(t)
	if _, err := reapWorkspace(root, jobsDir, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(closed); err != nil {
		t.Errorf("the anchor wasn't closed: %v\n%s", err, stderr.String())
	}
	if _, err := workspace.ReadSessionMapping(root, reapDeadSessionID); err == nil {
		t.Error("the record is still there")
	}
}

// What niwa ran into is said once, also when the secrets met the same thing.
func TestOnReapSaysWhatKeptItsSettingsAway(t *testing.T) {
	root := optionalWorkspace(t, "")
	unsetStore(t)
	useTwoVaults(t, "[global.claude.env.vars]\nSTORE_BUCKET = made-up-bucket\n")
	log := filepath.Join(t.TempDir(), "ran")
	appendConfigText(t, root, "\n[vault.providers.team]\nkind = \"hooktwo\"\nproject = \"team\"\n\n[env.secrets]\nTEAM_KEY = \"vault://team/key\"\n"+sharedStoreDecls)
	appendOnReapConfig(t, root, fmt.Sprintf("command = %q\nenv = %s\nsecrets = [\"TEAM_KEY\"]", "touch '"+log+"'", quotedList(storeEnvNames)))
	var buf bytes.Buffer
	outcome := removalpass.NewOnReapStep(root, &buf).Run(removalpass.RemovedSession{
		SessionID: reapDeadSessionID, ReapKey: reapDeadSessionID, InstancePath: root, Mapped: true,
	})
	if outcome != removalpass.OnReapNotStarted {
		t.Errorf("outcome = %v, want %v", outcome, removalpass.OnReapNotStarted)
	}
	assertNotStarted(t, log)
	if n := strings.Count(buf.String(), "the personal config could not be parsed (line 2)"); n != 1 {
		t.Errorf("niwa says %d times what it ran into, want once:\n%s", n, buf.String())
	}
	if !strings.Contains(buf.String(), "STORE_BUCKET") {
		t.Errorf("the setting isn't named:\n%s", buf.String())
	}
	if strings.Contains(buf.String(), "the command runs without them") {
		t.Errorf("niwa says the command runs:\n%s", buf.String())
	}
	// The line that can't be parsed holds the bucket, so quoting it would fail here.
	assertNoSettingValue(t, buf.String())
}

// removedFrom is one removed session of root's workspace.
func removedFrom(root string, mapped bool) removalpass.RemovedSession {
	return removalpass.RemovedSession{SessionID: reapDeadSessionID, ReapKey: reapDeadSessionID, InstancePath: root, Mapped: mapped}
}

// The settings of the configuration and the listed secret reach a command
// together, and neither is printed when the command uses them unquoted.
func TestRemovalCommandsGetSettingsAndSecretsAndPrintNeither(t *testing.T) {
	const decls = "\n[vault.providers.team]\nkind = \"hooktwo\"\nproject = \"team\"\n\n[env.secrets]\nTEAM_KEY = \"vault://team/key\"\n" +
		"\n[claude.env.vars]\nSTORE_BACKEND = \"shared-kind \"\nSTORE_BUCKET = \"  made-up  \\t bucket\"\n"
	table := func(t *testing.T) (body, log string) {
		log = filepath.Join(t.TempDir(), "sees")
		return fmt.Sprintf("command = %q\nenv = %s\nsecrets = [\"TEAM_KEY\"]",
			fmt.Sprintf(`echo at $STORE_BACKEND $STORE_BUCKET $TEAM_KEY; echo at $STORE_BUCKET >&2; echo "${#STORE_BUCKET} ${#TEAM_KEY}" > '%s'; exit 1`, log),
			quotedList(storeEnvNames)), log
	}
	check := func(t *testing.T, log string, texts ...string) {
		t.Helper()
		if got, want := strings.TrimSpace(readCleanupLog(t, log)), fmt.Sprintf("19 %d", len(teamSecretValue)); got != want {
			t.Errorf("the command sees values of length %q, want %q", got, want)
		}
		assertNoTeamValue(t, texts...)
		for _, text := range texts {
			if strings.Contains(text, "made-up bucket") || strings.Contains(text, "shared-kind") {
				t.Errorf("a setting reached niwa's output:\n%s", text)
			}
		}
	}
	t.Run("before_remove", func(t *testing.T) {
		root := optionalWorkspace(t, "")
		unsetStore(t)
		useTwoVaults(t, "")
		body, log := table(t)
		appendConfigText(t, root, decls)
		appendBeforeRemoveConfig(t, root, body)
		_, reason, out := askGate(t, root)
		check(t, log, reason, out)
	})
	t.Run("on_reap", func(t *testing.T) {
		root := optionalWorkspace(t, "")
		unsetStore(t)
		useTwoVaults(t, "")
		body, log := table(t)
		appendConfigText(t, root, decls)
		appendOnReapConfig(t, root, body)
		var buf bytes.Buffer
		step := removalpass.NewOnReapStep(root, &buf)
		step.Run(removedFrom(root, true))
		check(t, log, buf.String(), step.LastWarning)
	})
}

// A configuration that changes between niwa's reading it and the lookup of the
// settings never gives a command the old kind of store with the new place, and
// one that goes away is reported as missing.
func TestRemovalCommandsDoNotMixOldAndNewSettings(t *testing.T) {
	const kind = "STORE_BACKEND = \"shared-kind\""
	for _, c := range []struct {
		name   string
		change func(t *testing.T, file string)
		why    string
	}{
		{"changed", func(t *testing.T, file string) {
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			writeTestFile(t, file, strings.Replace(string(data), kind, "STORE_BACKEND = \"callers-kind\"", 1))
			writeTestFile(t, filepath.Join(filepath.Dir(file), "store.env"), "STORE_BUCKET=callers-bucket\n")
		}, string(workspace.CauseSecretChanged)},
		{"gone", func(t *testing.T, file string) {
			if err := os.Remove(file); err != nil {
				t.Fatal(err)
			}
		}, "workspace.toml"},
	} {
		prepare := func(t *testing.T) (root, body, log string) {
			root = optionalWorkspace(t, "")
			unsetStore(t)
			appendConfigText(t, root, "\n[env]\nfiles = [\"store.env\"]\n\n[claude.env]\npromote = [\"STORE_BUCKET\"]\n\n[claude.env.vars]\n"+kind+"\n")
			writeTestFile(t, filepath.Join(filepath.Dir(sessionlist.WorkspaceConfigPath(root)), "store.env"), "STORE_BUCKET=made-up-bucket\n")
			log = filepath.Join(t.TempDir(), "ran")
			return root, fmt.Sprintf("command = %q\nenv = %s", "touch '"+log+"'", quotedList(storeEnvNames)), log
		}
		t.Run("before_remove "+c.name, func(t *testing.T) {
			root, body, log := prepare(t)
			appendBeforeRemoveConfig(t, root, body)
			var buf bytes.Buffer
			gate := removalpass.NewRemovalGate(root, "reap", &buf)
			if !gate.Active() {
				t.Fatal("no command is declared")
			}
			c.change(t, sessionlist.WorkspaceConfigPath(root))
			for range 2 {
				allowed, reason := gate.Check(filepath.Join(root, "test-ws-1"), nil)
				if allowed || !strings.Contains(reason, c.why) {
					t.Errorf("allowed = %v (%s), want it kept for %q", allowed, reason, c.why)
				}
				assertNoSettingValue(t, reason, buf.String())
			}
			assertNotStarted(t, log)
		})
		t.Run("on_reap "+c.name, func(t *testing.T) {
			root, body, log := prepare(t)
			appendOnReapConfig(t, root, body)
			var buf bytes.Buffer
			step := removalpass.NewOnReapStep(root, &buf)
			if !step.Declared() {
				t.Fatal("no command is declared")
			}
			c.change(t, sessionlist.WorkspaceConfigPath(root))
			if got := step.Run(removedFrom(root, true)); got != removalpass.OnReapNotStarted {
				t.Errorf("outcome = %v, want %v", got, removalpass.OnReapNotStarted)
			}
			if !strings.Contains(buf.String(), c.why) {
				t.Errorf("niwa doesn't say %q:\n%s", c.why, buf.String())
			}
			assertNoSettingValue(t, buf.String())
			assertNotStarted(t, log)
		})
	}
}

// niwa promises a later run only where a record is left for one.
func TestOnReapPromisesALaterRunOnlyWithARecord(t *testing.T) {
	for _, c := range []struct {
		name             string
		mapped, rootGoes bool
		ends             string
	}{
		{"a record stays", true, false, "; a later reap runs it"},
		{"the record may be gone", false, false, "; a later reap runs it if the session's record is still there"},
		{"the workspace goes", true, true, "nothing runs the command"},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := optionalWorkspace(t, "")
			unsetStore(t)
			t.Setenv("STORE_BUCKET", "callers-bucket")
			appendConfigText(t, root, sharedStoreDecls)
			appendOnReapConfig(t, root, fmt.Sprintf("command = \"true\"\nenv = %s", quotedList(storeEnvNames)))
			var buf bytes.Buffer
			step := removalpass.NewOnReapStep(root, &buf)
			step.RootGoes = c.rootGoes
			step.Run(removedFrom(root, c.mapped))
			if !strings.HasSuffix(strings.TrimSpace(buf.String()), c.ends) {
				t.Errorf("the line doesn't end in %q:\n%s", c.ends, buf.String())
			}
		})
	}
}

// personalStore gives the settings in the personal config alone, the bucket as a
// reference to its vault.
const personalStore = `
[global.vault.provider]
kind = "hooktwo"
project = "%s"

[global.claude.env.vars]
STORE_BACKEND = "shared-kind"
STORE_BUCKET = "vault://bucket"
`

// Settings only the personal config gives reach the command, and a value from a
// vault stays out of niwa's output when the command prints it.
func TestRemovalCommandsGetTheSettingsOfThePersonalConfig(t *testing.T) {
	const printAll = `echo "at $STORE_BUCKET"; echo "at $STORE_BUCKET $STORE_BACKEND" >&2; echo "$STORE_BACKEND ${#STORE_BUCKET}" > '%s'; exit 1`
	want := fmt.Sprintf("shared-kind %d\n", len(teamSecretValue))
	t.Run("before_remove", func(t *testing.T) {
		root := optionalWorkspace(t, "")
		unsetStore(t)
		useTwoVaults(t, fmt.Sprintf(personalStore, "team"))
		log := filepath.Join(t.TempDir(), "sees")
		appendBeforeRemoveConfig(t, root, fmt.Sprintf("command = %q\nenv = %s", fmt.Sprintf(printAll, log), quotedList(storeEnvNames)))
		allowed, reason, out := askGate(t, root)
		if allowed {
			t.Error("the command refused and the removal was allowed")
		}
		if got := readCleanupLog(t, log); got != want {
			t.Errorf("the command sees %q, want %q\n%s", got, want, reason)
		}
		assertNoTeamValue(t, reason, out)
		assertNoSettingValue(t, reason, out)
	})
	t.Run("on_reap", func(t *testing.T) {
		root := optionalWorkspace(t, "")
		unsetStore(t)
		useTwoVaults(t, fmt.Sprintf(personalStore, "team"))
		log := filepath.Join(t.TempDir(), "sees")
		appendOnReapConfig(t, root, fmt.Sprintf("command = %q\nenv = %s", fmt.Sprintf(printAll, log), quotedList(storeEnvNames)))
		var buf bytes.Buffer
		step := removalpass.NewOnReapStep(root, &buf)
		if got := step.Run(removalpass.RemovedSession{SessionID: reapDeadSessionID, ReapKey: reapDeadSessionID, InstancePath: root}); got != removalpass.OnReapFailed {
			t.Errorf("outcome = %v, want a failed run", got)
		}
		if got := readCleanupLog(t, log); got != want {
			t.Errorf("the command sees %q, want %q\n%s", got, want, buf.String())
		}
		assertNoTeamValue(t, buf.String(), step.LastWarning)
		assertNoSettingValue(t, buf.String(), step.LastWarning)
	})
}

// A setting whose value can't be had keeps the session, whatever niwa's own
// environment has, and niwa cleanup says which and why without a value.
func TestCleanupKeepsWhenASettingCannotBeHad(t *testing.T) {
	const teamVault = "\n[vault.providers.team]\nkind = \"hooktwo\"\nproject = \"team\"\n"
	for _, c := range []struct {
		name, team, personal, why, warned string
	}{
		{"the vault refuses", sharedStoreDecls, fmt.Sprintf(personalStore, "mine"),
			"STORE_BUCKET (" + workspace.LayerPersonal + ": " + string(workspace.CauseSecretRefused) + ")", ""},
		{"the personal config can't be parsed", sharedStoreDecls, "[global.claude.env.vars]\nSTORE_BUCKET = made-up-bucket\n",
			"STORE_BACKEND, STORE_BUCKET, STORE_ENDPOINT (" + workspace.LayerPersonal + ": " + string(workspace.CauseSecretUnreadable) + ")",
			"the personal config could not be parsed (line 2)"},
	} {
		for _, caller := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, caller=%v", c.name, caller), func(t *testing.T) {
				f := newCleanupFixture(t)
				f.seed(t, tgtAlpha)
				useTwoVaults(t, c.personal)
				unsetStore(t)
				if caller {
					t.Setenv("STORE_BACKEND", "shared-kind")
					t.Setenv("STORE_BUCKET", "made-up-bucket")
					t.Setenv("STORE_ENDPOINT", "https://made-up.example")
				}
				appendConfigText(t, f.root, teamVault+c.team+newTwoStores(t).tables())

				out, errOut, err := f.run(t, "--json", tgtAlpha.sessionID)
				_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupRemovalGate)
				if doc.RemovalAnswer != clidoc.AnswerCouldNotCheck {
					t.Errorf("removal answer = %q, want %q", doc.RemovalAnswer, clidoc.AnswerCouldNotCheck)
				}
				if want := "whose value could not be had: " + c.why; !strings.Contains(doc.Detail, want) {
					t.Errorf("the reason lacks %q:\n%s", want, doc.Detail)
				}
				// With a personal config niwa can't read, clearing them changes nothing.
				if says := strings.Contains(doc.Detail, "to unset under [claude.env] in "); says != (c.warned == "") {
					t.Errorf("says how a machine does without them: %v\n%s", says, doc.Detail)
				}
				if !strings.Contains(errOut, c.warned) {
					t.Errorf("no line says %q:\n%s", c.warned, errOut)
				}
				assertCleanupKeptAll(t, f, tgtAlpha)
				assertNoTeamValue(t, out, errOut)
				assertNoSettingValue(t, out, errOut)
			})
		}
	}
}

// A personal config past one of niwa's limits on TOML isn't read, so it may give
// settings nobody has seen: the command isn't started, whatever niwa's own
// environment has, and the session stays.
func TestCleanupKeepsWithAPersonalConfigPastALimit(t *testing.T) {
	deep := "zz = " + strings.Repeat("[", 64) + strings.Repeat("]", 64) + "\n\n[global.claude.env.vars]\nSTORE_BUCKET = \"callers-bucket\"\n"
	for _, caller := range []bool{false, true} {
		t.Run(fmt.Sprintf("caller=%v", caller), func(t *testing.T) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			useTwoVaults(t, deep)
			unsetStore(t)
			if caller {
				t.Setenv("STORE_BACKEND", "shared-kind")
				t.Setenv("STORE_BUCKET", "made-up-bucket")
				t.Setenv("STORE_ENDPOINT", "https://made-up.example")
			}
			log := filepath.Join(t.TempDir(), "started")
			appendConfigText(t, f.root, sharedStoreDecls)
			appendBeforeRemoveConfig(t, f.root, fmt.Sprintf("command = %q\nenv = %s", "touch '"+log+"'", quotedList(storeEnvNames)))

			out, errOut, err := f.run(t, "--json", tgtAlpha.sessionID)
			_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupRemovalGate)
			if doc.RemovalAnswer != clidoc.AnswerCouldNotCheck {
				t.Errorf("removal answer = %q, want %q", doc.RemovalAnswer, clidoc.AnswerCouldNotCheck)
			}
			if want := workspace.GlobalConfigOverrideFile + " is nested too deeply: niwa reads TOML of at most 64 levels"; !strings.Contains(errOut, want) {
				t.Errorf("no line says %q:\n%s", want, errOut)
			}
			assertNotStarted(t, log)
			assertCleanupKeptAll(t, f, tgtAlpha)
			assertNoSettingValue(t, out, errOut)
		})
	}
}

// With the vault's sign-in expired the stored value is used and said to be, and
// with nothing stored the command isn't started.
func TestRemovalGateSettingsFromAVaultThatCannotBeAsked(t *testing.T) {
	const decls = "\n[vault.providers.team]\nkind = \"hookfailing\"\n\n[claude.env.vars]\nSTORE_BACKEND = \"shared-kind\"\nSTORE_BUCKET = \"vault://team/store-access\"\n"
	for _, stored := range []bool{true, false} {
		t.Run(fmt.Sprintf("stored=%v", stored), func(t *testing.T) {
			root := optionalWorkspace(t, "")
			unsetStore(t)
			useFailingVault(t, failingVault{err: loggedOut()}, time.Second)
			if stored {
				storeValues(t, 3*time.Hour, map[string]string{"store-access": storedAccessValue})
			}
			appendConfigText(t, root, decls)
			log := filepath.Join(t.TempDir(), "sees")
			appendBeforeRemoveConfig(t, root, fmt.Sprintf("command = %q\nenv = %s", fmt.Sprintf(`echo "at $STORE_BUCKET"; echo "${#STORE_BUCKET}" > '%s'`, log), quotedList(storeEnvNames)))
			allowed, reason, out := askGate(t, root)
			assertNoStoredValue(t, reason, out)
			assertNoSettingValue(t, reason, out)
			if !stored {
				assertNotStarted(t, log)
				if want := "STORE_BUCKET (" + workspace.LayerWorkspace + ": " + string(workspace.CauseSecretLoggedOut) + ")"; allowed || !strings.Contains(reason, want) {
					t.Errorf("allowed = %v, reason lacks %q:\n%s", allowed, want, reason)
				}
				return
			}
			if want := fmt.Sprintf("%d\n", len(storedAccessValue)); !allowed || readCleanupLog(t, log) != want {
				t.Errorf("allowed = %v (%s), the command sees a bucket of length %q, want %q", allowed, reason, readCleanupLog(t, log), want)
			}
			if !strings.Contains(out, "stored values that may be stale") {
				t.Errorf("niwa doesn't say the value may be stale:\n%s", out)
			}
		})
	}
}

// This machine's own tables have the last word, as they have for a session. One it
// clears for its sessions counts as not given.
func TestRemovalGateSettingsThisMachineClears(t *testing.T) {
	root := optionalWorkspace(t, "\n[claude.env]\nunset = [\"STORE_BACKEND\", \"STORE_ENDPOINT\"]\n\n[claude.env.vars]\nSTORE_BUCKET = \"elsewhere\"\n")
	body, log := settingsCase{config: sharedStoreDecls}.apply(t, root)
	appendBeforeRemoveConfig(t, root, body)
	if allowed, reason, _ := askGate(t, root); !allowed {
		t.Errorf("not allowed: %s", reason)
	}
	if got := strings.TrimSpace(readCleanupLog(t, log)); got != "|elsewhere||" {
		t.Errorf("the command sees %q", got)
	}
}

// When the workspace's .niwa is taken away after its config was loaded, its
// recorded choices are gone too. Then no other layer stands in for the ones it
// uses: the command isn't started.
func TestRemovalGateOfAWorkspaceThatWentAwayAfterTheLoad(t *testing.T) {
	const other = "[global.claude.env.vars]\nSTORE_BACKEND = \"callers-kind\"\n"
	setUp := func(t *testing.T) (*removalpass.RemovalGate, string, string) {
		root := optionalWorkspace(t, "")
		if err := workspace.SaveState(root, &workspace.InstanceState{SchemaVersion: workspace.SchemaVersion, InstanceName: "test-ws", Root: root, SkipGlobal: true}); err != nil {
			t.Fatal(err)
		}
		useTwoVaults(t, other)
		body, log := settingsCase{config: sharedStoreDecls}.apply(t, root)
		appendBeforeRemoveConfig(t, root, body)
		gate := removalpass.NewRemovalGate(root, "reap", &bytes.Buffer{})
		if !gate.Active() {
			t.Fatal("no removal command")
		}
		return gate, root, log
	}

	gate, root, log := setUp(t)
	if allowed, reason := gate.Check(filepath.Join(root, "test-ws-1"), nil); !allowed {
		t.Errorf("while it is there: not allowed: %s", reason)
	}
	if got := strings.TrimSpace(readCleanupLog(t, log)); got != "shared-kind|made-up-bucket|https://made-up.example|" {
		t.Errorf("while it is there, the command sees %q", got)
	}

	gate, root, log = setUp(t)
	if err := os.RemoveAll(filepath.Join(root, config.ConfigDir)); err != nil {
		t.Fatal(err)
	}
	allowed, reason := gate.Check(filepath.Join(root, "test-ws-1"), nil)
	if want := "workspace.toml is missing"; allowed || !strings.Contains(reason, want) {
		t.Errorf("allowed = %v, reason lacks %q:\n%s", allowed, want, reason)
	}
	assertNotStarted(t, log)
	assertNoSettingValue(t, reason)
}
