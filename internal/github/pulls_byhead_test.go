package github

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestListPullsByHead_SendsOwnerPrefixedHeadAndParses(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/acme/widget/pulls" {
			t.Errorf("path %q", r.URL.Path)
		}
		q := r.URL.Query()
		if got := q.Get("head"); got != "acme:fix/thing" {
			t.Errorf("head = %q, want acme:fix/thing (GitHub ignores a head filter without the owner)", got)
		}
		if got := q.Get("state"); got != "all" {
			t.Errorf("state = %q, want all", got)
		}
		_, _ = io.WriteString(w, `[
			{"number": 12, "state": "closed", "merged_at": "2026-09-01T00:00:00Z", "head": {"ref": "fix/thing", "sha": "aaa"}},
			{"number": 4, "state": "closed", "merged_at": null, "head": {"ref": "fix/thing", "sha": "bbb"}},
			{"number": 99, "state": "open", "merged_at": null, "head": {"ref": "some-other-branch", "sha": "ccc"}}
		]`)
	}))
	defer srv.Close()

	c := &APIClient{HTTPClient: http.DefaultClient, BaseURL: srv.URL}
	pulls, err := c.ListPullsByHead(context.Background(), "acme", "widget", "acme", "fix/thing")
	if err != nil {
		t.Fatalf("ListPullsByHead: %v", err)
	}
	// #99 has another head: an ignored filter must not leak it in.
	if len(pulls) != 2 {
		t.Fatalf("got %d pulls, want 2: %+v", len(pulls), pulls)
	}
	if pulls[0].Number != 12 || pulls[0].MergedAt == "" || pulls[0].HeadSHA != "aaa" {
		t.Errorf("first pull %+v", pulls[0])
	}
	if pulls[1].Number != 4 || pulls[1].MergedAt != "" || pulls[1].State != "closed" {
		t.Errorf("second pull %+v", pulls[1])
	}
}

func TestListPullsByHead_NonOKIsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	c := &APIClient{HTTPClient: http.DefaultClient, BaseURL: srv.URL}
	if _, err := c.ListPullsByHead(context.Background(), "acme", "widget", "acme", "b"); err == nil {
		t.Fatal("expected an error for a 404")
	}
}

// A fork's pull requests are asked of the parent, with the fork owner's
// prefix on the head.
func TestListPullsByHead_ForkOwnerPrefixesTheHeadInTheParent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/upstream/widget/pulls" {
			t.Errorf("path %q", r.URL.Path)
		}
		if got := r.URL.Query().Get("head"); got != "acme:feat" {
			t.Errorf("head = %q, want acme:feat", got)
		}
		_, _ = io.WriteString(w, `[{"number": 5, "state": "open", "merged_at": null, "head": {"ref": "feat", "sha": "abc"}}]`)
	}))
	defer srv.Close()

	c := &APIClient{HTTPClient: http.DefaultClient, BaseURL: srv.URL}
	pulls, err := c.ListPullsByHead(context.Background(), "upstream", "widget", "acme", "feat")
	if err != nil || len(pulls) != 1 || pulls[0].Number != 5 || pulls[0].HeadSHA != "abc" {
		t.Fatalf("pulls %+v, err %v", pulls, err)
	}
}

// A branch name holding "&" or "#" stays one value of the head parameter.
func TestListPullsByHead_BranchNameCantAlterTheQuery(t *testing.T) {
	for _, branch := range []string{"a&state=open", "a#frag", "a b", "a%26b", "a+b"} {
		var rawQuery string
		var got map[string][]string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rawQuery = r.URL.RawQuery
			got = r.URL.Query()
			_, _ = io.WriteString(w, `[]`)
		}))
		c := &APIClient{HTTPClient: http.DefaultClient, BaseURL: srv.URL}
		if _, err := c.ListPullsByHead(context.Background(), "acme", "widget", "fork", branch); err != nil {
			t.Fatalf("%q: %v", branch, err)
		}
		srv.Close()
		if len(got["head"]) != 1 || got["head"][0] != "fork:"+branch {
			t.Errorf("%q: head = %q (query %q), want one value fork:%s", branch, got["head"], rawQuery, branch)
		}
		if len(got["state"]) != 1 || got["state"][0] != "all" {
			t.Errorf("%q: state = %q, want all only (query %q)", branch, got["state"], rawQuery)
		}
	}
}

// Every part is validated, and nothing is requested for a bad one.
func TestListPullsByHead_InvalidPartsAreRefusedBeforeARequest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("a request was made for invalid coordinates")
	}))
	defer srv.Close()
	c := &APIClient{HTTPClient: http.DefaultClient, BaseURL: srv.URL}
	for _, a := range [][4]string{
		{"", "widget", "acme", "b"},
		{"acme", "", "acme", "b"},
		{"acme", "widget", "", "b"},
		{"acme", "widget", "acme", ""},
		{"ac/me", "widget", "acme", "b"},
		{"acme", "wid get", "acme", "b"},
		{"acme", "widget", "ac:me", "b"},
		{"acme", "widget", "acme", "b\nx"},
		{"..", "widget", "acme", "b"},
	} {
		if _, err := c.ListPullsByHead(context.Background(), a[0], a[1], a[2], a[3]); err == nil {
			t.Errorf("%q: expected an error", a)
		}
	}
}
