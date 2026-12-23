//go:build !linux && !darwin

package removal

// readProcCommandOS has no reader to call here.
func readProcCommandOS(int) (exe string, argv []string, err error) {
	return "", nil, errNoSessionReader
}
