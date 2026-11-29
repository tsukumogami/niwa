// Package diskspace reads free disk space. It's the one reader the mirror's
// pre-seed check and the launch admission check share, so there is one place
// that knows how to ask the operating system and one seam for tests.
package diskspace

import "golang.org/x/sys/unix"

// Free reports the bytes an unprivileged user can still write on the file
// system holding dir: the figure `df -k` prints as Available, in bytes. It's a
// variable so tests can report any figure without filling a disk.
var Free = func(dir string) (uint64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return 0, err
	}
	// Bsize is uint32 on macOS and int64 on Linux; both convert.
	return uint64(st.Bavail) * uint64(st.Bsize), nil
}
