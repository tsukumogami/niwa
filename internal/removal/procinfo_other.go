//go:build !linux && !darwin

package removal

import (
	"context"
	"errors"
)

// ReadProcess has no reader to call here, so no process can be read.
func (e *Env) ReadProcess(context.Context, int) (ProcessInfo, error) {
	return ProcessInfo{}, errors.New("no process reader on this platform")
}
