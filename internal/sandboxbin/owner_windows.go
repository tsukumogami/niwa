//go:build windows

package sandboxbin

import "os"

// Owner never knows the owner on Windows, where no AppArmor profile applies,
// so Attachment keeps the exact path there.
func Owner(os.FileInfo) (uint32, bool) {
	return 0, false
}
