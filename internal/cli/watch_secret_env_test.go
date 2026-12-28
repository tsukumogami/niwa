package cli

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Fake values only. A failure message names variables, never their values,
// since the test process may hold the developer's own credentials too.
const watchSecretFake = "fake-value-for-the-withhold-test"

// oddValue is the value of ZEBRA_WIDGET, a variable no credential shape
// matches, so only the review allowlist keeps it out.
const oddValue = "odd-value-for-the-allowlist-test"

// instanceFilesHolding lists the files under dir, relative to it, whose bytes
// hold marker. .git and the PR clone are skipped: niwa writes no env there.
func instanceFilesHolding(t *testing.T, dir, marker string) []string {
	t.Helper()
	var hits []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == watch.DefaultCloneRelDir {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if strings.Contains(string(data), marker) {
			rel, _ := filepath.Rel(dir, p)
			hits = append(hits, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return hits
}

// reviewModelCredentials are the names a review session needs to reach the
// model, which every launch keeps.
var reviewModelCredentials = []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN"}

// credentialShaped reports whether name has a shape niwa's declared env lists
// refuse as a credential.
func credentialShaped(name string) bool {
	err := config.ValidateSessionEnvName(name)
	return err != nil && strings.Contains(err.Error(), "looks like a credential")
}

// withheldNamesIn lists the credential-shaped names in env that aren't model
// credentials, sorted.
func withheldNamesIn(names []string) []string {
	var out []string
	for _, n := range names {
		if credentialShaped(n) && !slices.Contains(reviewModelCredentials, n) {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

// setReviewCallerEnv sets the caller environment the review tests launch
// from: secret-named variables a review must not get, the model credentials
// and plain variables it must.
func setReviewCallerEnv(t *testing.T) {
	t.Helper()
	for _, n := range []string{"GH_TOKEN", "GITHUB_TOKEN", "DEPLOY_SECRET", "AWS_ACCESS_KEY_ID", "OPENAI_API_KEY", "db_password"} {
		t.Setenv(n, watchSecretFake)
	}
	for _, n := range reviewModelCredentials {
		t.Setenv(n, watchSecretFake)
	}
	t.Setenv("ANTHROPIC_BASE_URL", "http://127.0.0.1:1")
	t.Setenv("LANG", "C.UTF-8")
}

// TestWatchReviewWithholdsSecretNamedEnv pins niwa#732: a secret-named
// variable in the caller's environment never reaches a review session that
// niwa watch stages, in its process environment or its settings env, and the
// variables the session needs to run (the model credentials, PATH, HOME and
// the rest of the plain environment) still do.
func TestWatchReviewWithholdsSecretNamedEnv(t *testing.T) {
	setReviewCallerEnv(t)
	inst := t.TempDir()
	req := testReviewLaunch(inst, "s", "review it", "", false, testPlaces(inst, false), watchLaunchEnv(t.TempDir(), "watch-reap-key"))

	var procNames []string
	for _, kv := range req.Env {
		n, _, _ := strings.Cut(kv, "=")
		procNames = append(procNames, n)
	}
	if got := withheldNamesIn(procNames); len(got) > 0 {
		t.Errorf("a secret-named variable reaches the review session's process environment: %s", strings.Join(got, ", "))
	}
	var settingsNames []string
	for n := range settingsEnv(t, req.Passthrough) {
		settingsNames = append(settingsNames, n)
	}
	if got := withheldNamesIn(settingsNames); len(got) > 0 {
		t.Errorf("a secret-named variable reaches the review session's settings env: %s", strings.Join(got, ", "))
	}

	for _, n := range append([]string{"ANTHROPIC_BASE_URL", "LANG", "PATH", "HOME"}, reviewModelCredentials...) {
		if _, ok := envLookup(req.Env, n); !ok {
			t.Errorf("the review session lost %s, which it needs to run", n)
		}
	}
	if v, _ := envLookup(req.Env, config.ReapKeyEnv); v != "watch-reap-key" {
		t.Errorf("the review session lost its reap key")
	}
}

// The names are judged alone: an empty variable counts, the model's and the
// reap key don't, and a key niwa names otherwise does.
func TestWithheldEnvNames(t *testing.T) {
	env := []string{"FOO_TOKEN=", "db_password=" + watchSecretFake, "FOO_TOKEN=" + watchSecretFake, "NIWA_REAP_KEY=x", "NIWA_REAP_KEY_KEY=x",
		"NIWA_CALLER_KEY=x", "ANTHROPIC_API_KEY=x", "PATH=/usr/bin", "ODD.NAME_KEY=x"}
	want := []string{"FOO_TOKEN", "NIWA_CALLER_KEY", "NIWA_REAP_KEY_KEY", "ODD.NAME_KEY", "db_password"}
	if got := withheldEnvNames(env); !slices.Equal(got, want) {
		t.Errorf("withheld = %q, want %q", got, want)
	}
	// A name the sandbox can't take is left out, so the tool hook refuses.
	want = []string{"CLAUDE_CODE_MESSAGING_TOKEN", "CLAUDE_CODE_SESSION_ACCESS_TOKEN", "FOO_TOKEN", "NIWA_CALLER_KEY", "NIWA_REAP_KEY_KEY", "db_password"}
	if got := namesWithheldFromCommands(env); !slices.Equal(got, want) {
		t.Errorf("kept from commands = %q, want %q", got, want)
	}
	if got := unlistedCredentials(env, strings.Join(want, " ")); !slices.Equal(got, []string{"ODD.NAME_KEY"}) {
		t.Errorf("unlisted = %q, want the odd name", got)
	}
}

// What a session's sandbox keeps from its commands and what its tool hook is
// told are the same names, for a review and a document session, and neither
// file nor launch has a value.
func TestLaunchListsWithheldNames(t *testing.T) {
	_, home := setupWatchCharEnv(t)
	prev := reviewHomeDir
	reviewHomeDir = func() (string, error) { return home, nil }
	t.Cleanup(func() { reviewHomeDir = prev })
	t.Setenv("DEPLOY_TOKEN", watchSecretFake)
	t.Setenv("BUILD_KEY", "")
	inst := canonicalTempDir(t)
	want := []string{"BUILD_KEY", "CLAUDE_CODE_MESSAGING_TOKEN", "CLAUDE_CODE_SESSION_ACCESS_TOKEN", "DEPLOY_TOKEN", "NIWA_CALLER_KEY"}
	places, err := newSessionPlaces(t.Context(), filepath.Dir(inst), inst, true, nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(places.Withheld, want) {
		t.Fatalf("withheld = %q, want %q", places.Withheld, want)
	}
	store := watch.KotoStore{Live: filepath.Join(inst, "s"), StoresRoot: inst, KotoHome: inst}
	for name, req := range map[string]launchRequest{
		"review":   testReviewLaunch(inst, "s", "review it", "", true, places, watchLaunchEnv(t.TempDir(), "k")),
		"document": testDocumentLaunch(inst, "s", "decide it", "", inst, store, places, watchLaunchEnv(t.TempDir(), "k")),
	} {
		text := launchedSettings(t, req.Passthrough)
		var doc struct {
			Env     map[string]string
			Sandbox struct {
				Credentials struct{ EnvVars []struct{ Name, Mode string } }
			}
		}
		if err := json.Unmarshal([]byte(text), &doc); err != nil {
			t.Fatal(err)
		}
		if got := doc.Env[watch.WithheldNamesEnv]; got != strings.Join(want, " ") {
			t.Errorf("%s: the hook is told %q, want %q", name, got, want)
		}
		var denied []string
		for _, v := range doc.Sandbox.Credentials.EnvVars {
			if v.Mode == "deny" && !slices.Contains(reviewModelCredentials, v.Name) {
				denied = append(denied, v.Name)
			}
		}
		if !slices.Equal(denied, want) {
			t.Errorf("%s: the sandbox denies %q, want %q", name, denied, want)
		}
		if strings.Contains(text+strings.Join(req.Env, "\n")+strings.Join(req.Passthrough, "\n"), watchSecretFake) {
			t.Errorf("%s: a withheld value is in the launch", name)
		}
	}
}

// TestStageReview_WithholdsSecretNamedEnv drives a whole stage: provisioning
// leaves promoted secrets in the review instance's settings env, the caller's
// environment holds secret-named variables, and the launched session gets
// neither, keeps its model credentials, and the operator is told the names
// withheld from each place, never a value.
func TestStageReview_WithholdsSecretNamedEnv(t *testing.T) {
	root, home := setupWatchCharEnv(t)
	fakes := installWatchCharFakes(t)
	prev := provisionInstanceFunc
	t.Cleanup(func() { provisionInstanceFunc = prev })
	reviewProvisioning := false
	provisionInstanceFunc = func(ctx context.Context, root, cwd, namePrefix, sep string, workers int) (provisionResult, error) {
		reviewProvisioning = isReviewProvisioning(ctx)
		res, err := prev(ctx, root, cwd, namePrefix, sep, workers)
		if err != nil {
			return res, err
		}
		// What an apply that didn't keep to the allowlist would leave: values
		// in the root settings env and a repository's settings.local.json,
		// one of them oddly named rather than secret-shaped.
		writeSettingsEnv := func(rel string, env map[string]string) {
			doc, _ := json.Marshal(map[string]any{"env": env})
			p := filepath.Join(res.Path, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, doc, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := workspace.RecordManagedFile(res.Path, p, nil, false, doc); err != nil {
				t.Fatal(err)
			}
		}
		writeSettingsEnv(".claude/settings.json", map[string]string{
			"GH_TOKEN":             watchSecretFake,
			"KOTO_DECIDER_API_KEY": watchSecretFake,
			"ANTHROPIC_API_KEY":    watchSecretFake,
			"ZEBRA_WIDGET":         oddValue,
		})
		writeSettingsEnv("public/app/.claude/settings.local.json", map[string]string{
			"DEPLOY_SECRET":     watchSecretFake,
			"ANTHROPIC_API_KEY": watchSecretFake,
			"ZEBRA_WIDGET":      oddValue,
		})
		return res, nil
	}
	stubWatchTrust(t, home, false)
	client := newPullHeadServer(t)
	cmd, _, stderr := newWatchCharCmd()
	stubDispatchRand(t, constByteReader(0xab))
	setReviewCallerEnv(t)

	if err := stageReview(cmd, root, root, "", client, watchCharPR, reviewPlan{}); err != nil {
		t.Fatalf("stageReview: %v\nstderr:\n%s", err, stderr.String())
	}
	if len(fakes.launches) != 1 {
		t.Fatalf("launches = %d, want 1", len(fakes.launches))
	}
	if !reviewProvisioning {
		t.Error("the review instance wasn't provisioned on the review allowlist")
	}
	launch := fakes.launches[0]
	for _, kv := range launch.Env {
		n, v, _ := strings.Cut(kv, "=")
		if strings.Contains(v, oddValue) || (strings.Contains(v, watchSecretFake) && !slices.Contains(reviewModelCredentials, n)) {
			t.Errorf("a value off the review allowlist reaches the launch environment as %s", n)
		}
	}
	if hits := instanceFilesHolding(t, fakes.provisioned.path, oddValue); len(hits) > 0 {
		t.Errorf("an oddly named variable reaches files in the review instance: %s", strings.Join(hits, ", "))
	}
	if hits := instanceFilesHolding(t, fakes.provisioned.path, watchSecretFake); len(hits) > 0 {
		t.Errorf("files of the instance holding a value from its settings = %v, want none", hits)
	}
	// The model credential reaches the session through the settings file the
	// launch names, and no value is on the command line.
	for _, arg := range append(slices.Clone(launch.Passthrough), launch.Body) {
		if strings.Contains(arg, watchSecretFake) || strings.Contains(arg, oddValue) || strings.Contains(arg, config.ReapKeyEnv) {
			t.Errorf("a settings value is on the launch's command line")
		}
	}
	launchEnv := settingsEnv(t, launch.Passthrough)
	if launchEnv["ANTHROPIC_API_KEY"] != watchSecretFake || launchEnv["DEPLOY_SECRET"] != nil || launchEnv["ZEBRA_WIDGET"] != nil {
		t.Errorf("the launch's settings file lacks the model credential or holds more than it")
	}
	var procNames []string
	for _, kv := range launch.Env {
		n, _, _ := strings.Cut(kv, "=")
		procNames = append(procNames, n)
	}
	if got := withheldNamesIn(procNames); len(got) > 0 {
		t.Errorf("a secret-named variable reaches the review session's process environment: %s", strings.Join(got, ", "))
	}
	for _, n := range reviewModelCredentials {
		if _, ok := envLookup(launch.Env, n); !ok {
			t.Errorf("the review session lost %s, which it needs to reach the model", n)
		}
	}

	data, err := os.ReadFile(filepath.Join(fakes.provisioned.path, ".claude", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var settings struct {
		Env map[string]string `json:"env"`
	}
	if err := json.Unmarshal(data, &settings); err != nil {
		t.Fatal(err)
	}
	for n := range settings.Env {
		t.Errorf("the instance settings keep %s", n)
	}

	out := stderr.String()
	if strings.Contains(out, watchSecretFake) || strings.Contains(out, oddValue) {
		t.Errorf("the stage printed a withheld value")
	}
	wantSettings := "niwa watch: kept 4 variable(s) off the review allowlist from the instance settings out of the review session for acme/widget#7: DEPLOY_SECRET, GH_TOKEN, KOTO_DECIDER_API_KEY, ZEBRA_WIDGET\n"
	if !strings.Contains(out, wantSettings) {
		t.Errorf("stderr lacks %q:\n%s", wantSettings, out)
	}
	envLine := ""
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "from your environment out of the review session for acme/widget#7: ") {
			envLine = line
		}
	}
	for _, n := range []string{"GH_TOKEN", "GITHUB_TOKEN", "DEPLOY_SECRET", "AWS_ACCESS_KEY_ID", "OPENAI_API_KEY", "db_password"} {
		if !strings.Contains(envLine, n) {
			t.Errorf("the environment line doesn't name %s: %q", n, envLine)
		}
	}
	for _, n := range reviewModelCredentials {
		if strings.Contains(envLine, " "+n) {
			t.Errorf("the environment line names the kept %s: %q", n, envLine)
		}
	}
}

// TestContinueReview_WithholdsSecretNamedEnv: a review's continuation wake is
// withheld the secret-named variables its stage was, and keeps the model
// credentials.
func TestContinueReview_WithholdsSecretNamedEnv(t *testing.T) {
	f := newWatchContinueFixture(t, true, nil)
	setReviewCallerEnv(t)
	out, _, err := f.run(t)
	if err != nil {
		t.Fatalf("continueReview: %v\nstdout:\n%s", err, out)
	}
	if len(f.wakeEnvs) != 1 {
		t.Fatalf("wake environments recorded = %d, want 1", len(f.wakeEnvs))
	}
	var names []string
	for _, kv := range f.wakeEnvs[0] {
		n, _, _ := strings.Cut(kv, "=")
		names = append(names, n)
	}
	if got := withheldNamesIn(names); len(got) > 0 {
		t.Errorf("a secret-named variable reaches the review session's wake: %s", strings.Join(got, ", "))
	}
	for _, n := range reviewModelCredentials {
		if _, ok := envValue(t, f.wakeEnvs[0], n); !ok {
			t.Errorf("the wake lost %s, which the session needs to reach the model", n)
		}
	}
}

// TestLaunchEnv_WithholdOnlyWhenAsked: only watch withholds. A CLI wake
// (resume, retask, the observer) and a dispatch keep the caller's environment
// as before, and the report lists each withheld name once, letter case kept.
func TestLaunchEnv_WithholdOnlyWhenAsked(t *testing.T) {
	base := []string{"GH_TOKEN=" + watchSecretFake, "ANTHROPIC_API_KEY=" + watchSecretFake, "HOME=/h"}
	if v, _ := envLookup(launchplan.ResumeEnv(base, nil, nil), "GH_TOKEN"); v != watchSecretFake {
		t.Errorf("launchplan.ResumeEnv withheld GH_TOKEN without being asked")
	}
	proc, _ := launchplan.ShapeEnv(base, launchplan.EnvShape{})
	if _, ok := envLookup(proc, "GH_TOKEN"); !ok {
		t.Errorf("a dispatch's shaping withheld GH_TOKEN without being asked")
	}
	proc, _ = launchplan.ShapeEnv(base, launchplan.EnvShape{WithholdCredentials: true, ReapKey: "watch-reap-key"})
	if _, ok := envLookup(proc, "GH_TOKEN"); ok {
		t.Errorf("WithholdCredentials kept GH_TOKEN")
	}
	for _, n := range []string{"ANTHROPIC_API_KEY", "HOME", config.ReapKeyEnv} {
		if _, ok := envLookup(proc, n); !ok {
			t.Errorf("WithholdCredentials removed %s", n)
		}
	}
	if got := withheldEnvNames(append(base, "GH_TOKEN=again", "aws_region=x")); !slices.Equal(got, []string{"GH_TOKEN", "aws_region"}) {
		t.Errorf("withheldEnvNames = %q", got)
	}
}
