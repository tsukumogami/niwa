package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/launchplan"
)

// wakeVars returns every KOTO_WAKE_WATCHER and KOTO_WAKE_WATCHER_ON entry in
// a process environment, in order.
func wakeVars(proc []string) []string {
	var out []string
	for _, kv := range proc {
		if strings.HasPrefix(kv, config.KotoWakeWatcherEnv+"=") || strings.HasPrefix(kv, config.KotoWakeWatcherOnEnv+"=") {
			out = append(out, kv)
		}
	}
	return out
}

// settingsWakeVars returns the two wake names a settings env holds.
func settingsWakeVars(t *testing.T, env launchplan.EnvObject) map[string]string {
	t.Helper()
	doc, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]string
	if err := json.Unmarshal(doc, &m); err != nil {
		t.Fatalf("settings env %s: %v", doc, err)
	}
	out := map[string]string{}
	for _, n := range []string{config.KotoWakeWatcherEnv, config.KotoWakeWatcherOnEnv} {
		if v, ok := m[n]; ok {
			out[n] = v
		}
	}
	return out
}

// TestWakeLaunchVarsSetInBothHalves: a launch shape with a switch path sets
// KOTO_WAKE_WATCHER=niwa and KOTO_WAKE_WATCHER_ON to that path, once each, in
// the process environment and the settings env, replacing whatever the caller
// exported or a workspace passes through.
func TestWakeLaunchVarsSetInBothHalves(t *testing.T) {
	const on = "/home/dev/.niwa/wake/on"
	base := []string{"HOME=/home/dev", config.KotoWakeWatcherEnv + "=other", config.KotoWakeWatcherOnEnv + "=/elsewhere/on", "PATH=/bin"}
	for _, c := range []struct {
		name  string
		shape launchplan.EnvShape
	}{
		{"plain", launchplan.EnvShape{WakeWatcherOn: on}},
		{"passthrough declared", launchplan.EnvShape{WakeWatcherOn: on, Passthrough: []string{config.KotoWakeWatcherEnv, config.KotoWakeWatcherOnEnv}}},
		{"koto dispatcher kept", launchplan.EnvShape{WakeWatcherOn: on, KotoDispatcher: true}},
	} {
		t.Run(c.name, func(t *testing.T) {
			proc, env := launchplan.ShapeEnv(base, c.shape)
			want := []string{config.KotoWakeWatcherEnv + "=niwa", config.KotoWakeWatcherOnEnv + "=" + on}
			if got := wakeVars(proc); !slices.Equal(got, want) {
				t.Errorf("process environment wake vars = %q, want %q", got, want)
			}
			got := settingsWakeVars(t, env)
			if got[config.KotoWakeWatcherEnv] != "niwa" || got[config.KotoWakeWatcherOnEnv] != on {
				t.Errorf("settings env wake vars = %v, want niwa and %s", got, on)
			}
		})
	}
}

// TestWakeLaunchVarsWithoutAPath: a shape with no usable switch path sets
// neither variable and still removes inherited values from both halves, so a
// session never sees a watcher niwa didn't name.
func TestWakeLaunchVarsWithoutAPath(t *testing.T) {
	base := []string{"HOME=/h", config.KotoWakeWatcherEnv + "=other", config.KotoWakeWatcherOnEnv + "=/elsewhere/on", "PATH=/bin"}
	for _, on := range []string{"", "relative/.niwa/wake/on", "/h/../h/.niwa/wake/on", "/h/.niwa/wake/on\n", "/" + strings.Repeat("a", 1024)} {
		for _, pass := range [][]string{nil, {config.KotoWakeWatcherEnv, config.KotoWakeWatcherOnEnv}} {
			proc, env := launchplan.ShapeEnv(base, launchplan.EnvShape{WakeWatcherOn: on, Passthrough: pass})
			if got := wakeVars(proc); len(got) != 0 {
				t.Errorf("path %q, passthrough %v: process environment kept %q", on, pass, got)
			}
			if got := settingsWakeVars(t, env); len(got) != 0 {
				t.Errorf("path %q, passthrough %v: settings env holds %v", on, pass, got)
			}
		}
	}
}

// TestWakeWatcherOnPathFollowsHome: the path every launch is given is the
// switch marker under the home niwa resolves, and none without a home.
func TestWakeWatcherOnPathFollowsHome(t *testing.T) {
	prev := enginebase.HomeDir
	t.Cleanup(func() { enginebase.HomeDir = prev })

	enginebase.HomeDir = func() string { return "/home/dev" }
	if got := launchplan.WakeWatcherOnPath(); got != "/home/dev/.niwa/wake/on" {
		t.Errorf("launchplan.WakeWatcherOnPath() = %q", got)
	}
	enginebase.HomeDir = func() string { return "" }
	if got := launchplan.WakeWatcherOnPath(); got != "" {
		t.Errorf("launchplan.WakeWatcherOnPath() with no home = %q, want empty", got)
	}
}

// TestWakeLaunchVarsWatchReview: a watch review's launch carries both
// variables, with the switch under the reviewer's home.
func TestWakeLaunchVarsWatchReview(t *testing.T) {
	home := canonicalTempDir(t)
	prev := enginebase.HomeDir
	enginebase.HomeDir = func() string { return home }
	t.Cleanup(func() { enginebase.HomeDir = prev })
	t.Setenv(config.KotoWakeWatcherEnv, "other")

	proc, env := launchplan.ShapeEnv(os.Environ(), watchLaunchEnv(canonicalTempDir(t), "abababab-abab-4bab-abab-abababababab"))
	want := []string{config.KotoWakeWatcherEnv + "=niwa", config.KotoWakeWatcherOnEnv + "=" + filepath.Join(home, ".niwa", "wake", "on")}
	if got := wakeVars(proc); !slices.Equal(got, want) {
		t.Errorf("review process environment wake vars = %q, want %q", got, want)
	}
	if got := settingsWakeVars(t, env); got[config.KotoWakeWatcherEnv] != "niwa" {
		t.Errorf("review settings env wake vars = %v", got)
	}
}

// TestWakeLaunchVarsResumeEnv: a resume puts the recorded values back, and a
// record written before the variables existed gets the current host's.
func TestWakeLaunchVarsResumeEnv(t *testing.T) {
	home := canonicalTempDir(t)
	prev := enginebase.HomeDir
	enginebase.HomeDir = func() string { return home }
	t.Cleanup(func() { enginebase.HomeDir = prev })
	base := []string{"HOME=" + home, config.KotoWakeWatcherEnv + "=other"}
	current := filepath.Join(home, ".niwa", "wake", "on")

	got := wakeVars(launchplan.ResumeEnv(base, nil, nil))
	if want := []string{config.KotoWakeWatcherEnv + "=niwa", config.KotoWakeWatcherOnEnv + "=" + current}; !slices.Equal(got, want) {
		t.Errorf("pre-change record: wake vars = %q, want %q", got, want)
	}

	const recorded = "/old/home/.niwa/wake/on"
	got = wakeVars(launchplan.ResumeEnv(base, nil, map[string]string{config.KotoWakeWatcherEnv: "niwa", config.KotoWakeWatcherOnEnv: recorded}))
	if !slices.Contains(got, config.KotoWakeWatcherOnEnv+"="+recorded) || slices.Contains(got, config.KotoWakeWatcherEnv+"=other") {
		t.Errorf("recorded values: wake vars = %q, want the recorded path and no inherited value", got)
	}
	if v, _ := envLookup(launchplan.ResumeEnv(base, nil, map[string]string{config.KotoWakeWatcherEnv: "niwa", config.KotoWakeWatcherOnEnv: recorded}), config.KotoWakeWatcherOnEnv); v != recorded {
		t.Errorf("resumed %s = %q, want the recorded %q", config.KotoWakeWatcherOnEnv, v, recorded)
	}
}

// TestWakeLaunchVarsCheckResumeEnv: a resume accepts the values a dispatch
// records and refuses a record that names another watcher, a path that isn't
// a switch marker, or the path without the watcher.
func TestWakeLaunchVarsCheckResumeEnv(t *testing.T) {
	none := func(string) bool { return false }
	ok := map[string]string{config.KotoWakeWatcherEnv: "niwa", config.KotoWakeWatcherOnEnv: "/home/dev/.niwa/wake/on"}
	for _, inSettings := range []bool{false, true} {
		if err := launchplan.CheckRecordedEnv(ok, none, launchplan.Profile{}, "", "", inSettings); err != nil {
			t.Errorf("dispatched values refused (settings %v): %v", inSettings, err)
		}
	}
	for name, env := range map[string]map[string]string{
		"another watcher":     {config.KotoWakeWatcherEnv: "other"},
		"not a switch":        {config.KotoWakeWatcherEnv: "niwa", config.KotoWakeWatcherOnEnv: "/home/dev/.niwa/wake/off"},
		"relative path":       {config.KotoWakeWatcherEnv: "niwa", config.KotoWakeWatcherOnEnv: "home/.niwa/wake/on"},
		"not under .niwa":     {config.KotoWakeWatcherEnv: "niwa", config.KotoWakeWatcherOnEnv: "/home/dev/wake/on"},
		"path alone":          {config.KotoWakeWatcherOnEnv: "/home/dev/.niwa/wake/on"},
		"unclean path":        {config.KotoWakeWatcherEnv: "niwa", config.KotoWakeWatcherOnEnv: "/home/dev/x/../.niwa/wake/on"},
		"control in the path": {config.KotoWakeWatcherEnv: "niwa", config.KotoWakeWatcherOnEnv: "/home/dev\t/.niwa/wake/on"},
	} {
		if err := launchplan.CheckRecordedEnv(env, none, launchplan.Profile{}, "", "", false); err == nil {
			t.Errorf("%s: record %v accepted", name, env)
		}
	}
}

// TestWakeLaunchVarsRetaskWake: a retask's wake carries KOTO_WAKE_WATCHER=niwa
// and the switch under the current home, whatever the caller exports.
func TestWakeLaunchVarsRetaskWake(t *testing.T) {
	rf := newRetaskFixture(t, nil)
	t.Setenv(config.KotoWakeWatcherEnv, "other")
	t.Setenv(config.KotoWakeWatcherOnEnv, "/elsewhere/on")
	wakeEnv := captureWakeEnv(t)
	if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
		t.Fatalf("retask: %v\nstderr:\n%s", err, stderr)
	}
	if len(wakeCalls(rf.stubCalls(t))) != 1 {
		t.Fatalf("want one wake")
	}
	want := []string{config.KotoWakeWatcherEnv + "=niwa", config.KotoWakeWatcherOnEnv + "=" + filepath.Join(rf.home, ".niwa", "wake", "on")}
	if got := wakeVars(*wakeEnv); !slices.Equal(got, want) {
		t.Errorf("wake env holds %q, want %q", got, want)
	}
}

// TestWakeLaunchVarsResumeLaunch: a resumed worker's process gets both
// variables, and the resume touches ~/.niwa/wake/needed once it wrote the
// session mapping.
func TestWakeLaunchVarsResumeLaunch(t *testing.T) {
	f := newResumeFixture(t, "")
	f.writeRecord(t, f.record())
	f.writeTranscript(t, resumeTestSessionID)
	t.Setenv(config.KotoWakeWatcherEnv, "other")

	if _, stderr, err := runResumeCmd(t, resumeTestInstance, "-carry on"); err != nil {
		t.Fatalf("resume: %v\nstderr:\n%s", err, stderr)
	}
	var launch []string
	for _, c := range f.calls(t) {
		if a := argsOf(c); len(a) > 0 && a[0] == "--bg" {
			launch = c
		}
	}
	if launch == nil {
		t.Fatal("no launch")
	}
	if !listHas(launch, "wake:niwa") || !listHas(launch, "wake-on:"+filepath.Join(f.home, ".niwa", "wake", "on")) {
		t.Errorf("resumed worker's wake variables: %q", launch)
	}
	if fi, err := os.Lstat(hostdir.WakeNeededPath(f.home)); err != nil || !fi.Mode().IsRegular() {
		t.Errorf("wake needed stamp after resume: %v", err)
	}
}

// TestWakeNeededAfterDispatch: a dispatch that wrote its session mapping
// leaves ~/.niwa/wake/needed behind, and its worker carries both variables.
func TestWakeNeededAfterDispatch(t *testing.T) {
	var home string
	got := runProfileFixtureDispatch(t, profileFixtureCase{name: "plain"}, func(t *testing.T) {
		home = canonicalTempDir(t)
		t.Setenv("HOME", home)
	})
	if fi, err := os.Lstat(hostdir.WakeNeededPath(home)); err != nil || !fi.Mode().IsRegular() {
		t.Errorf("wake needed stamp after dispatch: %v", err)
	}
	want := []string{config.KotoWakeWatcherEnv + "=niwa", config.KotoWakeWatcherOnEnv + "=" + filepath.Join(home, ".niwa", "wake", "on")}
	if w := wakeVars(got.req.Env); !slices.Equal(w, want) {
		t.Errorf("dispatched worker's wake vars = %q, want %q", w, want)
	}
}

// TestTouchWakeNeeded: the stamp is created private, its time moves on a
// second touch, and anything at the path that isn't a regular file is
// refused rather than followed.
func TestTouchWakeNeeded(t *testing.T) {
	home := canonicalTempDir(t)
	first := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := hostdir.TouchWakeNeeded(home, first); err != nil {
		t.Fatal(err)
	}
	p := hostdir.WakeNeededPath(home)
	fi, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 || !fi.ModTime().Equal(first) {
		t.Errorf("stamp mode %v time %v, want 0600 and %v", fi.Mode().Perm(), fi.ModTime(), first)
	}
	second := first.Add(time.Minute)
	if err := hostdir.TouchWakeNeeded(home, second); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Lstat(p); !fi.ModTime().Equal(second) {
		t.Errorf("stamp time %v after a second touch, want %v", fi.ModTime(), second)
	}
	if fi, _ := os.Lstat(hostdir.WakeDir(home)); fi.Mode().Perm() != 0o700 {
		t.Errorf("wake dir mode %v, want 0700", fi.Mode().Perm())
	}

	other := canonicalTempDir(t)
	target := filepath.Join(other, "target")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, p); err != nil {
		t.Fatal(err)
	}
	if err := hostdir.TouchWakeNeeded(home, second.Add(time.Minute)); err == nil {
		t.Error("touch followed a symlink at the stamp")
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(p, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := hostdir.TouchWakeNeeded(home, second.Add(time.Minute)); err == nil {
		t.Error("touch accepted a directory at the stamp")
	}
}
