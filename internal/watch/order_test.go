package watch

import (
	"reflect"
	"slices"
	"testing"
)

func orderRec(handle, owner, repo string, number int, createdAt string, draft bool) StagedRecord {
	return StagedRecord{Handle: handle, Owner: owner, Repo: repo, Number: number, CreatedAt: createdAt, Draft: draft}
}

func handlesOf(rs []Ranked) []string {
	out := make([]string, len(rs))
	for i, r := range rs {
		out[i] = r.Record.Handle
	}
	return out
}

func reasonsOf(rs []Ranked) []string {
	out := make([]string, len(rs))
	for i, r := range rs {
		out[i] = r.Reason
	}
	return out
}

const (
	orderT0 = "2026-12-01T09:00:00Z"
	orderT1 = "2026-12-02T09:00:00Z"
	orderT2 = "2026-12-03T09:00:00Z"
)

func TestOrder(t *testing.T) {
	cases := []struct {
		name        string
		in          []StagedRecord
		wantHandles []string
		wantReasons []string
	}{
		{
			name: "ready oldest first, then draft",
			in: []StagedRecord{
				orderRec("d0", "a", "x", 1, orderT0, true),
				orderRec("r2", "a", "x", 3, orderT2, false),
				orderRec("r1", "a", "x", 2, orderT1, false),
			},
			wantHandles: []string{"r1", "r2", "d0"},
			wantReasons: []string{"ready, opened " + orderT1, "ready, opened " + orderT2, "draft, opened " + orderT0},
		},
		{
			name: "same time: repository, then number as an integer",
			in: []StagedRecord{
				orderRec("h10", "a", "x", 10, orderT0, false),
				orderRec("hy1", "a", "y", 1, orderT0, false),
				orderRec("h9", "a", "x", 9, orderT0, false),
			},
			wantHandles: []string{"h9", "h10", "hy1"},
		},
		{
			name: "repository ties compare case-insensitively",
			in: []StagedRecord{
				orderRec("lower-y", "acme", "y", 1, orderT0, false),
				orderRec("upper-x", "ACME", "X", 1, orderT0, false),
			},
			wantHandles: []string{"upper-x", "lower-y"},
		},
		{
			name: "same PR twice: handle breaks the tie",
			in: []StagedRecord{
				orderRec("bbb", "a", "x", 1, orderT0, false),
				orderRec("aaa", "a", "x", 1, orderT0, false),
			},
			wantHandles: []string{"aaa", "bbb"},
		},
		{
			name: "legacy record is last of the ready group, before drafts",
			in: []StagedRecord{
				orderRec("draft", "a", "x", 1, orderT0, true),
				{Handle: "legacy", Owner: "a", Repo: "x", Number: 2},
				orderRec("r2", "a", "x", 3, orderT2, false),
				orderRec("r1", "a", "x", 4, orderT1, false),
			},
			wantHandles: []string{"r1", "r2", "legacy", "draft"},
			wantReasons: []string{"ready, opened " + orderT1, "ready, opened " + orderT2, "ready, opened unknown", "draft, opened " + orderT0},
		},
		{
			name: "offset times compare by instant and print in UTC",
			in: []StagedRecord{
				orderRec("utc", "a", "x", 1, "2026-12-01T08:30:00Z", false),
				// 09:00+02:00 is 07:00Z, before 08:30Z.
				orderRec("offset", "a", "x", 2, "2026-12-01T09:00:00+02:00", false),
			},
			wantHandles: []string{"offset", "utc"},
			wantReasons: []string{"ready, opened 2026-12-01T07:00:00Z", "ready, opened 2026-12-01T08:30:00Z"},
		},
		{
			name: "unparseable time is unknown",
			in: []StagedRecord{
				orderRec("junk", "a", "x", 1, "yesterday", false),
				orderRec("known", "a", "x", 2, orderT2, false),
			},
			wantHandles: []string{"known", "junk"},
			wantReasons: []string{"ready, opened " + orderT2, "ready, opened unknown"},
		},
		{
			name:        "empty input",
			in:          nil,
			wantHandles: []string{},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Order(tc.in)
			if h := handlesOf(got); !slices.Equal(h, tc.wantHandles) {
				t.Fatalf("order = %v, want %v", h, tc.wantHandles)
			}
			if tc.wantReasons != nil {
				if r := reasonsOf(got); !slices.Equal(r, tc.wantReasons) {
					t.Fatalf("reasons = %q, want %q", r, tc.wantReasons)
				}
			}
		})
	}
}

func TestOrder_DoesNotMutateInput(t *testing.T) {
	in := []StagedRecord{
		orderRec("d0", "a", "x", 1, orderT0, true),
		orderRec("r1", "a", "x", 2, orderT1, false),
	}
	before := slices.Clone(in)
	_ = Order(in)
	if !reflect.DeepEqual(in, before) {
		t.Fatalf("input changed: %+v", in)
	}
}

// A draft flag on a record from a source without drafts never demotes it.
// github has drafts, so this guards the registry lookup rather than a live
// case: an unregistered source is taken at its field.
func TestOrder_UnregisteredSourceUsesItsDraftField(t *testing.T) {
	got := Order([]StagedRecord{
		{Handle: "other", Source: "other", Owner: "a", Repo: "x", Number: 1, CreatedAt: orderT0, Draft: true},
		orderRec("ready", "a", "x", 2, orderT2, false),
	})
	if h := handlesOf(got); !slices.Equal(h, []string{"ready", "other"}) {
		t.Fatalf("order = %v", h)
	}
}
