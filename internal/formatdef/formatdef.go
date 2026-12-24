// Package formatdef reads the definitions of the file formats niwa publishes
// and holds a file to one.
//
// A definition is a JSON Schema document in a small subset of the language:
// type, properties, required, enum, items, additionalProperties and
// description. A definition that uses any other keyword is refused, so one
// can't state something this package doesn't enforce, and a program in
// another language can give the same document to any JSON Schema validator.
package formatdef

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
)

// Definition is one definition, or the part of one that describes a member.
type Definition struct {
	Type        string                 `json:"type"`
	Description string                 `json:"description"`
	Properties  map[string]*Definition `json:"properties"`
	Required    []string               `json:"required"`
	// Enum is the closed set of values a string member takes; nil when it
	// takes any.
	Enum  []string    `json:"enum"`
	Items *Definition `json:"items"`
	// AdditionalProperties is false when an object may hold only the members
	// Properties lists. Absent, it may hold others, as in JSON Schema.
	AdditionalProperties *bool `json:"additionalProperties"`
}

// Parse reads a definition. It refuses a keyword outside the subset, a type
// it doesn't check, and a definition that contradicts itself.
func Parse(data []byte) (*Definition, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var d *Definition
	if err := dec.Decode(&d); err != nil {
		return nil, fmt.Errorf("reading the definition: %w", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("reading the definition: there is text after the document")
	}
	if err := d.check(""); err != nil {
		return nil, fmt.Errorf("reading the definition: %w", err)
	}
	return d, nil
}

func (d *Definition) check(at string) error {
	if d == nil {
		return fmt.Errorf("%s: null isn't a definition", member(at))
	}
	switch d.Type {
	case "object", "array", "string", "integer", "boolean":
	default:
		return fmt.Errorf("%s: type %q isn't one of object, array, string, integer and boolean", member(at), d.Type)
	}
	if d.Type != "object" && (d.Properties != nil || d.Required != nil || d.AdditionalProperties != nil) {
		return fmt.Errorf("%s: only an object has properties", member(at))
	}
	if (d.Type == "array") != (d.Items != nil) {
		return fmt.Errorf("%s: an array has items, and nothing else has", member(at))
	}
	if d.Enum != nil && (d.Type != "string" || len(d.Enum) == 0) {
		return fmt.Errorf("%s: an enum lists the values of a string", member(at))
	}
	for _, name := range d.Required {
		if d.Properties[name] == nil {
			return fmt.Errorf("%s is required and has no definition", member(join(at, name)))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(d.Properties)) {
		if err := d.Properties[name].check(join(at, name)); err != nil {
			return err
		}
	}
	if d.Items != nil {
		return d.Items.check(at + "[]")
	}
	return nil
}

// Mismatch is where a file differs from its definition.
type Mismatch struct {
	// Member is the path of the member that differs, such as
	// mode.attribution or ledger[2].kind; empty for the whole document.
	Member string
	// Problem says how it differs.
	Problem string
}

func (m *Mismatch) Error() string { return member(m.Member) + " " + m.Problem }

// Validate reports the first member of file that differs from d, as a
// *Mismatch, or nil.
func (d *Definition) Validate(file []byte) error {
	doc, err := decode(file)
	if err != nil {
		return err
	}
	return d.validate(doc, "")
}

func decode(file []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(file))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil {
		return nil, &Mismatch{Problem: "isn't JSON"}
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, &Mismatch{Problem: "has text after it"}
	}
	return doc, nil
}

func (d *Definition) validate(v any, at string) error {
	wrong := &Mismatch{at, "isn't of type " + d.Type}
	switch d.Type {
	case "object":
		obj, ok := v.(map[string]any)
		if !ok {
			return wrong
		}
		for _, name := range d.Required {
			if _, ok := obj[name]; !ok {
				return &Mismatch{join(at, name), "is required and missing"}
			}
		}
		for _, name := range slices.Sorted(maps.Keys(obj)) {
			p := d.Properties[name]
			if p == nil {
				if d.AdditionalProperties != nil && !*d.AdditionalProperties {
					return &Mismatch{join(at, name), "isn't in the definition"}
				}
				continue
			}
			if err := p.validate(obj[name], join(at, name)); err != nil {
				return err
			}
		}
	case "array":
		items, ok := v.([]any)
		if !ok {
			return wrong
		}
		for i, item := range items {
			if err := d.Items.validate(item, at+"["+strconv.Itoa(i)+"]"); err != nil {
				return err
			}
		}
	case "string":
		s, ok := v.(string)
		if !ok {
			return wrong
		}
		if d.Enum != nil && !slices.Contains(d.Enum, s) {
			return &Mismatch{at, fmt.Sprintf("holds %q, which isn't one of its values", s)}
		}
	case "integer":
		n, ok := v.(json.Number)
		if !ok {
			return wrong
		}
		if _, err := n.Int64(); err != nil {
			return wrong
		}
	case "boolean":
		if _, ok := v.(bool); !ok {
			return wrong
		}
	}
	return nil
}

func join(at, name string) string {
	if at == "" {
		return name
	}
	return at + "." + name
}

func member(at string) string {
	if at == "" {
		return "the document"
	}
	return "the member " + at
}
