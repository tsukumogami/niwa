package watch

import (
	"cmp"
	"slices"
	"time"
)

// Ranked is one staged record in priority order, with the reason it sits
// where it does.
type Ranked struct {
	Record StagedRecord
	// Reason is "ready" or "draft", then ", opened " and the request's open
	// time in RFC 3339 UTC, or ", opened unknown" when the record has none.
	Reason string
}

// Order ranks staged records for review: ready before draft, then requests
// with a known open time before those without one, then oldest first, then by
// repository, number and handle so every tie breaks the same way on every
// host. It reads only fields the platform or niwa wrote -- a record carries no
// title, body or labels -- so nothing a PR's author types can move it. It
// copies its input and never modifies it.
func Order(recs []StagedRecord) []Ranked {
	type keyed struct {
		rec   StagedRecord
		draft bool
		at    time.Time
		known bool
	}
	ks := make([]keyed, len(recs))
	for i, r := range recs {
		at, known := requestTime(r.CreatedAt)
		ks[i] = keyed{rec: r, draft: recordIsDraft(r), at: at, known: known}
	}
	slices.SortStableFunc(ks, func(a, b keyed) int {
		if a.draft != b.draft {
			if a.draft {
				return 1
			}
			return -1
		}
		if a.known != b.known {
			if a.known {
				return -1
			}
			return 1
		}
		if a.known {
			// Compare instants, not strings: two times written with different
			// offsets order by when they happened.
			if c := a.at.Compare(b.at); c != 0 {
				return c
			}
		}
		if c := cmp.Compare(RepoKey(a.rec.Owner, a.rec.Repo), RepoKey(b.rec.Owner, b.rec.Repo)); c != 0 {
			return c
		}
		if c := cmp.Compare(a.rec.Number, b.rec.Number); c != 0 {
			return c
		}
		return cmp.Compare(a.rec.Handle, b.rec.Handle)
	})
	out := make([]Ranked, len(ks))
	for i, k := range ks {
		out[i] = Ranked{Record: k.rec, Reason: orderReason(k.draft, k.at, k.known)}
	}
	return out
}

// requestTime parses a record's open time. An empty or unparseable value is
// unknown, which ranks after every known time in its group.
func requestTime(s string) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

func orderReason(draft bool, at time.Time, known bool) string {
	kind := "ready"
	if draft {
		kind = "draft"
	}
	if !known {
		return kind + ", opened unknown"
	}
	return kind + ", opened " + at.UTC().Format(time.RFC3339)
}
