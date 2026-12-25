package watch

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// launchKinds are the three kinds of session a launch file is written for.
// guards is how many of its hooks run niwa.
func launchKinds(t *testing.T, inst string) map[string]launchKind {
	t.Helper()
	store := testKotoStore(t)
	return map[string]launchKind{
		"review":             {testReadPlaces(inst), nil, true, 2},
		"review, no sandbox": {testPlainPlaces(inst), nil, false, 2},
		"document":           {testDocumentPlaces(inst, store), &store, true, 3},
	}
}

type launchKind struct {
	places  *ReadPlaces
	store   *KotoStore
	sandbox bool
	guards  int
}

// The hooks a session runs with are in its launch file, each one the settings
// check asks for and no other, with the mode and the WebFetch deny.
func TestLaunchFileHoldsTheHooksAndLimits(t *testing.T) {
	inst := t.TempDir()
	for name, k := range launchKinds(t, inst) {
		doc := copyJSON(t, ReviewLaunchSettings(inst, k.store, k.places))
		hooks := containedHooks(inst, k.sandbox, k.store != nil, k.places.Plugin)
		for _, h := range hooks {
			if !hasPreToolUseHook(doc, h.matcher, h.command) {
				t.Errorf("%s: the launch file lacks the %s hook", name, h.name)
			}
		}
		if got := preToolUseEntries(doc); len(got) != len(hooks) {
			t.Errorf("%s: the launch file holds %d hooks, want %d", name, len(got), len(hooks))
		}
		perms := map[string]any{"defaultMode": ReviewPermissionMode}
		if k.sandbox {
			perms["deny"] = append([]string{WebFetchDenyRule}, k.places.Keys...)
		}
		if !sameJSON(doc["permissions"], perms) || doc["disableAllHooks"] != false {
			t.Errorf("%s: permissions = %v, disableAllHooks = %v", name, doc["permissions"], doc["disableAllHooks"])
		}
	}
}

// Every hook in the launch file that runs niwa refuses the call when that niwa
// is gone, with the one exit code Claude Code takes as a refusal.
func TestLaunchFileHooksRefuseWithoutTheirNiwa(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "niwa-1.0.0", "niwa")
	t.Cleanup(SetGuardBinPath(gone))
	inst := t.TempDir()
	for name, k := range launchKinds(t, inst) {
		seen := 0
		for _, e := range preToolUseEntries(copyJSON(t, ReviewLaunchSettings(inst, k.store, k.places))) {
			cmd := hookCommand(e.(map[string]any))
			if !strings.Contains(cmd, gone) {
				continue
			}
			seen++
			if code, _, _ := runHookCommand(t, cmd, bashPayload(t, "git status")); code != 2 {
				t.Errorf("%s: exit %d, want 2, from %s", name, code, cmd)
			}
		}
		if seen != k.guards {
			t.Errorf("%s: %d hooks run niwa, want %d", name, seen, k.guards)
		}
	}
}

// The file holds the hooks and the limits because the option leaves the
// instance's settings out: neither passes without the other, after an upgrade
// as well.
func TestLaunchFileAndSettingSourcesGoTogether(t *testing.T) {
	t.Cleanup(SetGuardBinPath("/old/niwa"))
	inst := t.TempDir()
	p := testReadPlaces(inst)
	full := testLaunchText(inst, `{}`, nil, p)
	check := func(doc string, sources ...string) error {
		opts := append([]string{"--permission-mode", ReviewPermissionMode, "--strict-mcp-config"}, sources...)
		return CheckReviewSavedOptions(putLaunchOption(t, p, append(opts, "--settings", doc)), inst, true, p)
	}
	for _, niwa := range []string{"/old/niwa", "/new/niwa"} {
		SetGuardBinPath(niwa)
		if err := check(full, SettingSourcesFlag, SettingSources); err != nil {
			t.Errorf("%s: both together: %v", niwa, err)
		}
		if err := check(full); err == nil || !strings.Contains(err.Error(), SettingSourcesFlag) {
			t.Errorf("%s: the file without the option: %v, want a refusal naming it", niwa, err)
		}
		for _, key := range []string{"hooks", "permissions", "disableAllHooks"} {
			doc := copyJSON(t, json.RawMessage(full))
			delete(doc, key)
			b, err := json.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
			if err := check(string(b), SettingSourcesFlag, SettingSources); err == nil {
				t.Errorf("%s: the option passed with a file without %s", niwa, key)
			}
		}
	}
}

// After an upgrade a wake writes this niwa's hooks into the launch file. Its
// env stays, the file stays the user's alone, and its hash is the recorded one.
func TestRenewLaunchSettings(t *testing.T) {
	t.Cleanup(SetGuardBinPath("/old/niwa"))
	inst := t.TempDir()
	p := testReadPlaces(inst)
	const env = `{"K":"made-up","OTHER":"made-up-2"}`
	putLaunchText(t, p, testLaunchText(inst, env, nil, p))
	staged, before := *p, fileText(t, p.Settings)
	if err := p.RenewLaunchSettings(inst); err != nil || fileText(t, p.Settings) != before {
		t.Errorf("the niwa that wrote the file changed it (err %v)", err)
	}

	SetGuardBinPath("/new/niwa")
	if err := p.RenewLaunchSettings(inst); err != nil {
		t.Fatal(err)
	}
	got := fileText(t, p.Settings)
	if strings.Contains(got, "/old/niwa") || !sameJSON(json.RawMessage(got), json.RawMessage(testLaunchText(inst, env, nil, p))) {
		t.Errorf("the renewed file holds %s", got)
	}
	if info, err := os.Stat(p.Settings); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the renewed file: %v (err %v), want mode 0600", info, err)
	}
	if err := p.CheckLaunchFile(); err != nil || p.Guard != "/new/niwa" {
		t.Errorf("the record after the renewal: guard %q, %v", p.Guard, err)
	}
	// A niwa killed before it saved the record leaves the staged one, which
	// the new file doesn't fit: every wake refuses, as for changed settings.
	if err := staged.RenewLaunchSettings(inst); err == nil || !strings.Contains(err.Error(), "isn't as niwa wrote it") {
		t.Errorf("the new file against the staged record: %v, want a refusal", err)
	}
}

// No refusal over the launch file gives a value it holds, whatever is wrong
// with it, since a model credential can be among them.
func TestLaunchFileErrorsGiveNoValue(t *testing.T) {
	const secret = "31337.25"
	t.Cleanup(SetGuardBinPath("/old/niwa"))
	inst := t.TempDir()
	p := testReadPlaces(inst)
	check := func(what string, err error) {
		t.Helper()
		if err == nil || strings.Contains(err.Error(), "31337") {
			t.Errorf("%s: err = %v, want a refusal without the value", what, err)
		}
	}
	check("not encodable", p.WriteLaunchSettings(map[string]any{"env": map[string]any{"K": failingValue{secret}}}))
	for name, text := range map[string]string{
		"cut off":       `{"env":{"K":"` + secret + `"`,
		"not an object": `"` + secret + `"`,
		"a number":      secret,
	} {
		SetGuardBinPath("/old/niwa")
		check(name+", the option", CheckLaunchSettings([]string{"--settings", putLaunchText(t, p, text)}, inst, nil, p))
		SetGuardBinPath("/new/niwa")
		check(name+", the renewal", p.RenewLaunchSettings(inst))
	}
	putLaunchText(t, p, testLaunchText(inst, `{"K":"`+secret+`"}`, nil, p))
	putAt(t, p.Settings, fileText(t, p.Settings)+" ")
	check("changed, the renewal", p.RenewLaunchSettings(inst))
	mustRemove(t, p.Settings)
	check("gone, the renewal", p.RenewLaunchSettings(inst))
}

// failingValue can't be encoded, and the error quotes it.
type failingValue struct{ v string }

func (f failingValue) MarshalJSON() ([]byte, error) { return nil, errors.New(f.v) }
