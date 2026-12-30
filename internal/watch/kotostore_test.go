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

// RemoveLive removes live/ whether decide sealed it or not, and leaves
// decided/ and everything in it as it was. A missing live/ is no error, and a
// link planted as live/ is removed without touching what it points at.
func TestKotoStore_RemoveLive(t *testing.T) {
	for _, sealed := range []bool{false, true} {
		t.Run(map[bool]string{false: "unsealed", true: "sealed"}[sealed], func(t *testing.T) {
			s := testKotoStore(t)
			write := func(p, body string) {
				t.Helper()
				if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			write(filepath.Join(s.Live, "sessions", "w", "koto-w.state.jsonl"), "live state\n")
			write(filepath.Join(s.Live, "cache", "t.json"), "{}")
			write(filepath.Join(s.Decided(), "sessions", "w", "koto-w.state.jsonl"), "decided state\n")
			if sealed {
				if err := SealTree(s.Live); err != nil {
					t.Fatal(err)
				}
				if err := SealTree(s.Decided()); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					_ = filepath.WalkDir(s.Dir(), func(p string, d os.DirEntry, err error) error {
						if err == nil {
							_ = os.Chmod(p, 0o700)
						}
						return nil
					})
				})
			}
			if err := s.RemoveLive(); err != nil {
				t.Fatalf("RemoveLive: %v", err)
			}
			if _, err := os.Lstat(s.Live); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("live/ is still there (%v)", err)
			}
			got, err := os.ReadFile(filepath.Join(s.Decided(), "sessions", "w", "koto-w.state.jsonl"))
			if err != nil || string(got) != "decided state\n" {
				t.Errorf("decided/ changed: %q, %v", got, err)
			}
			if sealed {
				fi, err := os.Stat(s.Decided())
				if err != nil || fi.Mode().Perm()&0o200 != 0 {
					t.Errorf("decided/ was unsealed: %v, %v", fi.Mode(), err)
				}
			}
			if err := s.RemoveLive(); err != nil {
				t.Errorf("a second RemoveLive on a missing live/: %v", err)
			}
		})
	}
	t.Run("link", func(t *testing.T) {
		s := testKotoStore(t)
		target := filepath.Join(t.TempDir(), "elsewhere")
		if err := os.MkdirAll(target, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(target, "keep"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		// live/ holds the seeded config, so it goes with its contents.
		if err := os.RemoveAll(s.Live); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, s.Live); err != nil {
			t.Fatal(err)
		}
		if err := s.RemoveLive(); err != nil {
			t.Fatalf("RemoveLive: %v", err)
		}
		if _, err := os.Lstat(s.Live); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the live/ link is still there (%v)", err)
		}
		if _, err := os.Stat(filepath.Join(target, "keep")); err != nil {
			t.Errorf("the link's target was touched: %v", err)
		}
	})
}

// The document settings hold exactly one write path outside the instance,
// the store's live/ directory, with each of koto's trust and identity files
// denied under it, and the rest of the review settings.
func TestApplyDocumentSettings_StoreIsTheOnlyAddedWritePath(t *testing.T) {
	inst := t.TempDir()
	store := testKotoStore(t)
	if err := ApplyDocumentSettings(inst, store, testDocumentPlaces(inst, store), "flow"); err != nil {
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
	for _, n := range []string{"config.toml", "trust.toml", "owner/", "host-id", ".host-id.*", "home-id.json", "prompt-uses/"} {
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

	var merged map[string]any
	if err := json.Unmarshal(data, &merged); err != nil {
		t.Fatal(err)
	}
	if err := VerifyDocumentSettings(merged, inst, store, testDocumentPlaces(inst, store)); err != nil {
		t.Errorf("VerifyDocumentSettings on what ApplyDocumentSettings wrote: %v", err)
	}
	// A review's check refuses the same document: a review holds no write
	// path outside its instance.
	if err := VerifyReviewSettings(merged, inst, true, testReadPlaces(inst)); err == nil {
		t.Error("VerifyReviewSettings accepted a sandbox filesystem block")
	}
	// A second write path is refused.
	sb := merged["sandbox"].(map[string]any)
	fsb := sb["filesystem"].(map[string]any)
	fsb["allowWrite"] = append(fsb["allowWrite"].([]any), filepath.Join(store.StoresRoot, "other"))
	if err := VerifyDocumentSettings(merged, inst, store, testDocumentPlaces(inst, store)); err == nil {
		t.Error("VerifyDocumentSettings accepted a second write path")
	}
}

// The document settings let Bash write the session's part of the store and its
// instance, and none of koto's trust and identity files, the rest of the
// stores or the developer's koto home.
func TestDocumentSettings_KotoStoreWrites(t *testing.T) {
	inst := t.TempDir()
	store := testKotoStore(t)
	if err := ApplyDocumentSettings(inst, store, testDocumentPlaces(inst, store), "flow"); err != nil {
		t.Fatal(err)
	}
	settings := readSettings(t, inst)
	for p, want := range map[string]bool{
		filepath.Join(store.Live, "sessions", "doc-wf", "koto-doc-wf.state.jsonl"): true,
		filepath.Join(store.Live, "cache", "t.json"):                               true,
		filepath.Join(inst, "notes.md"):                                            true,
		filepath.Join(store.Live, "config.toml"):                                   false,
		filepath.Join(store.Live, "trust.toml"):                                    false,
		filepath.Join(store.Live, "owner", "key"):                                  false,
		filepath.Join(store.Live, "host-id"):                                       false,
		filepath.Join(store.Live, "home-id.json"):                                  false,
		filepath.Join(store.Live, "prompt-uses", "x"):                              false,
		filepath.Join(store.Dir(), "decided", "sessions", "s", "state"):            false,
		filepath.Join(store.StoresRoot, "other", "live", "x"):                      false,
		filepath.Join(filepath.Dir(inst), "elsewhere"):                             false,
		filepath.Join(store.KotoHome, "owner", "key"):                              false,
	} {
		if got := sandboxBashWrite(t, settings, inst, p); got != want {
			t.Errorf("a write to %s: allowed %v, want %v", p, got, want)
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
		"koto 0.50.0":    true,
		"koto 0.51.0":    true,
		"koto 0.51.1":    false,
		"koto 0.52.0":    false,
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
	KotoVersionFunc = func(context.Context) (string, error) { return "koto 0.52.3", nil }
	if err := CheckKotoVersion(context.Background()); err == nil || !strings.Contains(err.Error(), "0.52.3") {
		t.Errorf("the refusal doesn't name the installed version: %v", err)
	}
	KotoVersionFunc = func(context.Context) (string, error) { return "", errors.New("not found") }
	if err := CheckKotoVersion(context.Background()); !errors.Is(err, ErrKotoVersion) {
		t.Errorf("a missing koto: err = %v; want ErrKotoVersion", err)
	}
}
