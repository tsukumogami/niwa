package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// withCallerDispatcher sets the dispatching session's koto dispatcher in the
// environment a dispatch runs in.
func withCallerDispatcher(t *testing.T) {
	t.Setenv(config.KotoDispatcherAnchorEnv, testDispatcher)
	t.Setenv(config.KotoDispatcherPrefixEnv, testDispatcherPrefix)
}

// TestDispatchCarriesKotoDispatcher: a dispatch launches its worker with the
// dispatching session's KOTO_DISPATCHER_ANCHOR and KOTO_DISPATCHER_PREFIX in
// the process environment and the settings env, and the launch record holds
// both, names and values.
func TestDispatchCarriesKotoDispatcher(t *testing.T) {
	got := runProfileFixtureDispatch(t, profileFixtureCase{name: "plain"}, withCallerDispatcher)
	for name, want := range map[string]string{
		config.KotoDispatcherAnchorEnv: testDispatcher,
		config.KotoDispatcherPrefixEnv: testDispatcherPrefix,
	} {
		if v, ok := envLookup(got.req.Env, name); !ok || v != want {
			t.Errorf("worker process %s = %q (set %v), want %q", name, v, ok, want)
		}
		if v, ok := settingsEnvValue(t, got.argv, name); !ok || v != want {
			t.Errorf("worker settings env %s = %q (set %v), want %q", name, v, ok, want)
		}
	}
	rec, err := workspace.ReadLaunchRecord(got.root, profileFixtureDispatchID)
	if err != nil {
		t.Fatalf("reading the launch record: %v", err)
	}
	if rec.Env[config.KotoDispatcherAnchorEnv] != testDispatcher || rec.Env[config.KotoDispatcherPrefixEnv] != testDispatcherPrefix {
		t.Errorf("launch record Env = %v, want the dispatcher's anchor and prefix", rec.Env)
	}
}

// TestDispatchRefusesOldKoto: on a machine whose koto predates the release
// that keeps the dispatcher, dispatch exits with an error naming both
// versions, and launches nothing, writes no launch record and leaves no
// instance behind.
func TestDispatchRefusesOldKoto(t *testing.T) {
	var root string
	got, reqs, err := tryProfileFixtureDispatch(t, profileFixtureCase{name: "plain"}, func(t *testing.T) {
		stubKoto(t, true, func([]string) ([]byte, int, error) {
			return []byte(`{"version":"0.47.0","commit":"x","built_at":"y"}`), 0, nil
		})
	})
	root = got.root
	if err == nil {
		t.Fatal("dispatch onto koto 0.47.0 succeeded")
	}
	if !strings.Contains(err.Error(), "0.47.0") || !strings.Contains(err.Error(), requiredKotoVersion) {
		t.Errorf("the refusal doesn't name the installed and required versions: %v", err)
	}
	if len(reqs) != 0 {
		t.Errorf("launches = %d, want none", len(reqs))
	}
	if recs, _ := workspace.ListLaunchRecords(root); len(recs) != 0 {
		t.Errorf("launch records left behind: %d", len(recs))
	}
	if insts, _ := workspace.EnumerateInstances(root); len(insts) != 0 {
		t.Errorf("instances left behind: %v", insts)
	}
}

// TestResumeRestoresRecordedKotoDispatcher: a resumed worker gets the
// dispatcher its launch record names, whatever the resuming shell exports,
// and a record written before dispatch set the prefix restores the anchor
// and passes no prefix.
func TestResumeRestoresRecordedKotoDispatcher(t *testing.T) {
	for _, c := range []struct {
		name       string
		recorded   map[string]string
		wantPrefix string
	}{
		{"with a prefix", map[string]string{config.KotoDispatcherAnchorEnv: testDispatcher, config.KotoDispatcherPrefixEnv: testDispatcherPrefix}, testDispatcherPrefix},
		{"pre-change record", map[string]string{config.KotoDispatcherAnchorEnv: testDispatcher}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newResumeFixture(t, "")
			rec := f.record()
			if rec.Env == nil {
				rec.Env = map[string]string{}
			}
			for k, v := range c.recorded {
				rec.Env[k] = v
			}
			f.writeRecord(t, rec)
			f.writeTranscript(t, resumeTestSessionID)
			t.Setenv(config.KotoDispatcherAnchorEnv, callerDispatcher)
			t.Setenv(config.KotoDispatcherPrefixEnv, callerPrefix)
			env, _ := launchedResumeEnv(t, f)
			if v, _ := envLookup(env, config.KotoDispatcherAnchorEnv); v != testDispatcher {
				t.Errorf("resumed %s = %q, want the recorded %q", config.KotoDispatcherAnchorEnv, v, testDispatcher)
			}
			v, ok := envLookup(env, config.KotoDispatcherPrefixEnv)
			switch {
			case c.wantPrefix == "" && ok:
				t.Errorf("resumed %s = %q, want none", config.KotoDispatcherPrefixEnv, v)
			case c.wantPrefix != "" && v != c.wantPrefix:
				t.Errorf("resumed %s = %q, want %q", config.KotoDispatcherPrefixEnv, v, c.wantPrefix)
			}
		})
	}
}

// TestRetaskWakeKeepsRecordedKotoDispatcher: a retask's wake runs with the
// dispatcher the launch record names, never the caller's, so a session the
// wake starts as a copy opens its anchor under the recorded dispatcher.
func TestRetaskWakeKeepsRecordedKotoDispatcher(t *testing.T) {
	rf := newRetaskFixture(t, func(_ *retaskFixture, s *retaskSetup) {
		s.Record.Env[config.KotoDispatcherAnchorEnv] = testDispatcher
		s.Record.Env[config.KotoDispatcherPrefixEnv] = testDispatcherPrefix
	})
	t.Setenv(config.KotoDispatcherAnchorEnv, callerDispatcher)
	t.Setenv(config.KotoDispatcherPrefixEnv, callerPrefix)
	wakeEnv := captureWakeEnv(t)
	if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
		t.Fatalf("retask: %v\nstderr:\n%s", err, stderr)
	}
	if v, _ := envLookup(*wakeEnv, config.KotoDispatcherAnchorEnv); v != testDispatcher {
		t.Errorf("wake %s = %q, want the recorded %q", config.KotoDispatcherAnchorEnv, v, testDispatcher)
	}
	if v, _ := envLookup(*wakeEnv, config.KotoDispatcherPrefixEnv); v != testDispatcherPrefix {
		t.Errorf("wake %s = %q, want the recorded %q", config.KotoDispatcherPrefixEnv, v, testDispatcherPrefix)
	}
}

// TestInstanceContextHookCorrectsKotoDispatcher: the instance-root
// SessionStart hook writes koto's correction for a session with a launch
// record, and still prints its context when koto can't be reached.
func TestInstanceContextHookCorrectsKotoDispatcher(t *testing.T) {
	// A resume runs the authority lookup too, which can read the agent's
	// session records; keep those under a home of the test's own.
	testCallerRecordsRoot(t)
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, workspace.StateDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, workspace.StateDir, workspace.WorkspaceConfigFile), []byte("[workspace]\nname = \"w\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	inst := filepath.Join(root, "w+-0123abcd")
	if err := os.MkdirAll(filepath.Join(inst, "public", "niwa", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := workspace.SaveState(inst, &workspace.InstanceState{SchemaVersion: workspace.SchemaVersion}); err != nil {
		t.Fatal(err)
	}
	if got, ok := resolveHookWorkspaceRoot(inst); !ok || got != root {
		t.Fatalf("instance %s resolves to workspace %q (%v), want %s", inst, got, ok, root)
	}
	if err := workspace.WriteLaunchRecord(root, workspace.LaunchRecord{DispatchID: resumeTestDispatchID, SessionID: kotoTestSessionID, Env: map[string]string{
		config.KotoDispatcherAnchorEnv: testDispatcher,
		config.KotoDispatcherPrefixEnv: testDispatcherPrefix,
	}}); err != nil {
		t.Fatal(err)
	}
	payload := instanceHookPayload{HookEventName: hookEventSessionStart, SessionID: kotoTestSessionID, Cwd: inst, Source: "resume"}

	koto := &fakeOrigin{dispatcher: callerDispatcher}
	stubKoto(t, true, koto.run)
	var out strings.Builder
	if err := writeInstanceContext(&out, inst, payload); err != nil {
		t.Fatal(err)
	}
	if koto.corrections != 1 || koto.dispatcher != testDispatcher {
		t.Errorf("koto holds %q after %d corrections, want the recorded dispatcher after one", koto.dispatcher, koto.corrections)
	}
	if !strings.Contains(out.String(), "This directory is a niwa instance root.") {
		t.Errorf("the hook lost its context: %s", out.String())
	}

	// The session takes over a run, and koto moves it to another dispatcher:
	// the next start keeps that one and says nothing about koto.
	koto.dispatcher, koto.prefix, koto.changedBy = callerDispatcher, callerPrefix, "continues"
	out.Reset()
	if err := writeInstanceContext(&out, inst, payload); err != nil {
		t.Fatal(err)
	}
	if koto.corrections != 1 || koto.dispatcher != callerDispatcher || koto.prefix != callerPrefix {
		t.Errorf("after a takeover koto holds %q at %q after %d corrections, want the dispatcher koto moved it to", koto.dispatcher, koto.prefix, koto.corrections)
	}
	if strings.Contains(out.String(), "koto dispatcher") {
		t.Errorf("a kept dispatcher put a notice in the context: %s", out.String())
	}

	log := kotoLogHome(t)
	stubKoto(t, false, nil)
	out.Reset()
	if err := writeInstanceContext(&out, inst, payload); err != nil {
		t.Fatalf("koto missing failed the hook: %v", err)
	}
	if !strings.Contains(out.String(), "This directory is a niwa instance root.") || strings.Contains(out.String(), "koto") {
		t.Errorf("koto missing: want the context and nothing about koto, got %s", out.String())
	}
	if line := oneKotoLogLine(t, log); line["result"] != "not-written" || line["stands"] != "unknown" {
		t.Errorf("koto missing: log line %v, want a correction not written and a dispatcher that can't be told", line)
	}
}
