package workspace

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/filelock"
)

const stateSID = "c3333333-3333-4333-8333-333333333333"

func setMode(value, setBy, via string) func(*SessionState) error {
	return func(st *SessionState) error {
		st.Mode = &ModeFact{Value: value, SetBy: setBy, Via: via, SetAt: time.Now().UTC().Truncate(time.Second)}
		return nil
	}
}

func writeStateBytes(t *testing.T, root, sid string, data []byte, mode os.FileMode) string {
	t.Helper()
	for _, dir := range []string{LaunchDir(root), SessionStateDir(root)} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(SessionStateDir(root), sid+".json")
	if err := os.WriteFile(path, data, mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestUpdateSessionStateCreatesTheFile(t *testing.T) {
	root := t.TempDir()
	st, err := UpdateSessionState(context.Background(), root, stateSID, "test", setMode("interactive", ModeSetByPerson, ModeViaOutside))
	if err != nil {
		t.Fatal(err)
	}
	if st.Schema != SessionStateSchema || st.SessionID != stateSID || st.Mode == nil || st.Mode.Value != "interactive" {
		t.Errorf("state = %+v", st)
	}
	for path, want := range map[string]fs.FileMode{
		LaunchDir(root):       0o700,
		SessionStateDir(root): 0o700,
		filepath.Join(SessionStateDir(root), stateSID+".json"): 0o600,
	} {
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != want {
			t.Errorf("%s: %v %v, want mode %04o", path, info, err, want)
		}
	}
	got, err := ReadSessionState(root, stateSID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode == nil || got.Mode.SetBy != ModeSetByPerson || got.Mode.Via != ModeViaOutside || !got.Mode.SetAt.Equal(st.Mode.SetAt) {
		t.Errorf("read back %+v, want %+v", got.Mode, st.Mode)
	}
}

func TestReadSessionStateMissingIsNotExist(t *testing.T) {
	_, err := ReadSessionState(t.TempDir(), stateSID)
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("error = %v, want not-exist", err)
	}
}

func TestReadSessionStateRefusesWhatItCantTrust(t *testing.T) {
	good := `{"schema":"niwa.session-state/v1","session_id":"` + stateSID + `","mode":{"value":"auto","set_by":"person","via":"outside","set_at":"2026-01-02T03:04:05Z"}}`
	cases := map[string]struct {
		data string
		mode os.FileMode
	}{
		"group readable":  {good, 0o644},
		"bad json":        {"{", 0o600},
		"wrong schema":    {strings.Replace(good, "session-state/v1", "session-state/v9", 1), 0o600},
		"other session":   {strings.Replace(good, stateSID, "d4444444-4444-4444-8444-444444444444", 1), 0o600},
		"bad value":       {strings.Replace(good, `"auto"`, `"maybe"`, 1), 0o600},
		"bad set_by":      {strings.Replace(good, `"person"`, `"dispatch"`, 1), 0o600},
		"person no via":   {strings.Replace(good, `"via":"outside",`, "", 1), 0o600},
		"agent with via":  {strings.Replace(good, `"person"`, `"agent"`, 1), 0o600},
		"no set_at":       {strings.Replace(good, `,"set_at":"2026-01-02T03:04:05Z"`, "", 1), 0o600},
		"over size limit": {good + strings.Repeat(" ", MaxSessionStateBytes), 0o600},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			writeStateBytes(t, root, stateSID, []byte(c.data), c.mode)
			if _, err := ReadSessionState(root, stateSID); err == nil || errors.Is(err, fs.ErrNotExist) {
				t.Errorf("error = %v, want a refusal", err)
			}
		})
	}
	t.Run("good", func(t *testing.T) {
		root := t.TempDir()
		writeStateBytes(t, root, stateSID, []byte(good), 0o600)
		if _, err := ReadSessionState(root, stateSID); err != nil {
			t.Errorf("error = %v, want the state", err)
		}
	})
}

func TestReadSessionStateRefusesSymlinkAndFIFO(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(SessionStateDir(root), 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "elsewhere.json")
	if err := os.WriteFile(target, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(SessionStateDir(root), stateSID+".json")
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadSessionState(root, stateSID); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Errorf("symlink: error = %v, want a refusal", err)
	}
	os.Remove(path)
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Skipf("no FIFO: %v", err)
	}
	done := make(chan error, 1)
	go func() { _, err := ReadSessionState(root, stateSID); done <- err }()
	select {
	case err := <-done:
		if err == nil || errors.Is(err, fs.ErrNotExist) {
			t.Errorf("FIFO: error = %v, want a refusal", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("reading a FIFO blocked")
	}
}

func TestSessionStateRefusesBadIDs(t *testing.T) {
	root := t.TempDir()
	for _, id := range []string{"", "../x", "a/b"} {
		if _, err := ReadSessionState(root, id); err == nil {
			t.Errorf("read %q: no error", id)
		}
		if _, err := UpdateSessionState(context.Background(), root, id, "t", setMode("auto", ModeSetByPerson, ModeViaOutside)); err == nil {
			t.Errorf("update %q: no error", id)
		}
	}
	if _, err := os.Stat(LaunchDir(root)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a bad id created the launch store: %v", err)
	}
}

func TestUpdateSessionStateSetsAnUnreadableFileAside(t *testing.T) {
	root := t.TempDir()
	bad := []byte("not json MARKER-UNREADABLE")
	path := writeStateBytes(t, root, stateSID, bad, 0o600)
	if _, err := UpdateSessionState(context.Background(), root, stateSID, "t", setMode("auto", ModeSetByPerson, ModeViaOutside)); err != nil {
		t.Fatal(err)
	}
	kept, err := os.ReadFile(path + ".unreadable")
	if err != nil || !bytes.Equal(kept, bad) {
		t.Errorf("set-aside file = %q, %v; want the bad bytes", kept, err)
	}
	st, err := ReadSessionState(root, stateSID)
	if err != nil || st.Mode == nil || st.Mode.Value != "auto" {
		t.Errorf("state = %+v, %v", st, err)
	}
}

func TestUpdateSessionStateNoChangeWritesNothing(t *testing.T) {
	root := t.TempDir()
	noChange := func(*SessionState) error { return ErrSessionStateNoChange }
	if _, err := UpdateSessionState(context.Background(), root, stateSID, "t", noChange); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(SessionStateDir(root), stateSID+".json")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("no-change created the file: %v", err)
	}
	if _, err := UpdateSessionState(context.Background(), root, stateSID, "t", setMode("auto", ModeSetByPerson, ModeViaOutside)); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(SessionStateDir(root), stateSID+".json")
	before, _ := os.ReadFile(path)
	st, err := UpdateSessionState(context.Background(), root, stateSID, "t", noChange)
	if err != nil || st.Mode == nil || st.Mode.Value != "auto" {
		t.Errorf("no-change returned %+v, %v; want the current state", st, err)
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Error("no-change rewrote the file")
	}
}

func TestUpdateSessionStateNoChangeStillRepairsAnUnreadableFile(t *testing.T) {
	root := t.TempDir()
	path := writeStateBytes(t, root, stateSID, []byte("garbage"), 0o600)
	noChange := func(*SessionState) error { return ErrSessionStateNoChange }
	if _, err := UpdateSessionState(context.Background(), root, stateSID, "t", noChange); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".unreadable"); err != nil {
		t.Errorf("the bad file wasn't set aside: %v", err)
	}
	st, err := ReadSessionState(root, stateSID)
	if err != nil || st.Mode != nil {
		t.Errorf("state = %+v, %v; want a readable empty state", st, err)
	}
}

func TestUpdateSessionStateBusyLock(t *testing.T) {
	saved := sessionStateLockTimeout
	sessionStateLockTimeout = 200 * time.Millisecond
	t.Cleanup(func() { sessionStateLockTimeout = saved })

	root := t.TempDir()
	if err := os.MkdirAll(LaunchDir(root), 0o700); err != nil {
		t.Fatal(err)
	}
	lockPath, _ := sessionStateLockPath(root, stateSID)
	release, err := filelock.TryFileLock(lockPath, "someone")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	_, err = UpdateSessionState(context.Background(), root, stateSID, "t", setMode("auto", ModeSetByPerson, ModeViaOutside))
	if !errors.Is(err, ErrSessionStateBusy) {
		t.Errorf("error = %v, want busy", err)
	}
	if _, err := os.Stat(filepath.Join(SessionStateDir(root), stateSID+".json")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a busy update wrote the file: %v", err)
	}
}

func TestUpdateSessionStateRefusesASymlinkedLock(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(SessionStateDir(root), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(SessionStateDir(root), 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "target")
	lockPath, _ := sessionStateLockPath(root, stateSID)
	if err := os.Symlink(target, lockPath); err != nil {
		t.Fatal(err)
	}
	if _, err := UpdateSessionState(context.Background(), root, stateSID, "t", setMode("auto", ModeSetByPerson, ModeViaOutside)); err == nil {
		t.Error("an update through a symlinked lock succeeded")
	}
	if _, err := os.Lstat(target); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the lock's symlink target was created: %v", err)
	}
}

func TestUpdateSessionStateConcurrentWriters(t *testing.T) {
	root := t.TempDir()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		value := "auto"
		if i%2 == 0 {
			value = "interactive"
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := UpdateSessionState(context.Background(), root, stateSID, "t", setMode(value, ModeSetByPerson, ModeViaOutside)); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	st, err := ReadSessionState(root, stateSID)
	if err != nil || st.Mode == nil {
		t.Fatalf("state = %+v, %v", st, err)
	}
	entries, _ := os.ReadDir(SessionStateDir(root))
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("a temp file was left: %s", e.Name())
		}
	}
}
