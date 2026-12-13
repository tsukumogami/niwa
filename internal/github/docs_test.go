package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const docsTestCommit = "0123456789abcdef0123456789abcdef01234567"

func newGraphQLServer(t *testing.T, handle func(vars map[string]any) string) *APIClient {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/graphql" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer tok" {
			t.Errorf("Authorization = %q, want the bearer token", got)
		}
		var req struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decoding request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, handle(req.Variables))
	}))
	t.Cleanup(srv.Close)
	return &APIClient{HTTPClient: srv.Client(), BaseURL: srv.URL, Token: "tok"}
}

func TestListDocTrees(t *testing.T) {
	var gotVars map[string]any
	c := newGraphQLServer(t, func(vars map[string]any) string {
		gotVars = vars
		return `{"data":{"repository":{
			"briefs":{"entries":[{"name":"BRIEF-x.md","type":"blob","oid":"b1"}]},
			"prds":null,"designs":{"entries":[]},"designsCurrent":null,
			"plans":{"entries":[{"name":"PLAN-x.md","type":"blob","oid":"p1"}]}}}}`
	})
	trees, err := c.ListDocTrees(context.Background(), "acme", "app", docsTestCommit)
	if err != nil {
		t.Fatalf("ListDocTrees: %v", err)
	}
	if gotVars["briefs"] != docsTestCommit+":docs/briefs" || gotVars["designsCurrent"] != docsTestCommit+":docs/designs/current" {
		t.Errorf("variables = %v", gotVars)
	}
	if len(trees["docs/briefs"]) != 1 || trees["docs/briefs"][0].OID != "b1" {
		t.Errorf("briefs = %+v", trees["docs/briefs"])
	}
	if len(trees["docs/prds"]) != 0 {
		t.Errorf("missing prds dir listed %+v", trees["docs/prds"])
	}
	if trees["docs/plans"][0].Name != "PLAN-x.md" {
		t.Errorf("plans = %+v", trees["docs/plans"])
	}
}

func TestReadDocument(t *testing.T) {
	c := newGraphQLServer(t, func(vars map[string]any) string {
		if vars["expr"] != docsTestCommit+":docs/briefs/BRIEF-x.md" {
			t.Errorf("expr = %v", vars["expr"])
		}
		return `{"data":{"repository":{"object":{"text":"---\nstatus: Accepted\n---\n","byteSize":25,"isBinary":false}}}}`
	})
	blob, err := c.ReadDocument(context.Background(), "acme", "app", docsTestCommit, "docs/briefs/BRIEF-x.md")
	if err != nil {
		t.Fatalf("ReadDocument: %v", err)
	}
	if !strings.Contains(blob.Text, "status: Accepted") || blob.ByteSize != 25 {
		t.Errorf("blob = %+v", blob)
	}
}

func TestGraphQLErrorsAreErrors(t *testing.T) {
	c := newGraphQLServer(t, func(map[string]any) string {
		return `{"data":null,"errors":[{"message":"Could not resolve to a Repository"}]}`
	})
	if _, err := c.ReadDocument(context.Background(), "acme", "app", docsTestCommit, "docs/prds/PRD-x.md"); err == nil || !strings.Contains(err.Error(), "Could not resolve") {
		t.Errorf("err = %v, want the GraphQL error", err)
	}
	if _, err := c.ListDocTrees(context.Background(), "acme", "app", docsTestCommit); err == nil {
		t.Error("ListDocTrees succeeded on a GraphQL error")
	}
}
