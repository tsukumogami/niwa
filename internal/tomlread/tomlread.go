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
// A test in this package fails when other code calls the parser directly.
package tomlread

import (
	"fmt"
	"io"
	"os"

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
	data, err := io.ReadAll(io.LimitReader(f, MaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxBytes {
		return nil, &LimitError{Source: path, limit: limitBytes}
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

// Decode decodes data into v as toml.Decode does, unless data is past a limit:
// then it gives a *LimitError that names source, and v is unchanged. source is
// the file's path, or words that say where the content is from.
func Decode(source string, data []byte, v any) (toml.MetaData, error) {
	if len(data) > MaxBytes {
		return toml.MetaData{}, &LimitError{Source: source, limit: limitBytes}
	}
	content := string(data)
	s := scan{in: content}
	s.run()
	if s.over {
		return toml.MetaData{}, &LimitError{Source: source, limit: s.past}
	}
	return toml.Decode(content, v)
}
