package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/watch"
)

// The session of a review whose record holds no session id.
const (
	unrecordedID    = "abcd1234-0000-4000-8000-000000000001"
	unrecordedShort = "abcd1234"
)

// unrecordedReview stages one review whose session Claude Code lists as
// running with the review's reap key in its saved settings, and whose record
// holds no session id.
func unrecordedReview(t *testing.T) (*discardEnv, watch.StagedRecord) {
	t.Helper()
	d, rec, _ := judgeFirstReview(t)
	if rec.ReapKey == "" {
		t.Fatal("the stage recorded no reap key")
	}
	d.saveJob(t, rec, rec.ReapKey)
	rec.SessionID, rec.ShortID = "", ""
	if err := watch.SaveStagedRecord(d.root, rec); err != nil {
		t.Fatal(err)
	}
	return d, rec
}

// saveJob writes the session's job entry with key as its saved reap key.
func (d *discardEnv) saveJob(t *testing.T, rec watch.StagedRecord, key string) {
	t.Helper()
	settings, err := json.Marshal(map[string]any{"env": map[string]string{"NIWA_REAP_KEY": key}})
	if err != nil {
		t.Fatal(err)
	}
	writeJobStateFile(t, d.jobsDir, unrecordedShort, unrecordedID, rec.InstancePath,
		map[string]any{"state": "running", "respawnFlags": []string{"--name", "a review", "--settings", string(settings)}})
}

// addSession lists another, stopped session in dir.
func (d *discardEnv) addSession(t *testing.T, dir string) {
	t.Helper()
	writeJobStateFile(t, d.jobsDir, "beef1234", "beef1234-0000-4000-8000-000000000002", dir, map[string]any{"state": "done"})
}

// dropJob removes the session's job entry, and so its listing row.
func (d *discardEnv) dropJob(t *testing.T) {
	t.Helper()
	if err := os.RemoveAll(filepath.Join(d.jobsDir, unrecordedShort)); err != nil {
		t.Fatal(err)
	}
}

// beforeListing runs do before the nth listing. newDiscardEnv restores the seam.
func beforeListing(n int, do func()) {
	list, calls := listClaudeSessionsFunc, 0
	listClaudeSessionsFunc = func(ctx context.Context) ([]claudeSessionRow, error) {
		if calls++; calls == n {
			do()
		}
		return list(ctx)
	}
}

// afterStop runs do once claude stop returned.
func afterStop(do func()) {
	stop := stopSessionFunc
	stopSessionFunc = func(ctx context.Context, short string) error {
		err := stop(ctx, short)
		do()
		return err
	}
}

// TestWatchDiscard_ARecordWithNoSessionID: both forms find the session in the
// review's instance and remove it only when it is certainly the review's and
// stays the only one there up to the stop and up to claude rm.
func TestWatchDiscard_ARecordWithNoSessionID(t *testing.T) {
	cases := map[string]struct {
		arrange func(t *testing.T, d *discardEnv, rec watch.StagedRecord)
		kept    string // why the review is kept; empty when it is discarded
		stops   int
		rms     int
	}{
		"the review's session": {stops: 1, rms: 1},
		"no session": {
			arrange: func(t *testing.T, d *discardEnv, _ watch.StagedRecord) { d.dropJob(t) },
		},
		"a session elsewhere beside it": {
			arrange: func(t *testing.T, d *discardEnv, _ watch.StagedRecord) { d.addSession(t, t.TempDir()) },
			stops:   1, rms: 1,
		},
		"another review's key": {
			arrange: func(t *testing.T, d *discardEnv, rec watch.StagedRecord) { d.saveJob(t, rec, "another-key") },
			kept:    "can't tell whether session " + unrecordedID,
		},
		"no saved key": {
			arrange: func(t *testing.T, d *discardEnv, rec watch.StagedRecord) { d.saveJob(t, rec, "") },
			kept:    "can't tell whether session " + unrecordedID,
		},
		"a stopped second session below the instance": {
			arrange: func(t *testing.T, d *discardEnv, rec watch.StagedRecord) {
				d.addSession(t, filepath.Join(rec.InstancePath, "public"))
			},
			kept: "lists 2 sessions in its instance",
		},
		"a listing that can't be read": {
			arrange: func(*testing.T, *discardEnv, watch.StagedRecord) {
				listClaudeSessionsFunc = func(context.Context) ([]claudeSessionRow, error) {
					return nil, errors.New("row 1: cwd isn't a string")
				}
			},
			kept: "sessions could not be listed",
		},
		"a session listed with no directory": {
			arrange: func(t *testing.T, d *discardEnv, _ watch.StagedRecord) { d.addSession(t, "") },
			kept:    "no directory niwa can read",
		},
		"a second session before the stop": {
			arrange: func(t *testing.T, d *discardEnv, rec watch.StagedRecord) {
				beforeListing(3, func() { d.addSession(t, rec.InstancePath) })
			},
			kept: "changed while discard ran",
		},
		"a session that appears where none was": {
			arrange: func(t *testing.T, d *discardEnv, rec watch.StagedRecord) {
				d.dropJob(t)
				beforeListing(2, func() { d.addSession(t, rec.InstancePath) })
			},
			kept: "changed while discard ran",
		},
		"a second session before claude rm": {
			arrange: func(t *testing.T, d *discardEnv, rec watch.StagedRecord) {
				afterStop(func() { d.addSession(t, rec.InstancePath) })
			},
			kept: "changed while discard ran", stops: 1,
		},
		"the session gone before claude rm": {
			arrange: func(t *testing.T, d *discardEnv, _ watch.StagedRecord) {
				afterStop(func() { d.dropJob(t) })
			},
			kept: "changed while discard ran", stops: 1,
		},
		"no session but its job directory": {
			arrange: func(*testing.T, *discardEnv, watch.StagedRecord) {
				listClaudeSessionsFunc = func(context.Context) ([]claudeSessionRow, error) { return nil, nil }
			},
			kept: filepath.Join("jobs", unrecordedShort),
		},
		"no session but a live process": {
			arrange: func(t *testing.T, d *discardEnv, rec watch.StagedRecord) {
				d.dropJob(t)
				realProcessListing(t)
				hookIn(t, rec.InstancePath, "60")
			},
			kept: "liveness check",
		},
	}
	for name, c := range cases {
		for form, run := range map[string]func(*discardRun, *discardEnv, watch.StagedRecord) error{
			"name": func(r *discardRun, d *discardEnv, rec watch.StagedRecord) error {
				return r.named([]string{d.root}, rec.Handle)
			},
			"source": func(r *discardRun, _ *discardEnv, _ watch.StagedRecord) error { return r.source("github") },
		} {
			t.Run(name+"/"+form, func(t *testing.T) {
				d, rec := unrecordedReview(t)
				if c.arrange != nil {
					c.arrange(t, d, rec)
				}
				out, errOut, err := runDiscardWith(t, discardOpts{yes: true}, func(r *discardRun) error { return run(r, d, rec) })
				out += errOut
				if len(d.claude.stops) != c.stops || len(d.claude.rms) != c.rms {
					t.Errorf("stops %v, rms %v; want %d and %d\n%s", d.claude.stops, d.claude.rms, c.stops, c.rms, out)
				}
				if c.kept != "" {
					if discardExit(err) != 1 || !strings.Contains(out, c.kept) || len(d.stagedNumbers(t)) != 1 || len(*d.destroyed) != 0 {
						t.Errorf("exit %d (%v), staged %v, destroyed %v; want it kept for %q\n%s", discardExit(err), err, d.stagedNumbers(t), *d.destroyed, c.kept, out)
					}
					return
				}
				if err != nil || len(d.stagedNumbers(t)) != 0 || !slices.Equal(*d.destroyed, []string{rec.InstancePath}) {
					t.Errorf("%v: staged %v, destroyed %v\n%s", err, d.stagedNumbers(t), *d.destroyed, out)
				}
			})
		}
	}
}

// TestWatchDiscard_NamesTheSessionItFound: the question, the source form's
// list and the document each name the session the record doesn't.
func TestWatchDiscard_NamesTheSessionItFound(t *testing.T) {
	d, rec := unrecordedReview(t)
	IsStdinTTY = func() bool { return true } // newDiscardEnv restores it
	_, errOut, err := d.discardNamed(t, rec.Handle, discardOpts{stdin: "no\n"})
	if err != nil || !strings.Contains(errOut, unrecordedID) {
		t.Errorf("the question doesn't name the session: %v\n%s", err, errOut)
	}
	list, _, err := runDiscardWith(t, discardOpts{stdin: "no\n"}, func(r *discardRun) error { return r.source("github") })
	if err != nil || !strings.Contains(list, unrecordedID) {
		t.Errorf("the list doesn't name the session: %v\n%s", err, list)
	}
	out, errOut, err := d.discardNamed(t, rec.Handle, discardOpts{jsonOut: true})
	if err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	doc := decodeDiscard(t, out)
	if len(doc.Reviews) != 1 || doc.Reviews[0].FoundSession != unrecordedID || doc.Reviews[0].Outcome != clidoc.WatchDiscarded {
		t.Errorf("reviews %+v, want one discarded with session %s", doc.Reviews, unrecordedID)
	}
	if !strings.Contains(errOut, "removed session "+unrecordedID) {
		t.Errorf("the result lines don't name the session:\n%s", errOut)
	}
}

// TestWatchDiscard_RerunsOnceTheFoundSessionIsGone: a discard that removed the
// session and then failed to destroy the instance is finished by the next,
// which finds no session.
func TestWatchDiscard_RerunsOnceTheFoundSessionIsGone(t *testing.T) {
	d, rec := unrecordedReview(t)
	destroyInstanceFunc = func(string) error { return errors.New("device busy") } // restored by newDiscardEnv
	out, _, err := d.discardNamed(t, rec.Handle, discardOpts{yes: true})
	if discardExit(err) != 1 || len(d.claude.rms) != 1 || !strings.Contains(out, unrecordedID) {
		t.Fatalf("exit %d (%v), rms %v\n%s", discardExit(err), err, d.claude.rms, out)
	}
	d.destroyForReal()
	out, _, err = d.discardNamed(t, rec.Handle, discardOpts{yes: true})
	if err != nil || len(d.stagedNumbers(t)) != 0 || len(d.claude.rms) != 1 || !slices.Equal(*d.destroyed, []string{rec.InstancePath}) {
		t.Errorf("%v: staged %v, rms %v, destroyed %v\n%s", err, d.stagedNumbers(t), d.claude.rms, *d.destroyed, out)
	}
}

// TestWatchDiscardDocument_WithNoSessionIDIsRefused: the search for a session
// is for reviews only. A document session with no session id is kept.
func TestWatchDiscardDocument_WithNoSessionIDIsRefused(t *testing.T) {
	f := setupDecide(t)
	d, _, destroyed, c := documentDiscarder(t, f)
	f.rec.SessionID, f.rec.ShortID = "", ""
	rows := []discardRow{f.discardRow()}
	(&discardRun{}).findUnrecordedSessions(f.root, rows)
	if why := d.discardWhy(rows[0]); !strings.Contains(why.Reason, noSessionID) || !f.hasRecord(t) {
		t.Errorf("reason %q, record there %v", why.Reason, f.hasRecord(t))
	}
	if len(*destroyed) != 0 || len(c.rms) != 0 || len(c.stops) != 0 {
		t.Errorf("destroyed %v, rms %v, stops %v", *destroyed, c.rms, c.stops)
	}
}
