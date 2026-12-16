package github

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const (
	proofSHA1 = "1111111111111111111111111111111111111111"
	proofSHA2 = "2222222222222222222222222222222222222222"
)

func proofServer(t *testing.T, routes map[string]string) *APIClient {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := routes[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"message":"Not Found"}`)
			return
		}
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return &APIClient{HTTPClient: http.DefaultClient, BaseURL: srv.URL}
}

func TestGetPullProofReadsEveryField(t *testing.T) {
	c := proofServer(t, map[string]string{
		"/repos/o/app/pulls/7": `{"merged":true,"base":{"ref":"main","sha":"` + proofSHA1 + `","repo":{"full_name":"o/app","default_branch":"main"}},"head":{"sha":"` + proofSHA2 + `"}}`,
		"/repos/o/app/pulls/8": `{"base":{"ref":"main","sha":"` + proofSHA1 + `","repo":{"full_name":"o/app","default_branch":"main"}},"head":{"sha":"` + proofSHA2 + `"}}`,
	})
	p, err := c.GetPullProof(context.Background(), "o", "app", 7)
	if err != nil {
		t.Fatal(err)
	}
	want := PullProof{Merged: true, BaseRef: "main", BaseSHA: proofSHA1, BaseRepo: "o/app", BaseDefault: "main", HeadSHA: proofSHA2}
	if p != want {
		t.Fatalf("GetPullProof = %+v, want %+v", p, want)
	}
	// A missing merged field is a decode failure, never false.
	if _, err := c.GetPullProof(context.Background(), "o", "app", 8); err == nil {
		t.Fatal("an answer with no merged field was read")
	}
	_, err = c.GetPullProof(context.Background(), "o", "app", 9)
	var se *StatusError
	if !errors.As(err, &se) || se.StatusCode != http.StatusNotFound {
		t.Fatalf("a missing pull request gave %v, want a 404 status error", err)
	}
}

func TestCompareStatusChecksIdsAndStatus(t *testing.T) {
	c := proofServer(t, map[string]string{
		"/repos/o/app/compare/" + proofSHA1 + "..." + proofSHA2: `{"status":"ahead"}`,
		"/repos/o/app/compare/" + proofSHA2 + "..." + proofSHA1: `{"status":"sideways"}`,
	})
	st, err := c.CompareStatus(context.Background(), "o", "app", proofSHA1, proofSHA2)
	if err != nil || st != "ahead" {
		t.Fatalf("CompareStatus = %q, %v", st, err)
	}
	if _, err := c.CompareStatus(context.Background(), "o", "app", proofSHA2, proofSHA1); err == nil {
		t.Fatal("an unknown status was accepted")
	}
	if _, err := c.CompareStatus(context.Background(), "o", "app", "main", proofSHA1); err == nil || !strings.Contains(err.Error(), "invalid") {
		t.Fatalf("a ref name was sent as a commit id: %v", err)
	}
}

func TestGetRepoDefaultReadsTheForkParent(t *testing.T) {
	c := proofServer(t, map[string]string{
		"/repos/o/app": `{"default_branch":"trunk","fork":true,"parent":{"full_name":"up/app"}}`,
	})
	r, err := c.GetRepoDefault(context.Background(), "o", "app")
	if err != nil {
		t.Fatal(err)
	}
	if r != (RepoDefault{DefaultBranch: "trunk", Fork: true, Parent: "up/app"}) {
		t.Fatalf("GetRepoDefault = %+v", r)
	}
}

func TestProofAnswersAreCappedAtOneMebibyte(t *testing.T) {
	big := `{"status":"ahead","pad":"` + strings.Repeat("x", MaxProofResponse) + `"}`
	c := proofServer(t, map[string]string{"/repos/o/app/compare/" + proofSHA1 + "..." + proofSHA2: big})
	if _, err := c.CompareStatus(context.Background(), "o", "app", proofSHA1, proofSHA2); err == nil {
		t.Fatal("an answer over the cap was read")
	}
}
