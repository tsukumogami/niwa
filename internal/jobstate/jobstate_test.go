package jobstate

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const sid = "77777777-7777-4777-8777-777777777777"

func writeState(t *testing.T, jobsDir, dir, body string) string {
	t.Helper()
	d := filepath.Join(jobsDir, dir)
	if err := os.MkdirAll(d, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(d, "state.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func notGone(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("checked read accepted an unsafe or mismatched state")
	}
	if errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a present but unusable entry reads as gone: %v", err)
	}
}

func TestReadChecked(t *testing.T) {
	uid := os.Getuid()
	valid := `{"sessionId":"` + sid + `","state":"done"}`

	t.Run("prefix directory", func(t *testing.T) {
		jobsDir := t.TempDir()
		path := writeState(t, jobsDir, "77777777", valid)
		e, err := ReadChecked(jobsDir, sid, uid)
		if err != nil {
			t.Fatal(err)
		}
		if e.Path != path || string(e.Data) != valid {
			t.Fatalf("entry = %+v", e)
		}
	})

	t.Run("full id directory", func(t *testing.T) {
		jobsDir := t.TempDir()
		writeState(t, jobsDir, sid, valid)
		if _, err := ReadChecked(jobsDir, sid, uid); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("a stray prefix directory doesn't hide the real one", func(t *testing.T) {
		jobsDir := t.TempDir()
		writeState(t, jobsDir, "7777", `{"sessionId":"77770000-0000-4000-8000-000000000000"}`)
		path := writeState(t, jobsDir, "77777777", valid)
		e, err := ReadChecked(jobsDir, sid, uid)
		if err != nil {
			t.Fatal(err)
		}
		if e.Path != path {
			t.Fatalf("read %s, want %s", e.Path, path)
		}
	})

	t.Run("symlink", func(t *testing.T) {
		jobsDir := t.TempDir()
		target := filepath.Join(t.TempDir(), "state.json")
		if err := os.WriteFile(target, []byte(valid), 0o600); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(jobsDir, "77777777")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(dir, "state.json")); err != nil {
			t.Fatal(err)
		}
		_, err := ReadChecked(jobsDir, sid, uid)
		notGone(t, err)
	})

	t.Run("symlinked job directory", func(t *testing.T) {
		jobsDir := t.TempDir()
		real := t.TempDir()
		writeState(t, real, "x", valid)
		if err := os.Symlink(filepath.Join(real, "x"), filepath.Join(jobsDir, "77777777")); err != nil {
			t.Fatal(err)
		}
		_, err := ReadChecked(jobsDir, sid, uid)
		notGone(t, err)
	})

	t.Run("fifo", func(t *testing.T) {
		jobsDir := t.TempDir()
		dir := filepath.Join(jobsDir, "77777777")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Mkfifo(filepath.Join(dir, "state.json"), 0o600); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			_, err := ReadChecked(jobsDir, sid, uid)
			done <- err
		}()
		select {
		case err := <-done:
			notGone(t, err)
		case <-time.After(5 * time.Second):
			t.Fatal("checked read hung on a FIFO")
		}
	})

	t.Run("other owner", func(t *testing.T) {
		jobsDir := t.TempDir()
		writeState(t, jobsDir, "77777777", valid)
		_, err := ReadChecked(jobsDir, sid, uid+1)
		notGone(t, err)
	})

	t.Run("too large", func(t *testing.T) {
		jobsDir := t.TempDir()
		writeState(t, jobsDir, "77777777", `{"sessionId":"`+sid+`","pad":"`+strings.Repeat("x", MaxBytes)+`"}`)
		_, err := ReadChecked(jobsDir, sid, uid)
		notGone(t, err)
	})

	t.Run("not json", func(t *testing.T) {
		jobsDir := t.TempDir()
		path := writeState(t, jobsDir, "77777777", `{"sessionId":"secret-content`)
		_, err := ReadChecked(jobsDir, sid, uid)
		notGone(t, err)
		if err.Error() != path+" is not a valid job state" || strings.Contains(err.Error(), "secret") {
			t.Fatalf("error = %q", err)
		}
	})

	t.Run("another session", func(t *testing.T) {
		jobsDir := t.TempDir()
		writeState(t, jobsDir, "77777777", `{"sessionId":"77777777-0000-4000-8000-000000000000"}`)
		_, err := ReadChecked(jobsDir, sid, uid)
		notGone(t, err)
	})

	t.Run("empty session id", func(t *testing.T) {
		jobsDir := t.TempDir()
		writeState(t, jobsDir, "77777777", `{"sessionId":""}`)
		_, err := ReadChecked(jobsDir, sid, uid)
		notGone(t, err)
	})

	t.Run("unusable ids", func(t *testing.T) {
		for _, id := range []string{"", ".", "..", "a/b", `a\b`} {
			if _, err := ReadChecked(t.TempDir(), id, uid); err == nil || errors.Is(err, fs.ErrNotExist) {
				t.Errorf("id %q: err = %v", id, err)
			}
		}
		if _, err := ReadChecked("", sid, uid); err == nil {
			t.Error("an empty jobs directory was accepted")
		}
	})

	t.Run("missing entry", func(t *testing.T) {
		jobsDir := t.TempDir()
		if _, err := ReadChecked(jobsDir, sid, uid); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("missing entry error = %v, want fs.ErrNotExist", err)
		}
		if err := os.Mkdir(filepath.Join(jobsDir, "77777777"), 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadChecked(jobsDir, sid, uid); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("entry without state.json error = %v, want fs.ErrNotExist", err)
		}
		if _, err := ReadChecked(filepath.Join(jobsDir, "absent"), sid, uid); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("missing jobs directory error = %v, want fs.ErrNotExist", err)
		}
	})
}
