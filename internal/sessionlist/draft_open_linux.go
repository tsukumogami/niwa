//go:build linux

package sessionlist

import (
	"errors"

	"golang.org/x/sys/unix"
)

// openDraftBeneath opens rel beneath dirfd with openat2, which refuses a path
// that leaves dirfd (RESOLVE_BENEATH) or crosses a link at any component
// (RESOLVE_NO_SYMLINKS). A kernel without openat2, or a filter that refuses
// it, falls back to the per-component walk, which gives the same answer.
func openDraftBeneath(dirfd int, rel string) (int, error) {
	fd, err := unix.Openat2(dirfd, rel, &unix.OpenHow{
		Flags:   unix.O_RDONLY | unix.O_NONBLOCK | unix.O_CLOEXEC | unix.O_NOFOLLOW,
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS,
	})
	if errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EPERM) {
		return OpenDraftWalk(dirfd, rel)
	}
	return fd, err
}
