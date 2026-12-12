//go:build !niwa_functional

package testhook

// AncestryStopPID returns 0: a release build walks a dispatch's process
// ancestors all the way up.
func AncestryStopPID() int { return 0 }
