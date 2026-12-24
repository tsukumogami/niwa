// Package niwa answers, for a program that hosts agent sessions, what niwa's
// read commands answer, takes the lock niwa's commands take on an instance and
// says who niwa would take the program's caller for, without running a niwa
// binary.
//
// It reads what the commands read: niwa's registry and records under the
// account's home directory, and the environment variables the commands read.
// A removal verdict runs the programs niwa reap --verdict-only runs, and a lock
// is a file niwa keeps under the home directory.
//
// It writes nothing to the calling program's standard output or standard
// error, and never ends the process. A configuration file that is too large or
// nested too deeply for niwa to read gives an error that names it. A warning a
// command would print to standard error comes back in the result.
//
// The exported types are structs niwa fills and a caller reads. A later
// release may add a field to any of them, so don't compare results with ==
// and don't build one with an unkeyed literal.
//
// docs/guides/library.md in niwa's repository says what the library promises
// and how that is checked.
package niwa
