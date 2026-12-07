package activity

import (
	"testing"
	"time"
)

// A scan records where its read began, and a checkpoint saved while the
// person's turn was still in reach carries it past the read.
func TestScanStartAndCheckpoint(t *testing.T) {
	const max = 64 << 10
	early := line(opening, "human", "human", "go") + line("2026-12-07T10:01:00Z", "human", "human", "typed early")
	half := filler(max / 2) // a little over half the read

	// The checkpoint is saved on a whole read, past the person's turn.
	p := writeTranscript(t, early+half)
	res, err := Scan(p, max)
	if err != nil || res.Start != 0 || !res.Whole {
		t.Fatalf("whole read: start %d whole %v err %v", res.Start, res.Whole, err)
	}
	a := Resolve(res, readNow)
	if a.State != StateAt {
		t.Fatalf("got %+v, want at", a)
	}
	saved := a.At
	cp := &Checkpoint{LastPersonAt: &saved, ScannedSize: res.Size}

	// Grown past the read, by less than the read: the tail starts after the
	// person's turn but before the checkpoint, so the checkpoint holds.
	p = writeTranscript(t, early+half+half)
	if res, err = Scan(p, max); err != nil {
		t.Fatal(err)
	}
	if res.Whole || res.Start != res.Size-max || res.Start > cp.ScannedSize || res.Start < int64(len(early)) {
		t.Fatalf("fixture: size %d start %d checkpoint %d early %d", res.Size, res.Start, cp.ScannedSize, len(early))
	}
	if plain := Resolve(res, readNow); plain.Reason != ReasonBeyondRead {
		t.Fatalf("without the checkpoint got %+v, want beyond-read", plain)
	}
	if got := ApplyCheckpoint(Resolve(res, readNow), res, cp); got.State != StateAt || !got.At.Equal(saved) {
		t.Errorf("got %+v, want the checkpoint's time", got)
	}

	// Grown by more than the read: beyond-read.
	p = writeTranscript(t, early+half+filler(2*max))
	if res, err = Scan(p, max); err != nil {
		t.Fatal(err)
	}
	if got := ApplyCheckpoint(Resolve(res, readNow), res, cp); got.State != StateUnknown || got.Reason != ReasonBeyondRead {
		t.Errorf("got %+v, want unknown beyond-read", got)
	}
}

func TestApplyCheckpoint(t *testing.T) {
	person := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	tail := person.Add(time.Hour)
	beyond := Activity{State: StateUnknown, Reason: ReasonBeyondRead}
	// A tail read from offset 1000 of a 9000-byte transcript.
	res := Result{Size: 9000, Start: 1000}

	cases := []struct {
		name string
		a    Activity
		res  Result
		cp   *Checkpoint
		want Activity
	}{
		{"no checkpoint", beyond, res, nil, beyond},
		{"checkpoint inside the tail gives its time", beyond, res, &Checkpoint{LastPersonAt: &person, ScannedSize: 4000}, Activity{State: StateAt, At: person}},
		{"checkpoint at the tail's start", beyond, res, &Checkpoint{LastPersonAt: &person, ScannedSize: 1000}, Activity{State: StateAt, At: person}},
		{"checkpoint at the end", beyond, res, &Checkpoint{LastPersonAt: &person, ScannedSize: 9000}, Activity{State: StateAt, At: person}},
		{"checkpoint of none gives none", beyond, res, &Checkpoint{ScannedSize: 4000}, Activity{State: StateNone}},
		{"checkpoint before the tail leaves beyond-read", beyond, res, &Checkpoint{LastPersonAt: &person, ScannedSize: 999}, beyond},
		{"checkpoint past the transcript is ignored", beyond, res, &Checkpoint{LastPersonAt: &person, ScannedSize: 9001}, beyond},
		{"a person in the tail wins", Activity{State: StateAt, At: tail}, res, &Checkpoint{LastPersonAt: &person, ScannedSize: 4000}, Activity{State: StateAt, At: tail}},
		{"an ambiguous claim stays", Activity{State: StateUnknown, Reason: ReasonAmbiguousClaim}, res, &Checkpoint{LastPersonAt: &person, ScannedSize: 4000}, Activity{State: StateUnknown, Reason: ReasonAmbiguousClaim}},
		{"a whole read's none stays", Activity{State: StateNone}, Result{Size: 10, Whole: true}, &Checkpoint{LastPersonAt: &person, ScannedSize: 5}, Activity{State: StateNone}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ApplyCheckpoint(c.a, c.res, c.cp)
			if got.State != c.want.State || got.Reason != c.want.Reason || !got.At.Equal(c.want.At) {
				t.Errorf("got %+v, want %+v", got, c.want)
			}
		})
	}
}
