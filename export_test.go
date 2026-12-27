package niwa

import "io/fs"

var realOwner = ownerOf

// StubOwner has the files at paths, and no other, belong to uid until restore
// is called.
func StubOwner(uid int, paths ...string) (restore func()) {
	ownerOf = func(path string, info fs.FileInfo) (int, bool) {
		for _, p := range paths {
			if p == path {
				return uid, true
			}
		}
		return realOwner(path, info)
	}
	return func() { ownerOf = realOwner }
}
