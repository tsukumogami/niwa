// Package launchreg makes and writes what niwa keeps about a worker session it
// starts, or composes the start of: the dispatch id, the caller key, the
// pending marker, and the authority record, lineage entry, launch record and
// session mapping. niwa dispatch, niwa resume and niwa watch share it, and the
// library registers a session a program holds with it.
//
// It never imports internal/removalpass, which reads what it writes.
package launchreg
