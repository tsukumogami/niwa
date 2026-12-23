package observe

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/hostdir"
)

// The armed marker turns acting on for a host. niwa observe arm writes it at
// ~/.niwa/observer/armed only when a person at a terminal arms the host, the
// host's record passes the accuracy bar, and the person states that
// shirabe's question guard reads niwa's wake record; niwa observe disarm
// removes it. Every pass reads it strictly: a marker that doesn't parse,
// carries another schema, lacks the guard acknowledgement or doesn't record
// a person as the one who armed it leaves the host unarmed. A marker written
// before niwa recorded the attribution has none, so it reads as unarmed until
// a person arms the host again. Once a day the pass scores the
// record again and removes the marker itself when a condition stops holding.
//
// The day's check time lives beside the marker in its own file, so a restart
// doesn't check early and the pass never rewrites the marker: a pass that
// rewrote it could bring back a marker disarm had just removed.

// ArmedSchema is the schema the armed marker carries.
const ArmedSchema = "niwa.observe.armed/v1"

// ArmedCheckSchema is the schema of the record of the marker's last check.
const ArmedCheckSchema = "niwa.observe.armed-check/v1"

// ArmCheckInterval is how long the pass goes between checks of an armed
// host's record.
const ArmCheckInterval = 24 * time.Hour

// GuardFlag is the flag niwa observe arm refuses without.
const GuardFlag = "--guard-reads-wake-record"

const (
	armedName      = "armed"
	armedCheckName = "armed-check.json"
	// armedMax bounds a marker read; the summary it holds lists planted
	// cases, so it is given more room than a state file.
	armedMax = 1 << 20
)

// Armed is the armed marker: when the host was armed, the summary that passed
// then, the person's statement that the question guard reads the wake record,
// and who armed it.
type Armed struct {
	Schema   string    `json:"schema"`
	ArmedAt  time.Time `json:"armed_at"`
	Summary  Summary   `json:"summary"`
	GuardAck bool      `json:"guard_ack"`
	ArmedBy  ArmedBy   `json:"armed_by"`
}

// ArmedBy is who armed a host: the operating-system user who ran niwa observe
// arm, niwa's configured principal on the host then, empty when none was
// configured, and how niwa placed the caller. Every act the host's watcher
// takes names it, so the record says on whose arming the watcher acted. A
// marker with no user, or whose attribution isn't a person, is unarmed.
type ArmedBy struct {
	User        string                  `json:"user"`
	Principal   string                  `json:"principal,omitempty"`
	Attribution attribution.Attribution `json:"attribution"`
}

// armedCheck records when the pass last checked the marker armed at ArmedAt.
type armedCheck struct {
	Schema    string    `json:"schema"`
	ArmedAt   time.Time `json:"armed_at"`
	CheckedAt time.Time `json:"checked_at"`
}

// ArmedPath is the armed marker for home.
func ArmedPath(home string) string {
	return filepath.Join(hostdir.ObserverDir(home), armedName)
}

// ArmedCheckPath is the record of the marker's last check for home.
func ArmedCheckPath(home string) string {
	return filepath.Join(hostdir.ObserverDir(home), armedCheckName)
}

// ArmRefusal is why niwa observe arm wrote no marker: the accuracy conditions
// that failed, in the summary's order, and whether the guard flag was
// missing.
type ArmRefusal struct {
	Failing      []string
	MissingGuard bool
}

func (r *ArmRefusal) Error() string {
	var parts []string
	if len(r.Failing) > 0 {
		parts = append(parts, "the record fails "+strings.Join(quoteAll(r.Failing), ", "))
	}
	if r.MissingGuard {
		parts = append(parts, GuardFlag+" wasn't given: arm only once shirabe's question guard on this host reads niwa's wake record")
	}
	return "acting stays off: " + strings.Join(parts, "; ")
}

func quoteAll(ss []string) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = fmt.Sprintf("%q", s)
	}
	return out
}

// FailingConditions are the names of s's conditions that don't hold, in the
// summary's order.
func FailingConditions(s Summary) []string {
	var failing []string
	for _, c := range s.Conditions {
		if !c.Pass {
			failing = append(failing, c.Name)
		}
	}
	return failing
}

// Arm scores home's record once and writes the armed marker at now, naming by
// as who armed it. It refuses with an *ArmRefusal, writing nothing, when a
// condition fails or guardAck is false. A record it can't read, a by with no
// user or whose attribution isn't a person, or a confirm that returns an
// error, is an error and writes nothing. confirm, when not nil, is asked once
// the record and the guard acknowledgement pass and before anything is
// written, so a person isn't asked to confirm an arm that would be refused. A
// ledger latch left from before (one a watcher set and couldn't clear once
// the marker was gone) is removed before the marker is written, so it can't
// turn the new arming off; one it can't remove refuses the arm.
func Arm(home string, guardAck bool, by ArmedBy, confirm func() error, now time.Time) (Armed, error) {
	if by.User == "" {
		return Armed{}, errors.New("acting stays off: niwa can't name the user arming the host, and every act names who armed it")
	}
	if !by.Attribution.IsPerson() {
		return Armed{}, errors.New("acting stays off: only a person at a terminal arms the host; nothing was written")
	}
	s, err := ReadSummary(home)
	if err != nil {
		return Armed{}, err
	}
	refusal := &ArmRefusal{Failing: FailingConditions(s), MissingGuard: !guardAck}
	if !s.Pass || refusal.MissingGuard {
		return Armed{}, refusal
	}
	if confirm != nil {
		if err := confirm(); err != nil {
			return Armed{}, err
		}
	}
	a := Armed{Schema: ArmedSchema, ArmedAt: now.UTC(), Summary: s, GuardAck: true, ArmedBy: by}
	data, err := json.Marshal(a)
	if err != nil {
		return Armed{}, err
	}
	if err := hostdir.EnsureObserverTree(home); err != nil {
		return Armed{}, err
	}
	if err := clearLedgerLatch(home); err != nil {
		return Armed{}, fmt.Errorf("acting stays off: %w", err)
	}
	if err := writePrivateFile(hostdir.ObserverDir(home), ArmedPath(home), data); err != nil {
		return Armed{}, fmt.Errorf("writing the armed marker: %w", err)
	}
	return a, nil
}

// Disarm removes the armed marker and its check record. A host that isn't
// armed is no error.
func Disarm(home string) error {
	for _, path := range []string{ArmedPath(home), ArmedCheckPath(home)} {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("removing %s: %w", path, err)
		}
	}
	return nil
}

// ReadArmed reads the armed marker strictly. It returns an error, and the
// host counts as unarmed, when there is no marker (os.ErrNotExist), or the
// marker isn't a private regular file of the user's, doesn't parse, carries
// another schema, has no arming time, lacks the guard acknowledgement, names
// no user who armed it, or doesn't record that a person armed it (a marker
// written before niwa recorded the attribution among them).
func ReadArmed(home string) (Armed, error) {
	path := ArmedPath(home)
	if _, err := os.Lstat(path); err != nil {
		return Armed{}, err
	}
	if err := hostdir.CheckPrivateDir(hostdir.ObserverDir(home)); err != nil {
		return Armed{}, err
	}
	data, err := readPrivateFile(path, armedMax)
	if err != nil {
		return Armed{}, fmt.Errorf("the armed marker %s: %w", path, err)
	}
	var a Armed
	if err := json.Unmarshal(data, &a); err != nil {
		return Armed{}, fmt.Errorf("the armed marker %s doesn't parse", path)
	}
	switch {
	case a.Schema != ArmedSchema:
		return Armed{}, fmt.Errorf("the armed marker %s has schema %q, want %q", path, a.Schema, ArmedSchema)
	case a.ArmedAt.IsZero():
		return Armed{}, fmt.Errorf("the armed marker %s has no armed_at", path)
	case !a.GuardAck:
		return Armed{}, fmt.Errorf("the armed marker %s lacks guard_ack", path)
	case a.ArmedBy.User == "":
		return Armed{}, fmt.Errorf("the armed marker %s names no user in armed_by", path)
	case !a.ArmedBy.Attribution.IsPerson():
		return Armed{}, fmt.Errorf("the armed marker %s doesn't record a person in armed_by.attribution; a person arms the host again with niwa observe arm", path)
	}
	return a, nil
}

// lastArmCheck is when the marker armed at a.ArmedAt was last checked: the
// check record's time when it was written for this arming, else the arming
// itself. A check record that can't be read counts as none, which at worst
// checks early.
func lastArmCheck(home string, a Armed) time.Time {
	data, err := readPrivateFile(ArmedCheckPath(home), unstickMax)
	if err != nil {
		return a.ArmedAt
	}
	var c armedCheck
	if err := json.Unmarshal(data, &c); err != nil || c.Schema != ArmedCheckSchema || !c.ArmedAt.Equal(a.ArmedAt) || c.CheckedAt.IsZero() {
		return a.ArmedAt
	}
	return c.CheckedAt
}

// writeArmCheck records that the marker armed at a.ArmedAt was checked at now.
func writeArmCheck(home string, a Armed, now time.Time) error {
	data, err := json.Marshal(armedCheck{Schema: ArmedCheckSchema, ArmedAt: a.ArmedAt.UTC(), CheckedAt: now.UTC()})
	if err != nil {
		return err
	}
	if err := writePrivateFile(hostdir.ObserverDir(home), ArmedCheckPath(home), data); err != nil {
		return fmt.Errorf("writing the armed marker's check time: %w", err)
	}
	return nil
}

// The ledger latch. When a delivered wake finds no observe entry in its
// session's ledger, the watcher turns acting off and keeps it off until the
// armed marker is gone. The latch is kept in a file beside the marker as well
// as in the watcher's memory, so a watcher that restarts while a disarm that
// failed left the marker behind still doesn't act. The file is removed only
// once the marker is.

// LedgerLatchSchema is the schema of the ledger latch file.
const LedgerLatchSchema = "niwa.observe.ledger-latch/v1"

const ledgerLatchName = "ledger-latch.json"

// ledgerLatch is the latch file's contents: when it was set.
type ledgerLatch struct {
	Schema string    `json:"schema"`
	SetAt  time.Time `json:"set_at"`
}

// LedgerLatchPath is the ledger latch file for home.
func LedgerLatchPath(home string) string {
	return filepath.Join(hostdir.ObserverDir(home), ledgerLatchName)
}

// writeLedgerLatch sets the latch file at now.
func writeLedgerLatch(home string, now time.Time) error {
	data, err := json.Marshal(ledgerLatch{Schema: LedgerLatchSchema, SetAt: now.UTC()})
	if err != nil {
		return err
	}
	if err := writePrivateFile(hostdir.ObserverDir(home), LedgerLatchPath(home), data); err != nil {
		return fmt.Errorf("writing the ledger latch: %w", err)
	}
	return nil
}

// ledgerLatched reports whether the latch file is set. Anything there, read
// or not, counts as set, so a latch file that can't be read keeps acting off;
// err says why it couldn't be looked at, when it couldn't.
func ledgerLatched(home string) (bool, error) {
	_, err := os.Lstat(LedgerLatchPath(home))
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, os.ErrNotExist):
		return false, nil
	}
	return true, fmt.Errorf("the ledger latch %s couldn't be looked at: %w", LedgerLatchPath(home), err)
}

// clearLedgerLatch removes the latch file. One that isn't there is no error.
func clearLedgerLatch(home string) error {
	if err := os.Remove(LedgerLatchPath(home)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("removing the ledger latch: %w", err)
	}
	return nil
}
