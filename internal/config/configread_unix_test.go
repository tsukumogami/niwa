//go:build unix

package config

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// readDirFixture is a config directory with a workspace config and a file
// "value" that holds want. It shortens the wait to limit.
func readDirFixture(t *testing.T, limit time.Duration) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), ConfigDir)
	fillConfigDir(t, dir, "whole", true)
	prev := configReadWait
	configReadWait = limit
	t.Cleanup(func() { configReadWait = prev })
	return dir
}

func fillConfigDir(t *testing.T, dir, value string, withConfig bool) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "value"), []byte(value), 0o600); err != nil {
		t.Fatal(err)
	}
	if !withConfig {
		return
	}
	if err := os.WriteFile(filepath.Join(dir, ConfigFile), []byte("[workspace]\nname = \"ws\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func moveDir(t *testing.T, from, to string) {
	t.Helper()
	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}
}

// readValue is a read of the file "value" through reader.
func readValue(reader func(string, func(*os.Root) error) error, dir string) (string, error) {
	var got string
	err := reader(dir, func(d *os.Root) error {
		data, err := d.ReadFile("value")
		got = string(data)
		return err
	})
	return got, err
}

// wantUnread checks err is want and never reads as a file that isn't there.
func wantUnread(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Errorf("err = %v, want %v", err, want)
	}
	if errors.Is(err, fs.ErrNotExist) {
		t.Errorf("err = %v matches fs.ErrNotExist", err)
	}
}

// TestReadConfigDir_FinishedFolderNeedsNoLock: a folder that holds its
// workspace config is read at once, with a .prev beside it and the lock held.
func TestReadConfigDir_FinishedFolderNeedsNoLock(t *testing.T) {
	dir := readDirFixture(t, time.Minute)
	fillConfigDir(t, dir+PrevSuffix, "earlier", true)
	release, err := AcquireSnapshotLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	start := time.Now()
	got, err := readValue(ReadConfigDir, dir)
	if err != nil || got != "whole" {
		t.Errorf("read = %q, %v; want the folder in place", got, err)
	}
	if took := time.Since(start); took > 30*time.Second {
		t.Errorf("the read waited %s", took)
	}
}

// TestReadConfigDir_WaitIsLimited: with the lock held all along, a missing
// folder and one without its workspace config both end in ErrConfigDirBusy
// after the limit.
func TestReadConfigDir_WaitIsLimited(t *testing.T) {
	for name, nearlyEmpty := range map[string]bool{"missing": false, "without its workspace config": true} {
		t.Run(name, func(t *testing.T) {
			const limit = 150 * time.Millisecond
			dir := readDirFixture(t, limit)
			release, err := AcquireSnapshotLock(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			moveDir(t, dir, dir+PrevSuffix)
			if nearlyEmpty {
				fillConfigDir(t, dir, "partial", false)
			}
			start := time.Now()
			_, err = readValue(ReadConfigDir, dir)
			took := time.Since(start)
			wantUnread(t, err, ErrConfigDirBusy)
			if took < limit || took > 30*time.Second {
				t.Errorf("the read took %s, want about %s", took, limit)
			}
		})
	}
}

// TestReadConfigDir_TheWaitIsASecond: one read waits a second at most.
func TestReadConfigDir_TheWaitIsASecond(t *testing.T) {
	if configReadWait <= 0 || configReadWait > time.Second {
		t.Errorf("one read waits %s, want no more than a second", configReadWait)
	}
}

// TestReadConfigDir_LockHeldBeyondTheLimit: the folder is moved during the read
// while the lock is held all along. With another one in its place, that one is
// read once the limit has passed. With none, the read ends in ErrConfigDirBusy.
func TestReadConfigDir_LockHeldBeyondTheLimit(t *testing.T) {
	for name, inPlace := range map[string]bool{"another folder in place": true, "no folder in place": false} {
		t.Run(name, func(t *testing.T) {
			const limit = 150 * time.Millisecond
			dir := readDirFixture(t, limit)
			release, err := AcquireSnapshotLock(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			calls, got := 0, ""
			start := time.Now()
			err = ReadConfigDir(dir, func(d *os.Root) error {
				if calls++; calls == 1 {
					moveDir(t, dir, dir+PrevSuffix)
					if inPlace {
						fillConfigDir(t, dir, "refreshed", true)
					}
				}
				data, err := d.ReadFile("value")
				got = string(data)
				return err
			})
			if took := time.Since(start); took < limit || took > 30*time.Second {
				t.Errorf("the read took %s, want about %s", took, limit)
			}
			if !inPlace {
				wantUnread(t, err, ErrConfigDirBusy)
				return
			}
			if err != nil || got != "refreshed" || calls != 2 {
				t.Errorf("read = %q, %v in %d calls; want the folder in place in two", got, err, calls)
			}
		})
	}
}

// TestReadConfigDir_ReadsAgainAfterARefresh: a read that starts while the
// folder is away gives what is in the folder the refresh leaves.
func TestReadConfigDir_ReadsAgainAfterARefresh(t *testing.T) {
	dir := readDirFixture(t, time.Minute)
	release, err := AcquireSnapshotLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	moveDir(t, dir, dir+PrevSuffix)
	p := filepath.Join(t.TempDir(), "lock-wait")
	t.Setenv("NIWA_TEST_FAULT", "hold:"+p+"@snapshot-lock-wait")
	type result struct {
		got string
		err error
	}
	done := make(chan result, 1)
	go func() {
		got, err := readValue(ReadConfigDir, dir)
		done <- result{got, err}
	}()
	letGo := func() { _ = os.WriteFile(p, nil, 0o600) }
	guard := time.After(30 * time.Second)
	for waiting := false; !waiting; {
		if _, err := os.Stat(p + ".held"); err == nil {
			waiting = true
			continue
		}
		select {
		case r := <-done:
			release()
			t.Fatalf("the read gave %q, %v without waiting", r.got, r.err)
		case <-guard:
			release()
			letGo()
			t.Fatal("the read never came to the lock")
		case <-time.After(10 * time.Millisecond):
		}
	}
	fillConfigDir(t, dir, "refreshed", true)
	release()
	letGo()
	if r := <-done; r.err != nil || r.got != "refreshed" {
		t.Errorf("read = %q, %v; want the refreshed folder", r.got, r.err)
	}
}

// TestReadConfigDir_ReplacedDuringTheRead: what was read from a folder that
// was replaced meanwhile is dropped and read again, its error included.
func TestReadConfigDir_ReplacedDuringTheRead(t *testing.T) {
	dir := readDirFixture(t, time.Minute)
	calls, got := 0, ""
	err := ReadConfigDir(dir, func(d *os.Root) error {
		if calls++; calls == 1 {
			moveDir(t, dir, dir+PrevSuffix)
			fillConfigDir(t, dir, "refreshed", true)
			return errors.New("the first read's error")
		}
		data, err := d.ReadFile("value")
		got = string(data)
		return err
	})
	if err != nil || got != "refreshed" || calls != 2 {
		t.Errorf("read = %q, %v in %d calls; want the refreshed folder in two", got, err, calls)
	}
}

// TestReadConfigDir_Missing: no folder and no .prev is ErrConfigDirMissing,
// and the read makes no lock file.
func TestReadConfigDir_Missing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), ConfigDir)
	for name, reader := range map[string]func(string, func(*os.Root) error) error{
		"ReadConfigDir": ReadConfigDir, "ReadConfigDirLocked": ReadConfigDirLocked,
	} {
		_, err := readValue(reader, dir)
		if !errors.Is(err, ErrConfigDirMissing) {
			t.Errorf("%s: err = %v", name, err)
		}
		wantUnread(t, err, ErrConfigDirMissing)
	}
	if _, err := os.Lstat(SnapshotLockPath(dir)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the read made a lock file: %v", err)
	}
}

// TestReadConfigDir_FileErrorIsReturned: a file missing from a folder that is
// in place stays an ordinary missing file.
func TestReadConfigDir_FileErrorIsReturned(t *testing.T) {
	dir := readDirFixture(t, time.Minute)
	if err := os.Remove(filepath.Join(dir, "value")); err != nil {
		t.Fatal(err)
	}
	if _, err := readValue(ReadConfigDir, dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("err = %v, want fs.ErrNotExist", err)
	}
}

// TestReadConfigDirLocked_NeverWaits: the variant for a holder of the lock
// reads a folder in place and gives up at once on one that is away.
func TestReadConfigDirLocked_NeverWaits(t *testing.T) {
	dir := readDirFixture(t, time.Minute)
	release, err := AcquireSnapshotLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if got, err := readValue(ReadConfigDirLocked, dir); err != nil || got != "whole" {
		t.Errorf("read = %q, %v", got, err)
	}
	moveDir(t, dir, dir+PrevSuffix)
	start := time.Now()
	_, err = readValue(ReadConfigDirLocked, dir)
	wantUnread(t, err, ErrConfigDirBusy)
	if took := time.Since(start); took > 30*time.Second {
		t.Errorf("the read waited %s", took)
	}
}
