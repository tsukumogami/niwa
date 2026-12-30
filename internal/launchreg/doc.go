// Package launchreg makes and writes what niwa keeps about a worker session it
// starts: the dispatch id, the caller key, the pending marker, and the
// authority record, lineage entry, launch record and session mapping. niwa
// dispatch writes them through it, and niwa resume and niwa watch use the parts
// they share with it. It also registers the session of a program that hosts
// Claude Code, keeps the record of that program's hold and ends it, and writes the
// records of that session's launch (Compose), or takes them back when a write fails.
// The marks that niwa's start hooks leave for ConfirmHooks are its own too: it
// writes, reads and removes them.
//
// It never imports internal/removalpass, which reads what it writes.
package launchreg
