package github

import (
	"context"
	"errors"
	"net/http"
	"testing"
)

// ReadPullHead gives an open pull request's head commit, and says a closed
// one is closed, in one request either way.
func TestReadPullHead(t *testing.T) {
	for state, want := range map[string]PullState{
		"open":   {SHA: checksHead},
		"closed": {Closed: true},
	} {
		t.Run(state, func(t *testing.T) {
			f := newChecksFake(t)
			f.pull = jsonAnswer(`{"state":"` + state + `","head":{"sha":"` + checksHead + `"}}`)
			got, err := f.client().ReadPullHead(context.Background(), "acme", "app", 7)
			if err != nil || got != want {
				t.Fatalf("head = %+v (err %v), want %+v", got, err, want)
			}
			if n := f.asked("/"); n != 1 {
				t.Errorf("%d requests, want 1", n)
			}
		})
	}
}

// Every failure is a ChecksError with the kind a checks read would give, and
// an answer with no state it knows, or an open one whose head isn't a commit
// id, gives none.
func TestReadPullHeadFailures(t *testing.T) {
	for _, tc := range []struct {
		name string
		pull http.HandlerFunc
		want ChecksFailure
	}{
		{"not found", nil, ChecksNotFound},
		{"forbidden", statusAnswer(http.StatusForbidden, `{"message":"no"}`), ChecksForbidden},
		{"server error", statusAnswer(http.StatusBadGateway, ""), ChecksServerError},
		{"not JSON", jsonAnswer("<html>"), ChecksUnreadable},
		{"no head", jsonAnswer(`{"state":"open"}`), ChecksUnreadable},
		{"a branch name", jsonAnswer(`{"state":"open","head":{"sha":"main"}}`), ChecksUnreadable},
		{"no state", jsonAnswer(`{"head":{"sha":"` + checksHead + `"}}`), ChecksUnreadable},
		{"another state", jsonAnswer(`{"state":"locked","head":{"sha":"` + checksHead + `"}}`), ChecksUnreadable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newChecksFake(t)
			f.pull = tc.pull
			got, err := f.client().ReadPullHead(context.Background(), "acme", "app", 7)
			var ce *ChecksError
			if got != (PullState{}) || !errors.As(err, &ce) || ce.Kind != tc.want {
				t.Errorf("head = %+v, err = %v, want a ChecksError of kind %v", got, err, tc.want)
			}
		})
	}
}

// Names and a number niwa wouldn't put in a URL, and a spent request budget,
// make no request.
func TestReadPullHeadMakesNoRequest(t *testing.T) {
	f := newChecksFake(t)
	for _, tc := range []struct {
		owner, repo string
		number      int
	}{{"../x", "app", 7}, {"acme", "a/b", 7}, {"acme", "app", 0}} {
		if _, err := f.client().ReadPullHead(context.Background(), tc.owner, tc.repo, tc.number); err == nil {
			t.Errorf("%+v was read", tc)
		}
	}
	c := f.client()
	c.BeforeChecksRequest = func() bool { return false }
	var ce *ChecksError
	if _, err := c.ReadPullHead(context.Background(), "acme", "app", 7); !errors.As(err, &ce) || ce.Kind != ChecksBudgetSpent {
		t.Errorf("a spent budget: err %v, want ChecksBudgetSpent", err)
	}
	if n := f.asked("/"); n != 0 {
		t.Errorf("%d requests, want none", n)
	}
}
