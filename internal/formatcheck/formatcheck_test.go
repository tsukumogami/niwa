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
// may change. An index with no version niwa writes would leave the tests
// nothing to try, so it fails here.
func readIndex(t *testing.T) *formatdef.Index {
	t.Helper()
	x, err := formatdef.ReadIndex(definitions)
	must(t, err)
	if len(writtenVersions(x)) == 0 {
		t.Fatalf("%s lists no version as %s, so there is nothing to check", formatdef.IndexFile, formatdef.Written)
	}
	return x
}

// writtenVersions are the versions x lists as written. A version niwa only
// reads has samples and no files of niwa's writers.
func writtenVersions(x *formatdef.Index) []*formatdef.Entry {
	return slices.DeleteFunc(slices.Clone(x.Entries), func(e *formatdef.Entry) bool { return e.Status != formatdef.Written })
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

// newest is the one of entries for the newest version of format.
func newest(t *testing.T, format string, entries []*formatdef.Entry) *formatdef.Entry {
	t.Helper()
	var newest *formatdef.Entry
	for _, e := range entries {
		if e.Format == format && (newest == nil || e.Version > newest.Version) {
			newest = e
		}
	}
	if newest == nil {
		t.Fatalf("%s lists no version of %s as %s", formatdef.IndexFile, format, formatdef.Written)
	}
	return newest
}

// publish adds a next version of format: was, the newest one niwa writes, with
// a member more. It gives a file of next for each file of was, and a reader
// that takes those files too.
func (b *bench) publish(t *testing.T, format string) (was, next *formatdef.Entry, files []file, takes reader) {
	t.Helper()
	was = newest(t, format, writtenVersions(b.x))
	last := newest(t, format, b.x.Entries)
	states := later(last)

	body, err := json.Marshal(was.Definition)
	must(t, err)
	d, err := formatdef.Parse(body)
	must(t, err)
	d.Properties["schema"] = &formatdef.Definition{Type: "string", Enum: []string{states}}
	d.Properties["added"] = &formatdef.Definition{Type: "string"}
	if d.Required = append(d.Required, "added"); was.States == nil {
		d.Required = append(d.Required, "schema")
	}
	next = &formatdef.Entry{Format: format, Version: last.Version + 1, States: &states, Status: formatdef.Written, Definition: d}
	b.x.Entries = append(b.x.Entries, next)

	for _, f := range b.files {
		if f.format == format && b.entry(t, f) == was {
			files = append(files, altered(t, f, func(doc map[string]any) {
				maps.Copy(doc, map[string]any{"schema": states, "added": "x"})
			}))
		}
	}
	old := b.readers[format]
	return was, next, files, func(t *testing.T, data []byte) (any, error) {
		if doc := asObject(decode(t, data)); doc["schema"] == states {
			return doc, nil
		}
		return old(t, data)
	}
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

var formats = []string{lineageEntry, retaskTurns, sessionMapping, sessionState}

// produced is a fixture workspace and the files niwa's writers produce in it.
func produced(t *testing.T) (*fixturews.Workspace, []file) {
	t.Helper()
	w := fixturews.New(t)
	return w, produce(t, w, scenarios())
}

func TestWhatNoFileHoldsFails(t *testing.T) {
	w, files := produced(t)

	for _, e := range writtenVersions(readIndex(t)) {
		b := newBench(t, w, files)
		b.files = slices.DeleteFunc(b.files, func(f file) bool { return name(b.entry(t, f)) == name(e) })
		b.fails(t, "without the scenarios of "+name(e), name(e)+": niwa's writers produced no file of it")

		b = newBench(t, w, files)
		own := b.x.Entries[slices.IndexFunc(b.x.Entries, func(o *formatdef.Entry) bool { return name(o) == name(e) })]
		d := own.Definition
		d.Properties["spare"] = &formatdef.Definition{Type: "string"}
		b.fails(t, "with an optional member niwa doesn't write", name(e)+": ", "the member spare, and no file")

		delete(d.Properties, "spare")
		member := defined(t, own, closed[e.Format], "closed")
		member.Enum = append(member.Enum, "spare")
		b.fails(t, "with a value niwa doesn't write", name(e)+": ", `"spare" for the member `+closed[e.Format]+", and no file")
	}
}

// closed is a member of each format whose values are a closed set. These tests
// need it in every version niwa writes. That is a limit of theirs, not a rule
// for the formats: when a version drops the member, name another here. A
// member of an array's items is named as in turns[].by.
var closed = map[string]string{lineageEntry: "principal.trust", retaskTurns: "turns[].by.kind", sessionMapping: "dispatch_mode", sessionState: "mode.set_by"}

// required is a member of each format that every file of every version holds.
// It is a limit of these tests in the same way.
var required = map[string]string{lineageEntry: "instance", retaskTurns: "session_id", sessionMapping: "instance_name", sessionState: "session_id"}

// defined is the member at path in e's definition. The path is from table,
// closed or required, which has one for all versions of a format.
func defined(t *testing.T, e *formatdef.Entry, path, table string) *formatdef.Definition {
	t.Helper()
	needs := "whose values are a closed set in every version niwa writes"
	if table == "required" {
		needs = "that every file of every version holds"
	}
	in, m := owner(e.Definition, path)
	if in == nil || in.Properties[m] == nil {
		t.Fatalf("%s: its definition has no member %s, which these tests change. That is a limit of the tests, not of the format: in the table %s in formatcheck_test.go, name another member of %s %s", name(e), path, table, e.Format, needs)
	}
	return in.Properties[m]
}

// owner is the definition of the object the member at path is in, nil when d
// has none, and the member's name.
func owner(d *formatdef.Definition, path string) (*formatdef.Definition, string) {
	names := strings.Split(path, ".")
	for _, m := range names[:len(names)-1] {
		if d == nil {
			break
		}
		m, array := strings.CutSuffix(m, "[]")
		if d = d.Properties[m]; array && d != nil {
			d = d.Items
		}
	}
	return d, names[len(names)-1]
}

func TestAChangeUnderAPublishedVersionFails(t *testing.T) {
	w, files := produced(t)
	for _, e := range writtenVersions(readIndex(t)) {
		member := required[e.Format]
		defined(t, e, member, "required")
		defined(t, e, closed[e.Format], "closed")
		// The error names the item of an array, and the files' first is changed.
		value := strings.ReplaceAll(closed[e.Format], "[]", "[0]")
		type alteration struct {
			alter func(doc map[string]any)
			want  string
		}
		changes := map[string]alteration{
			"a renamed member":             {func(doc map[string]any) { doc["renamed"] = doc[member]; delete(doc, member) }, member},
			"an added member":              {func(doc map[string]any) { doc["added"] = "x" }, "added"},
			"a missing member":             {func(doc map[string]any) { delete(doc, member) }, member},
			"a changed type":               {func(doc map[string]any) { doc[member] = 1 }, member},
			"a value outside a closed set": {func(doc map[string]any) { in, m := holder(doc, closed[e.Format]); in[m] = "outside" }, value},
		}
		if strings.Contains(value, ".") {
			changes["a missing nested member"] = alteration{func(doc map[string]any) { in, m := holder(doc, closed[e.Format]); delete(in, m) }, value}
		}
		for change, c := range changes {
			b := newBench(t, w, files)
			// The altered file has to hold the closed member.
			i := slices.IndexFunc(b.files, func(f file) bool {
				return f.format == e.Format && name(b.entry(t, f)) == name(e) && holds(decode(t, f.data), closed[e.Format])
			})
			if i < 0 {
				t.Fatalf("niwa's writers produced no file of %s that holds the member %s", name(e), closed[e.Format])
			}
			b.files[i] = altered(t, b.files[i], c.alter)
			b.fails(t, change, "an incompatible change to a published version: "+name(e)+": the member "+c.want+" ")
		}
	}
}

func holds(doc any, path string) bool { in, m := holder(doc, path); _, ok := in[m]; return ok }

// holder is the object in doc the member at path is in, the first item of an
// array on the way, and the member's name. It is nil when doc has none.
func holder(doc any, path string) (map[string]any, string) {
	names := strings.Split(path, ".")
	in := asObject(doc)
	for _, m := range names[:len(names)-1] {
		m, array := strings.CutSuffix(m, "[]")
		next := in[m]
		if array {
			items := asArray(next)
			if len(items) == 0 {
				return nil, names[len(names)-1]
			}
			next = items[0]
		}
		in = asObject(next)
	}
	return in, names[len(names)-1]
}

func TestAnUnpublishedVersionFails(t *testing.T) {
	w, files := produced(t)
	for _, format := range formats {
		b := newBench(t, w, files)
		states := later(newest(t, format, b.x.Entries))
		f := b.first(t, newest(t, format, writtenVersions(b.x)))
		b.files = append(b.files, altered(t, f, func(doc map[string]any) { doc["schema"] = states }))
		b.fails(t, "a file of the next version", format+": the file states the version "+states+", which isn't published")
	}
}

// A format's newest version is made one niwa only reads, once niwa writes the
// version after it. So the test holds whichever versions the index lists as
// written.
func TestAVersionNiwaOnlyReads(t *testing.T) {
	w, files := produced(t)
	for _, format := range formats {
		b := newBench(t, w, files)
		e, next, newer, takes := b.publish(t, format)
		sample := b.first(t, e).data
		b.files, b.readers[format] = append(b.files, newer...), takes
		b.passes(t, format+", with both versions written")
		e.Status = formatdef.Read
		b.fails(t, "with a file of it written", name(e)+": niwa wrote a file of this version, which is listed as read")

		b.files = slices.DeleteFunc(b.files, func(f file) bool { return b.entry(t, f) == e })
		b.fails(t, "with no sample", name(e)+": niwa only reads this version, and no sample of it is committed")

		at := path.Join(format, "samples", fmt.Sprintf("v%d", e.Version), "a.json")
		b.fsys = withSample(t, at, sample)
		b.passes(t, format+", with a sample")
		b.fsys = withSample(t, at, newer[0].data)
		b.fails(t, "with a sample of another version", at, name(e)+": this sample of it is of "+name(next))
		b.fsys = withSample(t, at, sample)
		b.readers[format] = refusing(takes, e)
		b.fails(t, "with a sample the reader refuses", at, name(e)+": niwa's reader refuses the file")
	}
}

// withSample is the committed definitions and samples, with data at the path
// at.
func withSample(t *testing.T, at string, data []byte) fs.FS {
	t.Helper()
	all := fstest.MapFS{at: {Data: data}}
	must(t, fs.WalkDir(definitions, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || p == at {
			return err
		}
		body, err := fs.ReadFile(definitions, p)
		all[p] = &fstest.MapFile{Data: body}
		return err
	}))
	return all
}

// refusing is read made to refuse files of e's version.
func refusing(read reader, e *formatdef.Entry) reader {
	return func(t *testing.T, data []byte) (any, error) {
		stated, has := asObject(decode(t, data))["schema"]
		if has == (e.States != nil) && (!has || stated == *e.States) {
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
	// A version niwa only reads is here too, through its samples.
	for _, e := range readIndex(t).Entries {
		defined(t, e, required[e.Format], "required")
		b := newBench(t, w, files)
		b.readers[e.Format] = refusing(b.readers[e.Format], e)
		b.fails(t, "refusing a version", name(e)+": niwa's reader refuses the file")

		b = newBench(t, w, files)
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
		_, next, newer, takes := b.publish(t, format)
		b.fails(t, "with no file of it", name(next)+": niwa's writers produced no file of it")

		b.files = append(b.files, newer...)
		b.readers[format] = takes
		b.passes(t, format+", with a reader that takes it")
		b.readers[format] = refusing(takes, next)
		b.fails(t, "with a reader that refuses it", name(next)+": niwa's reader refuses the file")
		b.readers[format] = dropping(takes, "added")
		b.fails(t, "with a reader that drops its member", name(next)+": niwa's reader doesn't give back the member added")
	}
}
