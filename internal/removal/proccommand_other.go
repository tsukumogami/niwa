//go:build !linux && !darwin

package removal

// readProcWordsOS has no reader to call here.
func readProcWordsOS(int, int) (exe string, argv []string, err error) {
	return "", nil, errNoSessionReader
}
