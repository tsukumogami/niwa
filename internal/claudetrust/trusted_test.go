package claudetrust

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func writeConfig(t *testing.T, home, body string) string {
	t.Helper()
	path := filepath.Join(home, configBasename)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestIsTrusted(t *testing.T) {
	home := t.TempDir()
	root := t.TempDir()
	instance := filepath.Join(root, "instance")
	if err := os.MkdirAll(instance, 0o755); err != nil {
		t.Fatal(err)
	}
	rootKey, err := Key(root)
	if err != nil {
		t.Fatal(err)
	}
	instanceKey, err := Key(instance)
	if err != nil {
		t.Fatal(err)
	}
	env := Env{Home: home}

	if trusted, known := IsTrusted(env, instance); trusted || !known {
		t.Errorf("no config file: got trusted=%v known=%v, want untrusted and known", trusted, known)
	}
	if !ConfigMissing(env) {
		t.Error("ConfigMissing = false with no config file")
	}

	writeConfig(t, home, `{"projects":{"`+instanceKey+`":{"hasTrustDialogAccepted":true}}}`)
	if trusted, known := IsTrusted(env, instance); !trusted || !known {
		t.Errorf("instance trusted: got trusted=%v known=%v", trusted, known)
	}

	writeConfig(t, home, `{"projects":{"`+rootKey+`":{"hasTrustDialogAccepted":true}}}`)
	if trusted, known := IsTrusted(env, instance); !trusted || !known {
		t.Errorf("trusted ancestor: got trusted=%v known=%v, want inherited trust", trusted, known)
	}

	writeConfig(t, home, `{"projects":{"`+instanceKey+`":{"hasTrustDialogAccepted":false}}}`)
	if ConfigMissing(env) {
		t.Error("ConfigMissing = true with a config file")
	}
	if trusted, known := IsTrusted(env, instance); trusted || !known {
		t.Errorf("explicitly untrusted: got trusted=%v known=%v", trusted, known)
	}

	path := writeConfig(t, home, `{not json`)
	before, _ := os.ReadFile(path)
	if _, known := IsTrusted(env, instance); known {
		t.Error("an unparseable config must report unknown")
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Error("IsTrusted must not modify the config file")
	}

	if _, known := IsTrusted(Env{}, instance); known {
		t.Error("no home must report unknown")
	}
}

// TestConfigMissing_LegacyFile: the legacy file, which Claude Code reads
// instead whenever it exists, is a configuration too.
func TestConfigMissing_LegacyFile(t *testing.T) {
	env := Env{Home: t.TempDir()}
	legacy, err := legacyConfigFile(env)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(legacy), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if ConfigMissing(env) {
		t.Error("ConfigMissing = true with a legacy config file")
	}
}

// TestIsTrustedItself: only a directory's own entry counts, any one of the
// directories asked about is enough, and what can't be read stays unknown.
func TestIsTrustedItself(t *testing.T) {
	home := t.TempDir()
	root := t.TempDir()
	env := Env{Home: home}
	clone, worktree := filepath.Join(root, "clone"), filepath.Join(root, "worktree")
	for _, d := range []string{clone, worktree} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	key := func(dir string) string {
		k, err := Key(dir)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	trusting := func(dir string) string {
		return `{"projects":{"` + key(dir) + `":{"hasTrustDialogAccepted":true}}}`
	}
	gone := filepath.Join(root, "gone")
	for _, c := range []struct {
		name, body     string
		dirs           []string
		trusted, known bool
	}{
		{"no config file", "", []string{worktree, clone}, false, true},
		{"the first", trusting(worktree), []string{worktree, clone}, true, true},
		{"the second", trusting(clone), []string{worktree, clone}, true, true},
		{"only a parent", trusting(root), []string{worktree, clone}, false, true},
		{"explicitly not", `{"projects":{"` + key(clone) + `":{"hasTrustDialogAccepted":false}}}`, []string{worktree, clone}, false, true},
		{"unparseable", `{not json`, []string{worktree, clone}, false, false},
		{"one is gone", trusting(root), []string{gone, clone}, false, false},
		{"one is gone, the other trusted", trusting(clone), []string{gone, clone}, true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(home, configBasename)
			if c.body == "" {
				_ = os.Remove(path)
			} else {
				writeConfig(t, home, c.body)
			}
			if trusted, known := IsTrustedItself(env, c.dirs...); trusted != c.trusted || known != c.known {
				t.Errorf("got trusted=%v known=%v, want %v and %v", trusted, known, c.trusted, c.known)
			}
			if c.body != "" {
				if after, err := os.ReadFile(path); err != nil || string(after) != c.body {
					t.Errorf("the config file changed: %s (%v)", after, err)
				}
			}
		})
	}
	if _, known := IsTrustedItself(Env{}, clone); known {
		t.Error("no home must report unknown")
	}
}

func TestIsTrusted_PrefersLegacyFile(t *testing.T) {
	home := t.TempDir()
	dir := t.TempDir()
	key, err := Key(dir)
	if err != nil {
		t.Fatal(err)
	}
	writeConfig(t, home, `{"projects":{"`+key+`":{"hasTrustDialogAccepted":true}}}`)
	legacyDir := filepath.Join(home, ".claude")
	if err := os.MkdirAll(legacyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyDir, legacyConfigBasename), []byte(`{"projects":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if trusted, known := IsTrusted(Env{Home: home}, dir); trusted || !known {
		t.Errorf("legacy file present: got trusted=%v known=%v, want what the legacy file says", trusted, known)
	}
	if trusted, known := IsTrustedItself(Env{Home: home}, dir); trusted || !known {
		t.Errorf("legacy file present: IsTrustedItself got trusted=%v known=%v, want what the legacy file says", trusted, known)
	}
}

// TestUntrustedThemselves: the directories without an entry of their own come
// back in order, and nothing does when the config is missing or unreadable.
func TestUntrustedThemselves(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	env := Env{Home: home}
	a, b := filepath.Join(root, "a"), filepath.Join(root, "b")
	for _, d := range []string{a, b} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	rootKey, err := Key(root)
	if err != nil {
		t.Fatal(err)
	}
	trusting := func(dir string) string {
		return `{"projects":{"` + dir + `":{"hasTrustDialogAccepted":true}}}`
	}
	gone := filepath.Join(root, "gone")
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"no config file", "", nil},
		{"none trusted", `{}`, []string{b, a}},
		{"one trusted", trusting(filepath.Join(rootKey, "a")), []string{b}},
		{"only the parent trusted", trusting(rootKey), []string{b, a}},
		{"not JSON", `{`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.body != "" {
				writeConfig(t, home, tc.body)
			}
			if got := UntrustedThemselves(env, b, gone, a); !slices.Equal(got, tc.want) {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}
