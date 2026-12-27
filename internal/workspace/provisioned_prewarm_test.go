package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// These tests check which settings.local.json an apply records after its
// plugin pre-warm: one that holds only what niwa put there, and no other.
// Failures name a case or a path, never the file's content.

// prewarmConfigTOML declares two plugins and two GitHub marketplaces, one
// pinned and one tracking its default branch, beside the hooks-side settings
// niwa writes to settings.json, none of which reach settings.local.json.
const prewarmConfigTOML = `
[claude]
plugins = ["one@pinned", "two@branch"]

[claude.settings]
permissions = "bypass"

[claude.env.vars]
DEMO = "a&b"

[[claude.marketplaces]]
source = "testorg/pinned"
track = "v2"

[[claude.marketplaces]]
source = "testorg/branch"
track = "main"
`

const (
	pinnedV1    = `"pinned":{"source":{"source":"github","repo":"testorg/pinned","ref":"v1"}}`
	pinnedV2    = `"pinned":{"source":{"source":"github","repo":"testorg/pinned","ref":"v2"}}`
	branchEntry = `"branch":{"source":{"source":"github","repo":"testorg/branch"}}`
	bothPlugins = `"enabledPlugins":{"one@pinned":true,"two@branch":true}`

	// recordedV1 is the file as an earlier run left it, generatedV2 what the
	// pre-warm generates for prewarmConfigTOML.
	recordedV1  = `{` + bothPlugins + `,"extraKnownMarketplaces":{` + pinnedV1 + `,` + branchEntry + `}}`
	generatedV2 = `{` + bothPlugins + `,"extraKnownMarketplaces":{` + pinnedV2 + `,` + branchEntry + `}}`
)

// prewarmFixture is an instance created with prewarmConfigTOML.
func prewarmFixture(t *testing.T) (*trustFixture, string, func()) {
	t.Helper()
	f := newTrustFixture(t)
	cfg := f.writeConfig(t, prewarmConfigTOML)
	f.mustCreate(t, cfg)
	path := filepath.Join(f.instanceRoot, filepath.FromSlash(ProvisionedLocalSettingsRel))
	return f, path, func() {
		t.Helper()
		f.freshOutput()
		out := f.mustApply(t, cfg)
		// Values only the file holds: the config's own plugin names may be
		// printed by other steps.
		for _, word := range []string{"secret-setting", "old@gone", "someone/branch", "planted@pinned"} {
			if strings.Contains(out, word) {
				t.Errorf("the apply's output names a setting of the file")
			}
		}
	}
}

func writeSettings(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// recorded reports whether the state holds a record matching the file now.
func recorded(t *testing.T, root, path string) bool {
	t.Helper()
	mf, ok := provisionedEntry(t, root, path)
	if !ok {
		return false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return mf.ContentHash == HashBytes(data)
}

func TestApplyPrewarm_RecordsOnlyWhatNiwaWrote(t *testing.T) {
	// extra adds a leftover the config no longer declares. A recorded file
	// may hold one; only the exact-match rule refuses it.
	extra := func(body string) string {
		return strings.Replace(body, `"enabledPlugins":{`, `"enabledPlugins":{"old@gone":true,`, 1)
	}
	// oldRef gives the marketplace declared without a ref the one it had.
	oldRef := func(body string) string {
		return strings.Replace(body, `"repo":"testorg/branch"`, `"repo":"testorg/branch","ref":"v0"`, 1)
	}
	top := func(body, member string) string { return strings.TrimSuffix(body, "}") + "," + member + "}" }

	tests := []struct {
		name string
		// record is what provisioning recorded, "" for no record.
		record string
		// before is what the file holds when the apply starts, after what
		// the pre-warm leaves.
		before, after string
		want          bool
	}{
		{"a new version", recordedV1, recordedV1, generatedV2, true},
		{"a new version beside a leftover", extra(recordedV1), extra(recordedV1), extra(generatedV2), true},
		{"other spacing and key order", extra(recordedV1), extra(recordedV1),
			" {\n \"extraKnownMarketplaces\":{" + branchEntry + `,` + pinnedV2 + `},"enabledPlugins":{"two@branch":true,"one@pinned":true,"old@gone":true}}`, true},
		{"a newly declared plugin", `{"enabledPlugins":{"old@gone":true}}`, `{"enabledPlugins":{"old@gone":true}}`, extra(generatedV2), true},
		{"a pre-warm that stopped part way", `{"enabledPlugins":{"old@gone":true}}`, `{"enabledPlugins":{"old@gone":true}}`, `{"enabledPlugins":{"old@gone":true,"one@pinned":true}}`, true},
		{"an old ref the merge kept", oldRef(recordedV1), oldRef(recordedV1), oldRef(generatedV2), true},

		{"edited before the pre-warm", recordedV1, top(recordedV1, `"secret-setting":1`), top(generatedV2, `"secret-setting":1`), false},
		{"a leftover edited in before the pre-warm", recordedV1, extra(recordedV1), extra(generatedV2), false},
		{"a setting added during it", recordedV1, recordedV1, top(generatedV2, `"secret-setting":1`), false},
		{"a setting changed during it", top(recordedV1, `"secret-setting":1`), top(recordedV1, `"secret-setting":1`), top(generatedV2, `"secret-setting":2`), false},
		{"a large number changed during it", top(recordedV1, `"secret-setting":9007199254740992`), top(recordedV1, `"secret-setting":9007199254740992`), top(generatedV2, `"secret-setting":9007199254740993`), false},
		{"a setting removed during it", top(extra(recordedV1), `"secret-setting":1`), top(extra(recordedV1), `"secret-setting":1`), extra(generatedV2), false},
		{"an undeclared plugin added during it", recordedV1, recordedV1, extra(generatedV2), false},
		{"a leftover turned off during it", extra(recordedV1), extra(recordedV1), strings.Replace(extra(generatedV2), `"old@gone":true`, `"old@gone":false`, 1), false},
		{"a plugin turned off during it", recordedV1, recordedV1, strings.Replace(generatedV2, `"one@pinned":true`, `"one@pinned":false`, 1), false},
		{"another marketplace source during it", recordedV1, recordedV1, strings.Replace(generatedV2, "testorg/branch", "someone/branch", 1), false},
		{"another ref during it", recordedV1, recordedV1, strings.Replace(generatedV2, `"v2"`, `"v9"`, 1), false},
		{"a marketplace subkey added during it", recordedV1, recordedV1, strings.Replace(generatedV2, `"ref":"v2"}`, `"ref":"v2"},"autoUpdate":true`, 1), false},
		{"a leftover removed during it", extra(recordedV1), extra(recordedV1), generatedV2, true},
		{"nested too deep", recordedV1, recordedV1, strings.Repeat(`{"a":`, 2_000_000), false},
		{"a key named twice", recordedV1, recordedV1, top(generatedV2, bothPlugins), false},
		{"a nested key named twice", recordedV1, recordedV1, strings.Replace(generatedV2, `"one@pinned":true`, `"one@pinned":false,"one@pinned":true`, 1), false},
		{"invalid JSON", recordedV1, recordedV1, generatedV2 + "x", false},
		{"cut short", recordedV1, recordedV1, strings.TrimSuffix(generatedV2, "}"), false},
		{"not an object", recordedV1, recordedV1, `[]`, false},

		{"no record, exactly generated", "", recordedV1, generatedV2, true},
		{"a stale record, exactly generated", `{"enabledPlugins":{}}`, recordedV1, generatedV2, true},
		{"no record, a leftover plugin", "", extra(recordedV1), extra(generatedV2), false},
		{"no record, another setting", "", top(recordedV1, `"secret-setting":1`), top(generatedV2, `"secret-setting":1`), false},
		{"no record, a plugin missing", "", recordedV1, strings.Replace(generatedV2, `,"two@branch":true`, "", 1), false},
		{"no record, an old version", "", recordedV1, recordedV1, false},
		{"no record, an old ref the merge kept", "", oldRef(recordedV1), oldRef(generatedV2), false},
		{"no record, a marketplace missing", "", recordedV1, strings.Replace(generatedV2, `,`+branchEntry, "", 1), false},
		{"no record, an empty section", "", recordedV1, `{"enabledPlugins":{}}`, false},
		{"no record, an empty file", "", recordedV1, ``, false},
		{"no record, an empty object", "", recordedV1, `{}`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, path, apply := prewarmFixture(t)
			if tt.record != "" {
				recordProvisioned(t, f.instanceRoot, tt.record)
			}
			writeSettings(t, path, tt.before)
			f.applier.PrewarmDeclaredPlugins = func(context.Context, string, *Reporter, bool) { writeSettings(t, path, tt.after) }

			apply()

			if got := recorded(t, f.instanceRoot, path); got != tt.want {
				t.Errorf("recorded = %v, want %v", got, tt.want)
			}
			data, err := os.ReadFile(path)
			if err != nil || string(data) != tt.after {
				t.Errorf("the apply changed or removed the file (read error %v)", err)
			}
		})
	}
}

// Expected settings come from this run, not from the settings.json on disk,
// which a session can write to.
func TestApplyPrewarm_ASettingsFileOnDiskVouchesForNothing(t *testing.T) {
	f, path, apply := prewarmFixture(t)
	recordProvisioned(t, f.instanceRoot, recordedV1)
	f.applier.PrewarmDeclaredPlugins = func(_ context.Context, root string, _ *Reporter, _ bool) {
		body := strings.Replace(generatedV2, `"enabledPlugins":{`, `"enabledPlugins":{"planted@pinned":true,`, 1)
		writeSettings(t, filepath.Join(root, ".claude", "settings.json"), body)
		writeSettings(t, path, body)
	}
	apply()
	if recorded(t, f.instanceRoot, path) {
		t.Error("the apply recorded a plugin only the settings.json on disk declares")
	}
}

// A link is never followed, before the pre-warm or after it.
func TestApplyPrewarm_ALinkIsNotRecorded(t *testing.T) {
	f, path, apply := prewarmFixture(t)
	recordProvisioned(t, f.instanceRoot, recordedV1)
	elsewhere := filepath.Join(t.TempDir(), "elsewhere.json")
	writeSettings(t, elsewhere, generatedV2)
	f.applier.PrewarmDeclaredPlugins = func(context.Context, string, *Reporter, bool) {
		if err := os.Remove(path); err != nil {
			t.Error(err)
		}
		if err := os.Symlink(elsewhere, path); err != nil {
			t.Error(err)
		}
	}
	apply()
	if _, ok := provisionedEntry(t, f.instanceRoot, path); ok {
		t.Error("the apply recorded a link")
	}
}

// A run without a pre-warm records nothing new.
func TestApplyPrewarm_SkippedRecordsNothing(t *testing.T) {
	f, path, apply := prewarmFixture(t)
	writeSettings(t, path, generatedV2)
	f.applier.SkipPluginInstall = true
	f.applier.PrewarmDeclaredPlugins = func(context.Context, string, *Reporter, bool) {}
	apply()
	if _, ok := provisionedEntry(t, f.instanceRoot, path); ok {
		t.Error("an apply that skipped the pre-warm recorded the file")
	}
}

// An apply that can't save its state, and one stopped during the pre-warm,
// leave the record as it was. It no longer matches the file, so the instance
// is kept. The next apply that finishes frees it when the file is exactly as
// generated, as it is here.
func TestApplyPrewarm_AFailedOrStoppedApplyRecordsNothing(t *testing.T) {
	for _, stopped := range []bool{false, true} {
		name := "failed"
		if stopped {
			name = "stopped"
		}
		t.Run(name, func(t *testing.T) {
			f, path, apply := prewarmFixture(t)
			recordProvisioned(t, f.instanceRoot, recordedV1)
			cfg := f.writeConfig(t, prewarmConfigTOML)
			f.applier.PrewarmDeclaredPlugins = func(context.Context, string, *Reporter, bool) {
				writeSettings(t, path, generatedV2)
				if stopped {
					panic("stopped")
				}
			}
			f.applier.saveState = func(string, *InstanceState) error { return errors.New("no space") }
			func() {
				defer func() {
					if r := recover(); r != nil && r != "stopped" {
						panic(r)
					}
				}()
				if _, err := f.applyAt(t, cfg, f.instanceRoot); err == nil {
					t.Error("the apply didn't fail, so this test proves nothing")
				}
			}()
			mf, ok := provisionedEntry(t, f.instanceRoot, path)
			if !ok || mf.ContentHash != HashBytes([]byte(recordedV1)) {
				t.Error("the apply changed the record it couldn't save")
			}
			if recorded(t, f.instanceRoot, path) {
				t.Error("the record matches a file the apply couldn't vouch for")
			}

			// The next apply that finishes records what the pre-warm wrote.
			f.applier.saveState = nil
			f.applier.PrewarmDeclaredPlugins = func(context.Context, string, *Reporter, bool) {}
			apply()
			if !recorded(t, f.instanceRoot, path) {
				t.Error("the next finished apply didn't record the generated file")
			}
		})
	}
}

// A settings file the pipeline produced already has the pipeline's record, so
// the pre-warm adds no second one.
func TestWatchPrewarm_AProducedFileIsLeftToThePipeline(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, filepath.FromSlash(ProvisionedLocalSettingsRel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	writeSettings(t, path, generatedV2)
	declared, ok := decodeSettings([]byte(generatedV2))
	if !ok {
		t.Fatal("the generated settings don't parse")
	}
	for _, produced := range []bool{false, true} {
		result := &pipelineResult{prewarmDeclared: declared}
		if produced {
			result.managedFiles = []ManagedFile{{Path: path, ContentHash: HashBytes([]byte(generatedV2))}}
		}
		carryProvisionedFiles(root, &InstanceState{}, result, watchPrewarm(root, &InstanceState{}, result).written())
		if len(result.managedFiles) != 1 || result.managedFiles[0].Provisioned == produced {
			t.Errorf("produced %v: got %d records, want one, the pipeline's only when it produced the file", produced, len(result.managedFiles))
		}
	}
}

func TestMarketplaceExplained(t *testing.T) {
	entry := func(source map[string]any, more ...any) map[string]any {
		m := map[string]any{"source": source}
		for i := 0; i < len(more); i += 2 {
			m[more[i].(string)] = more[i+1]
		}
		return m
	}
	src := func(ref string) map[string]any {
		s := map[string]any{"source": "github", "repo": "o/r"}
		if ref != "" {
			s["ref"] = ref
		}
		return s
	}
	tests := []struct {
		name           string
		was, now, want any
		ok             bool
	}{
		{"new entry", nil, entry(src("v2")), entry(src("v2"), "autoUpdate", true), true},
		{"replaced", entry(src("v1")), entry(src("v2")), entry(src("v2")), true},
		{"subkey kept", entry(src("v1"), "k", "x"), entry(src("v2"), "k", "x"), entry(src("v2")), true},
		{"old ref kept by a merge", entry(src("v1"), "k", "x"), entry(src("v1"), "k", "x"), entry(src("")), true},
		{"subkey removed", entry(src("v1"), "k", "x"), entry(src("v2")), entry(src("v2")), false},
		{"subkey changed", entry(src("v1"), "k", "x"), entry(src("v2"), "k", "y"), entry(src("v2")), false},
		{"a ref nobody declared", entry(src("")), entry(src("v9")), entry(src("")), false},
		{"nothing declared", nil, entry(src("v2")), nil, false},
	}
	for _, tt := range tests {
		if got := marketplaceExplained(tt.was, tt.now, tt.want); got != tt.ok {
			t.Errorf("%s: got %v, want %v", tt.name, got, tt.ok)
		}
	}
}

// A directory marketplace inside the instance takes its name from a manifest
// a session could have written, so nothing is expected of it. One outside
// the instance is, and may be missing from the file.
func TestPrewarmDeclarations_DirectoryMarketplaces(t *testing.T) {
	const root = "/ws/inst"
	dir := func(path string) map[string]any {
		return map[string]any{"source": map[string]any{"source": "directory", "path": path}, "autoUpdate": false}
	}
	declared := prewarmDeclarations(map[string]any{
		"hooks":                   map[string]any{"x": 1},
		enabledPluginsKey:         map[string]any{"one@out": true},
		extraKnownMarketplacesKey: map[string]any{"in": dir(root + "/public/tools"), "out": dir("/ws/.niwa/marketplaces/tools/current"), "beside": dir("/ws/inst-2/tools")},
	}, root)
	marketplaces, _ := section(declared, extraKnownMarketplacesKey)
	if len(declared) != 2 || len(marketplaces) != 2 || marketplaces["in"] != nil {
		t.Fatalf("got %d sections and %d marketplaces, want 2 and 2 without the one inside", len(declared), len(marketplaces))
	}
	plugins := map[string]any{"one@out": true}
	file := func(names ...string) map[string]any {
		doc := map[string]any{enabledPluginsKey: plugins}
		if len(names) > 0 {
			m := map[string]any{}
			for _, n := range names {
				path := "/ws/.niwa/marketplaces/tools/current"
				if n == "in" {
					path = root + "/public/tools"
				}
				m[n] = map[string]any{"source": map[string]any{"source": "directory", "path": path}}
			}
			doc[extraKnownMarketplacesKey] = m
		}
		return doc
	}
	if !generatedByPrewarm(file(), declared) || !generatedByPrewarm(file("out"), declared) {
		t.Error("a file the pre-warm generates wasn't recognized")
	}
	if generatedByPrewarm(file("out", "in"), declared) {
		t.Error("a marketplace inside the instance was vouched for")
	}
}
