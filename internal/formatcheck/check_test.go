package formatcheck

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"
	"testing"

	"github.com/tsukumogami/niwa/internal/formatdef"
)

// file is one file in a published format, and the scenario or the committed
// sample it is from.
type file struct {
	format, from string
	data         []byte
}

// reader gives what niwa reads from a file, as a value that encodes to the
// members read.
type reader func(t *testing.T, data []byte) (any, error)

// check holds files, which niwa's writers produced, to the definitions of x,
// and readers to the same files. It returns every problem it finds. Samples
// of a version niwa only reads are in fsys, in <format>/samples/v<N>.
func check(t *testing.T, x *formatdef.Index, fsys fs.FS, files []file, readers map[string]reader) []error {
	t.Helper()
	var problems []error
	produced := map[*formatdef.Entry][]any{}
	failed := map[string]bool{} // the formats with a file that doesn't pass
	// hold adds f to the files of its version. A sample is one of only's.
	hold := func(f file, only *formatdef.Entry) {
		e, err := matches(x, f)
		switch {
		case err != nil:
		case only == nil && e.Status != formatdef.Written:
			err = fmt.Errorf("%s: niwa wrote a file of this version, which is listed as %s", name(e), e.Status)
		case only != nil && e != only:
			err = fmt.Errorf("%s: this sample of it is of %s", name(only), name(e))
		default:
			produced[e] = append(produced[e], decode(t, f.data))
			err = givesBack(t, readers[f.format], e, f.data)
		}
		if err != nil {
			problems = append(problems, fmt.Errorf("%s: %w", f.from, err))
			failed[f.format] = true
		}
	}
	for _, f := range files {
		hold(f, nil)
	}
	for _, e := range x.Entries {
		if e.Status == formatdef.Written {
			// What such a file holds isn't counted, so the rest of its
			// format would read as unused.
			if failed[e.Format] {
				continue
			}
			for _, p := range unused(e.Definition, produced[e], "") {
				problems = append(problems, fmt.Errorf("%s: %s", name(e), p))
			}
			continue
		}
		samples, err := fs.Glob(fsys, path.Join(e.Format, "samples", fmt.Sprintf("v%d", e.Version), "*.json"))
		if err != nil {
			t.Fatal(err)
		}
		if len(samples) == 0 {
			problems = append(problems, fmt.Errorf("%s: niwa only reads this version, and no sample of it is committed", name(e)))
		}
		for _, sample := range samples {
			data, err := fs.ReadFile(fsys, sample)
			if err != nil {
				t.Fatal(err)
			}
			hold(file{e.Format, sample, data}, e)
		}
	}
	return problems
}

// matches holds f to the definition of the version it states.
func matches(x *formatdef.Index, f file) (*formatdef.Entry, error) {
	e, err := x.Check(f.format, f.data)
	var m *formatdef.Mismatch
	if errors.As(err, &m) {
		return nil, fmt.Errorf("an incompatible change to a published version: %w", err)
	}
	return e, err
}

func name(e *formatdef.Entry) string { return fmt.Sprintf("%s version %d", e.Format, e.Version) }

// givesBack has read take data, a file of e's version, and compares each
// member the definition lists with the one read.
func givesBack(t *testing.T, read reader, e *formatdef.Entry, data []byte) error {
	t.Helper()
	answer, err := read(t, data)
	if err != nil {
		return fmt.Errorf("%s: niwa's reader refuses the file: %w", name(e), err)
	}
	got, err := json.Marshal(answer)
	if err != nil {
		t.Fatal(err)
	}
	if at := differs(e.Definition, decode(t, data), decode(t, got), ""); at != "" {
		return fmt.Errorf("%s: niwa's reader doesn't give back the member %s", name(e), at)
	}
	return nil
}

// differs is the first member d lists that file holds and got doesn't hold
// with the same value, or "".
func differs(d *formatdef.Definition, file, got any, at string) string {
	switch d.Type {
	case "object":
		was, is := file.(map[string]any), asObject(got)
		for _, m := range slices.Sorted(maps.Keys(d.Properties)) {
			v, held := was[m]
			if !held {
				continue
			}
			if found := differs(d.Properties[m], v, is[m], join(at, m)); found != "" {
				return found
			}
		}
	case "array":
		was, is := file.([]any), asArray(got)
		if len(was) != len(is) {
			return at
		}
		for i := range was {
			if found := differs(d.Items, was[i], is[i], fmt.Sprintf("%s[%d]", at, i)); found != "" {
				return found
			}
		}
	default:
		if file != got {
			return at
		}
	}
	return ""
}

// unused says which members and enumeration values of d none of values holds,
// where values are what the files hold at the path at.
func unused(d *formatdef.Definition, values []any, at string) []string {
	if len(values) == 0 {
		if at == "" {
			return []string{"niwa's writers produced no file of it"}
		}
		return []string{fmt.Sprintf("the definition lists the member %s, and no file niwa's writers produced holds it", at)}
	}
	var missing []string
	for _, v := range d.Enum {
		if !slices.Contains(values, any(v)) {
			missing = append(missing, fmt.Sprintf("the definition lists %q for the member %s, and no file niwa's writers produced holds it", v, at))
		}
	}
	for _, m := range slices.Sorted(maps.Keys(d.Properties)) {
		var held []any
		for _, v := range values {
			if member, ok := asObject(v)[m]; ok {
				held = append(held, member)
			}
		}
		missing = append(missing, unused(d.Properties[m], held, join(at, m))...)
	}
	if d.Items != nil {
		var items []any
		for _, v := range values {
			items = append(items, asArray(v)...)
		}
		missing = append(missing, unused(d.Items, items, at+"[]")...)
	}
	return missing
}

func asObject(v any) map[string]any { obj, _ := v.(map[string]any); return obj }

func asArray(v any) []any { items, _ := v.([]any); return items }

func join(at, member string) string {
	if at == "" {
		return member
	}
	return at + "." + member
}

func decode(t *testing.T, data []byte) any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil {
		t.Fatal(err)
	}
	return doc
}
