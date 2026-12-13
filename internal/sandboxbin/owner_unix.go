//go:build !windows

package sandboxbin

import (
	"os"
	"syscall"
)

// Owner reads the owning uid from the platform's stat record.
func Owner(fi os.FileInfo) (uint32, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return st.Uid, true
}
