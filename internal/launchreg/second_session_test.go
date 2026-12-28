package launchreg

import (
	"errors"
	"fmt"
	"io/fs"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/workspace"
)

var errOther = errors.New("another session's")

// change raises the level in the authority record of r's dispatch for the
// session id, the way niwa authority change does: the check comes under the
// record's lock, before the write.
func change(r Registering, id string) error {
	return workspace.RewriteAuthorityRecord(r.Root, r.Instance, r.DispatchID, func(rec *authority.Record) error {
		if owner, _, err := workspace.AuthorityRecordSession(r.Root, r.DispatchID); err != nil {
			return err
		} else if owner != "" && owner != id {
			return errOther
		}
		rec.Level, rec.LevelCeiling = authority.Autonomous, authority.Autonomous
		return nil
	})
}

// eachRegisterWrite puts step around each write of Register, counted from 1.
func eachRegisterWrite(t *testing.T, step func(n int, write func() error) error) {
	t.Helper()
	create, mapping, replace := createRecord, writeMapping, replaceRecord
	t.Cleanup(func() { createRecord, writeMapping, replaceRecord = create, mapping, replace })
	n := 0
	next := func(write func() error) error { n++; return step(n, write) }
	createRecord = func(root string, h HolderRecord) error { return next(func() error { return create(root, h) }) }
	replaceRecord = func(root string, h HolderRecord) error { return next(func() error { return replace(root, h) }) }
	writeMapping = func(root string, m workspace.SessionMapping, key string, now time.Time) error {
		return next(func() error { return mapping(root, m, key, now) })
	}
}

// killedAt runs call and has the process die at write n, after it when did.
func killedAt(t *testing.T, n int, did bool, each func(*testing.T, func(int, func() error) error), call func() error) {
	t.Helper()
	killed := false
	each(t, func(i int, write func() error) error {
		if i != n || killed {
			return write()
		}
		killed = true
		if did {
			must(t, write())
		}
		panic("killed")
	})
	defer func() {
		if recover(); !killed {
			t.Fatalf("the call never got to write %d", n)
		}
	}()
	_ = call()
}

// names reports whether a record of r's dispatch names the session id: its
// mapping, the lineage entry or the launch record.
func names(t *testing.T, r Registering, id string) (mapping, entry, launch bool) {
	t.Helper()
	m, err := workspace.ReadSessionMapping(r.Root, id)
	mapping = err == nil && m.DispatchID == r.DispatchID
	e, _, err := workspace.ReadLineageEntry(r.Root, r.DispatchID)
	must(t, err)
	l, err := workspace.ReadLaunchRecordStrict(r.Root, r.DispatchID)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return mapping, e.Parsed.Entry.SessionID == id, l.SessionID == id
}

// Wherever a second session's registration or launch stops, a change for the
// first one is made while the record that decides names it, and refused from the
// write on that has it name the second. No record names the second before its
// holder record is there, and the second never gets what the change gave.
func TestSecondSession_AChangeForTheFirstAtEachStop(t *testing.T) {
	type stop struct {
		call string
		n    int
	}
	stops := []stop{{"register", 1}, {"register", 2}, {"register", 3}, {"compose", 1}, {"compose", 2}, {"compose", 3}, {"compose", 4}, {"compose", 5}}
	for _, noLaunch := range []bool{false, true} { // the first session's compose was itself cut short
		for _, s := range stops {
			for _, did := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s, write %d, made %v, first without a launch record %v", s.call, s.n, did, noLaunch), func(t *testing.T) {
					r := registered(t)
					must(t, Compose(t.Context(), r.composing()))
					must(t, EndHold(t.Context(), r.ending(t)))
					if noLaunch {
						must(t, workspace.RemoveLaunchRecord(r.Root, r.DispatchID))
					}
					second := r
					second.SessionID = secondSession
					register := func() error { return Register(t.Context(), second) }
					compose := func() error { return Compose(t.Context(), second.composing()) }
					if s.call == "register" {
						killedAt(t, s.n, did, eachRegisterWrite, register)
					} else {
						must(t, register())
						killedAt(t, s.n, did, eachWrite, compose)
					}

					mapping, entry, launch := names(t, r, secondSession)
					_, err := ReadHolder(r.Root, secondSession)
					if (mapping || entry || launch) && err != nil {
						t.Errorf("a record names the second session without its holder record: %v", err)
					}
					want := error(nil)
					if launch || noLaunch && entry {
						want = errOther
					}
					before := tree(t, r.Root)
					if err := change(r, holderSession); !errors.Is(err, want) || (err == nil) != (want == nil) {
						t.Errorf("the change gives %v, want %v", err, want)
					}
					if want != nil {
						wantTree(t, r.Root, before)
					}
					must(t, register())
					must(t, compose())
					wantLevel(t, r, authority.Strict)
				})
			}
		}
	}
}
