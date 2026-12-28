package launchreg

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// composing is the launch of r's session.
func (r Registering) composing() Composing {
	return Composing{
		Root: r.Root, Instance: r.Instance, SessionID: r.SessionID, DispatchID: r.DispatchID,
		MCPServers: []string{"two", "one"},
		Launch:     workspace.LaunchRecord{Schema: workspace.LaunchRecordSchema, Agent: r.Agent, Settings: `{"model":"first"}`, Env: map[string]string{}},
	}
}

// tree is every file under dir, by path, with its mode and text. The lock file
// of an authority record isn't in it: one stays from the first time it is taken.
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	must(t, filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if filepath.Ext(path) == ".lock" && filepath.Base(filepath.Dir(path)) == workspace.AuthorityCopyDirName {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		text, err := os.ReadFile(path)
		files[path] = info.Mode().String() + " " + string(text)
		return err
	}))
	return files
}

// wantTree fails the test unless the files under dir are the ones in want.
func wantTree(t *testing.T, dir string, want map[string]string) {
	t.Helper()
	got := tree(t, dir)
	for _, path := range slices.Sorted(maps.Keys(want)) {
		if got[path] != want[path] {
			t.Errorf("%s was %q and is %q", path, want[path], got[path])
		}
		delete(got, path)
	}
	for path, text := range got {
		t.Errorf("%s is new: %q", path, text)
	}
}

// composePaths is where Compose writes, in its order.
func composePaths(t *testing.T, c Composing) []string {
	t.Helper()
	record, err := workspace.LaunchRecordPath(c.Root, c.DispatchID)
	must(t, err)
	return []string{
		workspace.AuthorityRecordPath(c.Instance), workspace.AuthorityCopyPath(c.Root, c.DispatchID),
		filepath.Join(workspace.LineageDir(c.Root), c.DispatchID+".json"), record, SettingsPath(c.Instance),
	}
}

// eachWrite puts step around each write of Compose. The writes are counted from
// 1, in the order they are made.
func eachWrite(t *testing.T, step func(n int, write func() error) error) {
	t.Helper()
	record, copied, entry, launch, settings := WriteAuthorityRecord, writeAuthorityCopy, CreateLineageEntry, WriteLaunchRecord, writeSettings
	t.Cleanup(func() {
		WriteAuthorityRecord, writeAuthorityCopy, CreateLineageEntry, WriteLaunchRecord, writeSettings = record, copied, entry, launch, settings
	})
	n := 0
	next := func(write func() error) error { n++; return step(n, write) }
	WriteAuthorityRecord = func(dir string, r authority.Record) error {
		return next(func() error { return record(dir, r) })
	}
	writeAuthorityCopy = func(root string, r authority.Record) error {
		return next(func() error { return copied(root, r) })
	}
	CreateLineageEntry = func(root string, e lineage.Entry) error {
		return next(func() error { return entry(root, e) })
	}
	WriteLaunchRecord = func(root string, r workspace.LaunchRecord) error {
		return next(func() error { return launch(root, r) })
	}
	writeSettings = func(path string, text []byte) error {
		return next(func() error { return settings(path, text) })
	}
}

func TestCompose(t *testing.T) {
	r := registered(t)
	c := r.composing()
	before := tree(t, r.Root)
	must(t, Compose(t.Context(), c))
	for _, path := range composePaths(t, c) {
		info, err := os.Stat(path)
		must(t, err)
		if info.Mode().Perm() != 0o600 {
			t.Errorf("%s has the mode %v", path, info.Mode())
		}
		before[path] = tree(t, r.Root)[path]
	}
	wantTree(t, r.Root, before)

	rec, _, err := workspace.ReadAuthorityRecord(r.Instance)
	must(t, err)
	atRoot, _, err := workspace.ReadAuthorityCopy(r.Root, r.DispatchID)
	must(t, err)
	for _, rec := range []authority.Record{rec, atRoot} {
		if rec.Level != authority.Strict || len(rec.GrantCeiling)+len(rec.Grant)+len(rec.Roles) != 0 || rec.MayDispatch || !slices.Equal(rec.MCPServers, []string{"one", "two"}) {
			t.Errorf("an authority record is %+v", rec)
		}
	}
	entry, _, err := workspace.ReadLineageEntry(r.Root, r.DispatchID)
	if e := entry.Parsed.Entry; err != nil || e.SessionID != r.SessionID || e.DispatchID != r.DispatchID || e.Principal.Name != "" || e.ParentSession.ID != "" {
		t.Errorf("the lineage entry is %+v, %v", e, err)
	}
	launch, err := workspace.ReadLaunchRecordStrict(r.Root, r.DispatchID)
	if err != nil || launch.SessionID != r.SessionID || launch.InstanceName != "ws+a" || launch.Settings != c.Launch.Settings {
		t.Errorf("the launch record is %+v, %v", launch, err)
	}

	// Another call writes the settings file anew and nothing else.
	want := tree(t, r.Root)
	want[SettingsPath(r.Instance)] = `-rw------- {"model":"second"}`
	c.Launch.Settings = `{"model":"second"}`
	must(t, Compose(t.Context(), c))
	wantTree(t, r.Root, want)
}

// An error at any write, whether or not the write was made, leaves the files as
// they were before the call: nothing of a first call, all of an earlier one. The
// session stays held, and composing again works.
func TestCompose_ErrorAtEachWrite(t *testing.T) {
	for name, tc := range map[string]struct {
		writes int
		before func(t *testing.T, r Registering) Composing
	}{
		"a first call": {5, func(_ *testing.T, r Registering) Composing { return r.composing() }},
		"after an earlier call": {1, func(t *testing.T, r Registering) Composing {
			c := r.composing()
			must(t, Compose(t.Context(), c))
			c.Launch.Settings = `{"model":"second"}`
			return c
		}},
		"after another session's": {5, func(t *testing.T, r Registering) Composing { return anotherSession(t, r) }},
	} {
		for n := 1; n <= tc.writes; n++ {
			for _, did := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s, write %d, made %v", name, n, did), func(t *testing.T) {
					r := registered(t)
					c := tc.before(t, r)
					before := tree(t, r.Root)
					failed := false
					eachWrite(t, func(i int, write func() error) error {
						if i != n || failed {
							return write()
						}
						failed = true
						if did {
							must(t, write())
						}
						return errDisk
					})
					if err := Compose(t.Context(), c); !errors.Is(err, errDisk) || reasonOf(err) != "" {
						t.Errorf("the error is %v", err)
					}
					wantTree(t, r.Root, before)
					must(t, Compose(t.Context(), c))
					if text := tree(t, r.Root)[SettingsPath(r.Instance)]; !strings.HasSuffix(text, c.Launch.Settings) {
						t.Errorf("composed again, the settings file is %q", text)
					}
				})
			}
		}
	}
}

// composedAndChanged composes r's launch and raises its session's level, as a
// person can.
func composedAndChanged(t *testing.T, r Registering) {
	t.Helper()
	must(t, Compose(t.Context(), r.composing()))
	raiseLevel(t, r)
}

func raiseLevel(t *testing.T, r Registering) {
	t.Helper()
	rec, _, err := workspace.ReadAuthorityRecord(r.Instance)
	must(t, err)
	rec.Level, rec.LevelCeiling = authority.Autonomous, authority.Autonomous
	must(t, workspace.WriteAuthorityRecord(r.Instance, rec))
	must(t, workspace.WriteAuthorityCopy(r.Root, rec))
}

// wantLevel fails the test unless the authority record and its copy have level.
func wantLevel(t *testing.T, r Registering, level authority.Level) {
	t.Helper()
	rec, _, err := workspace.ReadAuthorityRecord(r.Instance)
	must(t, err)
	atRoot, _, err := workspace.ReadAuthorityCopy(r.Root, r.DispatchID)
	must(t, err)
	if rec.Level != level || atRoot.Level != level {
		t.Errorf("the record's level is %v and its copy's %v, want %v", rec.Level, atRoot.Level, level)
	}
}

// anotherSession composes r's launch, raises its level, ends its hold and is the
// launch of a second session, registered in the same instance.
func anotherSession(t *testing.T, r Registering) Composing {
	t.Helper()
	composedAndChanged(t, r)
	must(t, EndHold(t.Context(), r.ending(t)))
	r.SessionID = secondSession
	must(t, Register(t.Context(), r))
	c := r.composing()
	c.Launch.Settings = `{"model":"second"}`
	return c
}

// The records of a session held in the instance before give way. The authority
// record is one of them: a level raised for that session was raised for it alone.
func TestCompose_AfterAnotherSession(t *testing.T) {
	r := registered(t)
	c := anotherSession(t, r)
	paths := composePaths(t, c)
	before := tree(t, r.Root)
	// The lock a change of the authority record takes is held at every write.
	eachWrite(t, func(n int, write func() error) error {
		if release, err := filelock.TryFileLock(workspace.AuthorityLockPath(r.Root, r.DispatchID), "a test"); !errors.Is(err, filelock.ErrLockHeld) {
			t.Errorf("at write %d the authority record's lock is free: %v", n, err)
			if err == nil {
				release()
			}
		}
		return write()
	})
	must(t, Compose(t.Context(), c))
	after := tree(t, r.Root)
	for _, path := range paths {
		if after[path] == before[path] {
			t.Errorf("%s is as it was", path)
		}
	}
	wantLevel(t, r, authority.Strict)
	entry, _, err := workspace.ReadLineageEntry(r.Root, r.DispatchID)
	must(t, err)
	launch, err := workspace.ReadLaunchRecordStrict(r.Root, r.DispatchID)
	must(t, err)
	if entry.Parsed.Entry.SessionID != secondSession || launch.SessionID != secondSession {
		t.Errorf("the records are of %s and %s", entry.Parsed.Entry.SessionID, launch.SessionID)
	}
}

// A session a resume gave a new id is the same one, and keeps its level. The
// resume moved the launch record to the new id and left the lineage entry.
func TestCompose_AfterAResumeWithANewID(t *testing.T) {
	r := registered(t)
	composedAndChanged(t, r)
	must(t, EndHold(t.Context(), r.ending(t)))
	launch, err := workspace.ReadLaunchRecordStrict(r.Root, r.DispatchID)
	must(t, err)
	launch.SessionID = secondSession
	must(t, workspace.WriteLaunchRecord(r.Root, launch))
	r.SessionID = secondSession
	must(t, Register(t.Context(), r))
	must(t, Compose(t.Context(), r.composing()))
	wantLevel(t, r, authority.Autonomous)
	entry, _, err := workspace.ReadLineageEntry(r.Root, r.DispatchID)
	must(t, err)
	if id := entry.Parsed.Entry.SessionID; id != secondSession {
		t.Errorf("the lineage entry is of %s", id)
	}
}

// An authority record that neither the lineage entry nor the launch record says
// is this session's isn't taken for its own.
func TestCompose_AnAuthorityRecordOfNoKnownSession(t *testing.T) {
	r := registered(t)
	composedAndChanged(t, r)
	paths := composePaths(t, r.composing())
	must(t, os.Remove(paths[2]))
	must(t, os.Remove(paths[3]))
	must(t, Compose(t.Context(), r.composing()))
	wantLevel(t, r, authority.Strict)
}

// A process killed before or after any write of a second session's launch leaves
// the authority record the earlier session's until the launch record names the
// second one, and by then the record is the strictest. A level raised in between
// is the earlier session's, and composing again starts the second one without it.
func TestCompose_AfterADeathOfASecondSessionsCall(t *testing.T) {
	for n := 1; n <= 5; n++ {
		for _, did := range []bool{false, true} {
			t.Run(fmt.Sprintf("write %d, made %v", n, did), func(t *testing.T) {
				r := registered(t)
				c := anotherSession(t, r)
				killed := false
				eachWrite(t, func(i int, write func() error) error {
					if i != n || killed {
						return write()
					}
					killed = true
					if did {
						must(t, write())
					}
					panic("killed")
				})
				func() {
					defer func() { _ = recover() }()
					_ = Compose(t.Context(), c)
				}()
				if !killed {
					t.Fatal("the call never got there")
				}
				want := holderSession
				if n == 5 || n == 4 && did {
					want = secondSession
					wantLevel(t, r, authority.Strict)
				}
				if owner, _, err := workspace.AuthorityRecordSession(r.Root, r.DispatchID); err != nil || owner != want {
					t.Errorf("the authority record is of %s, %v, want %s", owner, err, want)
				}
				if want == holderSession {
					raiseLevel(t, r)
				}
				must(t, Compose(t.Context(), c))
				wantLevel(t, r, authority.Strict)
			})
		}
	}
}

// When a write fails and one before it can't be taken back, the earlier session's
// authority isn't put back either, and the second one never gets it.
func TestCompose_WhatCannotBeTakenBack(t *testing.T) {
	for name, tc := range map[string]struct{ fails, stays int }{
		"the lineage entry": {4, 2},
		"the launch record": {5, 3},
	} {
		t.Run(name, func(t *testing.T) {
			r := registered(t)
			c := anotherSession(t, r)
			stays := composePaths(t, c)[tc.stays]
			failed := false
			eachWrite(t, func(i int, write func() error) error {
				if i != tc.fails || failed {
					return write()
				}
				failed = true
				// A folder at its path can't be replaced by a file.
				must(t, os.Remove(stays))
				must(t, os.MkdirAll(filepath.Join(stays, "in the way"), 0o700))
				return errDisk
			})
			if err := Compose(t.Context(), c); !errors.Is(err, errDisk) || !strings.Contains(err.Error(), "taking back the session's "+strings.TrimPrefix(name, "the ")) {
				t.Errorf("the error is %v", err)
			}
			wantLevel(t, r, authority.Strict)
			must(t, os.RemoveAll(stays))
			must(t, Compose(t.Context(), c))
			wantLevel(t, r, authority.Strict)
		})
	}
}

// While an earlier session's authority is being changed its record isn't
// replaced: the change would then be written over this session's.
func TestCompose_WhileTheAuthorityRecordIsLocked(t *testing.T) {
	r := registered(t)
	c := anotherSession(t, r)
	release, err := filelock.TryFileLock(workspace.AuthorityLockPath(r.Root, r.DispatchID), "a test")
	must(t, err)
	before := tree(t, r.Root)
	if err := Compose(t.Context(), c); !errors.Is(err, filelock.ErrLockHeld) {
		t.Errorf("with the authority record locked: %v", err)
	}
	wantTree(t, r.Root, before)
	release()
	must(t, Compose(t.Context(), c))
	wantLevel(t, r, authority.Strict)
}

// A process killed before or after any write leaves the session held, and the
// call can be made again, with the same result as one that wasn't killed.
func TestCompose_AfterADeath(t *testing.T) {
	for n := 1; n <= 5; n++ {
		for _, did := range []bool{false, true} {
			t.Run(fmt.Sprintf("write %d, made %v", n, did), func(t *testing.T) {
				r := registered(t)
				c := r.composing()
				killed := false
				eachWrite(t, func(i int, write func() error) error {
					// What one write left stays through the next ones.
					if !readHold(t, r).Holds() {
						t.Errorf("before write %d the session isn't held", i)
					}
					if i == n && !killed {
						killed = true
						if did {
							must(t, write())
						}
						panic("killed")
					}
					return write()
				})
				func() {
					defer func() {
						if recover() == nil {
							t.Error("the call never got there")
						}
					}()
					_ = Compose(t.Context(), c)
				}()
				wantHold(t, r)
				for i, path := range composePaths(t, c) {
					_, err := os.Stat(path)
					if there := err == nil; there != (i+1 < n || i+1 == n && did) {
						t.Errorf("%s is there: %v", path, there)
					}
				}
				must(t, Compose(t.Context(), c))
				wantHold(t, r)
				for _, path := range composePaths(t, c) {
					if _, err := os.Stat(path); err != nil {
						t.Error(err)
					}
				}
				rec, _, err := workspace.ReadAuthorityRecord(r.Instance)
				must(t, err)
				atRoot, _, err := workspace.ReadAuthorityCopy(r.Root, r.DispatchID)
				must(t, err)
				if rec.DispatchID != r.DispatchID || atRoot.DispatchID != r.DispatchID {
					t.Errorf("the authority records are of %q and %q", rec.DispatchID, atRoot.DispatchID)
				}
			})
		}
	}
}

// An authority record changed after the first call stays as changed. When its
// copy is missing, the copy is made from it and not from the strictest one.
func TestCompose_KeepsAChangedAuthorityRecord(t *testing.T) {
	r := registered(t)
	c := r.composing()
	must(t, Compose(t.Context(), c))
	rec, _, err := workspace.ReadAuthorityRecord(r.Instance)
	must(t, err)
	rec.Level, rec.LevelCeiling = authority.Autonomous, authority.Autonomous
	must(t, workspace.WriteAuthorityRecord(r.Instance, rec))
	want := tree(t, r.Root)
	must(t, Compose(t.Context(), c))
	wantTree(t, r.Root, want)

	must(t, workspace.RemoveAuthorityCopy(r.Root, r.DispatchID))
	must(t, Compose(t.Context(), c))
	if atRoot, _, err := workspace.ReadAuthorityCopy(r.Root, r.DispatchID); err != nil || atRoot.Level != authority.Autonomous {
		t.Errorf("the copy's level is %v, %v", atRoot.Level, err)
	}
}

// Every refusal and every record that can't be read comes before the first write.
func TestCompose_WritesNothing(t *testing.T) {
	put := func(path func(Composing) string, text string) func(t *testing.T, c *Composing) {
		return func(t *testing.T, c *Composing) {
			must(t, os.MkdirAll(filepath.Dir(path(*c)), 0o700))
			must(t, os.WriteFile(path(*c), []byte(text), 0o600))
		}
	}
	for name, tc := range map[string]struct {
		change func(t *testing.T, c *Composing)
		reason string
	}{
		"the hold ended": {func(t *testing.T, c *Composing) {
			must(t, EndHold(t.Context(), Ending{Root: c.Root, Instance: c.Instance, SessionID: c.SessionID, Program: "a.program", CopyID: "copy-1", ClaudeDir: t.TempDir()}))
		}, clidoc.ReasonHoldEnded},
		"no hold": {func(t *testing.T, c *Composing) { c.SessionID = secondSession }, clidoc.ReasonHoldEnded},
		"the session is held in another instance": {func(t *testing.T, c *Composing) {
			other := newRegistering(t, c.Root, "ws+b", secondDispatch)
			c.Instance, c.DispatchID = other.Instance, other.DispatchID
		}, clidoc.ReasonHoldEnded},
		"a hold nobody can read": {func(t *testing.T, c *Composing) { putHolder(t, c.Root, "{", 0o600) }, clidoc.ReasonHoldUnreadable},
		"the instance is gone":   {func(t *testing.T, c *Composing) { must(t, os.RemoveAll(c.Instance)) }, clidoc.ReasonInstanceGone},
		"another instance at its path": {func(t *testing.T, c *Composing) {
			ownID(t, c.Instance, secondDispatch)
		}, clidoc.ReasonInstanceGone},
		"the instance is being removed": {func(t *testing.T, c *Composing) {
			must(t, workspace.RestoreLifecycle(c.Instance, workspace.LifecycleRemoving))
		}, clidoc.ReasonInstanceRemoving},
		"an authority record with no id": {func(t *testing.T, c *Composing) { ownID(t, c.Instance, "") }, ""},
		"an authority copy nobody can read": {put(func(c Composing) string {
			return workspace.AuthorityCopyPath(c.Root, c.DispatchID)
		}, "{"), ""},
		"a lineage entry nobody can read": {put(func(c Composing) string {
			return filepath.Join(workspace.LineageDir(c.Root), c.DispatchID+".json")
		}, "{"), ""},
		"a launch record nobody can read": {func(t *testing.T, c *Composing) {
			path, err := workspace.LaunchRecordPath(c.Root, c.DispatchID)
			must(t, err)
			put(func(Composing) string { return path }, "{")(t, c)
		}, ""},
		"a settings file others can write": {func(t *testing.T, c *Composing) {
			put(func(c Composing) string { return SettingsPath(c.Instance) }, "{}")(t, c)
			must(t, os.Chmod(SettingsPath(c.Instance), 0o666))
		}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			c := registered(t).composing()
			tc.change(t, &c)
			before := tree(t, c.Root)
			wantReason(t, Compose(t.Context(), c), tc.reason)
			wantTree(t, c.Root, before)
		})
	}
}

// A taken lock is an error at once, and so is a context that has ended.
func TestCompose_TakenLockAndEndedContext(t *testing.T) {
	r := registered(t)
	before := tree(t, r.Root)
	release, err := instancelock.Take(r.Instance, "a test")
	must(t, err)
	began := time.Now()
	if err := Compose(t.Context(), r.composing()); !errors.Is(err, filelock.ErrLockHeld) || time.Since(began) > 5*time.Second {
		t.Errorf("with the instance locked, after %v: %v", time.Since(began), err)
	}
	release()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Compose(ctx, r.composing()); !errors.Is(err, context.Canceled) {
		t.Errorf("with an ended context: %v", err)
	}
	wantTree(t, r.Root, before)
}
