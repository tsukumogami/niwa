// Package niwa does, for a program that hosts agent sessions, what some of
// niwa's commands do, without running a niwa binary.
//
// ListSessions, RemovalVerdict, SessionAuthority, ReadLaunchRecords and
// CallerStanding answer what niwa's read commands answer. LockInstance takes the
// lock niwa's commands take on an instance.
//
// PrepareInstance, RegisterSession and ComposeLaunch, called in that order,
// create an instance, tie the program's session to it and say how to start
// that session. ConfirmHooks says whether niwa's hooks ran in the process the
// program started, ComposeResume how to start the session again, and EndHold
// lets its instance go. The six are a trial for throwaway sessions, with the
// limits docs/guides/library.md lists.
//
// The calls use what the commands use: niwa's registry and records under the
// account's home directory, and the environment variables the commands read.
// A removal verdict runs the programs niwa reap --verdict-only runs, and a lock
// is a file niwa keeps under the home directory.
//
// They print nothing on the calling program's standard output or standard
// error, and never end the process themselves, though reading a configuration
// file within niwa's limits can take up to about 2 GiB of memory. The error for
// one that is too large or nested too deeply for niwa to read names the file. A
// warning a command would print to standard error comes back in the result.
//
// A later release may add a field to any exported struct, so don't compare
// results with == and don't build one with an unkeyed literal.
//
// docs/guides/library.md in niwa's repository says what the library promises
// and how that is checked.
package niwa
