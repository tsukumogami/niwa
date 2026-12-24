// Package authcheck assembles the answer niwa authority check gives for one
// session in one instance, from niwa's stores. The binding rules are
// internal/authority's; this package does their reads and resolves what a
// dispatch holds now.
//
// The command, the gate, the observer, dispatch's caps and the library's
// SessionAuthority all call it, so they read the same answer. It writes
// nothing, prints nothing and ends nothing: each caller words its own refusal
// and gives its own exit status.
package authcheck
