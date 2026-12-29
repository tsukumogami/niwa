package removal

import (
	"path/filepath"
	"strconv"
	"strings"
)

// readProcWordsOS reads the first n words from /proc/<pid>/cmdline and
// the program from the exe link, read and never followed. A link that can't be
// read leaves the program out, so the label takes the first word instead.
func readProcWordsOS(pid, n int) (exe string, argv []string, err error) {
	if pid <= 0 {
		return "", nil, ErrNoProcess
	}
	dir := filepath.Join("/proc", strconv.Itoa(pid))
	cmdline, err := procReadFile(filepath.Join(dir, "cmdline"))
	if err != nil {
		return "", nil, err
	}
	// The kernel adds this to the path of a program file that is gone.
	if target, err := procReadlink(filepath.Join(dir, "exe")); err == nil {
		exe = strings.TrimSuffix(target, " (deleted)")
	}
	return exe, parseCmdlineWords(cmdline, n), nil
}
