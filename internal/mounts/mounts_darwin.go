package mounts

import (
	"errors"

	"golang.org/x/sys/unix"
)

// mountOf returns the mount point of the filesystem dir is on.
var mountOf = func(dir string) (string, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return "", err
	}
	return unix.ByteSliceToString(st.Mntonname[:]), nil
}

func systemList() ([]string, error) {
	return listWith(unix.Getfsstat)
}

// listWith reads the mounts through getfsstat, which fills the buffer it is
// given and doesn't say when more would have followed. So only an answer that
// leaves room is the whole list.
func listWith(getfsstat func([]unix.Statfs_t, int) (int, error)) ([]string, error) {
	count, err := getfsstat(nil, unix.MNT_NOWAIT)
	if err != nil {
		return nil, err
	}
	for range 5 {
		buf := make([]unix.Statfs_t, count+8)
		// MNT_NOWAIT, so a network mount whose server is gone doesn't block.
		n, err := getfsstat(buf, unix.MNT_NOWAIT)
		if err != nil {
			return nil, err
		}
		if n < len(buf) {
			points := make([]string, n)
			for i := range points {
				points[i] = unix.ByteSliceToString(buf[i].Mntonname[:])
			}
			return points, nil
		}
		count = 2 * n
	}
	return nil, errors.New("the list of mounts kept growing while it was read")
}
