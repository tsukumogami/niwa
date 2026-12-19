package github

import (
	"context"
	"errors"
	"net/http"
	"testing"
)

// ReadPullHead gives the head commit of an open or a closed pull request in
// one request, and reports the rate limit as a checks read does.
func TestReadPullHead(t *testing.T) {
	for _, state := range []string{"open", "closed"} {
		t.Run(state, func(t *testing.T) {
			f := newChecksFake(t)
			f.pull = jsonAnswer(`{"state":"` + state + `","head":{"sha":"` + checksHead + `"}}`)
			got, err := f.client().ReadPullHead(context.Background(), "acme", "app", 7)
			if err != nil || got != checksHead {
				t.Fatalf("head = %q (err %v), want %s", got, err, checksHead)
			}
			if n := f.asked("/"); n != 1 {
				t.Errorf("%d requests, want 1", n)
			}
		})
	}
}

// Every failure is a ChecksError with the kind a checks read would give, and
// an answer whose head isn't a commit id gives none.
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
		{"a branch name", jsonAnswer(`{"head":{"sha":"main"}}`), ChecksUnreadable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newChecksFake(t)
			f.pull = tc.pull
			got, err := f.client().ReadPullHead(context.Background(), "acme", "app", 7)
			var ce *ChecksError
			if got != "" || !errors.As(err, &ce) || ce.Kind != tc.want {
				t.Errorf("head = %q, err = %v, want a ChecksError of kind %v", got, err, tc.want)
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
