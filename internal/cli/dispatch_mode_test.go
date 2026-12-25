package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// withInteractive is a prep that passes --interactive.
func withInteractive(t *testing.T) { dispatchMarkInteractive = true }

// bothPreps runs each prep in order.
func bothPreps(preps ...func(t *testing.T)) func(t *testing.T) {
	return func(t *testing.T) {
		for _, p := range preps {
			p(t)
		}
	}
}

// settingsEnvValue is name's value in the settings document's env object.
func settingsEnvValue(t *testing.T, argv []string, name string) (string, bool) {
	t.Helper()
	env, _ := launchSettingsDoc(t, argv)["env"].(map[string]any)
	v, ok := env[name]
	if !ok {
		return "", false
	}
	s, _ := v.(string)
	return s, true
}

// checkDispatchMode asserts that the launch carries want as NIWA_DISPATCH_MODE
// in the settings env (when the agent has one) and the process environment,
// and that the launch record and the session mapping hold it.
func checkDispatchMode(t *testing.T, got profileFixtureLaunch, want string, settings bool) {
	t.Helper()
	if settings {
		if v, ok := settingsEnvValue(t, got.argv, config.DispatchModeEnv); !ok || v != want {
			t.Errorf("settings env %s = %q (%v), want %q", config.DispatchModeEnv, v, ok, want)
		}
	}
	if v, ok := envLookup(got.req.Env, config.DispatchModeEnv); !ok || v != want {
		t.Errorf("process %s = %q (%v), want %q", config.DispatchModeEnv, v, ok, want)
	}
	n := 0
	for _, kv := range got.req.Env {
		if strings.HasPrefix(kv, config.DispatchModeEnv+"=") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("the process environment holds %s %d times, want once: %q", config.DispatchModeEnv, n, got.req.Env)
	}
	rec, err := workspace.ReadLaunchRecord(got.root, profileFixtureDispatchID)
	if err != nil {
		t.Fatalf("reading the launch record: %v", err)
	}
	if rec.DispatchMode != want {
		t.Errorf("launch record DispatchMode = %q, want %q", rec.DispatchMode, want)
	}
	if settings && rec.Env[config.DispatchModeEnv] != want {
		t.Errorf("launch record Env[%s] = %q, want %q", config.DispatchModeEnv, rec.Env[config.DispatchModeEnv], want)
	}
	m, err := workspace.ReadSessionMapping(got.root, dispatchTestSessionID)
	if err != nil {
		t.Fatalf("reading the session mapping: %v", err)
	}
	if m.DispatchMode != want {
		t.Errorf("mapping DispatchMode = %q, want %q", m.DispatchMode, want)
	}
}

// TestDispatchModeContract pins the contract a hook reads: the name and its
// two exact values, and the name's place among the names niwa owns in a
// launch's settings env, which [session.dispatch_env] can't declare.
func TestDispatchModeContract(t *testing.T) {
	if config.DispatchModeEnv != "NIWA_DISPATCH_MODE" {
		t.Errorf("DispatchModeEnv = %q, want NIWA_DISPATCH_MODE", config.DispatchModeEnv)
	}
	if config.DispatchModeInteractive != "interactive" || config.DispatchModeAuto != "auto" {
		t.Errorf("modes = %q, %q; want interactive, auto", config.DispatchModeInteractive, config.DispatchModeAuto)
	}
	if !slices.Contains(config.LaunchSettingsEnvNames, "NIWA_DISPATCH_MODE") {
		t.Errorf("LaunchSettingsEnvNames lacks NIWA_DISPATCH_MODE: %q", config.LaunchSettingsEnvNames)
	}
	for _, v := range []string{"interactive", "auto"} {
		if !config.ValidDispatchMode(v) {
			t.Errorf("ValidDispatchMode(%q) = false", v)
		}
	}
	for _, v := range []string{"", "Interactive", "AUTO", "interactive ", "manual"} {
		if config.ValidDispatchMode(v) {
			t.Errorf("ValidDispatchMode(%q) = true", v)
		}
	}
	f := dispatchCmd.Flags().Lookup("interactive")
	if f == nil || f.Value.Type() != "bool" || f.DefValue != "false" {
		t.Fatalf("--interactive flag = %#v, want a bool defaulting to false", f)
	}
}

// TestDispatchModeEveryDispatch: a dispatch without --interactive carries
// exactly "auto", and one with it exactly "interactive", in the settings env,
// the process environment, the launch record and the session mapping. A
// Codex worker, which takes no settings document, still carries "auto" in its
// process environment and records.
func TestDispatchModeEveryDispatch(t *testing.T) {
	t.Run("auto", func(t *testing.T) {
		got := runProfileFixtureDispatch(t, profileFixtureCase{name: "plain"}, nil)
		checkDispatchMode(t, got, "auto", true)
	})
	t.Run("interactive", func(t *testing.T) {
		got := runProfileFixtureDispatch(t, profileFixtureCase{name: "plain"}, withInteractive)
		checkDispatchMode(t, got, "interactive", true)
		auto := runProfileFixtureDispatch(t, profileFixtureCase{name: "plain"}, nil)
		want := slices.Clone(auto.argv)
		for i, el := range want {
			want[i] = strings.Replace(el, `"NIWA_DISPATCH_MODE":"auto"`, `"NIWA_DISPATCH_MODE":"interactive"`, 1)
		}
		if !slices.Equal(got.argv, want) {
			t.Errorf("--interactive changed more than the mark:\n got %q\nwant %q", got.argv, want)
		}
	})
	t.Run("codex auto", func(t *testing.T) {
		got := runProfileFixtureDispatch(t, profileFixtureCase{name: "codex", codex: true}, nil)
		checkDispatchMode(t, got, "auto", false)
	})
}

// TestDispatchModeCombinations: --interactive goes with any profile and with
// or without --detach, and prints nothing the same dispatch without it
// doesn't.
func TestDispatchModeCombinations(t *testing.T) {
	attached := func(t *testing.T) { dispatchDetach = false }
	for _, c := range []struct {
		name string
		c    profileFixtureCase
		prep func(t *testing.T)
	}{
		{"detached", profileFixtureCase{name: "plain"}, nil},
		{"attached", profileFixtureCase{name: "plain"}, attached},
		{"profile detached", profileFixtureCase{name: "profiled", decl: coordinatorProfileDecl}, withProfile("coordinator")},
		{"profile attached", profileFixtureCase{name: "profiled", decl: coordinatorProfileDecl}, bothPreps(withProfile("coordinator"), attached)},
		{"no-profile over a default", profileFixtureCase{name: "plain", decl: coordinatorProfileDecl + "\n[session]\ndefault_dispatch_profile = \"coordinator\"\n"}, withNoProfile},
	} {
		t.Run(c.name, func(t *testing.T) {
			plain := runProfileFixtureDispatch(t, c.c, c.prep)
			got := runProfileFixtureDispatch(t, c.c, bothPreps(func(t *testing.T) {
				if c.prep != nil {
					c.prep(t)
				}
			}, withInteractive))
			checkDispatchMode(t, got, "interactive", true)
			if strip := func(s, root string) string { return strings.ReplaceAll(s, root, profileFixtureRoot) }; strip(got.stderr, got.root) != strip(plain.stderr, plain.root) {
				t.Errorf("--interactive changed what dispatch prints:\n--- without\n%s\n--- with\n%s", plain.stderr, got.stderr)
			}
			if p, ok := envLookup(got.req.Env, config.DispatchProfileEnv); ok != (c.c.name == "profiled") || (ok && p != "coordinator") {
				t.Errorf("process %s = %q (%v)", config.DispatchProfileEnv, p, ok)
			}
		})
	}
}

// TestDispatchInteractive_RefusedWithoutSettingsEnv: --interactive for an
// agent whose launch takes no settings document refuses, naming the agent
// and the variable, before anything is provisioned or launched.
func TestDispatchInteractive_RefusedWithoutSettingsEnv(t *testing.T) {
	got, reqs, err := tryProfileFixtureDispatch(t, profileFixtureCase{name: "codex", codex: true}, withInteractive)
	if err == nil {
		t.Fatalf("dispatch went ahead; stderr:\n%s", got.stderr)
	}
	for _, want := range []string{"niwa: error: --interactive does not apply to the \"codex\" agent", "NIWA_DISPATCH_MODE", "without --interactive"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
	if got.fakes.provisionCalled != 0 || len(reqs) != 0 {
		t.Errorf("provisioned %d, launched %d; want neither", got.fakes.provisionCalled, len(reqs))
	}
}

// TestDispatchModeInheritedValueDropped: a dispatcher that itself runs with
// a mark (a session dispatched interactive dispatching again) hands its
// worker only the worker's own: auto without the flag, and the argv is the
// no-profile fixture's byte for byte.
func TestDispatchModeInheritedValueDropped(t *testing.T) {
	for _, inherited := range []string{"interactive", "auto", "bogus"} {
		t.Run(inherited, func(t *testing.T) {
			got := runProfileFixtureDispatch(t, profileFixtureCase{name: "plain"}, func(t *testing.T) {
				t.Setenv(config.DispatchModeEnv, inherited)
			})
			checkProfileFixture(t, "no_profile_plain", got.argv)
			checkDispatchMode(t, got, "auto", true)
		})
	}
}

// TestShapeLaunchEnvModeOnlyFromDispatch: a launch shape with no mode, which
// is every launch but a dispatch (a watch review or continuation, the base of
// a resume or a wake), and one with a value that isn't a mode, set nothing and
// remove an inherited value from the process environment.
func TestShapeLaunchEnvModeOnlyFromDispatch(t *testing.T) {
	base := []string{"HOME=/h", config.DispatchModeEnv + "=interactive", "PATH=/bin"}
	for _, mode := range []string{"", "bogus", "Interactive"} {
		proc, env := launchplan.ShapeEnv(base, launchplan.EnvShape{Mode: mode})
		if v, ok := envLookup(proc, config.DispatchModeEnv); ok {
			t.Errorf("mode %q: process environment kept %s=%s", mode, config.DispatchModeEnv, v)
		}
		if doc, _ := json.Marshal(env); strings.Contains(string(doc), config.DispatchModeEnv) {
			t.Errorf("mode %q: settings env holds the mark: %s", mode, doc)
		}
	}
	for _, mode := range []string{"interactive", "auto"} {
		proc, env := launchplan.ShapeEnv(base, launchplan.EnvShape{Mode: mode})
		if v, _ := envLookup(proc, config.DispatchModeEnv); v != mode {
			t.Errorf("process %s = %q, want %q", config.DispatchModeEnv, v, mode)
		}
		doc, _ := json.Marshal(env)
		if want := `"` + config.DispatchModeEnv + `":"` + mode + `"`; !strings.Contains(string(doc), want) {
			t.Errorf("settings env %s lacks %s", doc, want)
		}
	}
	// A wake or a resume puts back only what the record holds.
	got := launchplan.ResumeEnv(base, nil, nil)
	if v, ok := envLookup(got, config.DispatchModeEnv); ok {
		t.Errorf("launchplan.ResumeEnv with no record kept the caller's %s=%s", config.DispatchModeEnv, v)
	}
}

// TestLaunchRecordDispatchModeJSON: the records name the field dispatch_mode,
// and a record without a mode, as every record written before the mark
// existed, has no such key.
func TestLaunchRecordDispatchModeJSON(t *testing.T) {
	for _, v := range []any{
		workspace.LaunchRecord{DispatchMode: "interactive"},
		workspace.SessionMapping{DispatchMode: "interactive"},
	} {
		doc, err := json.Marshal(v)
		if err != nil || !strings.Contains(string(doc), `"dispatch_mode":"interactive"`) {
			t.Errorf("%T marshals to %s (%v)", v, doc, err)
		}
	}
	for _, v := range []any{workspace.LaunchRecord{}, workspace.SessionMapping{}} {
		if doc, _ := json.Marshal(v); strings.Contains(string(doc), "dispatch_mode") {
			t.Errorf("%T with no mode marshals the key: %s", v, doc)
		}
	}
}

// modedDispatchRecord is the record a real dispatch with or without
// --interactive writes, renamed to the resume fixture's identifiers.
func modedDispatchRecord(t *testing.T, interactive bool) workspace.LaunchRecord {
	t.Helper()
	var rec workspace.LaunchRecord
	t.Run("dispatch", func(t *testing.T) {
		var prep func(t *testing.T)
		if interactive {
			prep = withInteractive
		}
		got := runProfileFixtureDispatch(t, profileFixtureCase{name: "plain"}, prep)
		r, err := workspace.ReadLaunchRecord(got.root, profileFixtureDispatchID)
		if err != nil {
			t.Fatalf("reading the dispatch's launch record: %v", err)
		}
		rec = r
	})
	if rec.DispatchMode == "" || rec.Settings == "" {
		t.Fatalf("the dispatch recorded mode %q, settings %q", rec.DispatchMode, rec.Settings)
	}
	rec.DispatchID = resumeTestDispatchID
	rec.SessionID = resumeTestSessionID
	rec.InstanceName = resumeTestInstance
	rec.WrittenAt = time.Now().UTC().Add(-time.Hour)
	return rec
}

// launchedResumeEnv runs a resume of rec and returns the relaunch's process
// environment and the --settings document it carried.
func launchedResumeEnv(t *testing.T, f *resumeFixture) ([]string, string) {
	t.Helper()
	var launchedEnv []string
	prevLaunch := resumeLaunchFunc
	resumeLaunchFunc = func(ctx context.Context, bin string, args []string, dir string, env []string) error {
		launchedEnv = env
		return prevLaunch(ctx, bin, args, dir, env)
	}
	t.Cleanup(func() { resumeLaunchFunc = prevLaunch })
	_, stderr, err := runResumeCmd(t, resumeTestInstance, "-carry on")
	if err != nil {
		t.Fatalf("resume: %v\nstderr:\n%s", err, stderr)
	}
	var settings string
	for _, c := range f.calls(t) {
		a := argsOf(c)
		if len(a) == 0 || a[0] != "--bg" {
			continue
		}
		if i := indexOf(a, "--settings"); i >= 0 && i+1 < len(a) {
			settings = a[i+1]
		}
	}
	return launchedEnv, settings
}

// TestResumeDispatchMode: resume re-applies the recorded mode, whatever the
// resuming shell exports, in both the relaunch's settings document and its
// process environment, and the rewritten mapping carries it. A record written
// before the mark existed resumes with no mark at all, even from a shell that
// exports one.
func TestResumeDispatchMode(t *testing.T) {
	for _, interactive := range []bool{true, false} {
		want := "auto"
		if interactive {
			want = "interactive"
		}
		t.Run(want, func(t *testing.T) {
			rec := modedDispatchRecord(t, interactive)
			f := newResumeFixture(t, "")
			f.writeRecord(t, rec)
			f.writeTranscript(t, resumeTestSessionID)
			other := "auto"
			if !interactive {
				other = "interactive"
			}
			t.Setenv(config.DispatchModeEnv, other)
			env, settings := launchedResumeEnv(t, f)
			if v, _ := envLookup(env, config.DispatchModeEnv); v != want {
				t.Errorf("relaunch process %s = %q, want %q", config.DispatchModeEnv, v, want)
			}
			if settings != rec.Settings || !strings.Contains(settings, `"NIWA_DISPATCH_MODE":"`+want+`"`) {
				t.Errorf("relaunch --settings = %s, want the recorded document with %s", settings, want)
			}
			m, err := workspace.ReadSessionMapping(f.root, resumeTestSessionID)
			if err != nil {
				t.Fatalf("no session mapping after the resume: %v", err)
			}
			if m.DispatchMode != want {
				t.Errorf("rewritten mapping DispatchMode = %q, want %q", m.DispatchMode, want)
			}
		})
	}
	t.Run("pre-change record", func(t *testing.T) {
		f := newResumeFixture(t, "")
		f.writeRecord(t, f.record())
		f.writeTranscript(t, resumeTestSessionID)
		t.Setenv(config.DispatchModeEnv, "interactive")
		env, settings := launchedResumeEnv(t, f)
		if v, ok := envLookup(env, config.DispatchModeEnv); ok {
			t.Errorf("a pre-change record resumed with %s=%s from the shell", config.DispatchModeEnv, v)
		}
		if strings.Contains(settings, config.DispatchModeEnv) {
			t.Errorf("a pre-change record's relaunch settings hold the mark: %s", settings)
		}
		m, err := workspace.ReadSessionMapping(f.root, resumeTestSessionID)
		if err != nil {
			t.Fatalf("no session mapping after the resume: %v", err)
		}
		if m.DispatchMode != "" {
			t.Errorf("rewritten mapping DispatchMode = %q, want none", m.DispatchMode)
		}
	})
}

// TestResumeDispatchModeRefusals: a recorded mark that disagrees with the
// record's mode, is missing where the record has a mode, appears on a record
// written before the mark existed, or a mode that is neither value, refuses
// before anything is restored or launched.
func TestResumeDispatchModeRefusals(t *testing.T) {
	interactive := modedDispatchRecord(t, true)
	withEnv := func(r workspace.LaunchRecord, mut func(map[string]string)) workspace.LaunchRecord {
		env := map[string]string{}
		for k, v := range r.Env {
			env[k] = v
		}
		mut(env)
		r.Env = env
		return r
	}
	cases := []struct {
		name  string
		rec   func(t *testing.T, f *resumeFixture) workspace.LaunchRecord
		wants []string
	}{
		{
			name: "Env mark differs from the record's mode",
			rec: func(t *testing.T, f *resumeFixture) workspace.LaunchRecord {
				return withEnv(interactive, func(e map[string]string) { e[config.DispatchModeEnv] = "auto" })
			},
			wants: []string{config.DispatchModeEnv, `"auto"`, `"interactive"`},
		},
		{
			name: "settings mark differs from the record's mode",
			rec: func(t *testing.T, f *resumeFixture) workspace.LaunchRecord {
				r := interactive
				r.Settings = editSettingsEnv(t, r.Settings, func(env map[string]any) { env[config.DispatchModeEnv] = "auto" })
				return r
			},
			wants: []string{"settings", config.DispatchModeEnv, `"interactive"`},
		},
		{
			name: "Env lacks the record's mode",
			rec: func(t *testing.T, f *resumeFixture) workspace.LaunchRecord {
				return withEnv(interactive, func(e map[string]string) { delete(e, config.DispatchModeEnv) })
			},
			wants: []string{config.DispatchModeEnv, "isn't set"},
		},
		{
			name: "settings env lacks the record's mode",
			rec: func(t *testing.T, f *resumeFixture) workspace.LaunchRecord {
				r := interactive
				r.Settings = editSettingsEnv(t, r.Settings, func(env map[string]any) { delete(env, config.DispatchModeEnv) })
				return r
			},
			wants: []string{"settings", config.DispatchModeEnv, "isn't set"},
		},
		{
			name: "settings document with no env object",
			rec: func(t *testing.T, f *resumeFixture) workspace.LaunchRecord {
				r := interactive
				r.Settings = editSettings(t, r.Settings, func(m map[string]any) { delete(m, "env") })
				return r
			},
			wants: []string{"no env object", config.DispatchModeEnv},
		},
		{
			name: "Env mark on a pre-change record",
			rec: func(t *testing.T, f *resumeFixture) workspace.LaunchRecord {
				return withEnv(f.record(), func(e map[string]string) { e[config.DispatchModeEnv] = "interactive" })
			},
			wants: []string{config.DispatchModeEnv, "holds no dispatch mode"},
		},
		{
			name: "settings mark on a pre-change record",
			rec: func(t *testing.T, f *resumeFixture) workspace.LaunchRecord {
				r := f.record()
				r.Settings = editSettingsEnv(t, r.Settings, func(env map[string]any) { env[config.DispatchModeEnv] = "auto" })
				return r
			},
			wants: []string{"settings", config.DispatchModeEnv, "holds no dispatch mode"},
		},
		{
			name: "mode that is neither value",
			rec: func(t *testing.T, f *resumeFixture) workspace.LaunchRecord {
				r := withEnv(interactive, func(e map[string]string) { e[config.DispatchModeEnv] = "manual" })
				r.Settings = editSettingsEnv(t, r.Settings, func(env map[string]any) { env[config.DispatchModeEnv] = "manual" })
				r.DispatchMode = "manual"
				return r
			},
			wants: []string{"dispatch mode", `"manual"`},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newResumeFixture(t, "")
			f.writeRecord(t, c.rec(t, f))
			f.writeTranscript(t, resumeTestSessionID)
			_, stderr, err := runResumeCmd(t, resumeTestInstance)
			if err == nil {
				t.Fatalf("resume succeeded; want a refusal\nstderr:\n%s", stderr)
			}
			for _, w := range append([]string{`"` + resumeTestInstance + `"`}, c.wants...) {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("refusal lacks %q: %v", w, err)
				}
			}
			if calls := f.calls(t); len(calls) != 0 {
				t.Errorf("stub claude was called: %q", calls)
			}
			if _, err := os.Lstat(f.instancePath()); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("something was created at %s (%v)", f.instancePath(), err)
			}
			if _, err := workspace.ReadSessionMapping(f.root, resumeTestSessionID); err == nil {
				t.Errorf("a session mapping was written")
			}
		})
	}
}

// withRecordedMode gives a retask fixture's worker the mark a dispatch with
// mode records: the record's mode, its env entry and its settings env entry.
// The saved options follow from the record, so they agree with it.
func withRecordedMode(t *testing.T, mode string) func(*retaskFixture, *retaskSetup) {
	return func(_ *retaskFixture, s *retaskSetup) {
		s.Record.DispatchMode = mode
		s.Record.Env[config.DispatchModeEnv] = mode
		s.Record.Settings = editSettingsEnv(t, s.Record.Settings, func(env map[string]any) { env[config.DispatchModeEnv] = mode })
		s.Mapping.DispatchMode = mode
	}
}

// captureWakeEnv records the process environment the retask wake runs with.
func captureWakeEnv(t *testing.T) *[]string {
	t.Helper()
	var got []string
	prev := retaskWakeFunc
	retaskWakeFunc = func(ctx context.Context, bin string, args []string, dir string, env []string, stderr io.Writer) error {
		got = env
		return prev(ctx, bin, args, dir, env, stderr)
	}
	t.Cleanup(func() { retaskWakeFunc = prev })
	return &got
}

// TestRetaskWakeCarriesRecordedMode: a retask wake's process environment
// holds the mode the worker was dispatched with, put back from its launch
// record, and never the caller's own: a worker dispatched interactive wakes
// interactive from a shell that exports auto, never auto. A worker whose
// record has no mode wakes with no mark, whatever the shell exports.
func TestRetaskWakeCarriesRecordedMode(t *testing.T) {
	for _, c := range []struct {
		name     string
		recorded string
		shell    string
		want     string
	}{
		{"interactive from an auto shell", "interactive", "auto", "interactive"},
		{"interactive from a plain shell", "interactive", "", "interactive"},
		{"auto from an interactive shell", "auto", "interactive", "auto"},
		{"pre-change record from an interactive shell", "", "interactive", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			var setup func(*retaskFixture, *retaskSetup)
			if c.recorded != "" {
				setup = withRecordedMode(t, c.recorded)
			}
			rf := newRetaskFixture(t, setup)
			if c.shell != "" {
				t.Setenv(config.DispatchModeEnv, c.shell)
			} else {
				t.Setenv(config.DispatchModeEnv, "")
				os.Unsetenv(config.DispatchModeEnv)
			}
			wakeEnv := captureWakeEnv(t)
			if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
				t.Fatalf("retask: %v\nstderr:\n%s", err, stderr)
			}
			if len(wakeCalls(rf.stubCalls(t))) != 1 {
				t.Fatalf("want one wake")
			}
			var seen []string
			for _, kv := range *wakeEnv {
				if strings.HasPrefix(kv, config.DispatchModeEnv+"=") {
					seen = append(seen, kv)
				}
			}
			switch {
			case c.want == "" && len(seen) != 0:
				t.Errorf("wake env holds %q, want no mark", seen)
			case c.want != "" && !slices.Equal(seen, []string{config.DispatchModeEnv + "=" + c.want}):
				t.Errorf("wake env holds %q, want exactly %s=%s", seen, config.DispatchModeEnv, c.want)
			}
		})
	}
}

// TestRetaskRefusesInvalidRecordedMode: a launch record whose mode is
// neither value refuses the retask before any stop or wake.
func TestRetaskRefusesInvalidRecordedMode(t *testing.T) {
	rf := newRetaskFixture(t, withRecordedMode(t, "manual"))
	_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
	if msg := assertRefusal(t, err, resumeTestInstance, retaskInvalidRecord); !strings.Contains(msg, "dispatch mode") {
		t.Errorf("refusal doesn't name the dispatch mode: %s", msg)
	}
	rf.assertNoAction(t)
}
