//go:build windows

package livegate

import "os"

// ownedByMe can't read an owner on Windows, where the live gates never run,
// so the sweep there removes nothing.
func ownedByMe(os.FileInfo) bool { return false }
