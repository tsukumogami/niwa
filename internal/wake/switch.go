package wake

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/hostdir"
)

// The wake switch turns the wake pass's delivery on for a host. niwa wake on
// writes it at ~/.niwa/wake/on only when a person at a terminal turns it on,
// and niwa wake off removes it. It starts off on every host. Every read is
// strict: a marker that doesn't parse, carries another schema, has no time,
// or doesn't record a person as the one who turned it on reads as off, as a
// missing one does. The pass never writes it. Its path is also the file koto
// checks, through KOTO_WAKE_WATCHER_ON, before a watcher signal arms a stop.

// SwitchSchema is the schema the switch marker carries.
const SwitchSchema = "niwa.wake.on/v1"

// maxSwitch bounds a switch marker read.
const maxSwitch = 16 << 10

// The terms a person accepted when they turned the switch on. Terms 1, the
// first ones, let the pass wake a session that has ended; a marker written
// under them carries no terms field. Terms 2 also let it stop a live idle
// session with nothing in flight and resume it with its turn. An upgrade
// never moves a marker from one to the other: only niwa wake on, with its
// code typed at a terminal, writes the current terms.
const (
	TermsEndedOnly = 1
	TermsStopIdle  = 2
	// CurrentTerms are the terms niwa wake on shows and writes.
	CurrentTerms = TermsStopIdle
)

// Switch is the switch marker: when the host was turned on, by whom, and
// under which terms.
type Switch struct {
	Schema string    `json:"schema"`
	OnAt   time.Time `json:"on_at"`
	OnBy   OnBy      `json:"on_by"`
	// Terms are the terms accepted; 0, a marker without the field, reads as
	// TermsEndedOnly.
	Terms int `json:"terms,omitempty"`
}

// AcceptedTerms are the terms the marker records, TermsEndedOnly for one
// with no terms field.
func (s Switch) AcceptedTerms() int {
	if s.Terms < TermsEndedOnly {
		return TermsEndedOnly
	}
	return s.Terms
}

// StopsIdle reports whether the marker's terms let the pass stop a live idle
// session.
func (s Switch) StopsIdle() bool {
	return s.AcceptedTerms() >= TermsStopIdle
}

// OnBy is who turned the wake pass on: the operating-system user, niwa's
// configured principal on the host then (empty when none), and how niwa
// placed the caller. A marker whose attribution isn't a person reads as off.
type OnBy struct {
	User        string                  `json:"user"`
	Principal   string                  `json:"principal,omitempty"`
	Attribution attribution.Attribution `json:"attribution"`
}

// TurnOn writes the switch marker at now, naming by. It refuses, writing
// nothing, when by names no user or isn't a person, or when confirm, asked
// once before anything is written, returns an error.
func TurnOn(home string, by OnBy, confirm func() error, now time.Time) (Switch, error) {
	if by.User == "" {
		return Switch{}, errors.New("the wake pass stays off: niwa can't name the user turning it on")
	}
	if !by.Attribution.IsPerson() {
		return Switch{}, errors.New("the wake pass stays off: only a person at a terminal turns it on; nothing was written")
	}
	if confirm != nil {
		if err := confirm(); err != nil {
			return Switch{}, err
		}
	}
	s := Switch{Schema: SwitchSchema, OnAt: now.UTC(), OnBy: by, Terms: CurrentTerms}
	data, err := json.Marshal(s)
	if err != nil {
		return Switch{}, err
	}
	if err := ensureTree(home); err != nil {
		return Switch{}, err
	}
	if err := writePrivateFile(hostdir.WakeDir(home), hostdir.WakeOnPath(home), data); err != nil {
		return Switch{}, fmt.Errorf("writing the wake switch: %w", err)
	}
	// The new on_at releases any stops block already; removing it is tidying.
	if err := ClearStopsBlock(home); err != nil {
		return s, err
	}
	return s, nil
}

// TurnOff removes the switch marker. A host where it is off is no error.
func TurnOff(home string) error {
	if err := os.Remove(hostdir.WakeOnPath(home)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("removing %s: %w", hostdir.WakeOnPath(home), err)
	}
	return nil
}

// ReadSwitch reads the switch marker strictly. Any error means the switch is
// off: no marker (os.ErrNotExist), or one that isn't a private regular file
// of the user's, doesn't parse, carries another schema, has no time, names no
// user or doesn't record a person.
func ReadSwitch(home string) (Switch, error) {
	path := hostdir.WakeOnPath(home)
	if _, err := os.Lstat(path); err != nil {
		return Switch{}, err
	}
	if err := hostdir.CheckPrivateDir(hostdir.WakeDir(home)); err != nil {
		return Switch{}, err
	}
	data, err := readPrivateFile(path, maxSwitch)
	if err != nil {
		return Switch{}, fmt.Errorf("the wake switch %s: %w", path, err)
	}
	var s Switch
	if err := json.Unmarshal(data, &s); err != nil {
		return Switch{}, fmt.Errorf("the wake switch %s doesn't parse", path)
	}
	switch {
	case s.Schema != SwitchSchema:
		return Switch{}, fmt.Errorf("the wake switch %s has schema %q, want %q", path, s.Schema, SwitchSchema)
	case s.OnAt.IsZero():
		return Switch{}, fmt.Errorf("the wake switch %s has no on_at", path)
	case s.OnBy.User == "":
		return Switch{}, fmt.Errorf("the wake switch %s names no user in on_by", path)
	case !s.OnBy.Attribution.IsPerson():
		return Switch{}, fmt.Errorf("the wake switch %s doesn't record a person in on_by.attribution", path)
	case s.Terms < 0 || s.Terms > CurrentTerms:
		return Switch{}, fmt.Errorf("the wake switch %s records terms %d, which this niwa doesn't know", path, s.Terms)
	}
	return s, nil
}
