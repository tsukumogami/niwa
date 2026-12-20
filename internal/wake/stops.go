package wake

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

// The stops block. Once the pass has stopped a live idle session and can't
// confirm the session took its turn, it writes the block at
// ~/.niwa/wake/stops-blocked, naming the session, why, and the on_at of the
// switch it stopped under. While the block names the switch's current on_at
// the pass stops no more live sessions on the host; it still wakes sessions
// that have ended. A person allows stops again with niwa wake on, which
// writes a new on_at and removes the block.

// StopsBlockedSchema is the schema the block carries.
const StopsBlockedSchema = "niwa.wake.stops-blocked/v1"

// maxStopsBlocked bounds a block read.
const maxStopsBlocked = 16 << 10

// StopsBlocked is the block: the session niwa stopped, the run's outcome
// word, whether the turn is saved for the session's next start (a trust
// refusal after the stop), when, and the switch on_at it stopped under.
type StopsBlocked struct {
	Schema     string    `json:"schema"`
	SessionID  string    `json:"session_id"`
	WaitID     string    `json:"wait_id,omitempty"`
	Reason     string    `json:"reason"`
	TurnSaved  bool      `json:"turn_saved,omitempty"`
	At         time.Time `json:"at"`
	SwitchOnAt time.Time `json:"switch_on_at"`
}

// BlockStops writes the block. A block already there is replaced: the last
// unconfirmed stop is the one a person reads about.
func BlockStops(home string, b StopsBlocked) error {
	b.Schema = StopsBlockedSchema
	b.At, b.SwitchOnAt = b.At.UTC(), b.SwitchOnAt.UTC()
	data, err := json.Marshal(b)
	if err != nil {
		return err
	}
	if err := ensureTree(home); err != nil {
		return err
	}
	if err := writePrivateFile(hostdir.WakeDir(home), hostdir.WakeStopsBlockedPath(home), data); err != nil {
		return fmt.Errorf("writing the stops block: %w", err)
	}
	return nil
}

// ClearStopsBlock removes the block. No block is no error.
func ClearStopsBlock(home string) error {
	if err := os.Remove(hostdir.WakeStopsBlockedPath(home)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("removing %s: %w", hostdir.WakeStopsBlockedPath(home), err)
	}
	return nil
}

// ReadStopsBlock reads the block strictly: no block is os.ErrNotExist, and
// one that isn't a private regular file, doesn't parse or carries another
// schema is an error.
func ReadStopsBlock(home string) (StopsBlocked, error) {
	path := hostdir.WakeStopsBlockedPath(home)
	if _, err := os.Lstat(path); err != nil {
		return StopsBlocked{}, err
	}
	if err := hostdir.CheckPrivateDir(hostdir.WakeDir(home)); err != nil {
		return StopsBlocked{}, err
	}
	data, err := readPrivateFile(path, maxStopsBlocked)
	if err != nil {
		return StopsBlocked{}, fmt.Errorf("the stops block %s: %w", path, err)
	}
	var b StopsBlocked
	if err := json.Unmarshal(data, &b); err != nil {
		return StopsBlocked{}, fmt.Errorf("the stops block %s doesn't parse", path)
	}
	if b.Schema != StopsBlockedSchema {
		return StopsBlocked{}, fmt.Errorf("the stops block %s has schema %q, want %q", path, b.Schema, StopsBlockedSchema)
	}
	return b, nil
}

// StopsAllowed reports whether the pass may stop a live idle session under
// sw: sw's terms allow it, and no block stands for sw's on_at. A block that
// can't be read stands, so it allows nothing, and so does one with no on_at,
// written when the switch couldn't be read at the stop: only niwa wake on,
// which removes the block, lets stops go on after either. One naming another
// on_at was released by a later niwa wake on. It returns the block that
// stands, when one does.
func StopsAllowed(home string, sw Switch) (bool, *StopsBlocked) {
	if !sw.StopsIdle() {
		return false, nil
	}
	b, err := ReadStopsBlock(home)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return true, nil
	case err != nil:
		return false, &StopsBlocked{Reason: "unreadable"}
	case b.SwitchOnAt.IsZero():
		return false, &b
	case !b.SwitchOnAt.Equal(sw.OnAt.UTC()):
		return true, nil
	}
	return false, &b
}
