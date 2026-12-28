// Package tomlread is the one place niwa calls its TOML parser.
//
// The parser has no limits of its own. It recurses once per nested array or
// table, so content that nests deeply enough overflows the stack, which ends
// the process and can't be recovered from. Decode checks the content's size
// and nesting first, in a single pass that doesn't recurse, and the parser
// never sees content past a limit. To read a file, use DecodeFile or ReadFile,
// which stop reading at the size limit.
//
// The limits are fixed: nothing in a config or the environment changes them.
//
// The parser's own errors stay in this package, because they can quote the
// content: a value with no quotes around it, say, or a name. Decode gives a
// *ParseError in their place.
//
// A test in this package fails when other code calls the parser directly.
package tomlread

import (
	"encoding"
	"fmt"
	"io"
	"maps"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
)

const (
	// MaxBytes is the size of the largest content niwa parses. A real file
	// can pass 1 MiB: niwa also reads the developer's own Codex config, which
	// gains a table for every trusted folder.
	MaxBytes = 16 << 20

	// MaxDepth is the deepest nesting niwa parses. A level is an open array
	// or one part of a table or key name, so [a.b] and then c = [1] is four
	// levels. An inline table adds the parts of the keys in it.
	MaxDepth = 64

	// maxNameBytes bounds what the parser spends on names. For each part of a
	// name and each array or inline table, it builds the full name from the
	// top of the document, and it keeps each different one. A long table name
	// above many short keys therefore costs far more than the file's size:
	// without this limit, a file of 0.8 MiB took more than 4 GiB. Within all
	// three limits, the costliest content measured took about 2 GiB.
	maxNameBytes = 64 << 20
)

// limit is one of the limits content can be past.
type limit int

const (
	limitBytes limit = iota
	limitNames
	limitDepth
)

// LimitError reports content past a limit. Its text names the source and
// quotes nothing from the content, which may hold credentials.
type LimitError struct {
	// Source is the file's path, or words that say where the content is from.
	Source string
	limit  limit
}

func (e *LimitError) Error() string {
	switch e.limit {
	case limitDepth:
		return fmt.Sprintf("%s is nested too deeply: niwa reads TOML of at most %d levels", e.Source, MaxDepth)
	case limitNames:
		return fmt.Sprintf("%s has table and key names that are too long: written out in full, as in table.key, once for each part of a name and each array and inline table, they come to more than %d MiB; shorten the longest names or keep less under them", e.Source, maxNameBytes>>20)
	default:
		return fmt.Sprintf("%s is too large: niwa reads TOML of at most %d MiB", e.Source, MaxBytes>>20)
	}
}

// ReadFile is os.ReadFile for a TOML file. It gives a *LimitError for a file
// larger than MaxBytes, without reading the rest of it.
func ReadFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return ReadFrom(path, f)
}

// ReadFrom is ReadFile for a file the caller has opened; source names it.
func ReadFrom(source string, r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxBytes {
		return nil, &LimitError{Source: source, limit: limitBytes}
	}
	return data, nil
}

// DecodeFile is ReadFile followed by Decode.
func DecodeFile(path string, v any) (toml.MetaData, error) {
	data, err := ReadFile(path)
	if err != nil {
		return toml.MetaData{}, err
	}
	return Decode(path, data, v)
}

// ParseError reports content that isn't TOML, or a value in it that doesn't
// fit what it is decoded into. Its text gives the source and the line and
// quotes no value from the content, which may hold credentials; only a decode
// hook of niwa's own can name a key of the file. The parser's error is not in
// its chain, so no caller can print it by mistake.
type ParseError struct {
	// Source is the file's path, or words that say where the content is from.
	Source string
	// Line is where the parser stopped, or 0 when it doesn't say or its line can
	// be another value's.
	Line int
	// problem is niwa's own words for what is wrong.
	problem string
}

const (
	syntaxProblem = `not valid TOML; on that line or above it, look for a missing quote, a missing "=" or a name used twice`
	valueProblem  = "%s has the wrong type or is out of range; check for text without quotes, or a number or true/false with them"
)

func (e *ParseError) Error() string {
	if e.Line > 0 {
		return e.Source + ", " + e.Problem()
	}
	return e.Source + ": " + e.Problem()
}

// Problem is the error's text without the source, for a message that has named
// it already.
func (e *ParseError) Problem() string {
	if e.Line > 0 {
		return fmt.Sprintf("line %d: %s", e.Line, e.problem)
	}
	return e.problem
}

// hookError is an error a decode hook of niwa's own made with Errorf.
type hookError struct{ text string }

func (e *hookError) Error() string { return e.text }

// Errorf makes the error an UnmarshalTOML or UnmarshalText method returns.
// Decode passes its text on, so it must quote no value. Decode replaces the
// text of any other error from such a method with general words.
func Errorf(format string, args ...any) error {
	return &hookError{text: fmt.Sprintf(format, args...)}
}

// valueErrorLine finds the line in the errors the parser gives as plain text.
var valueErrorLine = regexp.MustCompile(`^toml: line ([0-9]+) \(last key `)

// place is where a value that doesn't fit is.
type place struct {
	// key is made of the toml tags in niwa's own types, of <name> for any name
	// the file chooses, and of the index in a list. It never holds a name from
	// the content, which can be a misplaced value. It is empty when the place
	// wasn't found.
	key string
	// inside is true when the key holds more values and any of them can be the
	// one.
	inside bool
	// noLine is true for a value in a list of several entries: the parser keeps
	// one line for a key in all of them, so its line can be another entry's.
	noLine bool
}

// under is the place p, found in the value at key.
func (p place) under(key string) place {
	if p.key != "" && p.key[0] != '[' {
		key += "."
	}
	p.key = key + p.key
	return p
}

// valueError is the *ParseError for err, which the parser gave for the value
// at p in well-formed content.
func valueError(source string, p place, err error) *ParseError {
	what := "a value"
	switch {
	case p.key != "" && p.inside:
		what = p.key + ", or a value in it,"
	case p.key != "":
		what = p.key
	}
	e := &ParseError{Source: source, problem: fmt.Sprintf(valueProblem, what)}
	perr, ok := err.(toml.ParseError)
	if ok {
		e.Line = perr.Position.Line
	} else if m := valueErrorLine.FindStringSubmatch(err.Error()); m != nil {
		e.Line, _ = strconv.Atoi(m[1])
	}
	if p.noLine {
		e.Line = 0
	}
	// The parser keeps the hook's error in a field it doesn't export, and has
	// no Unwrap. Without that field the general words stand.
	if f := reflect.ValueOf(perr).FieldByName("err"); f.Kind() == reflect.Interface && !f.IsNil() && f.Elem().Type() == reflect.TypeFor[*hookError]() {
		e.problem = perr.Message
		// The parser has no line for a table that only a longer name makes.
		if e.Line == 0 && p.key != "" {
			e.problem = "in " + p.key + ": " + e.problem
		}
	}
	return e
}

// findValue looks for what in value doesn't fit t, by decoding its parts one
// at a time. It returns the place and that part's own error, or no error if no
// single part is at fault.
func findValue(md *toml.MetaData, value toml.Primitive, t reflect.Type) (place, error) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	// A type with a decode hook doesn't follow its tags.
	if hasHook(t) {
		return place{}, nil
	}
	switch t.Kind() {
	case reflect.Struct:
		var table map[string]toml.Primitive
		if md.PrimitiveDecode(value, &table) != nil {
			return place{}, nil
		}
		for i := range t.NumField() {
			f := t.Field(i)
			tag, _, _ := strings.Cut(f.Tag.Get("toml"), ",")
			if tag == "" || tag == "-" || !f.IsExported() {
				continue
			}
			// The parser takes a name in any letter case.
			var names []string
			for name := range table {
				if strings.EqualFold(name, tag) {
					names = append(names, name)
				}
			}
			slices.Sort(names)
			for _, name := range names {
				if p, err := findPart(md, table[name], f.Type); err != nil {
					return p.under(tag), err
				}
			}
		}
	case reflect.Map:
		var table map[string]toml.Primitive
		if !hasParts(t.Elem()) || md.PrimitiveDecode(value, &table) != nil {
			return place{}, nil
		}
		for _, name := range slices.Sorted(maps.Keys(table)) {
			if p, err := findPart(md, table[name], t.Elem()); err != nil {
				return p.under("<name>"), err
			}
		}
	case reflect.Slice, reflect.Array:
		var list []toml.Primitive
		if !hasParts(t.Elem()) || md.PrimitiveDecode(value, &list) != nil {
			return place{}, nil
		}
		for i, part := range list {
			if p, err := findPart(md, part, t.Elem()); err != nil {
				p.noLine = p.noLine || len(list) > 1
				return p.under(fmt.Sprintf("[%d]", i)), err
			}
		}
	}
	return place{}, nil
}

// findPart is findValue for one part. It returns no error only for a part that
// fits t.
func findPart(md *toml.MetaData, part toml.Primitive, t reflect.Type) (place, error) {
	err := md.PrimitiveDecode(part, reflect.New(t).Interface())
	if err == nil {
		return place{}, nil
	}
	if p, inner := findValue(md, part, t); inner != nil {
		return p, inner
	}
	return place{inside: hasParts(t)}, err
}

// hasParts reports whether a value for t can hold other values.
func hasParts(t reflect.Type) bool {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.Struct, reflect.Map, reflect.Slice, reflect.Array, reflect.Interface:
		return true
	}
	return false
}

// hasHook reports whether t decodes itself.
func hasHook(t reflect.Type) bool {
	p := reflect.PointerTo(t)
	return p.Implements(reflect.TypeFor[toml.Unmarshaler]()) || p.Implements(reflect.TypeFor[encoding.TextUnmarshaler]())
}

// Decode decodes data into v as toml.Decode does, with its own errors. Data
// past a limit gives a *LimitError, and v is unchanged. Data the parser
// refuses gives a *ParseError. Both name source, which is the file's path, or
// words that say where the content is from.
// An error comes with no metadata. v must be a pointer and not nil.
func Decode(source string, data []byte, v any) (toml.MetaData, error) {
	target := reflect.ValueOf(v)
	if target.Kind() != reflect.Pointer || target.IsNil() {
		return toml.MetaData{}, fmt.Errorf("%s: can't decode into %T", source, v)
	}
	if len(data) > MaxBytes {
		return toml.MetaData{}, &LimitError{Source: source, limit: limitBytes}
	}
	content := string(data)
	s := scan{in: content}
	s.run()
	if s.over {
		return toml.MetaData{}, &LimitError{Source: source, limit: s.past}
	}
	// The parse and the decode into v are separate steps, so that broken TOML
	// and a value that doesn't fit v are told apart without reading the
	// parser's text.
	var whole toml.Primitive
	md, err := toml.Decode(content, &whole)
	if err != nil {
		e := &ParseError{Source: source, problem: syntaxProblem}
		if perr, ok := err.(toml.ParseError); ok {
			e.Line = perr.Position.Line
		}
		return toml.MetaData{}, e
	}
	if err := md.PrimitiveDecode(whole, v); err != nil {
		// The parser stops at any one of several such values, so the line has
		// to come from the same error as the key.
		p, found := findValue(&md, whole, target.Type())
		if found != nil {
			err = found
		}
		return toml.MetaData{}, valueError(source, p, err)
	}
	return md, nil
}
