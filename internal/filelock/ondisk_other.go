//go:build !darwin

package filelock

// caseOnDisk returns p unchanged: outside macOS, niwa treats paths that differ
// in letter case as different paths.
func caseOnDisk(p string) (string, error) { return p, nil }
