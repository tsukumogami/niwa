package worktree

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// fingerprintFile opens a regular file without following a link and without
// blocking, checks what it opened is the file it lstat'd, and reads it in
// chunks under the context. Every file here is under t.TempDir().

// swapAfterLstat replaces the file at path, between the lstat and the open,
// with what swap makes there.
func swapAfterLstat(t *testing.T, swap func(path string)) {
	t.Helper()
	prev := fingerprintAfterLstat
	fingerprintAfterLstat = func(path string) {
		if err := os.Remove(path); err != nil {
			t.Error(err)
		}
		swap(path)
	}
	t.Cleanup(func() { fingerprintAfterLstat = prev })
}

func TestFingerprintFile_AnUnchangedFileGivesTheSameText(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(p, []byte(strings.Repeat("x", 200000)), 0o640); err != nil {
		t.Fatal(err)
	}
	a, err := fingerprintFile(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	b, err := fingerprintFile(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	if a != b || !strings.HasPrefix(a, "sha256:") || !strings.HasSuffix(a, " 0640") {
		t.Errorf("fingerprints %q and %q; want the same sha256 text ending in the mode", a, b)
	}
}

func TestFingerprintFile_AFIFOSwappedInErrorsWithoutBlocking(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	swapAfterLstat(t, func(path string) {
		if err := syscall.Mkfifo(path, 0o644); err != nil {
			t.Skipf("mkfifo: %v", err)
		}
	})
	done := make(chan error, 1)
	go func() {
		_, err := fingerprintFile(context.Background(), p)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Errorf("fingerprinting a FIFO swapped in succeeded; want an error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("fingerprinting a FIFO swapped in blocked")
	}
}

func TestFingerprintFile_ALinkSwappedInIsNotFollowed(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "f")
	target := filepath.Join(dir, "target")
	for _, f := range []string{p, target} {
		if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	swapAfterLstat(t, func(path string) {
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
	})
	if got, err := fingerprintFile(context.Background(), p); err == nil {
		t.Errorf("fingerprinting a link swapped in gave %q; want an error", got)
	}
}

func TestFingerprintFile_AnExpiredContextStops(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got, err := fingerprintFile(ctx, p); err == nil {
		t.Errorf("fingerprinting under an expired context gave %q; want an error", got)
	}
}

// refreshFixture is a git worktree ignoring *.local* and skills/, with a
// session record and the files set up. Every path is under t.TempDir().
func refreshFixture(t *testing.T, files map[string]string) (sessionsDir, wt string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	root := t.TempDir()
	wt = filepath.Join(root, "wt")
	sessionsDir = filepath.Join(root, "sessions")
	for _, d := range []string{wt, sessionsDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command("git", "-C", wt, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	files[".git/info/exclude"] = "*.local*\nskills/\n"
	for p, body := range files {
		writeRel(t, wt, p, body)
	}
	st := NewSessionLifecycleState("aabbccdd", "app", "p", "", wt, "session/aabbccdd")
	if err := WriteSessionLifecycleState(sessionsDir, st); err != nil {
		t.Fatal(err)
	}
	return sessionsDir, wt
}

func writeRel(t *testing.T, wt, rel, body string) {
	t.Helper()
	p := filepath.Join(wt, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readRecord(t *testing.T, sessionsDir string) map[string]string {
	t.Helper()
	st, err := ReadSessionLifecycleState(sessionsDir, "aabbccdd")
	if err != nil {
		t.Fatal(err)
	}
	if st.IgnoredFingerprints == nil {
		return nil
	}
	return st.IgnoredFingerprints.Files
}

// A refresh replaces the entries of the paths it is given and of the
// ignored files under a directory it is given, drops the entries of those
// that are gone, and leaves every other entry, an edited one included, as
// it was.
func TestRefreshIgnoredBaseline_ReplacesOnlyWhatItIsGiven(t *testing.T) {
	sessionsDir, wt := refreshFixture(t, map[string]string{
		"a.local.md":            "a\n",
		"b.local.md":            "b\n",
		"gone.local.md":         "gone\n",
		"skills/tool/SKILL.md":  "one\n",
		"skills/tool/old.md":    "old\n",
		"skills/other/SKILL.md": "other\n",
	})
	ctx := context.Background()
	if err := RecordIgnoredBaseline(ctx, sessionsDir, "aabbccdd", wt, StdGitInvoker{}); err != nil {
		t.Fatal(err)
	}
	before := readRecord(t, sessionsDir)

	writeRel(t, wt, "a.local.md", "a rewritten\n")
	writeRel(t, wt, "b.local.md", "b edited by the agent\n")
	writeRel(t, wt, "agent-notes.local.txt", "mine\n")
	writeRel(t, wt, "skills/tool/SKILL.md", "two\n")
	writeRel(t, wt, "skills/tool/new.md", "new\n")
	for _, p := range []string{"skills/tool/old.md", "gone.local.md"} {
		if err := os.Remove(filepath.Join(wt, p)); err != nil {
			t.Fatal(err)
		}
	}
	written := []string{
		filepath.Join(wt, "a.local.md"),
		filepath.Join(wt, "gone.local.md"),
		filepath.Join(wt, "skills", "tool"),
		"/somewhere/else/x.local.md",
		filepath.Join(filepath.Dir(wt), "outside.local.md"),
	}
	if err := RefreshIgnoredBaseline(ctx, sessionsDir, "aabbccdd", wt, written, StdGitInvoker{}); err != nil {
		t.Fatal(err)
	}
	after := readRecord(t, sessionsDir)

	if after["a.local.md"] == before["a.local.md"] {
		t.Errorf("a.local.md wasn't re-fingerprinted")
	}
	if after["b.local.md"] != before["b.local.md"] {
		t.Errorf("b.local.md, not written, changed in the record")
	}
	if _, ok := after["gone.local.md"]; ok {
		t.Errorf("gone.local.md, written and gone, kept its entry")
	}
	if _, ok := after["agent-notes.local.txt"]; ok {
		t.Errorf("the agent's file was taken into the record")
	}
	if after["skills/tool/SKILL.md"] == before["skills/tool/SKILL.md"] {
		t.Errorf("skills/tool/SKILL.md wasn't re-fingerprinted")
	}
	if _, ok := after["skills/tool/new.md"]; !ok {
		t.Errorf("skills/tool/new.md wasn't recorded")
	}
	if _, ok := after["skills/tool/old.md"]; ok {
		t.Errorf("skills/tool/old.md, gone, kept its entry")
	}
	if after["skills/other/SKILL.md"] != before["skills/other/SKILL.md"] {
		t.Errorf("skills/other/SKILL.md, outside the given tree, changed")
	}
	for p := range after {
		if strings.Contains(p, "..") || strings.HasPrefix(p, "/") {
			t.Errorf("a path outside the worktree was recorded: %s", p)
		}
	}
}

// A record with no fingerprints gets a map holding only the paths given.
func TestRefreshIgnoredBaseline_CreatesTheMapWhenThereIsNone(t *testing.T) {
	sessionsDir, wt := refreshFixture(t, map[string]string{
		"a.local.md":     "a\n",
		"mine.local.txt": "mine\n",
	})
	if readRecord(t, sessionsDir) != nil {
		t.Fatal("the fixture's record already has fingerprints")
	}
	if err := RefreshIgnoredBaseline(context.Background(), sessionsDir, "aabbccdd", wt, []string{filepath.Join(wt, "a.local.md")}, StdGitInvoker{}); err != nil {
		t.Fatal(err)
	}
	got := readRecord(t, sessionsDir)
	if len(got) != 1 || got["a.local.md"] == "" {
		t.Errorf("record = %v; want only a.local.md", got)
	}
}
