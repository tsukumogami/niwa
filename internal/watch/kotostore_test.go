package watch

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// testKotoStore names a store for handle h1 under a temp host directory, with
// the developer's koto home beside it, and creates it.
func testKotoStore(t *testing.T) KotoStore {
	t.Helper()
	home := t.TempDir()
	s, err := NewKotoStore(home, filepath.Join(home, "ws"), filepath.Join(home, ".koto"), "doc_alpha-1a2b3c4d")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Create(); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestNewKotoStore_PathsAndRefusals(t *testing.T) {
	home := t.TempDir()
	s, err := NewKotoStore(home, filepath.Join(home, "ws"), filepath.Join(home, ".koto"), "doc_alpha-1a2b3c4d")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(s.Live) != "live" || filepath.Base(s.Dir()) != "doc_alpha-1a2b3c4d" || filepath.Dir(s.Dir()) != s.StoresRoot {
		t.Errorf("store paths = %+v; want <stores>/doc_alpha-1a2b3c4d/live", s)
	}
	if filepath.Base(s.StoresRoot) != KotoStoresDirName || !strings.HasPrefix(s.StoresRoot, filepath.Join(home, ".niwa")+string(os.PathSeparator)) {
		t.Errorf("stores root %s isn't ~/.niwa/w-<key>/%s", s.StoresRoot, KotoStoresDirName)
	}
	for _, h := range []string{"", "..", "../x", "a/b", "A", "-a", strings.Repeat("a", 129)} {
		if _, err := NewKotoStore(home, filepath.Join(home, "ws"), filepath.Join(home, ".koto"), h); err == nil {
			t.Errorf("handle %q accepted", h)
		}
	}
	if _, err := NewKotoStore(home, filepath.Join(home, "ws"), "relative/koto", "h1"); err == nil {
		t.Error("a relative koto home accepted")
	}
}

// The document settings hold exactly one write path outside the instance,
// the store's live/ directory, with each of koto's trust and identity files
// denied under it, and the rest of the review settings.
func TestApplyDocumentSettings_StoreIsTheOnlyAddedWritePath(t *testing.T) {
	inst := t.TempDir()
	store := testKotoStore(t)
	if err := ApplyDocumentSettings(inst, false, store); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(inst, ".claude", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Sandbox struct {
			Enabled    bool `json:"enabled"`
			Filesystem struct {
				AllowWrite []string `json:"allowWrite"`
				DenyWrite  []string `json:"denyWrite"`
				DenyRead   []string `json:"denyRead"`
			} `json:"filesystem"`
		} `json:"sandbox"`
		Permissions struct {
			Deny []string `json:"deny"`
		} `json:"permissions"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if !doc.Sandbox.Enabled {
		t.Error("the document settings don't enable the sandbox")
	}
	if got := doc.Sandbox.Filesystem.AllowWrite; len(got) != 1 || got[0] != store.Live {
		t.Errorf("allowWrite = %v; want only %s", got, store.Live)
	}
	for _, n := range []string{"config.toml", "trust.toml", "owner/", "host-id", ".host-id.*", "prompt-uses/"} {
		want := filepath.Join(store.Live, strings.TrimSuffix(n, "/"))
		if !slices.Contains(doc.Sandbox.Filesystem.DenyWrite, want) {
			t.Errorf("denyWrite lacks %s: %v", want, doc.Sandbox.Filesystem.DenyWrite)
		}
	}
	for _, p := range []string{store.KotoHome, store.StoresRoot} {
		if !slices.Contains(doc.Sandbox.Filesystem.DenyRead, p) {
			t.Errorf("denyRead lacks %s: %v", p, doc.Sandbox.Filesystem.DenyRead)
		}
	}
	if !slices.Contains(doc.Permissions.Deny, WebFetchDenyRule) {
		t.Errorf("permissions.deny lacks %s: %v", WebFetchDenyRule, doc.Permissions.Deny)
	}
	if !strings.Contains(string(data), "--store "+shellQuote(store.Live)) {
		t.Error("the filesystem guard hook isn't given the store's live/ directory")
	}

	var merged map[string]any
	if err := json.Unmarshal(data, &merged); err != nil {
		t.Fatal(err)
	}
	if err := VerifyDocumentSettings(merged, inst, false, store); err != nil {
		t.Errorf("VerifyDocumentSettings on what ApplyDocumentSettings wrote: %v", err)
	}
	// A review's check refuses the same document: a review holds no write
	// path outside its instance.
	if err := VerifyReviewSettings(merged, inst, true, false); err == nil {
		t.Error("VerifyReviewSettings accepted a sandbox filesystem block")
	}
	// A second write path is refused.
	sb := merged["sandbox"].(map[string]any)
	fsb := sb["filesystem"].(map[string]any)
	fsb["allowWrite"] = append(fsb["allowWrite"].([]any), filepath.Join(store.StoresRoot, "other"))
	if err := VerifyDocumentSettings(merged, inst, false, store); err == nil {
		t.Error("VerifyDocumentSettings accepted a second write path")
	}
}

// With synthetic tool input, the guard hook refuses a Write to each of koto's
// trust and identity files in live/ and to any other path outside the
// instance, and allows a Write inside live/ and inside the instance.
func TestGuardFSDecisionStore_KotoStore(t *testing.T) {
	inst := t.TempDir()
	store := testKotoStore(t)
	write := func(path string, ask bool) int {
		t.Helper()
		in, _ := json.Marshal(map[string]any{"tool_name": "Write", "tool_input": map[string]any{"file_path": path}})
		return GuardFSDecisionStore(strings.NewReader(string(in)), &strings.Builder{}, &strings.Builder{}, inst, store.Live, ask)
	}
	for _, ask := range []bool{false, true} {
		for _, p := range []string{
			filepath.Join(store.Live, "config.toml"),
			filepath.Join(store.Live, "trust.toml"),
			filepath.Join(store.Live, "owner", "key"),
			filepath.Join(store.Live, "host-id"),
			filepath.Join(store.Live, ".host-id.123.ab"),
			filepath.Join(store.Live, "prompt-uses", "x"),
			filepath.Join(store.Live, "Trust.TOML"),
		} {
			if got := write(p, ask); got != 2 {
				t.Errorf("ask=%v: a Write to %s = %d; want 2 (denied)", ask, p, got)
			}
		}
	}
	for _, p := range []string{
		filepath.Join(store.Dir(), "decided", "sessions", "s", "state"),
		filepath.Join(store.StoresRoot, "other", "live", "x"),
		filepath.Join(filepath.Dir(inst), "elsewhere"),
		store.KotoHome + "/owner/key",
		filepath.Join(store.Live, "..", "decided", "x"),
	} {
		if got := write(p, false); got != 2 {
			t.Errorf("a Write to %s = %d; want 2 (denied)", p, got)
		}
	}
	for _, p := range []string{
		filepath.Join(store.Live, "sessions", "doc-wf", "koto-doc-wf.state.jsonl"),
		filepath.Join(store.Live, "cache", "t.json"),
		filepath.Join(inst, "notes.md"),
		"draft.md",
	} {
		if got := write(p, false); got != 0 {
			t.Errorf("a Write to %s = %d; want 0 (allowed)", p, got)
		}
	}
}

func TestCheckKotoVersion(t *testing.T) {
	prev := KotoVersionFunc
	t.Cleanup(func() { KotoVersionFunc = prev })
	for line, ok := range map[string]bool{
		"koto 0.49.0 (b37fa68 2026-12-13T19:20:57Z)": true,
		"koto 0.49.7":    true,
		"koto 0.48.9":    false,
		"koto 0.50.0":    false,
		"koto 1.0.0":     false,
		"not koto":       false,
		"koto 0.49":      false,
		"koto 0.49.0-rc": true,
	} {
		KotoVersionFunc = func(context.Context) (string, error) { return line, nil }
		err := CheckKotoVersion(context.Background())
		if ok != (err == nil) {
			t.Errorf("%q: err = %v; want ok=%v", line, err, ok)
			continue
		}
		if err != nil {
			if !errors.Is(err, ErrKotoVersion) || !strings.Contains(err.Error(), KotoMinVersion) || !strings.Contains(err.Error(), KotoMaxVersion) {
				t.Errorf("%q: the refusal doesn't name the supported range: %v", line, err)
			}
		}
	}
	KotoVersionFunc = func(context.Context) (string, error) { return "koto 0.51.2", nil }
	if err := CheckKotoVersion(context.Background()); err == nil || !strings.Contains(err.Error(), "0.51.2") {
		t.Errorf("the refusal doesn't name the installed version: %v", err)
	}
	KotoVersionFunc = func(context.Context) (string, error) { return "", errors.New("not found") }
	if err := CheckKotoVersion(context.Background()); !errors.Is(err, ErrKotoVersion) {
		t.Errorf("a missing koto: err = %v; want ErrKotoVersion", err)
	}
}
