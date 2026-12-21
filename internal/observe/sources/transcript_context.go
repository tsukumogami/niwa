package sources

import (
	"bytes"
	"encoding/json"
	"strings"
)

// ContextScanBytes bounds how much of a transcript's end ReadContextHolds
// reads. Text older than this reads as not held, which errs toward sending it
// again.
const ContextScanBytes = 32 << 20

// compactNeedle is the part of a compaction boundary line a line must contain
// before it is decoded, so the scan decodes almost nothing.
var compactNeedle = []byte(`"compact_boundary"`)

// contextLine is the part of a transcript line ReadContextHolds decodes.
type contextLine struct {
	Type        string `json:"type"`
	Subtype     string `json:"subtype"`
	IsSidechain bool   `json:"isSidechain"`
}

// ReadContextHolds reports whether text is in the session's context as its
// transcript at path records it: on a main-chain line written after the
// session's last compaction, within the last ContextScanBytes of the file.
//
// Claude Code writes each transcript line as one JSON object, and a prompt, a
// hook's added context or a tool's output holds text as a JSON string, so the
// text is looked for in its JSON-escaped form. A compaction writes a
// main-chain system line whose subtype is compact_boundary; what came before
// it is no longer in the context, so a match before the last boundary doesn't
// count. A clear starts a new transcript, which holds nothing from before it.
// A subagent's line (isSidechain) is never the session's own context, so it
// neither holds the text nor ends it. A line that doesn't decode is passed
// over, so a line still being written counts for nothing.
//
// The transcript is the session's own record and any process running as the
// user can write it. A caller uses the answer only to leave out text the
// session would otherwise be sent again; a wrong true means the session isn't
// shown text identical to what its transcript already holds. The file is
// opened as ReadTurnEnd opens it.
func ReadContextHolds(path, text string) (bool, error) {
	if text == "" {
		return false, nil
	}
	needle, err := jsonEscaped(text)
	if err != nil {
		return false, err
	}
	f, info, err := openOwned(path, "the transcript")
	if err != nil {
		return false, err
	}
	defer f.Close()
	data, _, err := tailAt(f, info.Size(), ContextScanBytes, "the transcript")
	if err != nil {
		return false, err
	}
	held := false
	for len(data) > 0 {
		line := data
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			line, data = data[:i], data[i+1:]
		} else {
			data = nil
		}
		hasText := bytes.Contains(line, needle)
		if !hasText && !bytes.Contains(line, compactNeedle) {
			continue
		}
		var l contextLine
		if json.Unmarshal(line, &l) != nil || l.IsSidechain {
			continue
		}
		switch {
		case l.Type == "system" && l.Subtype == "compact_boundary":
			held = false
		case hasText:
			held = true
		}
	}
	return held, nil
}

// jsonEscaped is text as it appears inside a JSON string Claude Code wrote:
// quotes, backslashes and control characters escaped, and <, > and & left as
// they are, since Claude Code's JSON doesn't escape them.
func jsonEscaped(text string) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(text); err != nil {
		return nil, err
	}
	s := strings.TrimSuffix(b.String(), "\n")
	return []byte(s[1 : len(s)-1]), nil
}
