// Package launchreg makes and writes what niwa keeps about a worker session it
// starts: the dispatch id, the caller key, the pending marker, and the
// authority record, lineage entry, launch record and session mapping. niwa
// dispatch writes them through it, and niwa resume and niwa watch use the parts
// they share with it. It also registers the session of a program that hosts
// Claude Code, keeps the record of that program's hold and ends it.
//
// It never imports internal/removalpass, which reads what it writes.
package launchreg
