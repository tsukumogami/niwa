//go:build !linux

package cli

// openDraftBeneath opens rel beneath dirfd with no link followed at any
// component, one component at a time.
func openDraftBeneath(dirfd int, rel string) (int, error) {
	return openDraftWalk(dirfd, rel)
}
