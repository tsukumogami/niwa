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

// TestReadResumed reads the entry of a session that goes on under sid and
// started under firstID. Whatever leaves room for doubt about which entry is
// the session's is an error, and never one that says the entry is gone.
func TestReadResumed(t *testing.T) {
	const firstID = "66666666-6666-4666-8666-666666666666"
	uid := os.Getuid()
	valid := `{"sessionId":"` + firstID + `","resumeSessionId":"` + sid + `","state":"failed"}`

	t.Run("one entry", func(t *testing.T) {
		jobsDir := t.TempDir()
		path := writeState(t, jobsDir, "66666666", valid)
		// Neither another session's entry nor a broken one is in the way.
		writeState(t, jobsDir, "55555555", `{"sessionId":"55555555-5555-4555-8555-555555555555"}`)
		writeState(t, jobsDir, "44444444", `{"sessionId":`)
		e, err := ReadResumed(jobsDir, sid, firstID, uid)
		if err != nil {
			t.Fatal(err)
		}
		if e.Path != path || string(e.Data) != valid {
			t.Fatalf("entry = %+v", e)
		}
	})

	for name, write := range map[string]func(t *testing.T, jobsDir string){
		"no entry":          func(*testing.T, string) {},
		"no jobs directory": func(t *testing.T, jobsDir string) { mustDo(t, os.Remove(jobsDir)) },
		"the entry names no other id": func(t *testing.T, jobsDir string) {
			writeState(t, jobsDir, "66666666", `{"sessionId":"`+firstID+`"}`)
		},
		"the entry names a third id": func(t *testing.T, jobsDir string) {
			writeState(t, jobsDir, "66666666", `{"sessionId":"`+firstID+`","resumeSessionId":"55555555-5555-4555-8555-555555555555"}`)
		},
		"filed under another first id": func(t *testing.T, jobsDir string) {
			writeState(t, jobsDir, "55555555", `{"sessionId":"55555555-5555-4555-8555-555555555555","resumeSessionId":"`+sid+`"}`)
		},
		"two entries name it": func(t *testing.T, jobsDir string) {
			writeState(t, jobsDir, "66666666", valid)
			writeState(t, jobsDir, "55555555", `{"sessionId":"55555555-5555-4555-8555-555555555555","resumeSessionId":"`+sid+`"}`)
		},
		"two entries of the same session": func(t *testing.T, jobsDir string) {
			writeState(t, jobsDir, "66666666", valid)
			writeState(t, jobsDir, "6666", valid)
		},
		"an entry of its own as well": func(t *testing.T, jobsDir string) {
			writeState(t, jobsDir, "66666666", valid)
			writeState(t, jobsDir, "77777777", `{"sessionId":"`+sid+`"}`)
		},
		"a symlinked state": func(t *testing.T, jobsDir string) {
			target := writeState(t, t.TempDir(), "x", valid)
			dir := filepath.Join(jobsDir, "66666666")
			mustDo(t, os.Mkdir(dir, 0o700))
			mustDo(t, os.Symlink(target, filepath.Join(dir, "state.json")))
		},
		"a symlinked directory": func(t *testing.T, jobsDir string) {
			target := writeState(t, t.TempDir(), "x", valid)
			mustDo(t, os.Symlink(filepath.Dir(target), filepath.Join(jobsDir, "66666666")))
		},
		"too large": func(t *testing.T, jobsDir string) {
			writeState(t, jobsDir, "66666666", strings.TrimSuffix(valid, "}")+`,"pad":"`+strings.Repeat("x", MaxBytes)+`"}`)
		},
		"not json": func(t *testing.T, jobsDir string) {
			writeState(t, jobsDir, "66666666", strings.TrimSuffix(valid, "}"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			jobsDir := filepath.Join(t.TempDir(), "jobs")
			mustDo(t, os.Mkdir(jobsDir, 0o700))
			write(t, jobsDir)
			_, err := ReadResumed(jobsDir, sid, firstID, uid)
			notGone(t, err)
		})
	}

	t.Run("other owner", func(t *testing.T) {
		jobsDir := t.TempDir()
		writeState(t, jobsDir, "66666666", valid)
		_, err := ReadResumed(jobsDir, sid, firstID, uid+1)
		notGone(t, err)
	})

	t.Run("unusable ids", func(t *testing.T) {
		jobsDir := t.TempDir()
		writeState(t, jobsDir, "66666666", valid)
		writeState(t, jobsDir, "x", `{"sessionId":"","resumeSessionId":"`+sid+`"}`)
		for _, ids := range [][2]string{{"", firstID}, {sid, ""}, {"..", firstID}, {sid, "a/b"}, {firstID, firstID}} {
			_, err := ReadResumed(jobsDir, ids[0], ids[1], uid)
			notGone(t, err)
		}
		_, err := ReadResumed("", sid, firstID, uid)
		notGone(t, err)
	})
}

func mustDo(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
