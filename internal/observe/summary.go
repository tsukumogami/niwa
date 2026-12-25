package observe

import (
	"encoding/json"
	"fmt"
	"io"
	"time"
)

// The accuracy bar a host's record has to pass (PRD R26): at least MinStops
// stops, every planted case classed as planted, fewer than 1 in
// correctedOneIn stops corrected, and no more than 1 in cantTellOneIn stops
// can't tell.
const (
	MinStops       = 200
	correctedOneIn = 100
	cantTellOneIn  = 5

	summarySchema = "niwa.observe.summary/v1"
)

// Stop is one watched session leaving working (PRD R9a), named by its session
// and the time of the session line that started it, under the class that line
// gave it.
type Stop struct {
	Session string    `json:"session"`
	T       time.Time `json:"t"`
	Class   Class     `json:"class"`
	// ids are all the ids the record gives the session, when it has more
	// than Session.
	ids []string
}

// under is every id s's session is on the record under.
func (s Stop) under() []string {
	if len(s.ids) == 0 {
		return []string{s.Session}
	}
	return s.ids
}

// stopsOf counts the stops in the record's lines, in record order. Only the
// session lines of watched sessions count. A session's line starts a stop when
// its class isn't working and the session's previous counted line was working
// or it had none; a listing-unreadable line is skipped, neither starting nor
// ending a stop, so the next readable line carries on from the one before it.
// A session line is written only when the reading changed, so its lines are
// the session's passes with the unchanged ones left out, and a reading that
// didn't change never starts a second stop. A line that names the session's
// previous id carries on from that id's last line, so a stop that goes on
// under a new id is counted once, under the id it began with.
func stopsOf(lines []recordLine) []Stop {
	prev := map[string]Class{}
	ids := sessionIDs(lines)
	var stops []Stop
	for _, l := range lines {
		s := l.session
		if s != nil && s.PreviousSession != "" {
			if class, ok := prev[s.PreviousSession]; ok {
				prev[s.Session] = class
				delete(prev, s.PreviousSession)
			}
		}
		if s == nil || !s.Watched || s.Reason == ReasonListingUnreadable {
			continue
		}
		before, seen := prev[s.Session]
		prev[s.Session] = s.Class
		if s.Class == ClassWorking {
			continue
		}
		if !seen || before == ClassWorking {
			stops = append(stops, Stop{Session: s.Session, T: s.T, Class: s.Class, ids: ids[s.Session]})
		}
	}
	return stops
}

// PlantedResult is one planted case beside what the record gave it: Got is
// the class of the session's first stop, empty when no stop is recorded yet.
// Judged is false until such a stop is recorded, and a case not judged is
// never right.
type PlantedResult struct {
	Session string `json:"session"`
	Want    Class  `json:"want"`
	Got     Class  `json:"got,omitempty"`
	Judged  bool   `json:"judged"`
	Right   bool   `json:"right"`
}

// RetiredResult is one retired planted case: the class it was planted with,
// the class its session's first stop got (empty when none is recorded), and
// the person's reason for retiring it. A retired case isn't scored.
type RetiredResult struct {
	Session string `json:"session"`
	Want    Class  `json:"want"`
	Got     Class  `json:"got,omitempty"`
	Reason  string `json:"reason"`
}

// Condition is one of the four accuracy conditions and whether it holds.
type Condition struct {
	Name string `json:"name"`
	Pass bool   `json:"pass"`
}

// Summary is the record scored against the accuracy bar.
type Summary struct {
	Schema    string          `json:"schema"`
	Stops     int             `json:"stops"`
	CantTell  int             `json:"cant_tell"`
	Corrected int             `json:"corrected"`
	Planted   []PlantedResult `json:"planted"`
	// Retired are the planted cases taken out of the planted condition.
	Retired []RetiredResult `json:"retired"`
	// Conditions are, in order: enough stops, every planted case right, few
	// enough stops corrected, few enough stops can't tell.
	Conditions []Condition `json:"conditions"`
	Pass       bool        `json:"pass"`
}

// Condition names, as the summary prints them.
const (
	condStops     = "at least 200 stops"
	condPlanted   = "every planted case classed as planted"
	condCorrected = "fewer than 1 in 100 stops corrected"
	condCantTell  = "no more than 1 in 5 stops can't tell"
)

// summarize scores stops, the corrections and the planted cases. A stop counts
// as corrected when at least one correction names its session and time,
// however many do. A planted case is right when its session's first stop got
// the class it should. One with no stop recorded is not judged yet, and it
// fails the condition until it is: a mistyped session id, a session niwa
// didn't dispatch (stopsOf counts none of its stops) or a case whose stop
// hasn't happened can never pass the bar unseen. A session planted twice is
// listed once, under its latest line. A case retired after its latest planted
// line isn't scored: it is listed under Retired with its reason instead.
func summarize(stops []Stop, corrections []CorrectionLine, planted []PlantedLine) Summary {
	s := Summary{Schema: summarySchema, Stops: len(stops), Planted: []PlantedResult{}, Retired: []RetiredResult{}}
	type stopKey struct {
		session string
		t       int64
	}
	// isStop gives a stop's own key for every id its session has.
	isStop := make(map[stopKey]stopKey, len(stops))
	first := map[string]Class{}
	for _, st := range stops {
		for _, id := range st.under() {
			isStop[stopKey{id, st.T.UnixNano()}] = stopKey{st.Session, st.T.UnixNano()}
			if _, ok := first[id]; !ok {
				first[id] = st.Class
			}
		}
		if st.Class == ClassCantTell {
			s.CantTell++
		}
	}
	corrected := map[stopKey]bool{}
	for _, c := range corrections {
		k := stopKey{c.Session, c.At.UnixNano()}
		if own, ok := isStop[k]; ok {
			corrected[own] = true
		}
	}
	s.Corrected = len(corrected)

	plantedRight := true
	for _, c := range plantedCases(planted) {
		if c.retired {
			s.Retired = append(s.Retired, RetiredResult{Session: c.session, Want: c.want, Got: first[c.session], Reason: c.reason})
			continue
		}
		r := PlantedResult{Session: c.session, Want: c.want, Got: first[c.session]}
		r.Judged = r.Got != ""
		r.Right = r.Judged && r.Got == r.Want
		if !r.Right {
			plantedRight = false
		}
		s.Planted = append(s.Planted, r)
	}

	s.Conditions = []Condition{
		{condStops, s.Stops >= MinStops},
		{condPlanted, plantedRight},
		{condCorrected, s.Corrected*correctedOneIn < s.Stops},
		{condCantTell, s.CantTell*cantTellOneIn <= s.Stops},
	}
	s.Pass = true
	for _, c := range s.Conditions {
		s.Pass = s.Pass && c.Pass
	}
	return s
}

// ReadSummary scores home's record: its stops, its corrections and its
// planted cases. The observer directory and every file read must be private to
// the user, or it refuses. A host where no watcher has run yet has no stops.
func ReadSummary(home string) (Summary, error) {
	lines, err := readHostRecord(home)
	if err != nil {
		return Summary{}, err
	}
	corrections, err := readCorrections(home)
	if err != nil {
		return Summary{}, err
	}
	planted, err := readPlanted(home)
	if err != nil {
		return Summary{}, err
	}
	return summarize(stopsOf(lines), corrections, planted), nil
}

// share renders n out of all as a percentage.
func share(n, all int) string {
	if all == 0 {
		return "-"
	}
	return fmt.Sprintf("%.1f%%", float64(n)*100/float64(all))
}

// WriteSummary prints s for a person.
func WriteSummary(w io.Writer, s Summary) error {
	ew := &errWriter{w: w}
	ew.printf("stops: %d\n", s.Stops)
	ew.printf("can't tell: %d (%s of stops)\n", s.CantTell, share(s.CantTell, s.Stops))
	ew.printf("corrected: %d (%s of stops)\n", s.Corrected, share(s.Corrected, s.Stops))
	if len(s.Planted) == 0 {
		ew.printf("planted cases: none\n")
	} else {
		ew.printf("planted cases:\n")
		for _, p := range s.Planted {
			got := string(p.Got)
			if got == "" {
				got = "no stop recorded yet, not judged"
			}
			ew.printf("  %s  should be %q, got %s\n", p.Session, p.Want, quoteClass(got, p.Got != ""))
		}
	}
	if len(s.Retired) > 0 {
		ew.printf("retired cases, not scored:\n")
		for _, r := range s.Retired {
			ew.printf("  %s  planted as %q, retired: %q\n", r.Session, r.Want, r.Reason)
		}
	}
	ew.printf("conditions:\n")
	for _, c := range s.Conditions {
		ew.printf("  %-4s %s\n", passWord(c.Pass), c.Name)
	}
	ew.printf("record: %s\n", passWord(s.Pass))
	return ew.err
}

// WriteSummaryJSON prints s as one JSON object.
func WriteSummaryJSON(w io.Writer, s Summary) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(s)
}

func quoteClass(s string, isClass bool) string {
	if isClass {
		return fmt.Sprintf("%q", s)
	}
	return s
}

func passWord(ok bool) string {
	if ok {
		return "pass"
	}
	return "fail"
}

// errWriter keeps the first write error, so a run of prints is checked once.
type errWriter struct {
	w   io.Writer
	err error
}

func (e *errWriter) printf(format string, args ...any) {
	if e.err == nil {
		_, e.err = fmt.Fprintf(e.w, format, args...)
	}
}
