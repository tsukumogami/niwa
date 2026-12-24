package formatdef

import (
	"strings"
	"testing"
	"testing/fstest"
)

const sample = `{
  "type": "object",
  "required": ["schema", "id"],
  "additionalProperties": false,
  "properties": {
    "schema": {"type": "string", "enum": ["x/v1"]},
    "id": {"type": "string", "description": "An id."},
    "size": {"type": "integer"},
    "on": {"type": "boolean"},
    "rows": {"type": "array", "items": {
      "type": "object", "required": ["kind"],
      "properties": {"kind": {"type": "string", "enum": ["a", "b"]}}
    }}
  }
}`

func TestValidateNamesTheMember(t *testing.T) {
	d, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ file, want string }{
		{`{"schema":"x/v1","id":"1","size":3,"on":true,"rows":[{"kind":"a","more":1}]}`, ""},
		{`{"schema":"x/v1"}`, "the member id is required and missing"},
		{`{"schema":"x/v1","id":null}`, "the member id isn't of type string"},
		{`{"schema":"x/v1","id":"1","size":1.5}`, "the member size isn't of type integer"},
		{`{"schema":"x/v1","id":"1","size":"3"}`, "the member size isn't of type integer"},
		{`{"schema":"x/v1","id":"1","on":0}`, "the member on isn't of type boolean"},
		{`{"schema":"x/v1","id":"1","rows":{}}`, "the member rows isn't of type array"},
		{`{"schema":"x/v1","id":"1","rows":[{"kind":"a"},{}]}`, "the member rows[1].kind is required and missing"},
		{`{"schema":"x/v1","id":"1","rows":[{"kind":"c"}]}`, `the member rows[0].kind holds "c", which isn't one of its values`},
		{`{"schema":"x/v1","id":"1","extra":1}`, "the member extra isn't in the definition"},
		{`null`, "the document isn't of type object"},
		{`{"schema":`, "the document isn't JSON"},
		{`{"schema":"x/v1","id":"1"} {}`, "the document has text after it"},
	} {
		got := ""
		if err := d.Validate([]byte(c.file)); err != nil {
			got = err.Error()
		}
		if got != c.want {
			t.Errorf("Validate(%s) = %q, want %q", c.file, got, c.want)
		}
	}
}

func TestParseRefusesWhatItDoesNotEnforce(t *testing.T) {
	for _, def := range []string{
		`{"type":"string","pattern":"^a"}`,
		`{"type":"object","properties":{"a":{"type":"string","minLength":1}}}`,
		`{"type":"number"}`,
		`{"properties":{}}`,
		`{"type":"array"}`,
		`{"type":"string","items":{"type":"string"}}`,
		`{"type":"string","enum":[]}`,
		`{"type":"integer","enum":["1"]}`,
		`{"type":"string","required":["a"]}`,
		`{"type":"object","required":["a"],"properties":{}}`,
		`{"type":"object","properties":{"a":null}}`,
		`{"type":"object","additionalProperties":{"type":"string"}}`,
		`{"type":"string"} {}`,
		`null`,
	} {
		if _, err := Parse([]byte(def)); err == nil {
			t.Errorf("Parse(%s) took the definition", def)
		}
	}
}

func index(entries string) fstest.MapFS {
	return fstest.MapFS{
		IndexFile: {Data: []byte(`{"formats":[` + entries + `]}`)},
		"x1.json": {Data: []byte(sample)},
		"y1.json": {Data: []byte(`{"type":"object","properties":{"id":{"type":"string"}}}`)},
	}
}

func TestCheckPicksTheVersionTheFileStates(t *testing.T) {
	x, err := ReadIndex(index(`{"format":"x","version":1,"states":"x/v1","file":"x1.json","status":"written"},
		{"format":"y","version":1,"states":null,"file":"y1.json","status":"read"}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ format, file, want string }{
		{"x", `{"schema":"x/v1","id":"1"}`, ""},
		{"x", `{"schema":"x/v1"}`, "x version 1: the member id is required and missing"},
		{"x", `{"schema":"x/v2","id":"1"}`, "x: the file states the version x/v2, which isn't published"},
		{"x", `{"id":"1"}`, "x: the file states no version, and no published version is without one"},
		{"x", `null`, "x: the file states no version, and no published version is without one"},
		{"y", `{"id":"1"}`, ""},
		{"y", `{"schema":"y/v2"}`, "y: the file states the version y/v2, which isn't published"},
		{"z", `{"schema":"x/v1"}`, "z: the file states the version x/v1, which isn't published"},
	} {
		got := ""
		if _, err := x.Check(c.format, []byte(c.file)); err != nil {
			got = err.Error()
		}
		if got != c.want {
			t.Errorf("Check(%s, %s) = %q, want %q", c.format, c.file, got, c.want)
		}
	}
}

func TestReadIndexRefusesABadEntry(t *testing.T) {
	const good = `{"format":"x","version":1,"states":"x/v1","file":"x1.json","status":"written"}`
	for _, entries := range []string{
		strings.Replace(good, `"written"`, `"kept"`, 1),
		strings.Replace(good, `"version":1`, `"version":0`, 1),
		strings.Replace(good, "x1.json", "gone.json", 1),
		strings.Replace(good, `"status"`, `"note":"","status"`, 1),
		good + "," + good,
	} {
		if _, err := ReadIndex(index(entries)); err == nil {
			t.Errorf("ReadIndex took %s", entries)
		}
	}
}
