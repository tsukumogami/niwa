package launchreg

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	secondSession  = "22222222-2222-4222-8222-222222222222"
	secondDispatch = "00000000-0000-4000-8000-000000000002"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// reasonOf is the reason word err carries, "" for none.
func reasonOf(err error) string {
	var r interface{ RefusalReason() string }
	if errors.As(err, &r) {
		return r.RefusalReason()
	}
	return ""
}

func wantReason(t *testing.T, err error, reason string) {
	t.Helper()
	if got := reasonOf(err); got != reason || err == nil {
		t.Errorf("the reason is %q, want %q: %v", got, reason, err)
	}
}

// newRoot is a workspace root in the test's own folder. The home folder, where
// the locks are, is the test's too, and no process runs.
func newRoot(t *testing.T) string {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	home, root := filepath.Join(base, "home"), filepath.Join(base, "root")
	t.Setenv("HOME", home)
	must(t, os.MkdirAll(home, 0o700))
	must(t, os.MkdirAll(filepath.Join(root, ".niwa"), 0o755))
	must(t, os.WriteFile(filepath.Join(root, ".niwa", "workspace.toml"), []byte("[workspace]\nname = \"ws\"\n"), 0o644))
	processes(t)
	return root
}

// processes makes procs all that run.
func processes(t *testing.T, procs ...removal.Process) {
	t.Helper()
	prev := ListProcesses
	t.Cleanup(func() { ListProcesses = prev })
	ListProcesses = func(context.Context, string) *removal.Listing { return &removal.Listing{Procs: procs} }
}

// newRegistering prepares an instance and is a registration of holderSession in
// it.
func newRegistering(t *testing.T, root, name, dispatchID string) Registering {
	t.Helper()
	dir := filepath.Join(root, name)
	must(t, workspace.MarkProvisioning(dir, time.Now(), false))
	must(t, workspace.RestoreLifecycle(dir, workspace.LifecycleReady))
	must(t, WritePending(dir))
	key, err := NewCallerKey()
	must(t, err)
	return Registering{
		Root: root, Instance: dir, SessionID: holderSession, DispatchID: dispatchID, CallerKey: key,
		Agent: "claude", Program: "a.program", CopyID: "copy-1",
	}
}

func (r Registering) ending(t *testing.T) Ending {
	return Ending{Root: r.Root, Instance: r.Instance, SessionID: r.SessionID, Program: r.Program, CopyID: r.CopyID, ClaudeDir: t.TempDir()}
}

func readHold(t *testing.T, r Registering) HolderRecord {
	t.Helper()
	h, err := ReadHolder(r.Root, r.SessionID)
	must(t, err)
	return h
}

func TestRegister(t *testing.T) {
	r := newRegistering(t, newRoot(t), "ws+a", holderDispatch)
	before := time.Now()
	must(t, Register(t.Context(), r))
	h := readHold(t, r)
	if !h.Holds() || h.Instance != r.Instance || h.DispatchID != r.DispatchID || h.Program != r.Program || h.CopyID != r.CopyID {
		t.Errorf("the record is %+v", h)
	}
	if h.PreparedAt.Before(before.Add(-time.Second)) || h.RegisteredAt.Before(h.PreparedAt) {
		t.Errorf("it began at %v and finished at %v; the call began at %v", h.PreparedAt, h.RegisteredAt, before)
	}
	m, err := workspace.ReadSessionMapping(r.Root, r.SessionID)
	if err != nil || m.InstancePath != r.Instance || m.DispatchID != r.DispatchID {
		t.Errorf("the session's record is %+v, %v", m, err)
	}
	if _, pending := removal.ReadDispatchPending(r.Instance); pending {
		t.Error("the instance is still marked as waiting for a session")
	}

	// The same call again changes nothing.
	must(t, Register(t.Context(), r))
	if again := readHold(t, r); !again.PreparedAt.Equal(h.PreparedAt) || !again.RegisteredAt.Equal(*h.RegisteredAt) {
		t.Errorf("a second call wrote %+v over %+v", again, h)
	}
}

func TestRegister_Refusals(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(t *testing.T, r *Registering)
		reason string
	}{
		"a session id in capitals": {func(t *testing.T, r *Registering) {
			r.SessionID = strings.ToUpper("abcdefab-1111-4111-8111-111111111111")
		}, clidoc.ReasonSessionIDInvalid},
		"no program":          {func(t *testing.T, r *Registering) { r.Program = "" }, clidoc.ReasonRequestInvalid},
		"a copy with a slash": {func(t *testing.T, r *Registering) { r.CopyID = "a/b" }, clidoc.ReasonRequestInvalid},
		"no instance":         {func(t *testing.T, r *Registering) { must(t, os.RemoveAll(r.Instance)) }, clidoc.ReasonInstanceGone},
		"another instance at the path of a hold": {func(t *testing.T, r *Registering) {
			must(t, Register(t.Context(), *r))
			ownID(t, r.Instance, secondDispatch)
		}, clidoc.ReasonInstanceGone},
		"an instance being removed": {func(t *testing.T, r *Registering) {
			must(t, workspace.RestoreLifecycle(r.Instance, workspace.LifecycleRemoving))
		}, clidoc.ReasonInstanceRemoving},
		"another program's session": {func(t *testing.T, r *Registering) {
			must(t, Register(t.Context(), *r))
			r.Program = "another"
		}, clidoc.ReasonHeldByProgram},
		"another copy's session": {func(t *testing.T, r *Registering) {
			must(t, Register(t.Context(), *r))
			r.CopyID = "copy-2"
		}, clidoc.ReasonHeldByProgram},
		"a session held elsewhere": {func(t *testing.T, r *Registering) {
			must(t, Register(t.Context(), *r))
			*r = newRegistering(t, r.Root, "ws+b", secondDispatch)
		}, clidoc.ReasonHeldByProgram},
		"an instance that holds another session": {func(t *testing.T, r *Registering) {
			must(t, Register(t.Context(), *r))
			r.SessionID = secondSession
		}, clidoc.ReasonHeldByProgram},
		"a session niwa started": {func(t *testing.T, r *Registering) {
			must(t, workspace.WriteLaunchRecord(r.Root, workspace.LaunchRecord{
				DispatchID: secondDispatch, SessionID: r.SessionID, Agent: "claude", InstanceName: "ws+b", WrittenAt: time.Now(),
			}))
		}, clidoc.ReasonSessionInUse},
		"an instance whose other session's record can't be read": {func(t *testing.T, r *Registering) {
			must(t, Register(t.Context(), *r))
			putHolder(t, r.Root, "{", 0o600)
			r.SessionID = secondSession
		}, clidoc.ReasonHoldUnreadable},
		"a record that can't be read": {func(t *testing.T, r *Registering) { putHolder(t, r.Root, "{", 0o600) }, clidoc.ReasonHoldUnreadable},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRegistering(t, newRoot(t), "ws+a", holderDispatch)
			tc.change(t, &r)
			had, hadErr := ReadHolder(r.Root, holderSession)
			mapped, _ := workspace.ReadSessionMapping(r.Root, r.SessionID)
			wantReason(t, Register(t.Context(), r), tc.reason)
			if now, _ := workspace.ReadSessionMapping(r.Root, r.SessionID); now.DispatchID != mapped.DispatchID || now.InstancePath != mapped.InstancePath {
				t.Errorf("the session's record went from %+v to %+v", mapped, now)
			}
			has, hasErr := ReadHolder(r.Root, holderSession)
			if had.Holds() != has.Holds() || had.DispatchID != has.DispatchID || (hadErr == nil) != (hasErr == nil) {
				t.Errorf("the record went from %+v, %v to %+v, %v", had, hadErr, has, hasErr)
			}
		})
	}
}

// ownID gives the instance at dir an authority record with a dispatch id.
func ownID(t *testing.T, dir, dispatchID string) {
	t.Helper()
	rec := authority.RootRecord(authority.Policy{})
	rec.DispatchID = dispatchID
	must(t, workspace.WriteAuthorityRecord(dir, rec))
}

// A hold with another dispatch id than its instance's would keep nothing, so
// nothing of it is written. An instance with no id is held by its folder.
func TestRegister_GoesByTheInstancesOwnID(t *testing.T) {
	for own, refused := range map[string]bool{"": false, holderDispatch: false, secondDispatch: true} {
		for name, call := range map[string]func(Registering) error{
			"Register": func(r Registering) error { return Register(t.Context(), r) },
			"createHolder": func(r Registering) error {
				h := aHolder(r.Root)
				h.Instance = r.Instance
				return createHolder(r.Root, h)
			},
		} {
			t.Run(fmt.Sprintf("%s, the instance's id is %q", name, own), func(t *testing.T) {
				r := newRegistering(t, newRoot(t), "ws+a", holderDispatch)
				if own != "" {
					ownID(t, r.Instance, own)
				}
				err := call(r)
				if !refused {
					must(t, err)
					readHold(t, r)
					return
				}
				wantReason(t, err, clidoc.ReasonInstanceGone)
				if _, err := os.Lstat(holdersDir(r.Root)); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("the holders folder was made: %v", err)
				}
				if _, err := workspace.ReadSessionMapping(r.Root, r.SessionID); err == nil {
					t.Error("the session was recorded")
				}
			})
		}
	}
}

// An instance made anew at the path of a hold nobody ended has no id that tells
// them apart. A registration there never takes the old hold for its own: another
// session gets a hold beside it, which ending the old one leaves, and the same
// session gets a new one in its place.
func TestRegister_AtThePathOfAnOpenHold(t *testing.T) {
	for name, same := range map[string]bool{"another session": false, "the same session": true} {
		t.Run(name, func(t *testing.T) {
			processes(t)
			root := newRoot(t)
			old := newRegistering(t, root, "ws+a", holderDispatch)
			must(t, Register(t.Context(), old))
			must(t, os.RemoveAll(old.Instance))
			again := newRegistering(t, root, "ws+a", secondDispatch)
			if !same {
				again.SessionID = "22222222-2222-4222-8222-222222222222"
			}
			must(t, Register(t.Context(), again))
			holds := func(when string) {
				t.Helper()
				if h := readHold(t, again); !h.Holds() || h.DispatchID != secondDispatch {
					t.Errorf("%s, the new hold is %+v", when, h)
				}
			}
			holds("after registering")
			m, err := workspace.ReadSessionMapping(root, again.SessionID)
			must(t, err)
			if m.DispatchID != secondDispatch {
				t.Errorf("the session is recorded with launch %s", m.DispatchID)
			}
			if same {
				return
			}
			if h := readHold(t, old); !h.Holds() || h.DispatchID != holderDispatch {
				t.Errorf("the old hold is %+v", h)
			}
			must(t, EndAnyHold(t.Context(), root, old.Instance, old.SessionID, t.TempDir()))
			if readHold(t, old).Holds() {
				t.Error("the old hold stands")
			}
			holds("after the old one ended")
		})
	}
}

// An ended record goes back as it was, though another instance is at its path.
func TestRegister_ErrorPutsBackARecordWhoseInstanceIsAnother(t *testing.T) {
	root := newRoot(t)
	first := newRegistering(t, root, "ws+a", holderDispatch)
	must(t, Register(t.Context(), first))
	must(t, EndHold(t.Context(), first.ending(t)))
	had := readHold(t, first)
	ownID(t, first.Instance, "00000000-0000-4000-8000-000000000003")
	second := newRegistering(t, root, "ws+b", secondDispatch)
	failAt(t, 2, false)
	if err := Register(t.Context(), second); !errors.Is(err, errDisk) {
		t.Errorf("the error is %v", err)
	}
	has := readHold(t, first)
	if has.ReleasedAt == nil || !has.ReleasedAt.Equal(*had.ReleasedAt) || has.DispatchID != had.DispatchID || has.Instance != had.Instance {
		t.Errorf("the record went from %+v to %+v", had, has)
	}
}

// Neither lock is waited for: the instance's own, and the one of the instance
// the session was registered in before.
func TestRegister_TakenLocks(t *testing.T) {
	root := newRoot(t)
	first := newRegistering(t, root, "ws+a", holderDispatch)
	must(t, Register(t.Context(), first))
	must(t, EndHold(t.Context(), first.ending(t)))
	second := newRegistering(t, root, "ws+b", secondDispatch)
	for _, dir := range []string{first.Instance, second.Instance} {
		release, err := instancelock.Take(dir, "a test")
		must(t, err)
		if err := Register(t.Context(), second); err == nil || reasonOf(err) != "" {
			t.Errorf("with %s locked: %v", filepath.Base(dir), err)
		}
		release()
	}
	if h := readHold(t, first); h.Holds() || h.DispatchID != first.DispatchID {
		t.Errorf("the record is %+v", h)
	}
	must(t, Register(t.Context(), second))
	if h := readHold(t, second); !h.Holds() || h.Instance != second.Instance {
		t.Errorf("registered again in another instance: %+v", h)
	}
}

var errDisk = errors.New("the disk is full")

// failAt makes write n of a registration fail, counting from 1: the unfinished
// record, the mapping, the finished record. did says whether the write is made
// all the same. The writes after n are the taking back and work.
func failAt(t *testing.T, n int, did bool) {
	t.Helper()
	c, p, m := createRecord, replaceRecord, writeMapping
	t.Cleanup(func() { createRecord, replaceRecord, writeMapping = c, p, m })
	count := 0
	fail := func(write func() error) error {
		if count++; count != n {
			return write()
		}
		if did {
			must(t, write())
		}
		return errDisk
	}
	createRecord = func(root string, h HolderRecord) error { return fail(func() error { return c(root, h) }) }
	replaceRecord = func(root string, h HolderRecord) error { return fail(func() error { return p(root, h) }) }
	writeMapping = func(root string, s workspace.SessionMapping, key string, at time.Time) error {
		return fail(func() error { return m(root, s, key, at) })
	}
}

// An error at any write leaves no hold of that call, whether or not the write
// was made. When the finished record is there after all, the call succeeded.
func TestRegister_ErrorAtEachWrite(t *testing.T) {
	for n, what := range []string{"the unfinished record", "the session's record", "the finished record"} {
		for _, did := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, made %v", what, did), func(t *testing.T) {
				r := newRegistering(t, newRoot(t), "ws+a", holderDispatch)
				failAt(t, n+1, did)
				err := Register(t.Context(), r)
				if n == 2 && did {
					must(t, err)
					if !readHold(t, r).Holds() {
						t.Error("it succeeded with no hold")
					}
					return
				}
				if !errors.Is(err, errDisk) || reasonOf(err) != "" {
					t.Errorf("the error is %v", err)
				}
				if _, err := ReadHolder(r.Root, r.SessionID); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("a record is left: %v", err)
				}
				if _, err := workspace.ReadSessionMapping(r.Root, r.SessionID); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("the session's record is left: %v", err)
				}
				if _, pending := removal.ReadDispatchPending(r.Instance); !pending {
					t.Error("the instance isn't marked as waiting any more")
				}
				must(t, Register(t.Context(), r))
			})
		}
	}
}

// A call that fails leaves an earlier call's hold, here of an instance that is
// gone, as it was.
func TestRegister_ErrorKeepsTheEarlierHold(t *testing.T) {
	for n, did := range map[int]bool{1: false, 2: false, 3: false, -1: true, -2: true} {
		n = max(n, -n)
		t.Run(fmt.Sprintf("write %d, made %v", n, did), func(t *testing.T) {
			root := newRoot(t)
			first := newRegistering(t, root, "ws+a", holderDispatch)
			must(t, Register(t.Context(), first))
			had := readHold(t, first)
			must(t, os.RemoveAll(first.Instance))
			second := newRegistering(t, root, "ws+b", secondDispatch)
			failAt(t, n, did)
			if err := Register(t.Context(), second); !errors.Is(err, errDisk) {
				t.Errorf("the error is %v", err)
			}
			has := readHold(t, first)
			if !has.Holds() || has.DispatchID != had.DispatchID || has.Instance != had.Instance || !has.RegisteredAt.Equal(*had.RegisteredAt) {
				t.Errorf("the hold went from %+v to %+v", had, has)
			}
			m, err := workspace.ReadSessionMapping(root, first.SessionID)
			if err != nil || m.InstancePath != first.Instance || m.DispatchID != first.DispatchID {
				t.Errorf("the session's record is %+v, %v", m, err)
			}
		})
	}
}

// When neither the hold nor its absence can be made sure, the reason says so.
func TestRegister_UnsettledHold(t *testing.T) {
	r := newRegistering(t, newRoot(t), "ws+a", holderDispatch)
	p, rm := replaceRecord, removeRecord
	t.Cleanup(func() { replaceRecord, removeRecord = p, rm })
	var folder string
	replaceRecord = func(root string, h HolderRecord) error {
		must(t, p(root, h))
		// The record is there and can't be read back.
		folder = holdersDir(root)
		must(t, os.Rename(folder, folder+"-away"))
		must(t, os.WriteFile(folder, nil, 0o600))
		return errDisk
	}
	removeRecord = func(string, string) error { return errDisk }
	wantReason(t, Register(t.Context(), r), clidoc.ReasonHoldUnsettled)
}

// A process that dies between the writes leaves a record that doesn't hold, and
// the same registration can be made again.
func TestRegister_AfterADeath(t *testing.T) {
	r := newRegistering(t, newRoot(t), "ws+a", holderDispatch)
	h := HolderRecord{
		Program: r.Program, CopyID: r.CopyID, SessionID: r.SessionID, DispatchID: r.DispatchID,
		Instance: r.Instance, PreparedAt: time.Now().Add(-time.Minute),
	}
	must(t, createHolder(r.Root, h))
	must(t, Register(t.Context(), r))
	if got := readHold(t, r); !got.Holds() || !got.PreparedAt.After(h.PreparedAt) {
		t.Errorf("the record is %+v", got)
	}

	// One left by another session goes with the registration that finishes.
	other := newRegistering(t, r.Root, "ws+b", secondDispatch)
	h.SessionID, h.DispatchID, h.Instance = secondSession, secondDispatch, other.Instance
	must(t, createHolder(r.Root, h))
	other.SessionID = "33333333-3333-4333-8333-333333333333"
	must(t, Register(t.Context(), other))
	if _, err := ReadHolder(r.Root, secondSession); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the other session's unfinished record: %v", err)
	}
}

// wantHold fails the test unless r's session is held in r's instance and its
// mapping says so too.
func wantHold(t *testing.T, r Registering) {
	t.Helper()
	if h := readHold(t, r); !h.Holds() || h.DispatchID != r.DispatchID || h.Instance != r.Instance || h.MappingDispatchID != "" {
		t.Errorf("the record is %+v", h)
	}
	if m, err := workspace.ReadSessionMapping(r.Root, r.SessionID); err != nil || m.DispatchID != r.DispatchID || m.InstancePath != r.Instance {
		t.Errorf("the session's record is %+v, %v", m, err)
	}
}

// die makes a registration stop where it would make write n, counting from 1,
// as if its process were killed there. The locks go, as they do then.
func die(t *testing.T, r Registering, n int) {
	t.Helper()
	c, p, m := createRecord, replaceRecord, writeMapping
	defer func() { createRecord, replaceRecord, writeMapping = c, p, m }()
	count := 0
	step := func() {
		if count++; count == n {
			panic("killed")
		}
	}
	createRecord = func(root string, h HolderRecord) error { step(); return c(root, h) }
	replaceRecord = func(root string, h HolderRecord) error { step(); return p(root, h) }
	writeMapping = func(root string, s workspace.SessionMapping, key string, at time.Time) error {
		step()
		return m(root, s, key, at)
	}
	defer func() {
		if recover() == nil {
			t.Errorf("the registration never got to write %d", n)
		}
	}()
	_ = Register(t.Context(), r)
}

// A registration killed between two writes holds nothing, and the session can
// be registered again, in the same instance or another. That goes for a first
// registration and for one after an earlier hold, and when the next one is
// killed too.
func TestRegister_AfterADeathBetweenWrites(t *testing.T) {
	for _, earlier := range []bool{false, true} {
		for n := 2; n <= 3; n++ {
			for _, again := range []string{"the same instance", "another", "another, after a second death"} {
				t.Run(fmt.Sprintf("earlier hold %v, before write %d, then %s", earlier, n, again), func(t *testing.T) {
					root := newRoot(t)
					if earlier {
						first := newRegistering(t, root, "ws+a", holderDispatch)
						must(t, Register(t.Context(), first))
						must(t, EndHold(t.Context(), first.ending(t)))
					}
					r := newRegistering(t, root, "ws+b", secondDispatch)
					die(t, r, n)
					if readHold(t, r).Holds() {
						t.Error("the killed registration holds")
					}
					if again != "the same instance" {
						if again != "another" {
							die(t, newRegistering(t, root, "ws+c", "00000000-0000-4000-8000-000000000003"), n)
						}
						r = newRegistering(t, root, "ws+d", "00000000-0000-4000-8000-000000000004")
					}
					must(t, Register(t.Context(), r))
					wantHold(t, r)
				})
			}
		}
	}
}

// Two registrations of one session in two instances, both of which looked before
// either wrote. The interleaving is fixed, not left to two goroutines, and
// covers both orders of the last writes: the late one's only write comes before
// the winner's last write or after it. The late one never gets further, since
// the first write is made only where no record is. So the winner's hold stays,
// also when that first write fails for another reason. One that looks only now
// finds the instance of the record locked.
//
// The lock on the session's id rules this out between two registrations that take
// it. A program built with an older niwa doesn't, so here it is always free.
func TestRegister_TwoInstancesAtOnce(t *testing.T) {
	for name, tc := range map[string]struct {
		before bool
		fails  error
	}{
		"before the winner's last write":          {before: true},
		"after it":                                {},
		"before it, and the late one's own fails": {before: true, fails: errDisk},
		"after it, and the late one's own fails":  {fails: errDisk},
	} {
		t.Run(name, func(t *testing.T) {
			sessionLock(t, func(string, string) (func(), error) { return func() {}, nil })
			root := newRoot(t)
			late := newRegistering(t, root, "ws+a", holderDispatch)
			winner := newRegistering(t, root, "ws+b", secondDispatch)
			third := newRegistering(t, root, "ws+c", "00000000-0000-4000-8000-000000000003")
			c, p := createRecord, replaceRecord
			t.Cleanup(func() { createRecord, replaceRecord = c, p })
			createRecord = func(root string, h HolderRecord) error {
				createRecord = c
				write := func() error {
					if tc.fails != nil {
						return tc.fails
					}
					return c(root, h)
				}
				var err error
				if tc.before {
					replaceRecord = func(root string, last HolderRecord) error {
						replaceRecord = p
						err = write()
						if e := Register(t.Context(), third); e == nil || reasonOf(e) != "" {
							t.Errorf("one that looks during the winner's: %v", e)
						}
						return p(root, last)
					}
				}
				must(t, Register(t.Context(), winner))
				if !tc.before {
					err = write()
				}
				return err
			}
			err := Register(t.Context(), late)
			if tc.fails != nil {
				if !errors.Is(err, tc.fails) {
					t.Errorf("the error is %v", err)
				}
			} else {
				wantReason(t, err, clidoc.ReasonHeldByProgram)
			}
			wantHold(t, winner)
		})
	}
}

// A held session without its own record gets it back when it is registered
// again.
func TestRegister_AgainWritesAMissingMapping(t *testing.T) {
	r := newRegistering(t, newRoot(t), "ws+a", holderDispatch)
	must(t, Register(t.Context(), r))
	must(t, workspace.DeleteSessionMapping(r.Root, r.SessionID))
	t.Run("a write that fails", func(t *testing.T) {
		failAt(t, 1, false)
		wantReason(t, Register(t.Context(), r), clidoc.ReasonHoldUnsettled)
	})
	must(t, Register(t.Context(), r))
	wantHold(t, r)
}

// When the session's record can't be put back either, no hold of the failed call
// is left, an earlier one stays, and the session can be registered elsewhere.
func TestRegister_MappingThatStays(t *testing.T) {
	for _, earlier := range []bool{false, true} {
		t.Run(fmt.Sprintf("earlier hold %v", earlier), func(t *testing.T) {
			root := newRoot(t)
			if earlier {
				first := newRegistering(t, root, "ws+a", holderDispatch)
				must(t, Register(t.Context(), first))
				must(t, os.RemoveAll(first.Instance))
			}
			r := newRegistering(t, root, "ws+b", secondDispatch)
			failAt(t, 3, false)
			back, gone := restoreMapping, deleteMapping
			restoreMapping = func(string, workspace.SessionMapping) error { return errDisk }
			deleteMapping = func(string, string) error { return errDisk }
			err := Register(t.Context(), r)
			restoreMapping, deleteMapping = back, gone
			if !errors.Is(err, errDisk) || reasonOf(err) != "" {
				t.Errorf("the error is %v", err)
			}
			if h := readHold(t, r); h.Holds() != earlier || earlier != (h.DispatchID == holderDispatch) {
				t.Errorf("the record is %+v", h)
			}
			next := newRegistering(t, root, "ws+c", "00000000-0000-4000-8000-000000000003")
			must(t, Register(t.Context(), next))
			wantHold(t, next)
		})
	}
}

// The session's record can still be of a launch before the one that was killed
// last. When the next registration fails and can't put that record back, the
// session can still be registered, whichever launch the record names then.
func TestRegister_OlderMappingThatStays(t *testing.T) {
	for name, tc := range map[string]struct {
		// fails is the write that fails, and did whether it was made even so.
		fails int
		did   bool
		// unread says that the record can't be read then either.
		unread bool
		// stays says that the record is still the first launch's.
		stays bool
	}{
		"the mapping's write fails":                   {fails: 2, stays: true},
		"it fails after the mapping was written":      {fails: 2, did: true},
		"it fails, and the mapping can't be read":     {fails: 2, unread: true, stays: true},
		"the last one, and the mapping can't be read": {fails: 3, unread: true},
	} {
		t.Run(name, func(t *testing.T) {
			root := newRoot(t)
			first := newRegistering(t, root, "ws+a", holderDispatch)
			must(t, Register(t.Context(), first))
			must(t, EndHold(t.Context(), first.ending(t)))
			die(t, newRegistering(t, root, "ws+b", secondDispatch), 2)

			third := newRegistering(t, root, "ws+c", "00000000-0000-4000-8000-000000000003")
			failAt(t, tc.fails, tc.did)
			path := filepath.Join(root, workspace.StateDir, "sessions", first.SessionID+".json")
			back := restoreMapping
			restoreMapping = func(string, workspace.SessionMapping) error {
				if tc.unread {
					must(t, os.Rename(path, path+".away"))
				}
				return errDisk
			}
			err := Register(t.Context(), third)
			restoreMapping = back
			if tc.unread {
				must(t, os.Rename(path+".away", path))
			}
			if !errors.Is(err, errDisk) || reasonOf(err) != "" {
				t.Errorf("the error is %v", err)
			}
			want := third.DispatchID
			if tc.stays {
				want = first.DispatchID
			}
			if m, err := workspace.ReadSessionMapping(root, first.SessionID); err != nil || m.DispatchID != want {
				t.Errorf("the session's record is %+v, %v; want it of %s", m, err, want)
			}
			if h := readHold(t, first); h.Holds() || h.DispatchID != secondDispatch || h.MappingDispatchID != want {
				t.Errorf("the record is %+v; want the killed launch's, with its mapping of %s", h, want)
			}

			next := newRegistering(t, root, "ws+d", "00000000-0000-4000-8000-000000000004")
			must(t, Register(t.Context(), next))
			wantHold(t, next)
		})
	}
}

// With a folder of holder records that can't be used, the refusal says to keep
// the records, since what it is about can be a link to remove.
func TestRegister_FolderThatCannotBeUsed(t *testing.T) {
	root := newRoot(t)
	r := newRegistering(t, root, "ws+a", holderDispatch)
	must(t, Register(t.Context(), r))
	must(t, os.Rename(holdersDir(root), filepath.Join(root, "away")))
	must(t, os.Symlink(filepath.Join(root, "away"), holdersDir(root)))
	for name, err := range map[string]error{
		"registering": Register(t.Context(), r),
		"ending":      EndHold(t.Context(), r.ending(t)),
	} {
		wantReason(t, err, clidoc.ReasonHoldUnreadable)
		if err != nil && !strings.Contains(err.Error(), "keep the holder records") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// An earlier hold that can't be put back is hold-unsettled, and so is a hold
// this call wrote that can't be taken back.
func TestRegister_UnsettledHoldSaysWhich(t *testing.T) {
	restore := func(t *testing.T) {
		p, w, d, rm := replaceRecord, writeMapping, deleteMapping, removeRecord
		t.Cleanup(func() { replaceRecord, writeMapping, deleteMapping, removeRecord = p, w, d, rm })
	}
	t.Run("the earlier one", func(t *testing.T) {
		root := newRoot(t)
		first := newRegistering(t, root, "ws+a", holderDispatch)
		must(t, Register(t.Context(), first))
		must(t, os.RemoveAll(first.Instance))
		second := newRegistering(t, root, "ws+b", secondDispatch)
		restore(t)
		writeMapping = func(string, workspace.SessionMapping, string, time.Time) error { return errDisk }
		write, writes := replaceRecord, 0
		replaceRecord = func(root string, h HolderRecord) error {
			if writes++; writes > 1 {
				return errDisk
			}
			return write(root, h)
		}
		err := Register(t.Context(), second)
		wantReason(t, err, clidoc.ReasonHoldUnsettled)
		if err == nil || !strings.Contains(err.Error(), "the hold it had in "+first.Instance+" couldn't be put back") {
			t.Errorf("it says %v", err)
		}
	})
	t.Run("the one it wrote", func(t *testing.T) {
		r := newRegistering(t, newRoot(t), "ws+a", holderDispatch)
		restore(t)
		path, err := holderPath(r.Root, r.SessionID)
		must(t, err)
		// The finished record is there and can't be read until the mapping is
		// taken back.
		write, drop := replaceRecord, deleteMapping
		replaceRecord = func(root string, h HolderRecord) error {
			must(t, write(root, h))
			must(t, os.Chmod(path, 0o640))
			return errDisk
		}
		deleteMapping = func(root, sessionID string) error {
			must(t, os.Chmod(path, 0o600))
			return drop(root, sessionID)
		}
		removeRecord = func(string, string) error { return errDisk }
		err = Register(t.Context(), r)
		wantReason(t, err, clidoc.ReasonHoldUnsettled)
		if err == nil || !strings.Contains(err.Error(), "the hold it wrote couldn't be taken back") {
			t.Errorf("it says %v", err)
		}
		if !readHold(t, r).Holds() {
			t.Error("no hold is there")
		}
	})
}

func TestRegister_EndedContextWritesNothing(t *testing.T) {
	r := newRegistering(t, newRoot(t), "ws+a", holderDispatch)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Register(ctx, r); !errors.Is(err, context.Canceled) {
		t.Errorf("the error is %v", err)
	}
	if _, err := ReadHolder(r.Root, r.SessionID); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a record is there: %v", err)
	}
}
