package observe

import (
	"strings"
	"testing"
)

const (
	wakeAlertSession = "a1b2c3d4-5555-4555-8555-555555555555"
	wakeAlertWait    = "w-3f9a1c2b7d4e"
)

// Each kind of wake alert names the short id, the host, the wait id and what
// the owner can do, is withheld and a first alert, and carries no more of
// the session id than its short form.
func TestWakeAlertText(t *testing.T) {
	cases := []struct {
		kind  string
		title string
		body  []string
	}{
		{WakeAlertOutcomeLost, "niwa: Session a1b2c3d4 on build-1 lost a wake", []string{"lost its wake for wait " + wakeAlertWait, "niwa retask delivers the turn by hand"}},
		{WakeAlertWakeLimit, "niwa: Session a1b2c3d4 on build-1 reached the wake limit", []string{"woken 10 times since a person last typed in it", wakeAlertWait, "until a person types in it"}},
		{WakeAlertRunningOverdue, "niwa: Session a1b2c3d4 on build-1 is still running with a met wait", []string{"still running past three passes", wakeAlertWait, "niwa retask", "niwa stop"}},
		{WakeAlertKeptUpOverdue, "niwa: Session a1b2c3d4 on build-1 is kept up by background work with a met wait", []string{"finished its turn", "background shell or Monitor", "past three passes", wakeAlertWait, "woken once its process ends", "niwa retask", "niwa stop"}},
		{WakeAlertAttachedOverdue, "niwa: Session a1b2c3d4 on build-1 has a terminal attached with a met wait", []string{"terminal attached past three passes", wakeAlertWait, "hasn't stopped it", "sent once the terminal closes", "would lose anything typed into that terminal"}},
		{WakeAlertAttachUnknownOverdue, "niwa: Session a1b2c3d4 on build-1 may have a terminal attached with a met wait", []string{wakeAlertWait, "couldn't tell whether a terminal is attached", "niwa wake status says what was read", "status record says no terminal is attached", "would lose anything typed into an attached terminal"}},
	}
	for _, tc := range cases {
		t.Run(tc.kind, func(t *testing.T) {
			a, ok := WakeAlert(tc.kind, wakeAlertSession, wakeAlertWait, "build-1")
			if !ok {
				t.Fatal("the kind isn't built")
			}
			if a.Title != tc.title {
				t.Errorf("title = %q, want %q", a.Title, tc.title)
			}
			if !strings.HasPrefix(a.Body, "Session a1b2c3d4 on build-1 ") {
				t.Errorf("body = %q, want it to name the short id and the host", a.Body)
			}
			for _, w := range tc.body {
				if !strings.Contains(a.Body, w) {
					t.Errorf("body = %q, want it to hold %q", a.Body, w)
				}
			}
			if !a.Withheld || a.Kind != AlertFirst {
				t.Errorf("alert = %+v, want a withheld first alert", a)
			}
			if strings.Contains(a.Title+a.Body, wakeAlertSession) {
				t.Errorf("the alert holds the whole session id: %+v", a)
			}
		})
	}
}

// The koto-unreadable alert gives the hold's age as time, the 6 minutes the
// pass waits before it alerts, never a count of passes, and names the
// follow-up command with the review's handle.
func TestWakeReviewAlertKotoUnreadableSaysSixMinutes(t *testing.T) {
	a, ok := WakeReviewAlert(WakeAlertKotoUnreadable, wakeAlertSession, wakeAlertWait, "acme-widget-7", "build-1")
	if !ok {
		t.Fatal("the kind isn't built")
	}
	for _, w := range []string{"couldn't be read for 6 minutes", wakeAlertWait, "niwa retask -- acme-widget-7 <text>"} {
		if !strings.Contains(a.Body, w) {
			t.Errorf("body = %q, want it to hold %q", a.Body, w)
		}
	}
	if strings.Contains(a.Body, "passes") {
		t.Errorf("body = %q counts passes, want the time", a.Body)
	}
}

// A kind that isn't one of the three builds nothing.
func TestWakeAlertUnknownKind(t *testing.T) {
	for _, kind := range []string{"", "running", "switch-off", "cleared"} {
		if a, ok := WakeAlert(kind, wakeAlertSession, wakeAlertWait, "h"); ok {
			t.Errorf("kind %q built %+v", kind, a)
		}
	}
}

// A host with control bytes or a long name is cleaned and cut, the title
// keeps to printable ASCII, and no host reads as an unnamed one.
func TestWakeAlertCleansTheHost(t *testing.T) {
	a, _ := WakeAlert(WakeAlertOutcomeLost, wakeAlertSession, wakeAlertWait, "h\x1b[31mé\x07"+strings.Repeat("x", 100))
	if strings.ContainsAny(a.Title+a.Body, "\x1b\x07") {
		t.Errorf("control bytes reached the alert: %q", a.Title+a.Body)
	}
	for _, r := range a.Title {
		if r < 0x20 || r >= 0x7f {
			t.Fatalf("title %q holds a byte outside printable ASCII", a.Title)
		}
	}
	if !strings.Contains(a.Body, cutMark) {
		t.Errorf("a long host wasn't cut: %q", a.Body)
	}
	a, _ = WakeAlert(WakeAlertOutcomeLost, wakeAlertSession, wakeAlertWait, "")
	if !strings.Contains(a.Title, "on an unnamed host") {
		t.Errorf("title with no host = %q", a.Title)
	}
}

// The builder takes no label and no item text, so none can reach the alert:
// what it names is the short id, the host, the wait id and fixed words.
func TestWakeAlertHoldsNoSessionText(t *testing.T) {
	for _, kind := range []string{WakeAlertOutcomeLost, WakeAlertWakeLimit, WakeAlertRunningOverdue, WakeAlertKeptUpOverdue, WakeAlertAttachedOverdue, WakeAlertAttachUnknownOverdue} {
		a, _ := WakeAlert(kind, wakeAlertSession, wakeAlertWait, "build-1")
		text := a.Title + "\n" + a.Body
		for _, rest := range []string{"Session a1b2c3d4", "build-1", wakeAlertWait} {
			text = strings.ReplaceAll(text, rest, "")
		}
		for _, banned := range []string{"label", "payroll", "{", "\"", "http"} {
			if strings.Contains(text, banned) {
				t.Errorf("%s: alert text holds %q: %q", kind, banned, text)
			}
		}
	}
}
