package observe

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/hostdir"
)

// seedRecord writes 200 stops, cantTell of them can't tell, to home's record
// on the day of at, so the accuracy summary has a record to score.
func seedRecord(t *testing.T, home string, at time.Time, cantTell int) []Stop {
	t.Helper()
	if err := hostdir.EnsureObserverTree(home); err != nil {
		t.Fatal(err)
	}
	stops := stopsN(MinStops, cantTell)
	values := make([]any, len(stops))
	for i, s := range stops {
		s.T = at.Add(-time.Hour + time.Duration(i)*time.Second)
		stops[i] = s
		values[i] = SessionLine{T: s.T, Kind: kindSession, Session: s.Session, Class: s.Class, Reason: "seeded", Watched: true}
	}
	data, err := encodeLines(values...)
	if err != nil {
		t.Fatal(err)
	}
	if err := appendRecord(hostdir.ObserverRecordDir(home), at, data); err != nil {
		t.Fatal(err)
	}
	return stops
}

// regress plants a case on a session that never stopped, so the planted
// condition fails until the case is judged.
func regress(t *testing.T, home string, now time.Time) {
	t.Helper()
	if _, err := Plant(home, "ffffffff-0000-4000-8000-00000000ffff", ClassQuestionDialog, now); err != nil {
		t.Fatal(err)
	}
}

func noMarker(t *testing.T, home string) {
	t.Helper()
	if _, err := os.Lstat(ArmedPath(home)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("an armed marker is in place (%v)", err)
	}
}

var armAt = time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

// testArmedBy is who the tests arm their hosts as.
var testArmedBy = ArmedBy{User: "arming-user", Principal: "arming-principal", Attribution: attribution.Attribution{Kind: attribution.Person, Evidence: "controlling terminal, no agent ancestor"}}

func TestArmRefusesEachFailingConditionAndWritesNothing(t *testing.T) {
	for _, c := range []struct {
		name string
		seed func(t *testing.T, home string)
		want string
	}{
		{"no stops", func(t *testing.T, home string) {
			if err := hostdir.EnsureObserverTree(home); err != nil {
				t.Fatal(err)
			}
		}, condStops},
		{"a planted case unjudged", func(t *testing.T, home string) {
			seedRecord(t, home, armAt, 0)
			regress(t, home, armAt)
		}, condPlanted},
		{"two stops corrected", func(t *testing.T, home string) {
			stops := seedRecord(t, home, armAt, 0)
			for _, s := range stops[:2] {
				if _, err := Correct(home, s.Session, s.T, ClassTurnEndedIdle, "", armAt); err != nil {
					t.Fatal(err)
				}
			}
		}, condCorrected},
		{"41 stops can't tell", func(t *testing.T, home string) {
			seedRecord(t, home, armAt, 41)
		}, condCantTell},
	} {
		t.Run(c.name, func(t *testing.T) {
			home := t.TempDir()
			c.seed(t, home)
			_, err := Arm(home, true, testArmedBy, nil, armAt)
			var refusal *ArmRefusal
			if !errors.As(err, &refusal) {
				t.Fatalf("arm = %v, want a refusal", err)
			}
			// An empty record also fails the corrected condition, since
			// none of no stops is fewer than 1 in 100.
			if len(refusal.Failing) == 0 || refusal.Failing[0] != c.want || refusal.MissingGuard {
				t.Fatalf("refusal = %+v, want %q failing first", refusal, c.want)
			}
			if c.want != condStops && len(refusal.Failing) != 1 {
				t.Fatalf("refusal = %+v, want only %q failing", refusal, c.want)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("the refusal doesn't name %q: %v", c.want, err)
			}
			noMarker(t, home)
		})
	}
}

func TestArmRefusalNamesEveryFailingCondition(t *testing.T) {
	home := t.TempDir()
	if err := hostdir.EnsureObserverTree(home); err != nil {
		t.Fatal(err)
	}
	regress(t, home, armAt)
	_, err := Arm(home, false, testArmedBy, nil, armAt)
	for _, want := range []string{condStops, condPlanted, GuardFlag} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("the refusal doesn't name %q: %v", want, err)
		}
	}
	noMarker(t, home)
}

func TestArmRefusesWithoutTheGuardFlag(t *testing.T) {
	home := t.TempDir()
	seedRecord(t, home, armAt, 0)
	_, err := Arm(home, false, testArmedBy, nil, armAt)
	var refusal *ArmRefusal
	if !errors.As(err, &refusal) || !refusal.MissingGuard || len(refusal.Failing) != 0 {
		t.Fatalf("arm = %v, want a refusal for the missing flag alone", err)
	}
	if !strings.Contains(err.Error(), GuardFlag) {
		t.Fatalf("the refusal doesn't name %s: %v", GuardFlag, err)
	}
	noMarker(t, home)
}

func TestArmWritesAPrivateMarker(t *testing.T) {
	home := t.TempDir()
	seedRecord(t, home, armAt, 0)
	a, err := Arm(home, true, testArmedBy, nil, armAt)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(ArmedPath(home))
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("the marker has mode %04o, want 0600", perm)
	}
	data, _ := os.ReadFile(ArmedPath(home))
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	summary, _ := raw["summary"].(map[string]any)
	if raw["schema"] != ArmedSchema || raw["guard_ack"] != true || raw["armed_at"] != armAt.Format(time.RFC3339Nano) || summary["pass"] != true || summary["stops"] != float64(MinStops) {
		t.Fatalf("marker = %s", data)
	}
	by, _ := raw["armed_by"].(map[string]any)
	if by["user"] != testArmedBy.User || by["principal"] != testArmedBy.Principal {
		t.Fatalf("the marker doesn't name who armed it: %s", data)
	}
	if attr, _ := by["attribution"].(map[string]any); attr["kind"] != "person" || attr["evidence"] != testArmedBy.Attribution.Evidence {
		t.Fatalf("the marker doesn't record armed_by.attribution as a person: %s", data)
	}
	got, err := ReadArmed(home)
	if err != nil || !got.ArmedAt.Equal(a.ArmedAt) || got.ArmedBy != testArmedBy {
		t.Fatalf("ReadArmed = %+v, %v", got, err)
	}
}

// A host is armed only by someone niwa can name: Arm refuses a user it can't
// name, writing nothing.
func TestArmRefusesWithNoUserToName(t *testing.T) {
	home := t.TempDir()
	seedRecord(t, home, armAt, 0)
	if _, err := Arm(home, true, ArmedBy{Principal: "p"}, nil, armAt); err == nil {
		t.Fatal("armed with no user named")
	}
	noMarker(t, home)
}

// Only a person arms a host: Arm refuses an attribution that isn't a person,
// writing nothing, even when every other condition holds.
func TestArmRefusesAnAttributionThatIsntAPerson(t *testing.T) {
	for name, attr := range map[string]attribution.Attribution{
		"none":                  {},
		"identified agent":      {Kind: attribution.Agent, Session: "a1a1a1a1-1111-4111-8111-a1a1a1a1a1a1", Evidence: "caller key"},
		"unidentified agent":    {Kind: attribution.Agent, Evidence: "agent ancestor"},
		"unknown":               {Kind: attribution.Unknown, Evidence: "no controlling terminal"},
		"a kind niwa never set": {Kind: "operator", Evidence: "x"},
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			seedRecord(t, home, armAt, 0)
			by := testArmedBy
			by.Attribution = attr
			asked := false
			if _, err := Arm(home, true, by, func() error { asked = true; return nil }, armAt); err == nil {
				t.Fatal("armed for a caller that isn't a person")
			}
			if asked {
				t.Error("asked a caller that isn't a person to confirm")
			}
			noMarker(t, home)
		})
	}
}

// Arm asks for its confirmation only once the record and the guard
// acknowledgement pass, writes nothing when the confirmation fails, and
// writes the marker when it succeeds.
func TestArmConfirmsBeforeWriting(t *testing.T) {
	home := t.TempDir()
	asked := 0
	confirm := func(err error) func() error { return func() error { asked++; return err } }
	if err := hostdir.EnsureObserverTree(home); err != nil {
		t.Fatal(err)
	}
	if _, err := Arm(home, true, testArmedBy, confirm(nil), armAt); err == nil {
		t.Fatal("armed on an empty record")
	}
	seedRecord(t, home, armAt, 0)
	if _, err := Arm(home, false, testArmedBy, confirm(nil), armAt); err == nil {
		t.Fatal("armed without the guard acknowledgement")
	}
	if asked != 0 {
		t.Fatalf("asked to confirm %d times for arms the record or the flag refused", asked)
	}
	notTyped := errors.New("the code typed didn't match")
	if _, err := Arm(home, true, testArmedBy, confirm(notTyped), armAt); !errors.Is(err, notTyped) {
		t.Fatalf("Arm with a failed confirmation = %v, want it", err)
	}
	noMarker(t, home)
	if _, err := Arm(home, true, testArmedBy, confirm(nil), armAt); err != nil {
		t.Fatal(err)
	}
	if asked != 2 {
		t.Fatalf("asked to confirm %d times, want 2", asked)
	}
	if _, err := ReadArmed(home); err != nil {
		t.Fatalf("the confirmed marker doesn't read: %v", err)
	}
}

func TestDisarmRemovesTheMarkerAndIsQuietWithNone(t *testing.T) {
	home := t.TempDir()
	if err := Disarm(home); err != nil {
		t.Fatalf("disarm with no marker: %v", err)
	}
	seedRecord(t, home, armAt, 0)
	if _, err := Arm(home, true, testArmedBy, nil, armAt); err != nil {
		t.Fatal(err)
	}
	if err := Disarm(home); err != nil {
		t.Fatal(err)
	}
	noMarker(t, home)
	if _, err := ReadArmed(home); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ReadArmed after disarm = %v", err)
	}
}

func TestAMarkerThatIsntWholeReadsAsUnarmed(t *testing.T) {
	at := `"` + armAt.Format(time.RFC3339Nano) + `"`
	by := `,"armed_by":{"user":"u","attribution":{"kind":"person","evidence":"controlling terminal, no agent ancestor"}}`
	// The marker every case below breaks one part of reads as armed whole.
	whole := hostdirHome(t)
	if err := os.WriteFile(ArmedPath(whole), []byte(`{"schema":"`+ArmedSchema+`","armed_at":`+at+`,"guard_ack":true`+by+`}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadArmed(whole); err != nil {
		t.Fatalf("the whole marker reads as unarmed: %v", err)
	}
	head := `{"schema":"` + ArmedSchema + `","armed_at":` + at + `,"guard_ack":true`
	for name, body := range map[string]string{
		// A marker niwa wrote before it recorded the attribution.
		"written before the upgrade": head + `,"armed_by":{"user":"u","principal":"p"}}`,
		"attribution null":           head + `,"armed_by":{"user":"u","attribution":null}}`,
		"attribution no kind":        head + `,"armed_by":{"user":"u","attribution":{"evidence":"e"}}}`,
		"attribution an agent":       head + `,"armed_by":{"user":"u","attribution":{"kind":"agent","session":"a1a1a1a1-1111-4111-8111-a1a1a1a1a1a1","evidence":"caller key"}}}`,
		"attribution unknown":        head + `,"armed_by":{"user":"u","attribution":{"kind":"unknown","evidence":"no controlling terminal"}}}`,
		"attribution Person":         head + `,"armed_by":{"user":"u","attribution":{"kind":"Person","evidence":"e"}}}`,
		"doesn't parse":              `{"schema":`,
		"another schema":             `{"schema":"niwa.observe.armed/v2","armed_at":` + at + `,"guard_ack":true` + by + `}`,
		"no guard_ack":               `{"schema":"` + ArmedSchema + `","armed_at":` + at + by + `}`,
		"guard_ack false":            `{"schema":"` + ArmedSchema + `","armed_at":` + at + `,"guard_ack":false` + by + `}`,
		"no armed_at":                `{"schema":"` + ArmedSchema + `","guard_ack":true` + by + `}`,
		"no armed_by":                `{"schema":"` + ArmedSchema + `","armed_at":` + at + `,"guard_ack":true}`,
		"armed_by no user":           `{"schema":"` + ArmedSchema + `","armed_at":` + at + `,"guard_ack":true,"armed_by":{"principal":"p"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			home := hostdirHome(t)
			if err := os.WriteFile(ArmedPath(home), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := ReadArmed(home); err == nil {
				t.Fatal("the marker read as armed")
			}
		})
	}
}

func TestAMarkerOthersCanReachReadsAsUnarmed(t *testing.T) {
	home := t.TempDir()
	seedRecord(t, home, armAt, 0)
	if _, err := Arm(home, true, testArmedBy, nil, armAt); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(ArmedPath(home), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadArmed(home); err == nil {
		t.Fatal("a marker others can read read as armed")
	}
}

// hostdirHome is a home with the observer's tree in place.
func hostdirHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	if err := hostdir.EnsureObserverTree(home); err != nil {
		t.Fatal(err)
	}
	return home
}
