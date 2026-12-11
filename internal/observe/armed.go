package observe

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

// The armed marker turns acting on for a host. niwa observe arm writes it at
// ~/.niwa/observer/armed only when the host's record passes the accuracy bar
// and the person states that shirabe's question guard reads niwa's wake
// record; niwa observe disarm removes it. Every pass reads it strictly: a
// marker that doesn't parse, carries another schema or lacks the guard
// acknowledgement leaves the host unarmed. Once a day the pass scores the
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
// then, and the person's statement that the question guard reads the wake
// record.
type Armed struct {
	Schema   string    `json:"schema"`
	ArmedAt  time.Time `json:"armed_at"`
	Summary  Summary   `json:"summary"`
	GuardAck bool      `json:"guard_ack"`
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

// Arm scores home's record once and writes the armed marker at now. It
// refuses with an *ArmRefusal, writing nothing, when a condition fails or
// guardAck is false. A record it can't read is an error and writes nothing.
func Arm(home string, guardAck bool, now time.Time) (Armed, error) {
	s, err := ReadSummary(home)
	if err != nil {
		return Armed{}, err
	}
	refusal := &ArmRefusal{Failing: FailingConditions(s), MissingGuard: !guardAck}
	if !s.Pass || refusal.MissingGuard {
		return Armed{}, refusal
	}
	a := Armed{Schema: ArmedSchema, ArmedAt: now.UTC(), Summary: s, GuardAck: true}
	data, err := json.Marshal(a)
	if err != nil {
		return Armed{}, err
	}
	if err := hostdir.EnsureObserverTree(home); err != nil {
		return Armed{}, err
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
// another schema, has no arming time or lacks the guard acknowledgement.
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
