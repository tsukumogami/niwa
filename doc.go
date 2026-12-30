// Package niwa answers, for a program that hosts agent sessions, what niwa's
// read commands answer, takes the lock niwa's commands take on an instance and
// says who niwa would take the program's caller for, without running a niwa
// binary. PrepareInstance creates an instance for a session the program will
// start, RegisterSession ties the session to it and keeps niwa from removing it,
// ComposeLaunch says how to start it, ConfirmHooks whether niwa's hooks ran in
// it, and EndHold lets the instance go.
//
// It reads what the commands read: niwa's registry and records under the
// account's home directory, and the environment variables the commands read.
// A removal verdict runs the programs niwa reap --verdict-only runs, and a lock
// is a file niwa keeps under the home directory. PrepareInstance runs the
// programs a create runs, git, claude and a repository's setup scripts among
// them, and writes what a create writes. RegisterSession, ComposeLaunch and
// EndHold write niwa's records in the workspace, and EndHold runs the programs
// that list the person's processes.
//
// The package writes nothing to the calling program's standard output or
// standard error, and never ends the process itself, though reading a
// configuration file within niwa's limits can take up to about 2 GiB of memory.
// The error for one that is too large or nested too deeply for niwa to read
// names the file. A warning a command would print to standard error comes back
// in the result.
//
// The exported types are structs niwa fills and a caller reads. A later
// release may add a field to any of them, so don't compare results with ==
// and don't build one with an unkeyed literal.
//
// docs/guides/library.md in niwa's repository says what the library promises
// and how that is checked.
package niwa
