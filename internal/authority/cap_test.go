package authority

import (
	"errors"
	"testing"
)

func capTestRecord() Record {
	return Record{Grant: []GrantEntry{
		{Authority: MergePR, Sources: []Source{SourceDispatch}},
		{Authority: CloseIssue, Sources: []Source{SourceDispatch, RoleSource("coordinator")}},
	}}
}

func TestCapByDispatcherNilCapLimitsNothing(t *testing.T) {
	if _, err := CapByDispatcher(capTestRecord(), Request{}, nil); err != nil {
		t.Errorf("a nil cap refused: %v", err)
	}
}

func TestCapByDispatcherAllowsWhatTheDispatcherHolds(t *testing.T) {
	cap := &DispatcherCap{DispatchID: "3c803591-4c01-486f-a927-f96ec399d6a7", Held: []Authority{MergePR, CloseIssue, CutRelease}}
	if _, err := CapByDispatcher(capTestRecord(), Request{}, cap); err != nil {
		t.Errorf("refused a grant inside the cap: %v", err)
	}
	if _, err := CapByDispatcher(Record{}, Request{}, &DispatcherCap{DispatchID: cap.DispatchID}); err != nil {
		t.Errorf("refused an empty grant under an empty cap: %v", err)
	}
}

func TestCapByDispatcherNamesEveryWiderAuthority(t *testing.T) {
	cap := &DispatcherCap{DispatchID: "3c803591-4c01-486f-a927-f96ec399d6a7", Held: []Authority{MergePR}}
	_, err := CapByDispatcher(capTestRecord(), Request{}, cap)
	var wider *WiderThanDispatcherError
	if !errors.As(err, &wider) {
		t.Fatalf("err = %v, want *WiderThanDispatcherError", err)
	}
	want := "authority close-issue (requested by --grant, role coordinator) is wider than the dispatcher's grant: the dispatcher holds merge-pr (dispatch 3c803591-4c01-486f-a927-f96ec399d6a7)"
	if err.Error() != want {
		t.Errorf("message =\n%s\nwant\n%s", err.Error(), want)
	}
}

func TestCapByDispatcherHoldingNothing(t *testing.T) {
	for _, tc := range []struct {
		name string
		cap  DispatcherCap
		want string
	}{
		{"a record that grants nothing", DispatcherCap{DispatchID: "3c803591-4c01-486f-a927-f96ec399d6a7"},
			"authority merge-pr (requested by --grant) is wider than the dispatcher's grant: the dispatcher holds none (dispatch 3c803591-4c01-486f-a927-f96ec399d6a7)"},
		{"a missing record", DispatcherCap{DispatchID: "3c803591-4c01-486f-a927-f96ec399d6a7", Missing: true},
			"authority merge-pr (requested by --grant) is wider than the dispatcher's grant: the dispatcher's record is missing or can't be used, so it holds none (dispatch 3c803591-4c01-486f-a927-f96ec399d6a7)"},
		{"a stripped caller", DispatcherCap{Stripped: "no calling session resolves"},
			"authority merge-pr (requested by --grant) is wider than the dispatcher's grant: the dispatcher holds none: no calling session resolves"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := Record{Grant: []GrantEntry{{Authority: MergePR, Sources: []Source{SourceDispatch}}}}
			_, err := CapByDispatcher(rec, Request{}, &tc.cap)
			if err == nil || err.Error() != tc.want {
				t.Errorf("err = %v\nwant %s", err, tc.want)
			}
		})
	}
}

const capTestDispatch = "3c803591-4c01-486f-a927-f96ec399d6a7"

func levelPtr(l Level) *Level { return &l }

// TestCapByDispatcherRefusesAWiderLevel: a --level wider than the
// dispatcher's is refused, naming the requested level, the dispatcher's and
// its dispatch; a missing record or a stripped caller holds the child to
// strict.
func TestCapByDispatcherRefusesAWiderLevel(t *testing.T) {
	strict := DispatcherCap{DispatchID: capTestDispatch, Level: levelPtr(Strict)}
	for _, tc := range []struct {
		name  string
		cap   DispatcherCap
		level Level
		want  string
	}{
		{"supervised under strict", strict, Supervised,
			"--level supervised is wider than the dispatcher's level: the dispatcher is at strict (dispatch " + capTestDispatch + ")"},
		{"autonomous under strict", strict, Autonomous,
			"--level autonomous is wider than the dispatcher's level: the dispatcher is at strict (dispatch " + capTestDispatch + ")"},
		{"autonomous under supervised", DispatcherCap{DispatchID: capTestDispatch, Level: levelPtr(Supervised)}, Autonomous,
			"--level autonomous is wider than the dispatcher's level: the dispatcher is at supervised (dispatch " + capTestDispatch + ")"},
		{"a missing record holds the child to strict", DispatcherCap{DispatchID: capTestDispatch, Missing: true}, Supervised,
			"--level supervised is wider than the dispatcher's level: the dispatcher's record is missing or can't be used, so it is held to strict (dispatch " + capTestDispatch + ")"},
		{"a stripped caller holds the child to strict", DispatcherCap{Stripped: "no calling session resolves"}, Supervised,
			"--level supervised is wider than the dispatcher's level: the dispatcher is held to strict: no calling session resolves"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := Record{Level: tc.level, LevelSource: LayerFlag, Grant: []GrantEntry{}}
			_, err := CapByDispatcher(rec, Request{Level: levelPtr(tc.level)}, &tc.cap)
			var wider *WiderThanDispatcherError
			if !errors.As(err, &wider) || wider.Level == nil || *wider.Level != tc.level {
				t.Fatalf("err = %v, want *WiderThanDispatcherError naming --level %s", err, tc.level)
			}
			if err.Error() != tc.want {
				t.Errorf("message =\n%s\nwant\n%s", err.Error(), tc.want)
			}
		})
	}
}

// TestCapByDispatcherLevelAndGrantTogether: a request wider on both counts
// names the level first, then every authority.
func TestCapByDispatcherLevelAndGrantTogether(t *testing.T) {
	cap := &DispatcherCap{DispatchID: capTestDispatch, Held: []Authority{MergePR}, Level: levelPtr(Strict)}
	_, err := CapByDispatcher(capTestRecord(), Request{Level: levelPtr(Supervised)}, cap)
	want := "--level supervised is wider than the dispatcher's level: the dispatcher is at strict (dispatch " + capTestDispatch + ")\n" +
		"authority close-issue (requested by --grant, role coordinator) is wider than the dispatcher's grant: the dispatcher holds merge-pr (dispatch " + capTestDispatch + ")"
	if err == nil || err.Error() != want {
		t.Errorf("err = %v\nwant\n%s", err, want)
	}
}

// TestCapByDispatcherLevelInsideTheCap: a --level at or narrower than the
// dispatcher's is kept as asked, with its flag source.
func TestCapByDispatcherLevelInsideTheCap(t *testing.T) {
	for _, tc := range []struct{ cap, asked Level }{
		{Strict, Strict}, {Supervised, Strict}, {Supervised, Supervised}, {Autonomous, Autonomous},
	} {
		rec := Record{Level: tc.asked, LevelSource: LayerFlag, Grant: []GrantEntry{}}
		got, err := CapByDispatcher(rec, Request{Level: levelPtr(tc.asked)}, &DispatcherCap{DispatchID: capTestDispatch, Level: levelPtr(tc.cap)})
		if err != nil {
			t.Errorf("--level %s under %s refused: %v", tc.asked, tc.cap, err)
			continue
		}
		if got.Level != tc.asked || got.LevelSource != LayerFlag {
			t.Errorf("--level %s under %s: level %s from %s, want %s from flag", tc.asked, tc.cap, got.Level, got.LevelSource, tc.asked)
		}
	}
}

// TestCapByDispatcherNoLevelTakesTheNarrower: with no --level the child runs
// at the narrower of what resolved and the dispatcher's level. Only when the
// dispatcher's is narrower does the level source become dispatcher.
func TestCapByDispatcherNoLevelTakesTheNarrower(t *testing.T) {
	for _, tc := range []struct {
		name     string
		resolved Level
		cap      DispatcherCap
		want     Level
		wantSrc  Layer
	}{
		{"a strict dispatcher narrows supervised", Supervised, DispatcherCap{DispatchID: capTestDispatch, Level: levelPtr(Strict)}, Strict, LayerDispatcher},
		{"a supervised dispatcher narrows autonomous", Autonomous, DispatcherCap{DispatchID: capTestDispatch, Level: levelPtr(Supervised)}, Supervised, LayerDispatcher},
		{"an equal level keeps its source", Strict, DispatcherCap{DispatchID: capTestDispatch, Level: levelPtr(Strict)}, Strict, LayerWorkspace},
		{"a wider dispatcher leaves it", Strict, DispatcherCap{DispatchID: capTestDispatch, Level: levelPtr(Autonomous)}, Strict, LayerWorkspace},
		{"a missing record narrows to strict", Autonomous, DispatcherCap{DispatchID: capTestDispatch, Missing: true}, Strict, LayerDispatcher},
		{"a stripped caller narrows to strict", Supervised, DispatcherCap{Stripped: "no calling session resolves"}, Strict, LayerDispatcher},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := Record{Level: tc.resolved, LevelSource: LayerWorkspace, Grant: []GrantEntry{}}
			got, err := CapByDispatcher(rec, Request{}, &tc.cap)
			if err != nil {
				t.Fatalf("refused: %v", err)
			}
			if got.Level != tc.want || got.LevelSource != tc.wantSrc {
				t.Errorf("level %s from %s, want %s from %s", got.Level, got.LevelSource, tc.want, tc.wantSrc)
			}
		})
	}
}

// TestCapByDispatcherNilCapLeavesTheRecord: with no dispatcher the record
// comes back as resolved, so the root share alone caps a parentless dispatch.
func TestCapByDispatcherNilCapLeavesTheRecord(t *testing.T) {
	rec := Record{Level: Autonomous, LevelSource: LayerBuiltIn, Grant: []GrantEntry{}}
	got, err := CapByDispatcher(rec, Request{Level: levelPtr(Autonomous)}, nil)
	if err != nil || got.Level != Autonomous || got.LevelSource != LayerBuiltIn {
		t.Errorf("nil cap: level %s from %s, err %v; want the record unchanged", got.Level, got.LevelSource, err)
	}
}
