package observe

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
)

// extraMembers are the members of a JSON object this niwa doesn't know, as
// they were read. The unstick store writes them back, so a niwa older than
// the one that added a member doesn't lose it. A nil one holds none.
type extraMembers struct{ byName map[string]json.RawMessage }

// readExtra gives the members of the object data that known, a struct type,
// has no field for. Names are matched as encoding/json matches them, case
// ignored, so a member that was read into a field is never kept a second time.
func readExtra(data []byte, known reflect.Type) (*extraMembers, error) {
	var all map[string]json.RawMessage
	if err := json.Unmarshal(data, &all); err != nil {
		return nil, err
	}
	for i := range known.NumField() {
		name, _, _ := strings.Cut(known.Field(i).Tag.Get("json"), ",")
		if name == "" {
			continue
		}
		for have := range all {
			if strings.EqualFold(have, name) {
				delete(all, have)
			}
		}
	}
	if len(all) == 0 {
		return nil, nil
	}
	return &extraMembers{byName: all}, nil
}

// addTo gives the object data with e's members after its own, in name order.
func (e *extraMembers) addTo(data []byte) ([]byte, error) {
	if e == nil {
		return data, nil
	}
	names := make([]string, 0, len(e.byName))
	for name := range e.byName {
		names = append(names, name)
	}
	slices.Sort(names)
	out := bytes.NewBuffer(bytes.TrimSuffix(data, []byte("}")))
	for _, name := range names {
		if out.Len() > 1 {
			out.WriteByte(',')
		}
		key, err := json.Marshal(name)
		if err != nil {
			return nil, err
		}
		out.Write(key)
		out.WriteByte(':')
		out.Write(e.byName[name])
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}

// The types below keep the members they don't know. Each goes through a plain
// type of the same fields, which has none of these methods.

type plainState UnstickState

// UnmarshalJSON reads st and keeps the members niwa doesn't know.
func (st *UnstickState) UnmarshalJSON(data []byte) (err error) {
	if err = json.Unmarshal(data, (*plainState)(st)); err == nil {
		st.extra, err = readExtra(data, reflect.TypeFor[UnstickState]())
	}
	return err
}

// MarshalJSON writes st with the members it was read with.
func (st UnstickState) MarshalJSON() ([]byte, error) {
	data, err := json.Marshal(plainState(st))
	if err != nil {
		return nil, err
	}
	return st.extra.addTo(data)
}

type plainPending PendingWake

// UnmarshalJSON reads p and keeps the members niwa doesn't know.
func (p *PendingWake) UnmarshalJSON(data []byte) (err error) {
	if err = json.Unmarshal(data, (*plainPending)(p)); err == nil {
		p.extra, err = readExtra(data, reflect.TypeFor[PendingWake]())
	}
	return err
}

// MarshalJSON writes p with the members it was read with.
func (p PendingWake) MarshalJSON() ([]byte, error) {
	data, err := json.Marshal(plainPending(p))
	if err != nil {
		return nil, err
	}
	return p.extra.addTo(data)
}

type plainDropped DroppedWake

// UnmarshalJSON reads d and keeps the members niwa doesn't know.
func (d *DroppedWake) UnmarshalJSON(data []byte) (err error) {
	if err = json.Unmarshal(data, (*plainDropped)(d)); err == nil {
		d.extra, err = readExtra(data, reflect.TypeFor[DroppedWake]())
	}
	return err
}

// MarshalJSON writes d with the members it was read with.
func (d DroppedWake) MarshalJSON() ([]byte, error) {
	data, err := json.Marshal(plainDropped(d))
	if err != nil {
		return nil, err
	}
	return d.extra.addTo(data)
}
