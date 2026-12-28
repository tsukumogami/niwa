package gaterecord

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/scrub"
)

// document is the niwa.gate.record/v1 document.
type document struct {
	Schema   string            `json:"schema"`
	Sessions []string          `json:"sessions"`
	Entries  []json.RawMessage `json:"entries"`
	Unread   int               `json:"unread"`
}

// WriteJSON writes r as one niwa.gate.record/v1 document: the session ids it
// brought together, each entry as stored with its disagrees member, and how
// many lines it couldn't read.
func (r Record) WriteJSON(w io.Writer) error {
	doc := document{Schema: clidoc.KindGateRecord, Sessions: r.Sessions, Entries: []json.RawMessage{}, Unread: r.Unread}
	for _, e := range r.Entries {
		b, err := e.document()
		if err != nil {
			return fmt.Errorf("encoding an entry of the gate record: %w", err)
		}
		doc.Entries = append(doc.Entries, b)
	}
	return clidoc.Encode(w, doc)
}

// document is the entry as stored, members this niwa doesn't know included,
// with this reader's disagrees in place of any the file holds. A character
// that doesn't print is escaped, so the entry says the same and is safe on a
// terminal.
func (e Read) document() (json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(e.Raw))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, fmt.Errorf("not an object")
	}
	out := []byte{'{'}
	add := func(key string, value []byte) error {
		k, err := json.Marshal(key)
		if err != nil {
			return err
		}
		if len(out) > 1 {
			out = append(out, ',')
		}
		out = append(append(append(out, k...), ':'), value...)
		return nil
	}
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return nil, err
		}
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, err
		}
		if key, _ := t.(string); key != "disagrees" {
			if err := add(key, v); err != nil {
				return nil, err
			}
		}
	}
	if len(e.Disagrees) > 0 {
		v, err := json.Marshal(e.Disagrees)
		if err != nil {
			return nil, err
		}
		if err := add("disagrees", v); err != nil {
			return nil, err
		}
	}
	// Without its spaces, whatever doesn't print is inside a string.
	var tight bytes.Buffer
	if err := json.Compact(&tight, append(out, '}')); err != nil {
		return nil, err
	}
	return escapeUnprintable(tight.Bytes()), nil
}

func escapeUnprintable(b []byte) []byte {
	out := make([]byte, 0, len(b))
	for len(b) > 0 {
		r, n := utf8.DecodeRune(b)
		switch {
		case r == utf8.RuneError && n == 1:
			out = append(out, `\ufffd`...)
		case unicode.IsPrint(r) && !scrub.Invisible(r):
			out = append(out, b[:n]...)
		case r > 0xFFFF:
			hi, lo := utf16.EncodeRune(r)
			out = fmt.Appendf(out, `\u%04x\u%04x`, hi, lo)
		default:
			out = fmt.Appendf(out, `\u%04x`, r)
		}
		b = b[n:]
	}
	return out
}
