package runner

import (
	"reflect"
	"strings"
	"testing"
)

func TestDecodeListingGoodShapes(t *testing.T) {
	for name, tc := range map[string]struct {
		in   string
		want []Row
	}{
		"empty":            {`[]`, []Row{}},
		"trailing newline": {"[]\n\n", []Row{}},
		"every used field": {
			`[{"id":"aaaaaaaa","sessionId":"aaaaaaaa-1","pid":7,"status":"waiting","state":"blocked","waitingFor":"permission prompt"}]`,
			[]Row{{ID: "aaaaaaaa", SessionID: "aaaaaaaa-1", PID: 7, Status: "waiting", State: "blocked", WaitingFor: "permission prompt"}},
		},
		"unused fields dropped, absent and null are zero": {
			`[{"id":"b","sessionId":"b-1","cwd":"/x","kind":"background","pid":null,"status":null,"nested":{"a":[1,2]}}]`,
			[]Row{{ID: "b", SessionID: "b-1", Cwd: "/x"}},
		},
		"keys match exactly": {
			`[{"ID":"x","SessionId":"y","PID":3,"Status":"busy","id":"c","sessionId":"c-1"}]`,
			[]Row{{ID: "c", SessionID: "c-1"}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			l, err := DecodeListing([]byte(tc.in))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(l.Rows, tc.want) {
				t.Fatalf("rows = %+v, want %+v", l.Rows, tc.want)
			}
		})
	}
}

// TestDecodeListingDropsUnusableValues holds the decoder to dropping a value
// a worker can grow without bound, marking the row instead of failing the
// listing, so one row can't blind the watcher to every other session.
func TestDecodeListingDropsUnusableValues(t *testing.T) {
	long := strings.Repeat("x", maxWordLen+1)
	for name, tc := range map[string]struct {
		in   string
		want Row
	}{
		"long status":         {`[{"id":"a","sessionId":"a-1","pid":4,"status":"` + long + `"}]`, Row{ID: "a", SessionID: "a-1", PID: 4, Unusable: true}},
		"long state":          {`[{"id":"a","sessionId":"a-1","state":"` + strings.Repeat("y", 2<<20) + `"}]`, Row{ID: "a", SessionID: "a-1", Unusable: true}},
		"odd waitingFor":      {`[{"id":"a","sessionId":"a-1","waitingFor":"a\nb"}]`, Row{ID: "a", SessionID: "a-1", Unusable: true}},
		"quote in status":     {`[{"id":"a","sessionId":"a-1","status":"bu\"sy"}]`, Row{ID: "a", SessionID: "a-1", Unusable: true}},
		"long id":             {`[{"id":"` + strings.Repeat("i", maxIDLen+1) + `","sessionId":"a-1","status":"busy"}]`, Row{SessionID: "a-1", Status: "busy", Unusable: true}},
		"two dropped":         {`[{"id":"a","sessionId":"a-1","status":"` + long + `","state":"` + long + `"}]`, Row{ID: "a", SessionID: "a-1", Unusable: true}},
		"words at the cap":    {`[{"id":"a","sessionId":"a-1","status":"` + long[1:] + `"}]`, Row{ID: "a", SessionID: "a-1", Status: long[1:]}},
		"id a path":           {`[{"id":"../a","sessionId":"a-1","status":"busy"}]`, Row{SessionID: "a-1", Status: "busy", Unusable: true}},
		"id dot dot":          {`[{"id":"..","sessionId":"a-1"}]`, Row{SessionID: "a-1", Unusable: true}},
		"sessionId a path":    {`[{"id":"a","sessionId":"a/b"}]`, Row{ID: "a", Unusable: true}},
		"sessionId backslash": {`[{"id":"a","sessionId":"a\\b"}]`, Row{ID: "a", Unusable: true}},
		"sessionId dot":       {`[{"id":"a","sessionId":"."}]`, Row{ID: "a", Unusable: true}},
		"sessionId with NUL":  {`[{"id":"a","sessionId":"a\u0000b"}]`, Row{ID: "a", Unusable: true}},
	} {
		t.Run(name, func(t *testing.T) {
			l, err := DecodeListing([]byte(tc.in))
			if err != nil {
				t.Fatal(err)
			}
			if len(l.Rows) != 1 || !reflect.DeepEqual(l.Rows[0], tc.want) {
				t.Fatalf("rows = %+v, want %+v", l.Rows, tc.want)
			}
		})
	}
}

// TestDecodeListingOneBadRowLeavesTheOthers is #599: a row whose id or
// sessionId isn't a bare name marks only itself unusable, and every other
// row of the listing still decodes.
func TestDecodeListingOneBadRowLeavesTheOthers(t *testing.T) {
	for name, bad := range map[string]string{
		"id a path":         `{"id":"../x","sessionId":"x-1","pid":9,"status":"busy"}`,
		"sessionId a path":  `{"id":"x","sessionId":"../../x","pid":9,"status":"busy"}`,
		"sessionId dot dot": `{"id":"x","sessionId":".."}`,
	} {
		t.Run(name, func(t *testing.T) {
			in := `[{"id":"a","sessionId":"a-1","pid":4,"status":"busy","state":"working"},` + bad +
				`,{"id":"b","sessionId":"b-1","state":"done"}]`
			l, err := DecodeListing([]byte(in))
			if err != nil {
				t.Fatalf("one bad row failed the listing: %v", err)
			}
			if len(l.Rows) != 3 || !l.Rows[1].Unusable {
				t.Fatalf("rows = %+v, want three with the middle one unusable", l.Rows)
			}
			want := []Row{
				{ID: "a", SessionID: "a-1", PID: 4, Status: "busy", State: "working"},
				{ID: "b", SessionID: "b-1", State: "done"},
			}
			if got := []Row{l.Rows[0], l.Rows[2]}; !reflect.DeepEqual(got, want) {
				t.Fatalf("the good rows = %+v, want %+v", got, want)
			}
			for _, r := range l.Rows[1:2] {
				if strings.Contains(r.ID+r.SessionID, "/") || r.SessionID == ".." {
					t.Fatalf("a non-bare value was kept: %+v", r)
				}
			}
		})
	}
}

func TestDecodeListingBadShapes(t *testing.T) {
	for name, in := range map[string]string{
		"empty output":         ``,
		"not json":             `not json`,
		"null":                 `null`,
		"an object":            `{"id":"a"}`,
		"a string":             `"[]"`,
		"more after the list":  `[] []`,
		"garbage after":        `[]x`,
		"a null row":           `[null]`,
		"a string row":         `["a"]`,
		"an array row":         `[[1]]`,
		"pid a string":         `[{"id":"a","sessionId":"a-1","pid":"4242"}]`,
		"pid a fraction":       `[{"id":"a","sessionId":"a-1","pid":4242.5}]`,
		"pid an exponent":      `[{"id":"a","sessionId":"a-1","pid":1e3}]`,
		"pid too large":        `[{"id":"a","sessionId":"a-1","pid":99999999999999999999999}]`,
		"status a number":      `[{"id":"a","sessionId":"a-1","status":1}]`,
		"state a bool":         `[{"id":"a","sessionId":"a-1","state":true}]`,
		"waitingFor an object": `[{"id":"a","sessionId":"a-1","waitingFor":{}}]`,
		"id a number":          `[{"id":1,"sessionId":"a-1"}]`,
		"truncated":            `[{"id":"a"`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := DecodeListing([]byte(in)); err == nil {
				t.Fatalf("%q decoded", in)
			}
		})
	}
}

func TestDecodeListingErrorsQuoteNothing(t *testing.T) {
	_, err := DecodeListing([]byte(`[{"id":"a","sessionId":"a-1","status":{"secret":"do not repeat me"}}]`))
	if err == nil || strings.Contains(err.Error(), "do not repeat me") {
		t.Fatalf("err = %v", err)
	}
}

func TestMatching(t *testing.T) {
	l := Listing{Rows: []Row{{SessionID: "a"}, {SessionID: "b", ID: "1"}, {SessionID: "b", ID: "2"}}}
	if got := l.Matching("b"); len(got) != 2 || got[0].ID != "1" || got[1].ID != "2" {
		t.Fatalf("Matching(b) = %+v", got)
	}
	if got := l.Matching("c"); len(got) != 0 {
		t.Fatalf("Matching(c) = %+v", got)
	}
}

func TestBareName(t *testing.T) {
	for _, s := range []string{"a", "aaaaaaaa-1111-4111-8111-111111111111", "a.b", "...", "a b"} {
		if !BareName(s) {
			t.Errorf("BareName(%q) = false", s)
		}
	}
	for _, s := range []string{"", ".", "..", "a/b", `a\b`, "a\x00", "a\nb", "a\x7f"} {
		if BareName(s) {
			t.Errorf("BareName(%q) = true", s)
		}
	}
}
