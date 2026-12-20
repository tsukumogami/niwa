package sources

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

const recordPID = 4242

// writeStatusRecord writes sessions/<recordPID>.json under a new sessions
// directory and returns the directory.
func writeStatusRecord(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "4242.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestReadStatusRecord(t *testing.T) {
	sid := `"sessionId":"` + askSession + `"`
	for name, tc := range map[string]struct {
		body string
		want StatusRecord
	}{
		"waiting on a permission prompt": {`{` + sid + `,"pid":4242,"status":"waiting","waitingFor":"permission prompt"}`, StatusRecordPermission},
		"waiting on a question":          {`{` + sid + `,"status":"waiting","waitingFor":"input needed"}`, StatusRecordOther},
		"waiting on nothing named":       {`{` + sid + `,"status":"waiting"}`, StatusRecordOther},
		"a waitingFor object":            {`{` + sid + `,"status":"waiting","waitingFor":{"kind":"x"}}`, StatusRecordOther},
		"busy with a stale waitingFor":   {`{` + sid + `,"status":"busy","waitingFor":"permission prompt"}`, StatusRecordOther},
		"idle":                           {`{` + sid + `,"status":"idle"}`, StatusRecordOther},
		"a status that isn't a string":   {`{` + sid + `,"status":7,"waitingFor":"permission prompt"}`, StatusRecordUnreadable},
		"another session's":              {`{"sessionId":"bbbbbbbb-2222-4222-8222-222222222222","status":"waiting","waitingFor":"permission prompt"}`, StatusRecordUnreadable},
		"no session id":                  {`{"status":"waiting","waitingFor":"permission prompt"}`, StatusRecordUnreadable},
		"doesn't decode":                 {`{"sessionId":`, StatusRecordUnreadable},
		"too large":                      {`{` + sid + `,"status":"waiting","waitingFor":"permission prompt","pad":"` + strings.Repeat("x", MaxStatusRecordBytes) + `"}`, StatusRecordUnreadable},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := ReadStatusRecord(writeStatusRecord(t, tc.body), recordPID, askSession)
			if got != tc.want {
				t.Fatalf("ReadStatusRecord = %q (%v), want %q", got, err, tc.want)
			}
			if (err != nil) != (tc.want == StatusRecordUnreadable) {
				t.Fatalf("ReadStatusRecord error = %v for %q", err, got)
			}
			if err != nil && strings.Contains(err.Error(), "permission prompt") {
				t.Fatalf("the error quotes the record: %v", err)
			}
		})
	}
}

func TestReadStatusRecordFiles(t *testing.T) {
	body := `{"sessionId":"` + askSession + `","status":"waiting","waitingFor":"permission prompt"}`

	t.Run("no record", func(t *testing.T) {
		got, err := ReadStatusRecord(t.TempDir(), recordPID, askSession)
		if got != StatusRecordNone || err != nil {
			t.Fatalf("ReadStatusRecord = %q, %v; want none", got, err)
		}
	})
	t.Run("no sessions directory", func(t *testing.T) {
		got, err := ReadStatusRecord(filepath.Join(t.TempDir(), "missing"), recordPID, askSession)
		if got != StatusRecordNone || err != nil {
			t.Fatalf("ReadStatusRecord = %q, %v; want none", got, err)
		}
	})
	t.Run("no directory named", func(t *testing.T) {
		if got, _ := ReadStatusRecord("", recordPID, askSession); got != StatusRecordUnreadable {
			t.Fatalf("ReadStatusRecord = %q, want unreadable", got)
		}
	})
	t.Run("no pid", func(t *testing.T) {
		if got, _ := ReadStatusRecord(writeStatusRecord(t, body), 0, askSession); got != StatusRecordUnreadable {
			t.Fatalf("ReadStatusRecord = %q, want unreadable", got)
		}
	})
	t.Run("a symlink", func(t *testing.T) {
		target := writeStatusRecord(t, body)
		dir := t.TempDir()
		if err := os.Symlink(filepath.Join(target, "4242.json"), filepath.Join(dir, "4242.json")); err != nil {
			t.Fatal(err)
		}
		if got, _ := ReadStatusRecord(dir, recordPID, askSession); got != StatusRecordUnreadable {
			t.Fatalf("ReadStatusRecord = %q, want unreadable", got)
		}
	})
	t.Run("a directory", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, "4242.json"), 0o700); err != nil {
			t.Fatal(err)
		}
		if got, _ := ReadStatusRecord(dir, recordPID, askSession); got != StatusRecordUnreadable {
			t.Fatalf("ReadStatusRecord = %q, want unreadable", got)
		}
	})
	t.Run("a fifo", func(t *testing.T) {
		dir := t.TempDir()
		if err := syscall.Mkfifo(filepath.Join(dir, "4242.json"), 0o600); err != nil {
			t.Skipf("mkfifo: %v", err)
		}
		if got, _ := ReadStatusRecord(dir, recordPID, askSession); got != StatusRecordUnreadable {
			t.Fatalf("ReadStatusRecord = %q, want unreadable", got)
		}
	})
}

// ReadUnwatched answers "nobody attached" only for a record of the session
// that holds unwatched as exactly true; the attach-signal probe saw the field
// true with no viewer and absent while a terminal was attached.
func TestReadUnwatched(t *testing.T) {
	sid := `"sessionId":"` + askSession + `"`
	for name, tc := range map[string]struct {
		body string
		want string // "" for nil
	}{
		"true, nobody attached":     {`{` + sid + `,"status":"idle","unwatched":true}`, ""},
		"absent, as while attached": {`{` + sid + `,"status":"idle"}`, "Claude Code's status record has no unwatched field"},
		"false":                     {`{` + sid + `,"status":"idle","unwatched":false}`, "Claude Code's status record reads unwatched false"},
		"a string":                  {`{` + sid + `,"status":"idle","unwatched":"true"}`, "Claude Code's status record holds an unwatched value other than true"},
		"null":                      {`{` + sid + `,"status":"idle","unwatched":null}`, "Claude Code's status record holds an unwatched value other than true"},
		"another session's record":  {`{"sessionId":"other","unwatched":true}`, "Claude Code's status record names another session"},
		"no session id":             {`{"unwatched":true}`, "Claude Code's status record names no session"},
		"not json":                  {`{` + sid, "Claude Code's status record isn't valid JSON"},
	} {
		t.Run(name, func(t *testing.T) {
			err := ReadUnwatched(writeStatusRecord(t, tc.body), 4242, askSession)
			if got := errText(err); got != tc.want {
				t.Errorf("ReadUnwatched = %q, want %q", got, tc.want)
			}
		})
	}
	for name, tc := range map[string]struct {
		err  error
		want string
	}{
		"no record":    {ReadUnwatched(t.TempDir(), 4242, askSession), "Claude Code has no status record for the session's process"},
		"no pid":       {ReadUnwatched(writeStatusRecord(t, `{`+sid+`,"unwatched":true}`), 0, askSession), "the session is listed with no process id"},
		"no directory": {ReadUnwatched("", 4242, askSession), "Claude Code's status record for the session's process can't be read"},
	} {
		if got := errText(tc.err); got != tc.want {
			t.Errorf("%s: ReadUnwatched = %q, want %q", name, got, tc.want)
		}
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
