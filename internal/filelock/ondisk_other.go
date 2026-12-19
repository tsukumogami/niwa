//go:build !darwin

package filelock

// caseOnDisk returns p unchanged: outside macOS niwa takes two paths that
// differ in case for two paths.
func caseOnDisk(p string) (string, error) { return p, nil }
