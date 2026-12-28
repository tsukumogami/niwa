package gate

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// WorkflowName reads the top-level name of a GitHub Actions workflow file:
// "" when the file gives none, since GitHub then goes by the file's path. ok
// is false when the file doesn't give it plainly. It isn't a YAML parser: it
// takes the layout every workflow file normally has, a mapping whose keys
// start their lines, and anything that could hide or change the name is
// refused rather than guessed at.
//
// So every line that starts at the left margin must be blank, a comment, a
// plain key, or an item of the list the key above it holds, with one ---
// allowed before them all. In that layout a key of the file itself can't be
// anywhere but at the start of such a line. The name must be there once, as
// one line of plain or simply quoted text that YAML reads as a string.
func WorkflowName(text string) (name string, ok bool) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	// The other line breaks YAML versions know, and a byte order mark.
	if !utf8.ValidString(text) || strings.ContainsAny(text, "\r\x00\u0085\u2028\u2029\ufeff\ufffd") {
		return "", false
	}
	lines := strings.Split(text, "\n")
	keys, start, named := 0, false, false
	for i, line := range lines {
		rest := strings.TrimLeft(line, " \t")
		switch {
		case rest == "" || rest[0] == '#':
			continue
		case line == "---" && keys == 0 && !start:
			start = true
			continue
		case line[0] == ' ' || line[0] == '\t' || strings.HasPrefix(line, "- "):
			// Something inside a key's value, once there is a key.
			if keys == 0 {
				return "", false
			}
			continue
		}
		m := workflowKey.FindStringSubmatch(line)
		if m == nil {
			return "", false
		}
		keys++
		key := strings.Trim(m[1], `"'`)
		if !strings.EqualFold(key, "name") {
			continue
		}
		if key != "name" || named || continues(lines[i+1:]) {
			return "", false
		}
		if name, named = plainString(m[2]); !named {
			return "", false
		}
	}
	return name, keys > 0
}

// workflowKey is a line holding a plain or simply quoted key at the margin,
// and what follows it.
var workflowKey = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_-]*|"[A-Za-z_][A-Za-z0-9_-]*"|'[A-Za-z_][A-Za-z0-9_-]*'):(?:[ \t]+(.*))?$`)

// continues reports whether the value above lines may go on into them: the
// next line that isn't blank doesn't start at the margin.
func continues(lines []string) bool {
	for _, l := range lines {
		if strings.TrimSpace(l) != "" {
			return l[0] == ' ' || l[0] == '\t' || l[0] == '-'
		}
	}
	return false
}

// yamlOther are the plain words some YAML version reads as something other
// than a string.
var yamlOther = map[string]bool{"null": true, "true": true, "false": true, "yes": true, "no": true, "on": true, "off": true, "y": true, "n": true}

// yamlNumberLike is a plain scalar that may be a number, a date or a time.
var yamlNumberLike = regexp.MustCompile(`^[0-9][0-9A-Fa-fxoTtZz_.:+ -]*$`)

// plainString is the string a one-line YAML value gives: text in single
// quotes, text in double quotes with no escape, or plain text that starts
// with a letter or a digit, each with a comment after it at most. ok is
// false for anything else, an empty string and one with spaces at its ends
// among them.
func plainString(v string) (s string, ok bool) {
	v = strings.TrimRight(v, " \t")
	if v == "" {
		return "", false
	}
	if q := v[0]; q == '\'' || q == '"' {
		end := strings.IndexByte(v[1:], q)
		if end < 0 {
			return "", false
		}
		s = v[1 : 1+end]
		after := v[end+2:]
		if comment := strings.TrimLeft(after, " \t"); comment != "" && (comment == after || comment[0] != '#') {
			return "", false
		}
		if strings.Contains(s, `\`) {
			return "", false
		}
	} else {
		s = v
		for i := 1; i < len(s); i++ {
			if s[i] == '#' && (s[i-1] == ' ' || s[i-1] == '\t') {
				s = strings.TrimRight(s[:i], " \t")
				break
			}
		}
		first, _ := utf8.DecodeRuneInString(s)
		if !unicode.IsLetter(first) && !unicode.IsDigit(first) || strings.Contains(s, ": ") || strings.Contains(s, ":\t") || strings.HasSuffix(s, ":") {
			return "", false
		}
		if _, err := strconv.ParseFloat(s, 64); err == nil || yamlOther[strings.ToLower(s)] || yamlNumberLike.MatchString(s) {
			return "", false
		}
	}
	if s == "" || strings.TrimSpace(s) != s || strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return "", false
	}
	return s, true
}
