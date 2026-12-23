// Package niwa answers, for a program that hosts agent sessions, what niwa's
// read commands answer, without running a niwa binary.
//
// It reads what the commands read: niwa's registry and records under the
// account's home directory, and the environment variables the commands read.
// It writes nothing to the calling program's standard output or standard
// error and never ends the process. A warning a command would print to
// standard error comes back in the result.
//
// The exported types are structs niwa fills and a caller reads. A later
// release may add a field to any of them, so don't compare results with ==
// and don't build one with an unkeyed literal.
//
// docs/guides/library.md in niwa's repository says what the library promises
// and how that is checked.
package niwa
