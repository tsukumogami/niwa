package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"

	"github.com/tsukumogami/niwa/internal/tomlread"
)

// RegistryRemoval is what RemoveRegistryEntriesFrom did.
type RegistryRemoval struct {
	// Removed names the entries taken out, sorted.
	Removed []string
}

// RemoveRegistryEntriesFrom removes from the config file at path every
// [registry.<name>] entry that match returns true for, and nothing else.
//
// It edits the file's text rather than re-encoding the parsed struct the way
// SaveGlobalConfigTo does, so the other entries, every other key (including
// keys this build doesn't declare) and the comments keep their bytes. Only
// the lines of each removed entry's table go. The edit is checked by parsing
// the result: it must hold exactly what the file held less the removed
// entries. When it doesn't -- an entry written as dotted keys or an inline
// table under [registry], which niwa never writes itself -- nothing is
// changed and an error says so. Writing the file again from its parsed keys
// would drop the comments and layout a person wrote, which is too much to
// take for one entry.
//
// The read, the cut and the atomic write (see writeGlobalConfigFile) all
// happen under the user config lock (LockGlobalConfig), so a niwa command
// writing the config at the same moment neither loses its change nor has this
// one lost. match runs under the lock and follows its leaf rule. A missing
// file, or one with no matching entry, is left alone and reports nothing
// removed.
func RemoveRegistryEntriesFrom(path string, match func(name string, entry RegistryEntry) bool) (RegistryRemoval, error) {
	// A missing config has nothing to remove: say so without creating its
	// directory for the lock.
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return RegistryRemoval{}, nil
	}
	release, err := LockGlobalConfig(path)
	if err != nil {
		return RegistryRemoval{}, err
	}
	defer release()

	data, err := tomlread.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return RegistryRemoval{}, nil
		}
		return RegistryRemoval{}, fmt.Errorf("reading global config: %w", err)
	}
	cfg, err := decodeGlobalConfig(path, data)
	if err != nil {
		return RegistryRemoval{}, err
	}
	var names []string
	for name, entry := range cfg.Registry {
		if match(name, entry) {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return RegistryRemoval{}, nil
	}
	sort.Strings(names)

	var whole map[string]any
	if _, err := tomlread.Decode(path, data, &whole); err != nil {
		return RegistryRemoval{}, fmt.Errorf("parsing global config: %w", err)
	}
	want := withoutRegistryEntries(whole, names)

	out := cutRegistryTables(data, names)
	if !sameTOMLData(out, want) {
		return RegistryRemoval{}, fmt.Errorf("registry entries %s in %s couldn't be edited safely: niwa only removes entries written as [registry.<name>] tables; nothing was changed", strings.Join(names, ", "), path)
	}

	if err := writeGlobalConfigFile(path, func(w io.Writer) error {
		_, err := w.Write(out)
		return err
	}); err != nil {
		return RegistryRemoval{}, err
	}
	return RegistryRemoval{Removed: names}, nil
}

// withoutRegistryEntries returns a copy of whole with the named entries taken
// out of its registry table, dropping the table when that empties it. Only the
// top level and the registry table are copied; nothing else is changed.
func withoutRegistryEntries(whole map[string]any, names []string) map[string]any {
	out := make(map[string]any, len(whole))
	for k, v := range whole {
		out[k] = v
	}
	reg, ok := whole["registry"].(map[string]any)
	if !ok {
		return out
	}
	kept := make(map[string]any, len(reg))
	for k, v := range reg {
		kept[k] = v
	}
	for _, n := range names {
		delete(kept, n)
	}
	if len(kept) == 0 {
		delete(out, "registry")
	} else {
		out["registry"] = kept
	}
	return out
}

// sameTOMLData reports whether data parses to want, an empty registry table
// counting as no registry table.
func sameTOMLData(data []byte, want map[string]any) bool {
	var got map[string]any
	if _, err := tomlread.Decode("the edited config", data, &got); err != nil {
		return false
	}
	if reg, ok := got["registry"].(map[string]any); ok && len(reg) == 0 {
		delete(got, "registry")
	}
	if got == nil {
		got = map[string]any{}
	}
	return reflect.DeepEqual(got, want)
}

// cutRegistryTables returns data without the lines of each [registry.<name>]
// table for the given names, and of any table nested under one. A table runs
// from its header line to the next header line that isn't nested under it,
// except that a block of comment lines after the table's last key line is
// kept when the next header is kept: by the usual layout that block is a
// note on the next table (or, at the end of the file, a note on nothing in
// the removed table), so it isn't the removed entry's to take. Blank lines
// between the last key line and that block go with the table. Lines inside a
// multi-line string are never read as headers.
//
// A comment block directly above a removed table's header goes with it too,
// but only when it is clearly that entry's: no blank line between the block
// and the header, and the block starts right after a blank line or right
// after a key line (the previous table's last). The file's leading comments,
// the ones before its first table or key, always stay, and so does a block
// right under a header with no keys, which may describe that table or the
// file rather than the entry below it. When in doubt the comment stays.
//
// The scanner knows only enough TOML to find headers; the result is a
// candidate, and the caller's parse check is what decides whether it holds.
func cutRegistryTables(data []byte, names []string) []byte {
	drop := make(map[string]bool, len(names))
	for _, n := range names {
		drop[n] = true
	}
	lines := bytes.SplitAfter(data, []byte("\n"))
	var out []keptLine
	cutting := false
	inMulti := ""
	// tail holds the comment block, and the blank lines after it, seen since
	// the last key line of the table being cut.
	var tail []keptLine
	for _, line := range lines {
		if inMulti == "" {
			if path, ok := tableHeaderPath(line); ok {
				next := len(path) >= 2 && path[0] == "registry" && drop[path[1]]
				if cutting && !next {
					out = append(out, tail...)
				}
				if !cutting && next {
					out = dropAttachedComment(out)
				}
				tail = nil
				cutting = next
				inMulti = multiLineState(line, inMulti)
				if !cutting {
					out = append(out, keptLine{line, lineHeader})
				}
				continue
			}
		}
		wasMulti := inMulti != ""
		inMulti = multiLineState(line, inMulti)
		kind := lineKey
		switch trimmed := bytes.TrimSpace(line); {
		case wasMulti || inMulti != "":
			// Part of a key's multi-line value, whatever it looks like.
		case len(trimmed) == 0:
			kind = lineBlank
		case trimmed[0] == '#':
			kind = lineComment
		}
		if !cutting {
			out = append(out, keptLine{line, kind})
			continue
		}
		switch kind {
		case lineBlank:
			if len(tail) > 0 {
				tail = append(tail, keptLine{line, kind})
			}
		case lineComment:
			tail = append(tail, keptLine{line, kind})
		default:
			tail = nil
		}
	}
	out = append(out, tail...)
	var buf bytes.Buffer
	for _, l := range out {
		buf.Write(l.text)
	}
	return buf.Bytes()
}

// lineKind is what cutRegistryTables reads a line as. lineKey covers every
// line of a key, a multi-line value's continuation lines included.
type lineKind int

const (
	lineBlank lineKind = iota
	lineComment
	lineHeader
	lineKey
)

// keptLine is one line of the output and what it was read as.
type keptLine struct {
	text []byte
	kind lineKind
}

// dropAttachedComment returns out without the comment block at its end when
// that block belongs to the header about to be removed: the block starts
// right after a blank line or a key line, and some table or key comes before
// it, so it isn't one of the file's leading comments. Otherwise out is
// returned as it is.
func dropAttachedComment(out []keptLine) []keptLine {
	start := len(out)
	for start > 0 && out[start-1].kind == lineComment {
		start--
	}
	if start == len(out) || start == 0 {
		return out
	}
	switch out[start-1].kind {
	case lineKey:
		return out[:start]
	case lineBlank:
		for _, l := range out[:start] {
			if l.kind == lineKey || l.kind == lineHeader {
				return out[:start]
			}
		}
	}
	return out
}

// multiLineState returns which multi-line string delimiter (three double
// quotes or three single quotes) is still open after line, given the one open
// before it ("" for none). It counts delimiters and ignores everything else,
// which is enough for a candidate the caller checks by parsing.
func multiLineState(line []byte, open string) string {
	s := string(line)
	for {
		if open == "" {
			i := strings.Index(s, `"""`)
			j := strings.Index(s, `'''`)
			if i < 0 && j < 0 {
				return ""
			}
			if j < 0 || (i >= 0 && i < j) {
				open, s = `"""`, s[i+3:]
			} else {
				open, s = `'''`, s[j+3:]
			}
			continue
		}
		k := strings.Index(s, open)
		if k < 0 {
			return open
		}
		open, s = "", s[k+3:]
	}
}

// tableHeaderPath parses a [table] header line into its key path. It returns
// false for any other line. An array-of-tables header ([[x]]) parses too, as
// a path that is never a registry entry's, so it ends any table being cut.
func tableHeaderPath(line []byte) ([]string, bool) {
	s := strings.TrimSpace(string(line))
	if !strings.HasPrefix(s, "[") {
		return nil, false
	}
	if strings.HasPrefix(s, "[[") {
		return []string{"[["}, true
	}
	s = s[1:]
	var path []string
	for {
		s = strings.TrimLeft(s, " \t")
		if s == "" {
			return nil, false
		}
		var part string
		switch s[0] {
		case '"':
			end := closingQuote(s)
			if end < 0 {
				return nil, false
			}
			p, err := strconv.Unquote(s[:end+1])
			if err != nil {
				return nil, false
			}
			part, s = p, s[end+1:]
		case '\'':
			end := strings.IndexByte(s[1:], '\'')
			if end < 0 {
				return nil, false
			}
			part, s = s[1:end+1], s[end+2:]
		default:
			n := 0
			for n < len(s) && isBareKeyByte(s[n]) {
				n++
			}
			if n == 0 {
				return nil, false
			}
			part, s = s[:n], s[n:]
		}
		path = append(path, part)
		s = strings.TrimLeft(s, " \t")
		if s == "" {
			return nil, false
		}
		switch s[0] {
		case '.':
			s = s[1:]
		case ']':
			return path, true
		default:
			return nil, false
		}
	}
}

// closingQuote returns the index of the quote that closes the basic string
// starting at s[0], or -1.
func closingQuote(s string) int {
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '"':
			return i
		}
	}
	return -1
}

func isBareKeyByte(c byte) bool {
	return c == '_' || c == '-' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}
