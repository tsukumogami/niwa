package removalpass

import (
	"strings"

	"github.com/tsukumogami/niwa/internal/paste"
)

// NoCommandNote is what a line says in place of a command one of whose
// words, from a record or a directory name, can't be pasted as it is.
const NoCommandNote = "no command is printed, because its name doesn't show as it is in a terminal"

// DestroyPasteCommand is `niwa destroy [flags] <name>` for the instance
// directory name, or false when the name can't be pasted as it is. A name
// starting with a dash, which destroy would read as one of its flags, gets
// -- before it. flags are niwa's own fixed words.
func DestroyPasteCommand(name string, flags ...string) (string, bool) {
	return InstancePasteCommand("niwa destroy", name, flags...)
}

// InstancePasteCommand is DestroyPasteCommand for command, any niwa command
// that takes an instance's directory name.
func InstancePasteCommand(command, name string, flags ...string) (string, bool) {
	q, ok := paste.Word(name)
	if !ok {
		return "", false
	}
	words := append([]string{command}, flags...)
	if strings.HasPrefix(name, "-") {
		words = append(words, "--")
	}
	return strings.Join(append(words, q), " "), true
}

// DestroyWay is how a refusal ends that sends a person to `niwa destroy`:
// the command, or, when the name can't be pasted as it is, the subcommand
// and a note that no command is printed.
func DestroyWay(name string) string {
	if cmd, ok := DestroyPasteCommand(name); ok {
		return cmd
	}
	return "niwa destroy, naming the instance; " + NoCommandNote
}
