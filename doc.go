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
// error. It never ends the process either, with one known exception: a
// configuration file nested too deeply for niwa's TOML parser ends it, and the
// program can't recover from that
// (https://github.com/tsukumogami/niwa/issues/1790). A warning a command would
// print to standard error comes back in the result.
//
// The exported types are structs niwa fills and a caller reads. A later
// release may add a field to any of them, so don't compare results with ==
// and don't build one with an unkeyed literal.
//
// docs/guides/library.md in niwa's repository says what the library promises
// and how that is checked.
package niwa
