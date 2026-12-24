package removalpass

import (
	"errors"
	"os"
)

// ErrText is the reason of an error without its operation and path prefix.
func ErrText(err error) string {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}
