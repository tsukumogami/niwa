package enginebase

import (
	"os"
	"slices"
	"strings"
)

// ResponseFileEnv names the file the shell wrapper has a niwa command write
// its landing directory to. The command unsets it as it starts, so nothing it
// runs has it. A program that uses the library may have it set, and an engine
// may not change the process's environment, so an engine builds what a child
// gets from ChildEnviron and LookupChildEnv.
const ResponseFileEnv = "NIWA_RESPONSE_FILE"

// ChildEnviron is os.Environ without what no child of niwa's gets.
func ChildEnviron() []string {
	return slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, ResponseFileEnv+"=") })
}

// LookupChildEnv is os.LookupEnv, with what no child of niwa's gets unset.
func LookupChildEnv(name string) (string, bool) {
	if name == ResponseFileEnv {
		return "", false
	}
	return os.LookupEnv(name)
}
