//go:build !linux && !darwin

package removal

import (
	"errors"
	"time"
)

var errNoSessionReader = errors.New("no process reader on this platform")

// processStart has no reader to call here.
func processStart(int) (time.Time, error) { return time.Time{}, errNoSessionReader }

// readProcessIdentity has no reader to call here, so no process is ever
// attributed to a session.
func readProcessIdentity(int) (processIdentity, error) {
	return processIdentity{}, errNoSessionReader
}
