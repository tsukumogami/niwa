package sources

import (
	"bytes"
	"encoding/json"
	"io"
)

// RelaunchScanBytes bounds how much of what a transcript gained since the
// last recorded pass ReadRelaunchNote reads. The runner writes its relaunch
// note as the relaunched session's first line, right after the death, so the
// note sits at the start of what was added; a pass a few seconds to a minute
// apart adds far less than this.
const RelaunchScanBytes = 4 << 20

// relaunchNotePrefix is how the runner's relaunch note begins: the text of
// the harness line Claude Code writes as the first line of a session it
// restarted after the session's process exited unexpectedly (seen from
// Claude Code 2.1.346). The note is matched on this whole prefix and on the
// line's shape (a main-chain user line marked isMeta whose rowSource is
// harness), never on a part of it, so a model's reply or a tool's output that
// quotes it never matches. A runner that changes the wording reads as no note,
// which leaves the session to be read from its row.
const relaunchNotePrefix = "Continue from where you left off. Note: this session was automatically restarted after its process exited unexpectedly;"

// relaunchNeedle is the part of the prefix a line must contain before it is
// decoded, so the scan decodes almost nothing.
var relaunchNeedle = []byte("restarted after its process exited unexpectedly")

// relaunchLine is the part of a transcript line ReadRelaunchNote decodes.
type relaunchLine struct {
	Type        string `json:"type"`
	IsMeta      bool   `json:"isMeta"`
	IsSidechain bool   `json:"isSidechain"`
	RowSource   string `json:"rowSource"`
	Message     struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

// ReadRelaunchNote reports whether the part of the transcript at path from
// byte offset from on (at most RelaunchScanBytes of it) holds the runner's
// relaunch note. from is the transcript's size at the last recorded pass, so
// a note already there before it is never read again. A line cut by from or
// by the bound is passed over. The file is opened as ReadTurnEnd opens it.
func ReadRelaunchNote(path string, from int64) (bool, error) {
	if from < 0 {
		from = 0
	}
	f, err := openOwnedRegular(path, "the transcript")
	if err != nil {
		return false, err
	}
	defer f.Close()
	// One byte before from says whether from starts a line.
	start := from
	if start > 0 {
		start--
	}
	info, err := f.Stat()
	if err != nil {
		return false, err
	}
	want := info.Size() - start
	if want <= 0 {
		return false, nil
	}
	if want > RelaunchScanBytes+1 {
		want = RelaunchScanBytes + 1
	}
	buf := make([]byte, want)
	n, err := f.ReadAt(buf, start)
	if err != nil && err != io.EOF {
		return false, err
	}
	data := buf[:n]
	if from > 0 && len(data) > 0 {
		if data[0] == '\n' {
			data = data[1:]
		} else if i := bytes.IndexByte(data, '\n'); i >= 0 {
			// from fell inside a line: that line began before it.
			data = data[i+1:]
		} else {
			return false, nil
		}
	}
	for len(data) > 0 {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			// The last line has no end yet, or the bound cut it.
			return false, nil
		}
		line := data[:i]
		data = data[i+1:]
		if isRelaunchNote(line) {
			return true, nil
		}
	}
	return false, nil
}

// isRelaunchNote reports whether one transcript line is the runner's
// relaunch note.
func isRelaunchNote(line []byte) bool {
	if !bytes.Contains(line, relaunchNeedle) {
		return false
	}
	var l relaunchLine
	if json.Unmarshal(line, &l) != nil {
		return false
	}
	if l.Type != "user" || !l.IsMeta || l.IsSidechain || l.RowSource != "harness" || l.Message.Role != "user" {
		return false
	}
	var text string
	if json.Unmarshal(l.Message.Content, &text) == nil {
		return hasNotePrefix(text)
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(l.Message.Content, &blocks) != nil || len(blocks) != 1 || blocks[0].Type != "text" {
		return false
	}
	return hasNotePrefix(blocks[0].Text)
}

func hasNotePrefix(text string) bool {
	return len(text) >= len(relaunchNotePrefix) && text[:len(relaunchNotePrefix)] == relaunchNotePrefix
}
