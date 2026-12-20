package removal

// maxCommandWord bounds each word of a label, in characters.
const maxCommandWord = 60

// ProcessCommand names the program the process pid runs and its first
// argument, for a refusal that tells a person which process to end.
func ProcessCommand(pid int) string {
	exe, argv, err := readProcCommand(pid)
	if err != nil {
		return ""
	}
	return commandLabel(exe, argv)
}

// readProcCommand reads the executable path and the first two words of the
// command line of the process pid.
var readProcCommand = func(int) (exe string, argv []string, err error) { return "", nil, nil }

// parseProcArgs2Command reads the executable path and the first two words of
// the command line out of a KERN_PROCARGS2 buffer.
func parseProcArgs2Command([]byte) (exe string, argv []string, err error) { return "", nil, nil }

// parseCmdline reads the first two words out of a /proc/<pid>/cmdline file.
func parseCmdline([]byte) []string { return nil }

// commandLabel is the label ProcessCommand gives.
func commandLabel(string, []string) string { return "" }
