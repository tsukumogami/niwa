package formatcheck

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/tsukumogami/niwa/internal/formatdef"
	"github.com/tsukumogami/niwa/internal/testutil/fixturews"
)

var definitions = os.DirFS("../../formats")

// readIndex reads the committed definitions. Each call gives a copy a test
// may change.
func readIndex(t *testing.T) *formatdef.Index {
	t.Helper()
	x, err := formatdef.ReadIndex(definitions)
	must(t, err)
	return x
}

// Every file niwa's writers produce passes against the published definition
// of the version it states, the files together hold every member and closed
// value of every version niwa writes, and niwa's readers give each back.
func TestNiwasFilesMatchTheirDefinitions(t *testing.T) {
	w, files := produced(t)
	x := readIndex(t)
	for _, problem := range check(t, x, definitions, files, readers(w)) {
		t.Error(problem)
	}
	for _, f := range files {
		if e, err := matches(x, f); err == nil {
			t.Logf("%s: %s, listed as %s", f.from, name(e), e.Status)
		}
	}
}

// The index lists every definition, so none ships that nothing is held to.
func TestEveryDefinitionIsListed(t *testing.T) {
	var listed []string
	for _, e := range readIndex(t).Entries {
		listed = append(listed, e.File)
		if want := fmt.Sprintf("%s/v%d.schema.json", e.Format, e.Version); e.File != want {
			t.Errorf("%s is defined in %s, want %s", name(e), e.File, want)
		}
	}
	must(t, fs.WalkDir(definitions, ".", func(p string, d fs.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(p, ".schema.json") && !slices.Contains(listed, p) {
			t.Errorf("%s is a definition the index doesn't list", p)
		}
		return err
	}))
}

// bench is what the tests below change one part of: the committed
// definitions, the files niwa's writers produce and niwa's readers. As it is,
// it passes.
type bench struct {
	x       *formatdef.Index
	fsys    fs.FS
	files   []file
	readers map[string]reader
}

func newBench(t *testing.T, w *fixturews.Workspace, files []file) *bench {
	return &bench{readIndex(t), definitions, slices.Clone(files), readers(w)}
}

// fails has the check fail with an error that holds each of want.
func (b *bench) fails(t *testing.T, when string, want ...string) {
	t.Helper()
	problems := check(t, b.x, b.fsys, b.files, b.readers)
	if !slices.ContainsFunc(problems, func(err error) bool {
		return !slices.ContainsFunc(want, func(s string) bool { return !strings.Contains(err.Error(), s) })
	}) {
		t.Errorf("%s: the check found %q, want a problem that says %q", when, problems, want)
	}
}

func (b *bench) passes(t *testing.T, when string) {
	t.Helper()
	if problems := check(t, b.x, b.fsys, b.files, b.readers); len(problems) > 0 {
		t.Errorf("%s: the check found %q", when, problems)
	}
}

// entry is the index's entry for the version f states.
func (b *bench) entry(t *testing.T, f file) *formatdef.Entry {
	t.Helper()
	e, err := b.x.Check(f.format, f.data)
	must(t, err)
	return e
}

// newest is the index's entry for the newest version of format.
func (b *bench) newest(format string) *formatdef.Entry {
	var newest *formatdef.Entry
	for _, e := range b.x.Entries {
		if e.Format == format && (newest == nil || e.Version > newest.Version) {
			newest = e
		}
	}
	return newest
}

// first is one of the files of e's version.
func (b *bench) first(t *testing.T, e *formatdef.Entry) file {
	t.Helper()
	i := slices.IndexFunc(b.files, func(f file) bool { return f.format == e.Format && b.entry(t, f) == e })
	if i < 0 {
		t.Fatalf("niwa's writers produced no file of %s", name(e))
	}
	return b.files[i]
}

// altered is f with change made to its document.
func altered(t *testing.T, f file, change func(doc map[string]any)) file {
	t.Helper()
	doc := decode(t, f.data).(map[string]any)
	change(doc)
	data, err := json.Marshal(doc)
	must(t, err)
	return file{f.format, f.from + ", altered", data}
}

// later is the string a file of the version after e states.
func later(e *formatdef.Entry) string {
	states := "niwa." + e.Format + "/v1"
	if e.States != nil {
		states = *e.States
	}
	return regexp.MustCompile(`[0-9]+$`).ReplaceAllString(states, fmt.Sprint(e.Version+1))
}

var formats = []string{lineageEntry, sessionMapping, sessionState}

// produced is a fixture workspace and the files niwa's writers produce in it.
func produced(t *testing.T) (*fixturews.Workspace, []file) {
	t.Helper()
	w := fixturews.New(t)
	return w, produce(t, w, scenarios())
}

func TestWhatNoFileHoldsFails(t *testing.T) {
	w, files := produced(t)

	b := newBench(t, w, files)
	b.files = slices.DeleteFunc(b.files, func(f file) bool { return f.format == sessionState && b.entry(t, f).Version == 2 })
	b.fails(t, "without the scenarios of session-state version 2", "session-state version 2: niwa's writers produced no file of it")

	for _, e := range readIndex(t).Entries {
		b := newBench(t, w, files)
		d := b.x.Entries[slices.IndexFunc(b.x.Entries, func(o *formatdef.Entry) bool { return name(o) == name(e) })].Definition
		d.Properties["spare"] = &formatdef.Definition{Type: "string"}
		b.fails(t, "with an optional member niwa doesn't write", name(e)+": ", "the member spare, and no file")

		delete(d.Properties, "spare")
		at, member := "", d
		for _, m := range strings.Split(closed[e.Format], ".") {
			at, member = join(at, m), member.Properties[m]
		}
		member.Enum = append(member.Enum, "spare")
		b.fails(t, "with a value niwa doesn't write", name(e)+": ", `"spare" for the member `+at+", and no file")
	}
}

// closed is a member of each format whose values are a closed set.
var closed = map[string]string{lineageEntry: "principal.trust", sessionMapping: "dispatch_mode", sessionState: "mode.set_by"}

// required is a member of each format that every file holds.
var required = map[string]string{lineageEntry: "instance", sessionMapping: "instance_name", sessionState: "session_id"}

func TestAChangeUnderAPublishedVersionFails(t *testing.T) {
	w, files := produced(t)
	for _, e := range readIndex(t).Entries {
		member := required[e.Format]
		object, inner, nested := strings.Cut(closed[e.Format], ".")
		type alteration struct {
			alter func(doc map[string]any)
			want  string
		}
		changes := map[string]alteration{
			"a renamed member":             {func(doc map[string]any) { doc["renamed"] = doc[member]; delete(doc, member) }, member},
			"an added member":              {func(doc map[string]any) { doc["added"] = "x" }, "added"},
			"a missing member":             {func(doc map[string]any) { delete(doc, member) }, member},
			"a changed type":               {func(doc map[string]any) { doc[member] = 1 }, member},
			"a value outside a closed set": {func(doc map[string]any) { set(doc, object, inner, "outside") }, closed[e.Format]},
		}
		if nested {
			changes["a missing nested member"] = alteration{func(doc map[string]any) { delete(asObject(doc[object]), inner) }, closed[e.Format]}
		}
		for change, c := range changes {
			b := newBench(t, w, files)
			// The altered file has to hold the closed member.
			i := slices.IndexFunc(b.files, func(f file) bool {
				return f.format == e.Format && name(b.entry(t, f)) == name(e) && holds(decode(t, f.data), object)
			})
			b.files[i] = altered(t, b.files[i], c.alter)
			b.fails(t, change, "an incompatible change to a published version: "+name(e)+": the member "+c.want+" ")
		}
	}
}

func holds(doc any, member string) bool { _, ok := asObject(doc)[member]; return ok }

// set gives the member of doc, or inner within it, the value v.
func set(doc map[string]any, member, inner string, v any) {
	if inner == "" {
		doc[member] = v
		return
	}
	doc[member].(map[string]any)[inner] = v
}

func TestAnUnpublishedVersionFails(t *testing.T) {
	w, files := produced(t)
	for _, format := range formats {
		b := newBench(t, w, files)
		e := b.newest(format)
		b.files = append(b.files, altered(t, b.first(t, e), func(doc map[string]any) { doc["schema"] = later(e) }))
		b.fails(t, "a file of the next version", format+": the file states the version "+later(e)+", which isn't published")
	}
}

func TestAVersionNiwaOnlyReads(t *testing.T) {
	w, files := produced(t)
	b := newBench(t, w, files)
	e := b.x.Entries[slices.IndexFunc(b.x.Entries, func(e *formatdef.Entry) bool { return e.Format == sessionState && e.Version == 1 })]
	sample := b.first(t, e).data
	newer := b.first(t, b.newest(sessionState)).data
	e.Status = formatdef.Read
	b.fails(t, "with a file of it written", "session-state version 1: niwa wrote a file of this version, which is listed as read")

	b.files = slices.DeleteFunc(b.files, func(f file) bool { return f.format == sessionState && b.entry(t, f) == e })
	b.fails(t, "with no sample", "session-state version 1: niwa only reads this version, and no sample of it is committed")

	at := path.Join(sessionState, "samples", "v1", "a.json")
	b.fsys = fstest.MapFS{at: {Data: sample}}
	b.passes(t, "with a sample")
	b.fsys = fstest.MapFS{at: {Data: newer}}
	b.fails(t, "with a sample of another version", at, "session-state version 1: this sample of it is of session-state version 2")
	b.fsys = fstest.MapFS{at: {Data: sample}}
	b.readers[sessionState] = refusing(b.readers[sessionState], *e.States)
	b.fails(t, "with a sample the reader refuses", at, "session-state version 1: niwa's reader refuses the file")
}

// refusing is read made to refuse files that state the version states.
func refusing(read reader, states string) reader {
	return func(t *testing.T, data []byte) (any, error) {
		if asObject(decode(t, data))["schema"] == states {
			return nil, errors.New("not a version this reader takes")
		}
		return read(t, data)
	}
}

// dropping is read made to lose the value of a member.
func dropping(read reader, member string) reader {
	return func(t *testing.T, data []byte) (any, error) {
		answer, err := read(t, data)
		if err != nil {
			return nil, err
		}
		body, err := json.Marshal(answer)
		must(t, err)
		doc := asObject(decode(t, body))
		doc[member] = ""
		return doc, nil
	}
}

func TestAReaderThatDoesntGiveAFileBackFails(t *testing.T) {
	w, files := produced(t)
	b := newBench(t, w, files)
	b.readers[sessionState] = refusing(b.readers[sessionState], "niwa.session-state/v1")
	b.fails(t, "refusing the oldest version", "session-state version 1: niwa's reader refuses the file")

	for _, e := range readIndex(t).Entries {
		b := newBench(t, w, files)
		b.readers[e.Format] = dropping(b.readers[e.Format], required[e.Format])
		b.fails(t, "dropping a member", name(e)+": niwa's reader doesn't give back the member "+required[e.Format])
	}
}

// A version published after the newest one passes once niwa writes it and
// reads it, and not before the reader does.
func TestPublishingAFurtherVersion(t *testing.T) {
	w, files := produced(t)
	for _, format := range formats {
		b := newBench(t, w, files)
		was := b.newest(format)
		states := later(was)

		// The new version is the newest one with a member more.
		body, err := json.Marshal(was.Definition)
		must(t, err)
		d, err := formatdef.Parse(body)
		must(t, err)
		d.Properties["schema"] = &formatdef.Definition{Type: "string", Enum: []string{states}}
		d.Properties["added"] = &formatdef.Definition{Type: "string"}
		if d.Required = append(d.Required, "added"); was.States == nil {
			d.Required = append(d.Required, "schema")
		}
		next := &formatdef.Entry{Format: format, Version: was.Version + 1, States: &states, Status: formatdef.Written, Definition: d}
		b.x.Entries = append(b.x.Entries, next)
		b.fails(t, "with no file of it", name(next)+": niwa's writers produced no file of it")

		// The writer stand-in writes each of the newest version's files in it
		// too, and the reader stand-in takes them.
		for _, f := range files {
			if f.format == format && b.entry(t, f) == was {
				b.files = append(b.files, altered(t, f, func(doc map[string]any) {
					maps.Copy(doc, map[string]any{"schema": states, "added": "x"})
				}))
			}
		}
		old := b.readers[format]
		takes := func(t *testing.T, data []byte) (any, error) {
			if doc := asObject(decode(t, data)); doc["schema"] == states {
				return doc, nil
			}
			return old(t, data)
		}
		b.readers[format] = takes
		b.passes(t, format+", with a reader that takes it")
		b.readers[format] = refusing(takes, states)
		b.fails(t, "with a reader that refuses it", name(next)+": niwa's reader refuses the file")
		b.readers[format] = dropping(takes, "added")
		b.fails(t, "with a reader that drops its member", name(next)+": niwa's reader doesn't give back the member added")
	}
}
