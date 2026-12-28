// Package authcheck assembles the answer niwa authority check gives for one
// session in one instance, from niwa's stores. The binding rules are
// internal/authority's; this package does their reads and resolves what a
// dispatch holds now.
//
// The command, the gate, the observer, dispatch's caps and the library's
// SessionAuthority all call it, so they read the same answer. It prints
// nothing and ends nothing: each caller words its own refusal and gives its own
// exit status. It writes nothing either, unless a caller has it find the config
// with config.Discover, which puts back a config dir an interrupted refresh left
// aside and prints a line that says so. The commands do; the library doesn't.
package authcheck
