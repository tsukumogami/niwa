package removalpass_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/testutil/fixturews"
)

// unreadIn has a transcript of session id, in the project folder of dir, that
// can't be read.
func (c *cut) unreadIn(t *testing.T, dir, id string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(claudeconfig.ProjectDir(claudePath(c), dir), id+".jsonl"), 0o700); err != nil {
		t.Fatal(err)
	}
}

// turnUnknown has the stopped session owed a wake whose stopped turn its
// transcript doesn't hold.
func (c *cut) turnUnknown(t *testing.T) {
	t.Helper()
	p := c.pending()
	p.TurnID = "call-9"
	c.state(t, c.w.Stopped.ID, observe.UnstickState{PendingWake: p})
}

func (c *cut) breakJob(t *testing.T) {
	t.Helper()
	writeFile(t, claudePath(c, "jobs", "88888888", "state.json"), "{")
}

func (c *cut) breakState(t *testing.T, id string) {
	t.Helper()
	writeFile(t, filepath.Join(observe.UnstickDir(c.w.Home), id+".json"), "{")
}

func (c *cut) breakMarker(t *testing.T) {
	t.Helper()
	writeFile(t, filepath.Join(hostdir.ObserverWatchedDir(c.w.Home), midID+".json"), "{")
}

// More than one thing can keep niwa from telling. The reason names what a person
// can repair whatever else is in the way, before the rest, and no removal beside it.
func TestOwedWakes_WhatCanBeRepairedIsNamed(t *testing.T) {
	brokenJob := filepath.Join("jobs", "88888888", "state.json")
	const (
		stateUnread = "the watcher's state file can't be read"
		brokenLine  = "a line of its transcript doesn't parse"
		mayBeOver   = "but this may say it's over"
	)
	kases := map[string]struct {
		set func(t *testing.T, c *cut)
		// says is what the reason has to say, in this order.
		says []string
		// left is whether the last of them has no room even at 30.
		left bool
	}{
		"its state file, and a transcript with a broken line": {set: func(t *testing.T, c *cut) {
			c.movedOn(t)
			c.brokenLine(t)
			c.breakState(t, strayID)
		}, says: []string{stateUnread, brokenLine}},
		"its state file, and a job entry": {set: func(t *testing.T, c *cut) {
			c.movedOn(t)
			c.breakState(t, strayID)
			c.breakJob(t)
		}, says: []string{stateUnread, brokenJob}, left: true},
		"its state file, for a session of this instance, and a job entry": {set: func(t *testing.T, c *cut) {
			c.breakState(t, c.w.Stopped.ID)
			c.breakJob(t)
		}, says: []string{stateUnread, brokenJob}, left: true},
		"another transcript, beside a wake that counts": {set: func(t *testing.T, c *cut) {
			c.owe(t, c.w.Stopped.ID)
			c.unreadIn(t, c.w.Running.Dir, c.w.Stopped.ID)
		}, says: []string{owes, mayBeOver, "its transcript can't be read"}},
		"a job entry, beside a wake that counts": {set: func(t *testing.T, c *cut) {
			c.owe(t, c.w.Stopped.ID)
			c.breakJob(t)
		}, says: []string{owes, mayBeOver, brokenJob}},
		"a job entry, beside a wake niwa gave up on": {set: func(t *testing.T, c *cut) {
			c.state(t, c.w.Stopped.ID, observe.UnstickState{DroppedWake: c.dropped()})
			c.breakJob(t)
		}, says: []string{gaveUp, mayBeOver, brokenJob}},
		"a job entry, beside a mark whose stop may not have been niwa's": {set: func(t *testing.T, c *cut) {
			d := c.dropped()
			d.Why = observe.DropTurnUnproven
			c.state(t, c.w.Stopped.ID, observe.UnstickState{DroppedWake: d})
			c.breakJob(t)
		}, says: []string{noTurn, mayBeOver, brokenJob}},
		"a job entry, beside a turn that can't be told": {set: func(t *testing.T, c *cut) {
			c.turnUnknown(t)
			c.breakJob(t)
		}, says: []string{turnOpen, brokenJob}},
		"the jobs folder, beside a turn that can't be told": {set: func(t *testing.T, c *cut) {
			c.turnUnknown(t)
			remove(t, claudePath(c, "jobs"))
			writeFile(t, claudePath(c, "jobs"), "not a folder")
		}, says: []string{turnOpen, "a folder of Claude Code's records can't be read", filepath.Join(".claude", "jobs")}},
		"a marker, with every session of this instance owed a wake": {set: func(t *testing.T, c *cut) {
			c.owe(t, c.w.Stopped.ID)
			c.breakMarker(t)
		}, says: []string{owes, mayBeOver, midID + ".json"}},
		"the folder of state files, with every session of this instance owed a wake": {set: func(t *testing.T, c *cut) {
			c.owe(t, c.w.Stopped.ID)
			removalpass.SetStateIDs(t, func(string, func(string) ([]string, error)) ([]string, error) {
				return nil, errors.New("the state files can't be listed")
			})
		}, says: []string{owes, mayBeOver, "the state files can't be listed"}},
		"a launch record, and a transcript with a broken line": {set: func(t *testing.T, c *cut) {
			c.movedOn(t)
			c.brokenLine(t)
			breakLaunch(t, c.w.Stopped)
		}, says: []string{unplaced, launchName, brokenLine}, left: true},
		"a job entry, and a transcript with a broken line": {set: func(t *testing.T, c *cut) {
			c.movedOn(t)
			c.brokenLine(t)
			c.breakJob(t)
		}, says: []string{unplaced, brokenJob, brokenLine}},
		"a job entry, with Claude Code's folders set to another place": {set: func(t *testing.T, c *cut) {
			c.stray(t)
			c.configElsewhere(t)
			writeFile(t, filepath.Join(filepath.Dir(c.w.Home), "moved", "jobs", "88888888", "state.json"), "{")
		}, says: []string{unplaced, brokenJob, claudeconfig.EnvVar + " is set"}},
	}
	for _, n := range []int{30, 62, 110} {
		for name, k := range kases {
			t.Run(fmt.Sprintf("%s, %d", name, n), func(t *testing.T) {
				fixturews.TempOfLength(t, n)
				w := fixturews.New(t)
				w.Use(t)
				c := newCut(t, w)
				k.set(t, c)
				items := removalpass.OwedWakeItems(w.Root, w.Stopped.Dir)
				if len(items) != 1 {
					t.Fatalf("the items are %+v, want one", items)
				}
				reason := items[0].Reason
				if !items[0].Repair {
					t.Errorf("the item isn't one to repair: %s", reason)
				}
				rest := reason
				// Of two things in the way the second may not fit beside the first.
				// TestOwedWakes_TheNextRunNamesTheRest has what the next run says then.
				two := k.says[0] == stateUnread || k.says[0] == unplaced
				for i, says := range k.says {
					if says == launchName {
						says = filepath.Base(launchPath(w.Stopped))
					}
					if says == brokenJob && n > 30 {
						says = "state.json"
					}
					_, after, found := strings.Cut(rest, says)
					if !found && (n > 30 || k.left) && two && i == len(k.says)-1 {
						break
					}
					if !found {
						t.Fatalf("the reason doesn't say %q in its place:\n%s", says, reason)
					}
					rest = after
				}
				if strings.Contains(reason, "niwa destroy") || strings.Contains(reason, "by hand") {
					t.Errorf("the reason names a removal beside a repair:\n%s", reason)
				}
				if (n < 110 || k.says[0] != stateUnread) && len([]rune(reason)) >= removalpass.VerdictEvidenceMax {
					t.Errorf("the reason was cut:\n%s", reason)
				}
			})
		}
	}
}

// Where the reason has no room to say that more is in the way, the next run names it
// all the same, once the first thing is repaired.
func TestOwedWakes_TheNextRunNamesTheRest(t *testing.T) {
	const brokenLine = "a line of its transcript doesn't parse"
	for name, k := range map[string]struct {
		n int
		// first is the file to repair first, and rest what the next run has to name.
		first func(c *cut) string
		rest  string
	}{
		"a launch record": {30, func(c *cut) string { return launchPath(c.w.Stopped) }, brokenLine},
		"its state file": {110, func(c *cut) string {
			return filepath.Join(observe.UnstickDir(c.w.Home), strayID+".json")
		}, brokenLine},
	} {
		t.Run(name, func(t *testing.T) {
			fixturews.TempOfLength(t, k.n)
			w := fixturews.New(t)
			w.Use(t)
			c := newCut(t, w)
			c.movedOn(t)
			c.brokenLine(t)
			first := k.first(c)
			whole, err := os.ReadFile(first)
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, first, "{")
			ask := func() string {
				t.Helper()
				items := removalpass.OwedWakeItems(w.Root, w.Stopped.Dir)
				if len(items) != 1 {
					t.Fatalf("the items are %+v, want one", items)
				}
				return items[0].Reason
			}
			if reason := ask(); !strings.Contains(reason, filepath.Base(first)) || strings.Contains(reason, k.rest) || strings.Contains(reason, "more is named") {
				t.Fatalf("the reason has to name %s alone, without a word on the rest:\n%s", filepath.Base(first), reason)
			}
			writeFile(t, first, string(whole))
			if reason := ask(); !strings.Contains(reason, k.rest) {
				t.Errorf("the next run doesn't say %q:\n%s", k.rest, reason)
			}
		})
	}
}

// launchName stands for the name of the stopped session's launch record.
const launchName = "<launch record>"

// Beside a wake that counts, what nobody can repair isn't worth naming.
func TestOwedWakes_OnlyARepairIsNamedBesideAWakeThatCounts(t *testing.T) {
	w := fixturews.New(t)
	w.Use(t)
	c := newCut(t, w)
	c.owe(t, w.Stopped.ID)
	items := removalpass.OwedWakeItems(w.Root, w.Stopped.Dir)
	if len(items) != 1 || items[0].Repair || !strings.Contains(items[0].Reason, owes) || strings.Contains(items[0].Reason, "may say") {
		t.Errorf("the items are %+v, want one that says no more than %q", items, owes)
	}
}
