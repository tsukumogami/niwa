// Package niwa does, for a program that hosts Claude Code sessions, what some
// of niwa's commands do, without running a niwa binary.
//
// ListSessions answers what niwa sessions answers, and writes nothing.
// PrepareInstance, RegisterSession and ComposeLaunch, called in that order,
// create an instance, tie the program's session to it and say how to start
// that session. The three are a trial for throwaway sessions, with the limits
// docs/guides/library.md lists.
//
// The calls use what the commands use: niwa's registry and records under the
// account's home directory, and the environment variables the commands read.
// They print nothing on the calling program's standard output or standard
// error and never end the process. A warning a command would print to
// standard error comes back in the result.
//
// A later release may add a field to any exported struct, so don't compare
// results with == and don't build one with an unkeyed literal.
//
// docs/guides/library.md in niwa's repository says what the library promises
// and how that is checked.
package niwa
