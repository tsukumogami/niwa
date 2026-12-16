package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/watch"
)

// decideStopProbe counts what decide's stop step does through the seams: the
// claude stop call and the process listings.
type decideStopProbe struct {
	stops, listings int
}

// probeDecideStop gives the fixture's record a short id, so the stop step
// calls claude stop, and counts the stop and the listings. onStop runs inside
// the stand-in claude stop, as the session's last act before it ends.
func probeDecideStop(t *testing.T, f *watchDecideFixture, onStop func()) *decideStopProbe {
	t.Helper()
	f.rec.ShortID = "a1b2c3d4"
	if err := watch.SaveStagedRecord(f.root, f.rec); err != nil {
		t.Fatal(err)
	}
	p := &decideStopProbe{}
	stopSessionFunc = func(context.Context, string) error {
		p.stops++
		if onStop != nil {
			onStop()
		}
		return nil
	}
	decideListProcesses = func(context.Context, string, string) *removal.Listing {
		p.listings++
		return &removal.Listing{}
	}
	return p
}

// recordBytes is the staged record's file as it is on disk.
func (f *watchDecideFixture) recordBytes(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(f.root, ".niwa", "watch", decideTestHandle+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// A decide refused as store-tampered for tampering that is already there
// when it starts must refuse before the stop: the session keeps running, no
// process is listed or killed, the record is unchanged, and the refusal says
// the session was left running.
func TestDecideTamperRefusalBeforeTheStop(t *testing.T) {
	cases := map[string]func(t *testing.T, f *watchDecideFixture){
		"settings digest changed": func(t *testing.T, f *watchDecideFixture) {
			f.rec.SettingsDigest = "0000"
			if err := watch.SaveStagedRecord(f.root, f.rec); err != nil {
				t.Fatal(err)
			}
		},
		"a file added to the instance's settings": func(t *testing.T, f *watchDecideFixture) {
			writeDecideFile(t, filepath.Join(f.inst, ".claude", "extra.json"), "{}")
		},
		"answer aimed already": func(t *testing.T, f *watchDecideFixture) {
			writeDecideFile(t, filepath.Join(f.store.Live, "sessions", decideTestRaiser, "ctx", "koto", "aimed", "a1"), "{}")
		},
	}
	for name, tamper := range cases {
		for _, verb := range []string{"accept", "discard"} {
			t.Run(name+"/"+verb, func(t *testing.T) {
				f := setupDecide(t)
				probe := probeDecideStop(t, f, nil)
				tamper(t, f)
				before := f.recordBytes(t)

				_, _, err := runDecide(t, false, decideTestHandle, verb)
				if decideWord(err) != decideStoreTampered {
					t.Fatalf("err = %v, want store-tampered", err)
				}
				if probe.stops != 0 || probe.listings != 0 || len(f.kills) != 0 {
					t.Errorf("a decide refused as store-tampered has already been stopped: %d claude stop call(s), %d process listing(s), kills %v",
						probe.stops, probe.listings, f.kills)
				}
				if after := f.recordBytes(t); !bytes.Equal(before, after) {
					t.Errorf("the refusal changed the staged record:\nbefore %s\nafter  %s", before, after)
				}
				if !strings.Contains(err.Error(), "the session was left running") {
					t.Errorf("the refusal doesn't say the session was left running: %v", err)
				}
				f.assertKotoEnv(t)
				f.assertNothingRecorded(t)
			})
		}
	}
}

// Tampering made while the session is being stopped is still refused by
// the check that runs on the stopped session. That refusal comes after the
// stop, so it leaves the record unchanged and says the session was stopped.
func TestDecideTamperRefusalAfterTheStop(t *testing.T) {
	for _, verb := range []string{"accept", "discard"} {
		t.Run(verb, func(t *testing.T) {
			f := setupDecide(t)
			probe := probeDecideStop(t, f, func() {
				writeDecideFile(t, filepath.Join(f.inst, ".claude", "extra.json"), "{}")
			})
			before := f.recordBytes(t)

			_, _, err := runDecide(t, false, decideTestHandle, verb)
			if decideWord(err) != decideStoreTampered {
				t.Fatalf("err = %v, want store-tampered", err)
			}
			if probe.stops != 1 || probe.listings == 0 {
				t.Errorf("stop calls = %d, listings = %d; want the session stopped once and confirmed", probe.stops, probe.listings)
			}
			if after := f.recordBytes(t); !bytes.Equal(before, after) {
				t.Errorf("the refusal changed the staged record:\nbefore %s\nafter  %s", before, after)
			}
			if !strings.Contains(err.Error(), "the session was stopped") || !strings.Contains(err.Error(), "its record is unchanged") {
				t.Errorf("the refusal doesn't say the session was stopped and its record is unchanged: %v", err)
			}
			f.assertKotoEnv(t)
			f.assertNothingRecorded(t)
		})
	}
}
