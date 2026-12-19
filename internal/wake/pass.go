package wake

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

// The pass's own host files, beside the switch: the lock that keeps passes
// one at a time on a host, and the stamp that spaces the pass's forge reads
// and remembers the forge's last rate-limit answer. Neither is ever read by
// anything but the pass.

// ForgeStampSchema is the schema the forge stamp carries.
const ForgeStampSchema = "niwa.wake.forge/v1"

// maxForgeStamp bounds a stamp read. A real one is well under a kilobyte.
const maxForgeStamp = 16 << 10

// PassLockPath is the host-wide pass lock, ~/.niwa/wake/pass.lock. A pass
// takes it without waiting before it reads anything.
func PassLockPath(home string) string { return filepath.Join(hostdir.WakeDir(home), "pass.lock") }

// ForgeStampPath is the forge stamp, ~/.niwa/wake/forge.json.
func ForgeStampPath(home string) string { return filepath.Join(hostdir.WakeDir(home), "forge.json") }

// ForgeStamp is what the pass remembers between passes about its forge
// reads: when the last pass that read the forge started, and the rate-limit
// headers of the last forge response that carried usable ones. A zero
// stamp lifts nothing a missing one wouldn't: no spacing, no rate skip.
type ForgeStamp struct {
	Schema        string     `json:"schema"`
	ReadStartedAt *time.Time `json:"read_started_at,omitempty"`
	RateRemaining int        `json:"rate_remaining,omitempty"`
	RateLimit     int        `json:"rate_limit,omitempty"`
	RateReset     *time.Time `json:"rate_reset,omitempty"`
}

// EnsureTree makes ~/.niwa and the wake tree private directories, as every
// wake write does, so the pass lock's directory is the 0700 one the lock
// requires.
func EnsureTree(home string) error { return ensureTree(home) }

// ReadForgeStamp reads home's forge stamp. A missing stamp is a zero stamp
// and no error. One that isn't a private regular file of the user's, is over
// the size cap, doesn't parse or carries another schema returns a zero stamp
// and an error saying why. The wake pass reads nothing from the forge on
// such an error, since it can't tell when the last read was: the stamp stays
// as it is until a person repairs or removes it.
func ReadForgeStamp(home string) (ForgeStamp, error) {
	path := ForgeStampPath(home)
	if _, err := os.Lstat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ForgeStamp{}, nil
		}
		return ForgeStamp{}, err
	}
	if err := hostdir.CheckPrivateDir(hostdir.WakeDir(home)); err != nil {
		return ForgeStamp{}, err
	}
	data, err := readPrivateFile(path, maxForgeStamp)
	if err != nil {
		return ForgeStamp{}, fmt.Errorf("the forge stamp %s: %w", path, err)
	}
	var s ForgeStamp
	if err := json.Unmarshal(data, &s); err != nil {
		return ForgeStamp{}, fmt.Errorf("the forge stamp %s doesn't parse", path)
	}
	if s.Schema != ForgeStampSchema {
		return ForgeStamp{}, fmt.Errorf("the forge stamp %s has schema %q, want %q", path, s.Schema, ForgeStampSchema)
	}
	return s, nil
}

// WriteForgeStamp writes s as home's forge stamp: 0600 in the 0700 wake
// directory, written beside its final name and renamed into place.
func WriteForgeStamp(home string, s ForgeStamp) error {
	s.Schema = ForgeStampSchema
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err := ensureTree(home); err != nil {
		return err
	}
	if err := writePrivateFile(hostdir.WakeDir(home), ForgeStampPath(home), data); err != nil {
		return fmt.Errorf("writing the forge stamp: %w", err)
	}
	return nil
}
