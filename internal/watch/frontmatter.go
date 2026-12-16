package watch

import (
	"bytes"
	"errors"
	"strings"
)

// MaxDocumentBytes caps how much of a watched document the status scanner
// reads. A document larger than this is reported as unparseable and never
// staged: its status line is in the first few lines of any real document, and
// the cap keeps a hostile file from costing the pass more than this.
const MaxDocumentBytes = 64 << 10

// Errors ScanStatus returns. Each one means the document's status can't be
// read, which the document source reports and never stages.
var (
	ErrNoFrontmatter       = errors.New("no frontmatter block")
	ErrUnclosedFrontmatter = errors.New("the frontmatter block never closes")
	ErrNoStatus            = errors.New("no top-level status line in the frontmatter")
	ErrDocumentTooLarge    = errors.New("the document is larger than the scanner reads")
)

// ScanStatus reads the frontmatter `status:` value of a watched document. It
// is a line scanner, not a YAML parser, and it evaluates nothing: the
// frontmatter block is the first line `---` up to the next line `---`, and the
// value is the first top-level `status:` line inside it (no leading
// whitespace), trimmed, with one pair of matching quotes removed. Anything
// else -- no block, a block that never closes, no status line, an empty value
// -- is an error, and the document counts as unparseable.
//
// The value is returned only to be compared with "Accepted" and recorded in
// the source's own state; it never reaches a prompt or a log line.
func ScanStatus(data []byte) (string, error) {
	if len(data) > MaxDocumentBytes {
		return "", ErrDocumentTooLarge
	}
	lines := bytes.Split(data, []byte("\n"))
	if len(lines) == 0 || !isFenceLine(lines[0]) {
		return "", ErrNoFrontmatter
	}
	status, found := "", false
	for _, raw := range lines[1:] {
		line := strings.TrimSuffix(string(raw), "\r")
		if isFenceLine(raw) {
			if !found {
				return "", ErrNoStatus
			}
			return status, nil
		}
		if found {
			continue
		}
		rest, ok := strings.CutPrefix(line, "status:")
		if !ok {
			continue
		}
		v := unquote(strings.TrimSpace(rest))
		if v == "" {
			return "", ErrNoStatus
		}
		status, found = v, true
	}
	return "", ErrUnclosedFrontmatter
}

// isFenceLine reports whether a line is a frontmatter fence: exactly `---`,
// allowing a trailing carriage return and trailing spaces.
func isFenceLine(line []byte) bool {
	return strings.TrimRight(string(line), " \t\r") == "---"
}

// unquote strips one pair of matching single or double quotes, or, for an
// unquoted value, a trailing ` #` comment.
func unquote(v string) string {
	if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
		return strings.TrimSpace(v[1 : len(v)-1])
	}
	if i := strings.Index(v, " #"); i >= 0 {
		v = strings.TrimSpace(v[:i])
	}
	return v
}
