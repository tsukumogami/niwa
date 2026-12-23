// Package reviewdraft holds a review's draft as niwa keeps it on the host: the
// strict niwa.review-draft/v1 parser, the digest that names one text on one
// commit for one account, and the host store a captured draft lives in.
//
// A review session writes its draft inside its own instance and can rewrite
// it at any time. niwa copies it once, on the host, into a file the session
// can't write, and every later reader uses the copy. The package does no
// capture itself: internal/cli opens the instance's file and hands the bytes
// to Parse.
package reviewdraft

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// DraftSchema is the schema of the draft a review session writes.
const DraftSchema = "niwa.review-draft/v1"

// DraftFileName is the draft's name in the review's instance.
const DraftFileName = "watch-review-draft.json"

// The verdicts a draft can suggest and a review can carry.
const (
	VerdictComment        = "COMMENT"
	VerdictApprove        = "APPROVE"
	VerdictRequestChanges = "REQUEST_CHANGES"
)

// The sides of a diff a line comment sits on.
const (
	SideLeft  = "LEFT"
	SideRight = "RIGHT"
)

// Draft is one parsed draft. It names the commit its author read and nothing
// else about the target: owner, repository and number come from niwa's own
// staged record, never from here.
type Draft struct {
	ReviewedCommit string
	Verdict        string
	Body           string
	Comments       []Comment
}

// Comment is one line comment. StartLine and StartSide are nil when the
// comment sits on a single line.
type Comment struct {
	Path      string  `json:"path"`
	Line      int     `json:"line"`
	Side      string  `json:"side"`
	StartLine *int    `json:"start_line"`
	StartSide *string `json:"start_side"`
	Body      string  `json:"body"`
}

// InvalidError is a draft that isn't a niwa.review-draft/v1 document. Field
// names where: a field path such as comments[2].line, or "draft" for the
// document itself.
type InvalidError struct {
	Field   string
	Problem string
}

func (e *InvalidError) Error() string { return e.Field + ": " + e.Problem }

func invalid(field, format string, args ...any) error {
	return &InvalidError{Field: field, Problem: fmt.Sprintf(format, args...)}
}

const wholeDraft = "draft"

var commitPattern = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

// ValidCommit reports whether s is a full commit id in lowercase hex.
func ValidCommit(s string) bool { return commitPattern.MatchString(s) }

// ValidVerdict reports whether s is one of the three verdicts.
func ValidVerdict(s string) bool {
	return s == VerdictComment || s == VerdictApprove || s == VerdictRequestChanges
}

// Parse reads a niwa.review-draft/v1 document strictly. Field names match
// exactly, and an unknown or repeated field, a missing or null required one,
// a value of the wrong type or anything after the document is an
// *InvalidError naming the field. schema may be left out; when given it must
// be DraftSchema. A comment's start_line and start_side may be null, which
// reads as left out.
func Parse(data []byte) (Draft, error) {
	var d Draft
	if !utf8.Valid(data) {
		return d, invalid(wholeDraft, "it isn't valid UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	fields, err := readObject(dec, wholeDraft, "", "schema", "reviewed_commit", "verdict", "body", "comments")
	if err != nil {
		return d, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return d, invalid(wholeDraft, "there is more after the JSON document")
	}
	if raw, ok := fields["schema"]; ok {
		s, err := stringValue(raw, "schema")
		if err != nil {
			return d, err
		}
		if s != DraftSchema {
			return d, invalid("schema", "it isn't %s", DraftSchema)
		}
	}
	if d.ReviewedCommit, err = requiredString(fields, "", "reviewed_commit"); err != nil {
		return d, err
	}
	if !ValidCommit(d.ReviewedCommit) {
		return d, invalid("reviewed_commit", "it isn't a full commit id in lowercase hex")
	}
	if d.Verdict, err = requiredString(fields, "", "verdict"); err != nil {
		return d, err
	}
	if !ValidVerdict(d.Verdict) {
		return d, invalid("verdict", "it isn't %s, %s or %s", VerdictComment, VerdictApprove, VerdictRequestChanges)
	}
	if d.Body, err = requiredString(fields, "", "body"); err != nil {
		return d, err
	}
	if raw, ok := fields["comments"]; ok {
		if d.Comments, err = parseComments(raw); err != nil {
			return d, err
		}
	}
	if err := checkContent(d.Body, d.Comments); err != nil {
		return d, err
	}
	return d, nil
}

func parseComments(raw json.RawMessage) ([]Comment, error) {
	var items []json.RawMessage
	if isNull(raw) || json.Unmarshal(raw, &items) != nil {
		return nil, invalid("comments", "it isn't a list")
	}
	comments := make([]Comment, 0, len(items))
	for i, item := range items {
		at := fmt.Sprintf("comments[%d]", i)
		fields, err := readObject(json.NewDecoder(bytes.NewReader(item)), at, at+".", "path", "line", "side", "start_line", "start_side", "body")
		if err != nil {
			return nil, err
		}
		var c Comment
		if c.Path, err = requiredString(fields, at+".", "path"); err != nil {
			return nil, err
		}
		line, ok := fields["line"]
		if !ok {
			return nil, invalid(at+".line", "it is missing")
		}
		if c.Line, err = intValue(line, at+".line"); err != nil {
			return nil, err
		}
		if c.Side, err = requiredString(fields, at+".", "side"); err != nil {
			return nil, err
		}
		if raw, ok := fields["start_line"]; ok && !isNull(raw) {
			n, err := intValue(raw, at+".start_line")
			if err != nil {
				return nil, err
			}
			c.StartLine = &n
		}
		if raw, ok := fields["start_side"]; ok && !isNull(raw) {
			s, err := stringValue(raw, at+".start_side")
			if err != nil {
				return nil, err
			}
			c.StartSide = &s
		}
		if c.Body, err = requiredString(fields, at+".", "body"); err != nil {
			return nil, err
		}
		comments = append(comments, c)
	}
	return comments, nil
}

// checkContent checks the values a review posts, whichever document they came
// from: the draft, an edit, or the stored copy read back. Every string is
// drawn from the allowlist and held to its cap, and so is the comment count.
func checkContent(body string, comments []Comment) error {
	if len(comments) > MaxComments {
		return invalid("comments", "it holds %d comments, more than the %d a review takes", len(comments), MaxComments)
	}
	if err := checkText("body", body, true); err != nil {
		return err
	}
	if strings.TrimSpace(body) == "" && len(comments) == 0 {
		return invalid("body", "it is empty and the draft has no comments")
	}
	for i, c := range comments {
		at := fmt.Sprintf("comments[%d].", i)
		if len(c.Path) > MaxPathBytes {
			return invalid(at+"path", "it is %d bytes long, more than %d", len(c.Path), MaxPathBytes)
		}
		if err := checkText(at+"path", c.Path, false); err != nil {
			return err
		}
		if err := checkText(at+"body", c.Body, true); err != nil {
			return err
		}
		switch {
		case !validPath(c.Path):
			return invalid(at+"path", "it isn't a plain path relative to the repository")
		case c.Line < 1:
			return invalid(at+"line", "it isn't a line number from 1 up")
		case !validSide(c.Side):
			return invalid(at+"side", "it isn't %s or %s", SideLeft, SideRight)
		case c.StartSide != nil && c.StartLine == nil:
			return invalid(at+"start_side", "it needs a start_line")
		case c.StartSide != nil && !validSide(*c.StartSide):
			return invalid(at+"start_side", "it isn't %s or %s", SideLeft, SideRight)
		case c.StartLine != nil && *c.StartLine < 1:
			return invalid(at+"start_line", "it isn't a line number from 1 up")
		case c.StartLine != nil && (c.StartSide == nil || *c.StartSide == c.Side) && *c.StartLine >= c.Line:
			return invalid(at+"start_line", "it isn't before line")
		case strings.TrimSpace(c.Body) == "":
			return invalid(at+"body", "it is empty")
		}
	}
	return nil
}

func validSide(s string) bool { return s == SideLeft || s == SideRight }

// validPath reports whether p is a clean slash-separated path inside a
// repository, holding nothing a terminal or a reader would act on.
func validPath(p string) bool {
	if p == "" || path.IsAbs(p) || path.Clean(p) != p || p == "." || p == ".." || strings.HasPrefix(p, "../") {
		return false
	}
	for _, r := range p {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

// readObject reads one JSON object from dec, its member names matched exactly
// against allowed. name is how an error names the object itself and prefix
// what comes before a member's name.
func readObject(dec *json.Decoder, name, prefix string, allowed ...string) (map[string]json.RawMessage, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, invalid(name, "it isn't valid JSON")
	}
	if tok != json.Delim('{') {
		return nil, invalid(name, "it isn't a JSON object")
	}
	fields := map[string]json.RawMessage{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, invalid(name, "it isn't valid JSON")
		}
		key, ok := tok.(string)
		if !ok {
			return nil, invalid(name, "it isn't valid JSON")
		}
		if !slices.Contains(allowed, key) {
			return nil, invalid(prefix+quoteKey(key), "it isn't a field of %s", DraftSchema)
		}
		if _, dup := fields[key]; dup {
			return nil, invalid(prefix+key, "it is given twice")
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, invalid(name, "it isn't valid JSON")
		}
		fields[key] = raw
	}
	if _, err := dec.Token(); err != nil {
		return nil, invalid(name, "it isn't valid JSON")
	}
	return fields, nil
}

// quoteKey is a member name the draft's author chose, safe to print: quoted,
// in ASCII, and cut when long.
func quoteKey(key string) string {
	const most = 40
	if r := []rune(key); len(r) > most {
		key = string(r[:most]) + "..."
	}
	return strconv.QuoteToASCII(key)
}

func isNull(raw json.RawMessage) bool { return string(bytes.TrimSpace(raw)) == "null" }

func requiredString(fields map[string]json.RawMessage, prefix, name string) (string, error) {
	raw, ok := fields[name]
	if !ok {
		return "", invalid(prefix+name, "it is missing")
	}
	return stringValue(raw, prefix+name)
}

func stringValue(raw json.RawMessage, field string) (string, error) {
	var s string
	if isNull(raw) || json.Unmarshal(raw, &s) != nil {
		return "", invalid(field, "it isn't a string")
	}
	return s, nil
}

// intValue reads a whole number that fits in 32 bits, so a number means the
// same on every platform niwa builds for and an absurd line is refused here.
func intValue(raw json.RawMessage, field string) (int, error) {
	var n int32
	if isNull(raw) || json.Unmarshal(raw, &n) != nil {
		return 0, invalid(field, "it isn't a whole number")
	}
	return int(n), nil
}
