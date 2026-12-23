package sources

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// relaunchFixture is the relaunch note as Claude Code 2.1.346 wrote it on a
// session it restarted after a kill -9 of the session's process: one line,
// copied from the transcript with only its cwd and gitBranch replaced.
const relaunchFixture = "testdata/relaunch-note-2.1.346.jsonl"

func readFixture(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(relaunchFixture)
	if err != nil {
		t.Fatal(err)
	}
	return bytes.TrimRight(data, "\n")
}

// assistantLine is a model reply in the middle of a turn.
const assistantLine = `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"working"}]}}`

// TestRelaunchNoteFixtureMatches pins the note to the text this host's runner
// writes: a change to the prefix, or to the line's shape, fails here.
func TestRelaunchNoteFixtureMatches(t *testing.T) {
	note := readFixture(t)
	if !isRelaunchNote(note) {
		t.Fatalf("the 2.1.346 relaunch note doesn't match:\n%s", note)
	}
	if !bytes.Contains(note, []byte(relaunchNotePrefix)) {
		t.Fatalf("the fixture doesn't hold the prefix %q", relaunchNotePrefix)
	}
}

// TestReadRelaunchNoteReadsOnlyWhatWasAdded finds the note only past from,
// the size at the last recorded pass.
func TestReadRelaunchNoteReadsOnlyWhatWasAdded(t *testing.T) {
	note := string(readFixture(t))
	path := writeTranscript(t, userLine, assistantLine, note, assistantLine)
	data, _ := os.ReadFile(path)
	before := int64(len(userLine) + len(assistantLine) + 2)
	after := before + int64(len(note)) + 1
	for _, tc := range []struct {
		name string
		from int64
		want bool
	}{
		{"from the start", 0, true},
		{"from the line before the note", before, true},
		{"from inside the line before the note", before - 5, true},
		{"from inside the note", before + 5, false},
		{"from after the note", after, false},
		{"from the end", int64(len(data)), false},
		{"from past the end", int64(len(data)) + 100, false},
	} {
		got, err := ReadRelaunchNote(path, tc.from)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got != tc.want {
			t.Fatalf("%s: found %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestReadRelaunchNoteIgnoresLookalikes holds the match to the runner's own
// line: the same words in a person's prompt, a model's reply, a tool's
// output, a subagent, or a line with other wording are no note.
func TestReadRelaunchNoteIgnoresLookalikes(t *testing.T) {
	note := string(readFixture(t))
	text := "Continue from where you left off. Note: this session was automatically restarted after its process exited unexpectedly; the user has not sent a new message since the restart."
	lookalikes := map[string]string{
		"a person's prompt": strings.Replace(strings.Replace(note, `"isMeta":true`, `"isMeta":false`, 1), `"rowSource":"harness"`, `"rowSource":"user"`, 1),
		"not meta":          strings.Replace(note, `"isMeta":true`, `"isMeta":false`, 1),
		"no harness source": strings.Replace(note, `"rowSource":"harness"`, `"rowSource":"user"`, 1),
		"a subagent's line": strings.Replace(note, `"isSidechain":false`, `"isSidechain":true`, 1),
		"other wording":     strings.Replace(note, "exited unexpectedly;", "exited unexpectedly (code 137);", 1),
		"text not at start": strings.Replace(note, `"text":"Continue`, `"text":"Note. Continue`, 1),
		"a model's reply":   `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"` + text + `"}]}}`,
		"a tool's output":   `{"type":"user","isMeta":true,"rowSource":"harness","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"x","content":"` + text + `"}]}}`,
		"two blocks":        strings.Replace(note, `"content":[{`, `"content":[{"type":"text","text":"x"},{`, 1),
		"not json":          "Continue " + text,
		"note with no end":  "",
	}
	for name, line := range lookalikes {
		var path string
		if name == "note with no end" {
			// A note the runner is still writing, with no newline yet.
			path = filepath.Join(t.TempDir(), "t.jsonl")
			if err := os.WriteFile(path, []byte(userLine+"\n"+note), 0o600); err != nil {
				t.Fatal(err)
			}
		} else {
			path = writeTranscript(t, userLine, line, assistantLine)
		}
		got, err := ReadRelaunchNote(path, 0)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got {
			t.Fatalf("%s read as a relaunch note", name)
		}
	}
	// A plain-string content with the note text is the note too.
	str := strings.Replace(note, `"content":[{"type":"text","text":"`+strings.SplitN(strings.SplitN(note, `"text":"`, 2)[1], `"`, 2)[0]+`"}]`, `"content":"`+text+`"`, 1)
	if got, _ := ReadRelaunchNote(writeTranscript(t, str), 0); !got {
		t.Fatalf("a string content note didn't match:\n%s", str)
	}
}

// TestReadRelaunchNoteRefusesWhatItWontRead gives an error, and no note, for
// a path that isn't a regular file the user owns.
func TestReadRelaunchNoteRefusesWhatItWontRead(t *testing.T) {
	dir := t.TempDir()
	if got, err := ReadRelaunchNote(filepath.Join(dir, "missing.jsonl"), 0); err == nil || got {
		t.Fatalf("missing file: found %v, err %v", got, err)
	}
	if got, err := ReadRelaunchNote(dir, 0); err == nil || got {
		t.Fatalf("a directory: found %v, err %v", got, err)
	}
	target := writeTranscript(t, string(readFixture(t)))
	link := filepath.Join(dir, "link.jsonl")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadRelaunchNote(link, 0); err == nil || got {
		t.Fatalf("a symlink: found %v, err %v", got, err)
	}
}

// TestReadRelaunchNoteIsBounded reads no further than RelaunchScanBytes past
// from: a note beyond the bound isn't found.
func TestReadRelaunchNoteIsBounded(t *testing.T) {
	filler := `{"type":"assistant","message":{"content":"` + strings.Repeat("x", 1<<10) + `"}}`
	var lines []string
	for n := 0; n < RelaunchScanBytes/len(filler)+2; n++ {
		lines = append(lines, filler)
	}
	lines = append(lines, string(readFixture(t)))
	if got, err := ReadRelaunchNote(writeTranscript(t, lines...), 0); err != nil || got {
		t.Fatalf("a note past the bound: found %v, err %v", got, err)
	}
}
