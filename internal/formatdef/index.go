package formatdef

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
)

// The marks a published version has.
const (
	Written = "written" // niwa writes files of this version
	Read    = "read"    // niwa only reads files of this version
)

// IndexFile is the index's path in the directory that holds the definitions.
const IndexFile = "index.json"

// Entry is one published version of one format.
type Entry struct {
	Format  string `json:"format"`
	Version int    `json:"version"`
	// States is what a file of this version holds in its schema member; nil
	// when it has no such member.
	States *string `json:"states"`
	// File is the definition's path, relative to the index.
	File   string `json:"file"`
	Status string `json:"status"`

	Definition *Definition `json:"-"`
}

// Index is every published version of every format.
type Index struct{ Entries []*Entry }

// ReadIndex reads the index at the root of fsys and every definition it
// names.
func ReadIndex(fsys fs.FS) (*Index, error) {
	data, err := fs.ReadFile(fsys, IndexFile)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Formats []*Entry `json:"formats"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("reading %s: %w", IndexFile, err)
	}
	x := &Index{}
	seen := map[string]bool{}
	for _, e := range doc.Formats {
		if e == nil || e.Format == "" || e.Version < 1 {
			return nil, fmt.Errorf("reading %s: an entry has no format or no version", IndexFile)
		}
		name := e.name()
		if e.Status != Written && e.Status != Read {
			return nil, fmt.Errorf("reading %s: the status of %s is %q, not %s or %s", IndexFile, name, e.Status, Written, Read)
		}
		if seen[name] {
			return nil, fmt.Errorf("reading %s: %s is listed twice", IndexFile, name)
		}
		seen[name] = true
		data, err := fs.ReadFile(fsys, e.File)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if e.Definition, err = Parse(data); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		x.Entries = append(x.Entries, e)
	}
	return x, nil
}

func (e *Entry) name() string { return fmt.Sprintf("%s version %d", e.Format, e.Version) }

// Check holds file, one of format's, to the definition of the version it
// states, and returns that version's entry. The error names the format, and
// the version and the member where there is one.
func (x *Index) Check(format string, file []byte) (*Entry, error) {
	doc, err := decode(file)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", format, err)
	}
	obj, _ := doc.(map[string]any)
	stated, has := obj["schema"]
	for _, e := range x.Entries {
		if e.Format != format || (e.States == nil) == has || (has && stated != any(*e.States)) {
			continue
		}
		if err := e.Definition.validate(doc, ""); err != nil {
			return nil, fmt.Errorf("%s: %w", e.name(), err)
		}
		return e, nil
	}
	if !has {
		return nil, fmt.Errorf("%s: the file states no version, and no published version is without one", format)
	}
	return nil, fmt.Errorf("%s: the file states the version %v, which isn't published", format, stated)
}
