package admission

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func recordVerdict() Verdict {
	return Verdict{
		Input:          "disk",
		At:             "/secret/workspace/root",
		AvailableBytes: 123456,
		FloorGiB:       15,
		FloorFrom:      LevelMachine,
		Short:          true,
	}
}

// recordFile returns a record path under a not-yet-created .niwa directory.
func recordFile(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), ".niwa", RecordFileName)
}

func readLines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.TrimSuffix(string(data), "\n")
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

func TestRecordLineHoldsTheFieldsAndNoPathOrSessionID(t *testing.T) {
	path := recordFile(t)
	// A zone other than UTC proves the time is converted.
	zone := time.FixedZone("x", 3*3600)
	now := time.Date(2026, 11, 30, 15, 4, 5, 0, zone)
	cases := []struct{ command, event string }{
		{CommandDispatch, EventRefused},
		{CommandCreate, EventRefused},
		{CommandDispatch, EventBypassed},
		{CommandCreate, EventBypassed},
		{CommandWatch, EventDeferred},
		{CommandHook, EventWarned},
	}
	for _, c := range cases {
		if err := appendRecord(path, recordMax, now, c.command, c.event, recordVerdict()); err != nil {
			t.Fatalf("%s %s: %v", c.command, c.event, err)
		}
	}
	lines := readLines(t, path)
	if len(lines) != len(cases) {
		t.Fatalf("got %d lines, want %d", len(lines), len(cases))
	}
	for i, line := range lines {
		var got map[string]any
		if err := json.Unmarshal([]byte(line), &got); err != nil {
			t.Fatalf("line %d is not one JSON object: %v\n%s", i, err, line)
		}
		want := map[string]any{
			"time":            "2026-11-30T12:04:05Z",
			"command":         cases[i].command,
			"event":           cases[i].event,
			"resource":        "disk",
			"available_bytes": float64(123456),
			"floor_gib":       float64(15),
			"floor_from":      "machine",
		}
		if len(got) != len(want) {
			t.Errorf("line %d holds %d keys, want %d: %s", i, len(got), len(want), line)
		}
		for k, v := range want {
			if got[k] != v {
				t.Errorf("line %d: %s = %v, want %v", i, k, got[k], v)
			}
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, banned := range []string{"/secret", "workspace/root", "session", "\"at\"", "\"path\""} {
		if bytes.Contains(data, []byte(banned)) {
			t.Errorf("the record holds %q:\n%s", banned, data)
		}
	}
}

func TestRecordFileAndDirectoryModes(t *testing.T) {
	path := recordFile(t)
	if err := appendRecord(path, recordMax, time.Now(), CommandDispatch, EventRefused, recordVerdict()); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("record mode = %v, want 0600", info.Mode().Perm())
	}
	dir, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if dir.Mode().Perm() != 0o700 {
		t.Errorf("a created directory has mode %v, want 0700", dir.Mode().Perm())
	}
}

func TestRecordKeepsEveryStringOnOneLine(t *testing.T) {
	path := recordFile(t)
	v := recordVerdict()
	v.Input = "di\nsk\x00" + strings.Repeat("x", 1000)
	v.FloorFrom = Level("a\r\nb")
	if err := appendRecord(path, recordMax, time.Now(), "dis\npatch", "ref\tused", v); err != nil {
		t.Fatal(err)
	}
	lines := readLines(t, path)
	if len(lines) != 1 {
		t.Fatalf("a line with newlines in its strings became %d lines", len(lines))
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &got); err != nil {
		t.Fatal(err)
	}
	if n := len(got["resource"].(string)); n > recordLineMax {
		t.Errorf("resource is %d bytes, want at most %d", n, recordLineMax)
	}
}

func TestRecordUsesTheHomeDirectory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := Record(CommandHook, EventWarned, recordVerdict()); err != nil {
		t.Fatal(err)
	}
	lines := readLines(t, filepath.Join(home, ".niwa", RecordFileName))
	if len(lines) != 1 || !strings.Contains(lines[0], `"event":"warned"`) {
		t.Fatalf("record = %v", lines)
	}
}

func TestRecordRotatesAtTheLimitKeepingOneOlderFile(t *testing.T) {
	path := recordFile(t)
	const limit = 400
	write := func() {
		t.Helper()
		if err := appendRecord(path, limit, time.Now(), CommandDispatch, EventRefused, recordVerdict()); err != nil {
			t.Fatal(err)
		}
	}
	write()
	first, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	perLine := first.Size()
	// Fill the file to the limit; no rotation yet, so there is no .1.
	n := 1
	for int64(n)*perLine < limit {
		write()
		n++
	}
	if _, err := os.Stat(path + ".1"); err == nil {
		t.Fatal("the file rotated before it reached the limit")
	}
	// The next line finds the file full: it is renamed and a fresh one starts.
	write()
	if got := readLines(t, path); len(got) != 1 {
		t.Fatalf("the fresh file holds %d lines, want 1", len(got))
	}
	if got := readLines(t, path+".1"); len(got) != n {
		t.Fatalf("the older file holds %d lines, want %d", len(got), n)
	}
	// Rotating again replaces the older file; no .2 appears.
	for i := 0; i < n+2; i++ {
		write()
	}
	if _, err := os.Stat(path + ".2"); err == nil {
		t.Error("a second older generation was kept")
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Errorf("the directory holds %d entries, want admission.log and admission.log.1", len(entries))
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("the rotated-in file has mode %v, want 0600", info.Mode().Perm())
	}
}

func TestRecordRefusesALinkAtTheFile(t *testing.T) {
	path := recordFile(t)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.WriteFile(target, []byte("keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if err := appendRecord(path, recordMax, time.Now(), CommandDispatch, EventRefused, recordVerdict()); err == nil {
		t.Fatal("a link at the record was followed")
	}
	if got, _ := os.ReadFile(target); string(got) != "keep\n" {
		t.Errorf("the link's target was written: %q", got)
	}
}

func TestRecordRefusesADirectoryAtTheFile(t *testing.T) {
	path := recordFile(t)
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := appendRecord(path, recordMax, time.Now(), CommandDispatch, EventRefused, recordVerdict()); err == nil {
		t.Fatal("a directory at the record was written")
	}
}

func TestRecordRefusesADirectoryThatIsALinkOrAFile(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(base, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, dir := range map[string]string{"link": link, "file": file} {
		if err := appendRecord(filepath.Join(dir, RecordFileName), recordMax, time.Now(), CommandDispatch, EventRefused, recordVerdict()); err == nil {
			t.Errorf("a %s as the directory was written through", name)
		}
	}
	if _, err := os.Stat(filepath.Join(real, RecordFileName)); err == nil {
		t.Error("a line landed behind the directory link")
	}
}

func TestRecordFailsWhenTheDirectoryCannotBeCreated(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can write anywhere")
	}
	base := t.TempDir()
	if err := os.Chmod(base, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(base, 0o700) })
	if err := appendRecord(filepath.Join(base, ".niwa", RecordFileName), recordMax, time.Now(), CommandDispatch, EventRefused, recordVerdict()); err == nil {
		t.Fatal("an unwritable home was written")
	}
}

// stubOwnership makes ownedByUser answer false for what deny matches and the
// real answer for everything else, and restores it when the test ends.
func stubOwnership(t *testing.T, deny func(os.FileInfo) bool) {
	t.Helper()
	orig := ownedByUser
	ownedByUser = func(info os.FileInfo) bool {
		if deny(info) {
			return false
		}
		return orig(info)
	}
	t.Cleanup(func() { ownedByUser = orig })
}

// A record file another user owns is never written, even though the directory
// holding it passes.
func TestRecordRefusesAFileTheUserDoesNotOwn(t *testing.T) {
	path := recordFile(t)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("existing\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stubOwnership(t, func(info os.FileInfo) bool { return info.Mode().IsRegular() })

	if err := appendRecord(path, recordMax, time.Now(), CommandDispatch, EventRefused, recordVerdict()); err == nil {
		t.Fatal("a record file the user doesn't own was written")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != int64(len("existing\n")) {
		t.Errorf("the file grew to %d bytes, want it unchanged", info.Size())
	}
}

// A directory another user owns is never written into, even for a file the
// user could create there.
func TestRecordRefusesADirectoryTheUserDoesNotOwn(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, RecordFileName)
	stubOwnership(t, func(info os.FileInfo) bool { return info.IsDir() })

	if err := appendRecord(path, recordMax, time.Now(), CommandDispatch, EventRefused, recordVerdict()); err == nil {
		t.Fatal("a directory the user doesn't own was written into")
	}
	if _, err := os.Lstat(path); err == nil {
		t.Error("a record file was created in a directory the user doesn't own")
	}
}
