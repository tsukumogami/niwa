package launchplan

import (
	"fmt"
	"io"
	"os"
	"syscall"
)

// notRegularError is ReadRegularFile's error for something other than a
// regular file.
type notRegularError struct{ Path string }

func (e notRegularError) Error() string { return e.Path + " is not a regular file" }

// tooLargeError is ReadRegularFile's error for a file over its limit.
type tooLargeError struct {
	Path  string
	Limit int64
}

func (e tooLargeError) Error() string {
	return fmt.Sprintf("%s is larger than %d bytes", e.Path, e.Limit)
}

// ReadRegularFile reads the regular file at path, at most limit bytes.
// It opens without blocking and checks the open handle, so a FIFO put in its
// place can't hang the pass. A file that doesn't exist wraps os.ErrNotExist.
// One that isn't regular is a notRegularError and one over the limit a
// tooLargeError, for a caller here that tells them apart. A socket can't be
// opened, so it gives the open's error.
func ReadRegularFile(path string, limit int64) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, notRegularError{Path: path}
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, tooLargeError{Path: path, Limit: limit}
	}
	return data, nil
}
