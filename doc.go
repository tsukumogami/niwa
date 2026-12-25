// Package niwa does, for a program that hosts agent sessions, what some of
// niwa's commands do, without running a niwa binary.
//
// ListSessions, RemovalVerdict, SessionAuthority, ReadLaunchRecords and
// CallerStanding answer what niwa's read commands answer. LockInstance takes the
// lock niwa's commands take on an instance.
//
// PrepareInstance, RegisterSession and ComposeLaunch, called in that order,
// create an instance, tie the program's session to it and say how to start
// that session. The three are a trial for throwaway sessions, with the limits
// docs/guides/library.md lists.
//
// The calls use what the commands use: niwa's registry and records under the
// account's home directory, and the environment variables the commands read.
// A removal verdict runs the programs niwa reap --verdict-only runs, and a lock
// is a file niwa keeps under the home directory.
//
// They print nothing on the calling program's standard output or standard
// error. They never end the process either, with one known exception: a
// configuration file nested too deeply for niwa's TOML parser ends it, and the
// program can't recover from that
// (https://github.com/tsukumogami/niwa/issues/1790). A warning a command would
// print to standard error comes back in the result.
//
// A later release may add a field to any exported struct, so don't compare
// results with == and don't build one with an unkeyed literal.
//
// docs/guides/library.md in niwa's repository says what the library promises
// and how that is checked.
package niwa
