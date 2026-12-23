//go:build !linux

package sessionlist

// openDraftBeneath opens rel beneath dirfd with no link followed at any
// component, one component at a time.
func openDraftBeneath(dirfd int, rel string) (int, error) {
	return OpenDraftWalk(dirfd, rel)
}
