package cli

import (
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"slices"

	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// readDispatchRecords is the one read of the records a dispatch makes. A
// variable so tests can count the reads and change what is there after one.
var readDispatchRecords = workspace.ReadStoredSessions

// dispatchRecords is the workspace's session records for one dispatch. They
// are read once, at the first need, and every later step looks them up here,
// so everything the dispatch decides, and the text the new session starts
// with, goes by one and the same answer. Only warnUnlinkedWorker, after the
// launch, reads them again: it needs the new session's own record. The
// clean-up steps have reads of their own, which decide nothing about the
// caller.
//
// When what a step looks for isn't found and something couldn't be read, niwa
// can't tell whether it is there. A detected agent session's dispatch then
// ends, before anything is created, with an error that names the file. A
// person's dispatch goes on as if nothing was found, with one warning that
// names it. A record that couldn't be read never matters once the one looked
// for is found.
type dispatchRecords struct {
	root string
	// person says the dispatch is the person's act (attribution.IsPerson).
	person bool
	warn   io.Writer
	// hint ends every error, "" for none.
	hint string

	loaded bool
	stored []workspace.StoredSession
	err    error
	warned bool
}

// readOnce reads the records on its first call and gives the same answer after.
func (r *dispatchRecords) readOnce() ([]workspace.StoredSession, error) {
	if !r.loaded {
		r.loaded = true
		r.stored, r.err = readDispatchRecords(r.root)
	}
	return r.stored, r.err
}

// list is every record that could be read. Like lookup, it says nothing to the
// user about records that couldn't be read at all, so a step before the launch
// whose use of either may be the first read needs a storeUnread after it.
func (r *dispatchRecords) list() ([]workspace.SessionMapping, error) {
	stored, err := r.readOnce()
	var mappings []workspace.SessionMapping
	for _, s := range stored {
		if s.Unread == nil {
			mappings = append(mappings, s.Mapping)
		}
	}
	return mappings, err
}

// unread is why each record that couldn't be read wasn't, once list has read
// them.
func (r *dispatchRecords) unread() []error {
	var unread []error
	for _, s := range r.stored {
		if s.Unread != nil {
			unread = append(unread, s.Unread)
		}
	}
	return unread
}

// cantTell ends an agent session's dispatch over fact, with what to do about
// it, or warns a person of it, once per dispatch.
func (r *dispatchRecords) cantTell(fact, remedy string) error {
	if !r.person {
		return refuse("%s; nothing was created or launched. %s%s", fact, remedy, r.hint)
	}
	if !r.warned {
		r.warned = true
		fmt.Fprintf(r.warn, "niwa dispatch: warning: %s; the dispatch goes on without it\n", fact)
	}
	return nil
}

// storeUnread is cantTell for records that couldn't be read at all, and nil
// when they could or nothing has read them.
func (r *dispatchRecords) storeUnread() error {
	if r.err == nil {
		return nil
	}
	return r.cantTell(fmt.Sprintf("niwa can't read the session records in %s: %v", workspace.SessionsDir(r.root), r.err),
		"Run the dispatch again once they can be read")
}

// notFound is what a search that found nothing comes to: nil when everything
// was read, else cantTell. missing says what no readable record does, and may
// what the unread one may still do.
func (r *dispatchRecords) notFound(missing, may string) error {
	if r.err != nil {
		return r.storeUnread()
	}
	for _, s := range r.stored {
		if s.Unread != nil {
			return r.cantTell(fmt.Sprintf("no session record niwa can read %s, and %s can't be read: %v; it may %s", missing, r.path(s), s.Unread.Err, may),
				"Run the dispatch again in a minute; if the file still can't be read, a person has to repair it")
		}
	}
	return nil
}

func (r *dispatchRecords) path(s workspace.StoredSession) string {
	return filepath.Join(workspace.SessionsDir(r.root), s.File)
}

// record is the session's own record.
func (r *dispatchRecords) record(sessionID string) (workspace.SessionMapping, bool, error) {
	if !workspace.ValidSessionID(sessionID) {
		return workspace.SessionMapping{}, false, nil
	}
	stored, err := r.readOnce()
	if err != nil {
		return workspace.SessionMapping{}, false, r.storeUnread()
	}
	for _, s := range stored {
		switch {
		case s.File != sessionID+".json":
		case s.Unread != nil:
			return workspace.SessionMapping{}, false, r.cantTell(fmt.Sprintf("the session record %s can't be read: %v", r.path(s), s.Unread.Err),
				"Run the dispatch again in a minute; if the file still can't be read, a person has to repair it")
		default:
			return s.Mapping, true, nil
		}
	}
	return workspace.SessionMapping{}, false, nil
}

// lookup is the session's own record for authcheck.GrantResolver,
// authcheck.BindReader and removalpass.CallerRunningID, which have their own
// answer for one they can't read, so this ends no dispatch and warns of
// nothing. See list for the storeUnread it may need after it.
func (r *dispatchRecords) lookup(sessionID string) (workspace.SessionMapping, error) {
	stored, err := r.readOnce()
	if err != nil {
		// Not wrapped: a missing folder isn't a missing record.
		return workspace.SessionMapping{}, fmt.Errorf("reading the session records: %v", err)
	}
	for _, s := range stored {
		if s.File != sessionID+".json" {
			continue
		}
		if s.Unread != nil {
			return workspace.SessionMapping{}, fmt.Errorf("reading %s: %v", r.path(s), s.Unread.Err)
		}
		return s.Mapping, nil
	}
	return workspace.SessionMapping{}, fmt.Errorf("session %s has no record: %w", sessionID, fs.ErrNotExist)
}

// keySession is callerplace.KeySession on these records.
func (r *dispatchRecords) keySession(key string) (id, reason string, err error) {
	id, reason = callerplace.KeySessionIn(r.list, key)
	hash := callerplace.KeyHash(key)
	if id != "" || hash == "" {
		return id, reason, nil
	}
	if slices.ContainsFunc(r.stored, func(s workspace.StoredSession) bool {
		return s.Mapping.Origin == workspace.MappingOriginDispatch && s.Mapping.CallerKeySHA256 == hash
	}) {
		// More than one matches, which the unread ones can't change.
		return "", reason, nil
	}
	return "", reason, r.notFound("matches the caller key", "be the calling session's")
}

// naming is a dispatch-written record whose instance is instance, symlinks
// resolved.
func (r *dispatchRecords) naming(instance string) (workspace.SessionMapping, bool, error) {
	mappings, _ := r.list()
	if m, ok := dispatchMappingNaming(mappings, instance); ok {
		return m, true, nil
	}
	return workspace.SessionMapping{}, false, r.notFound("names the instance "+instance, "name this instance")
}

// newest is the session id of the newest record naming instance, "" for none.
func (r *dispatchRecords) newest(instance string) (string, error) {
	mappings, _ := r.list()
	if id := newestMappedSession(mappings, instance); id != "" {
		return id, nil
	}
	return "", r.notFound("names the instance "+instance, "name this instance")
}

// dispatchMappingNaming finds a dispatch-written session mapping whose
// instance is instance, symlinks resolved.
func dispatchMappingNaming(mappings []workspace.SessionMapping, instance string) (workspace.SessionMapping, bool) {
	for _, m := range mappings {
		if m.Origin == workspace.MappingOriginDispatch && removalpass.MappingNamesInstance(m, instance) {
			return m, true
		}
	}
	return workspace.SessionMapping{}, false
}

// callerRecords is where atRootIn looks a caller up. Its errors end the
// command.
type callerRecords interface {
	keySession(key string) (id, reason string, err error)
	record(sessionID string) (workspace.SessionMapping, bool, error)
}

// rootRecords looks a caller up in the workspace at its path, reading it each
// time. A record that can't be read is one that isn't there.
type rootRecords string

func (r rootRecords) keySession(key string) (id, reason string, err error) {
	id, reason = callerplace.KeySession(string(r), key)
	return id, reason, nil
}

func (r rootRecords) record(sessionID string) (workspace.SessionMapping, bool, error) {
	m, err := workspace.ReadSessionMapping(string(r), sessionID)
	return m, err == nil, nil
}
