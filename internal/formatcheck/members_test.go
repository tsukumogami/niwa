package formatcheck

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/formatdef"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// written is the type niwa's writer encodes for each format.
var written = map[string]reflect.Type{
	lineageEntry:   reflect.TypeFor[lineage.Entry](),
	sessionMapping: reflect.TypeFor[workspace.SessionMapping](),
	sessionState:   reflect.TypeFor[workspace.SessionState](),
}

// unwritten are members a type has and no file niwa writes does. The two
// parent links share a type, and only the parent session's says which session
// is mapped.
var unwritten = map[string][]string{lineageEntry: {"parent_dispatch.mapped_session_id"}}

// An optional member no scenario sets is in no file the writers produce here,
// so the types are held to the definitions too.
func TestEveryMemberNiwaCanWriteIsDefined(t *testing.T) {
	for _, format := range formats {
		entries := writtenVersions(readIndex(t))
		last := name(newest(t, format, entries))
		var definitions []*formatdef.Definition
		for _, e := range entries {
			if e.Format == format {
				defined(t, e, closed[format], "closed")
				definitions = append(definitions, e.Definition)
			}
		}
		if got := undefined(written[format], definitions, ""); !slices.Equal(got, unwritten[format]) {
			t.Errorf("%s, the newest version niwa writes: niwa's type has the members %q that neither it nor an earlier written version defines, want %q: define a member in a version niwa writes, take it out of the type, or list it in unwritten when niwa writes it in no file", last, got, unwritten[format])
		}

		outer, inner, _ := strings.Cut(closed[format], ".")
		for _, d := range definitions {
			if inner != "" {
				delete(d.Properties[outer].Properties, inner)
			} else {
				delete(d.Properties, outer)
			}
		}
		if got := undefined(written[format], definitions, ""); !slices.Contains(got, closed[format]) {
			t.Errorf("%s: with the member %s taken from the definitions, they lack only %q", format, closed[format], got)
		}
	}
}

// undefined is the members of typ's JSON form that none of definitions has.
func undefined(typ reflect.Type, definitions []*formatdef.Definition, at string) []string {
	var missing []string
	switch typ.Kind() {
	case reflect.Pointer:
		return undefined(typ.Elem(), definitions, at)
	case reflect.Slice:
		var items []*formatdef.Definition
		for _, d := range definitions {
			if d.Items != nil {
				items = append(items, d.Items)
			}
		}
		return undefined(typ.Elem(), items, at+"[]")
	case reflect.Struct:
		// A type such as time.Time is a struct and isn't written as an object.
		if !slices.ContainsFunc(definitions, func(d *formatdef.Definition) bool { return d.Type == "object" }) {
			return nil
		}
		for _, field := range reflect.VisibleFields(typ) {
			member, _, _ := strings.Cut(field.Tag.Get("json"), ",")
			if !field.IsExported() || member == "-" {
				continue
			}
			if member == "" {
				// None has one today, so what it would be named isn't worked out.
				missing = append(missing, fmt.Sprintf("%s, a field with no name in its json tag", join(at, field.Name)))
				continue
			}
			var of []*formatdef.Definition
			for _, d := range definitions {
				if p := d.Properties[member]; p != nil {
					of = append(of, p)
				}
			}
			if len(of) == 0 {
				missing = append(missing, join(at, member))
				continue
			}
			missing = append(missing, undefined(field.Type, of, join(at, member))...)
		}
	}
	return missing
}
