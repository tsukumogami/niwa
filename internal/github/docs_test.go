package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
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

// The directories listed are the caller's, sent as variables; the query
// text holds only their indexes.
func TestListDocTrees(t *testing.T) {
	dirs := []string{"notes/ideas", "notes/specs", "notes/specs/current", "notes/tasks"}
	var gotVars map[string]any
	var gotQuery string
	srvClient := newGraphQLServer(t, func(vars map[string]any) string {
		gotVars = vars
		return `{"data":{"repository":{
			"d0":{"entries":[{"name":"IDEA-x.md","type":"blob","oid":"b1"}]},
			"d1":null,"d2":{"entries":[]},
			"d3":{"entries":[{"name":"TASK-x.md","type":"blob","oid":"p1"}]}}}}`
	})
	gotQuery = listDocTreesQuery(len(dirs))
	trees, err := srvClient.ListDocTrees(context.Background(), "acme", "app", docsTestCommit, dirs)
	if err != nil {
		t.Fatalf("ListDocTrees: %v", err)
	}
	for i, d := range dirs {
		if gotVars[fmt.Sprintf("d%d", i)] != docsTestCommit+":"+d {
			t.Errorf("variable d%d = %v, want %s", i, gotVars[fmt.Sprintf("d%d", i)], docsTestCommit+":"+d)
		}
		if strings.Contains(gotQuery, d) {
			t.Errorf("the query text holds the directory %q; only variables may", d)
		}
	}
	if len(trees["notes/ideas"]) != 1 || trees["notes/ideas"][0].OID != "b1" {
		t.Errorf("ideas = %+v", trees["notes/ideas"])
	}
	if len(trees["notes/specs"]) != 0 {
		t.Errorf("missing specs dir listed %+v", trees["notes/specs"])
	}
	if trees["notes/tasks"][0].Name != "TASK-x.md" {
		t.Errorf("tasks = %+v", trees["notes/tasks"])
	}
}

// A layout the workspace config accepts names at most config.MaxDocumentDirs
// distinct directories, and a pass lists them all in one call, so a call
// listing that many reaches the forge. If either cap moves without the
// other, a config that loads could name a directory no pass can list.
func TestListDocTreesListsEveryDirectoryAConfigAllows(t *testing.T) {
	dirs := make([]string, config.MaxDocumentDirs)
	aliases := make([]string, len(dirs))
	for i := range dirs {
		dirs[i] = fmt.Sprintf("d/%d", i)
		aliases[i] = fmt.Sprintf("%q:null", fmt.Sprintf("d%d", i))
	}
	calls := 0
	c := newGraphQLServer(t, func(map[string]any) string {
		calls++
		return `{"data":{"repository":{` + strings.Join(aliases, ",") + `}}}`
	})
	if _, err := c.ListDocTrees(context.Background(), "acme", "app", docsTestCommit, dirs); err != nil {
		t.Fatalf("ListDocTrees refused the %d directories the config allows: %v", len(dirs), err)
	}
	if calls != 1 {
		t.Errorf("listing %d directories made %d calls; want 1", len(dirs), calls)
	}
}

// A listing of no directory, too many, or one given twice is refused
// before any call.
func TestListDocTreesRefusesBadDirectoryLists(t *testing.T) {
	c := newGraphQLServer(t, func(map[string]any) string {
		t.Error("a refused listing reached the forge")
		return `{"data":{"repository":{}}}`
	})
	many := make([]string, MaxDocTreeDirs+1)
	for i := range many {
		many[i] = fmt.Sprintf("d/%d", i)
	}
	for name, dirs := range map[string][]string{
		"none":     nil,
		"too many": many,
		"repeated": {"notes/a", "notes/a"},
		"empty":    {""},
	} {
		if _, err := c.ListDocTrees(context.Background(), "acme", "app", docsTestCommit, dirs); err == nil {
			t.Errorf("%s: ListDocTrees accepted %v", name, dirs)
		}
	}
}

func TestReadDocument(t *testing.T) {
	c := newGraphQLServer(t, func(vars map[string]any) string {
		if vars["expr"] != docsTestCommit+":docs/briefs/BRIEF-x.md" {
			t.Errorf("expr = %v", vars["expr"])
		}
		return `{"data":{"repository":{"object":{"text":"---\nstatus: Accepted\n---\n","byteSize":25,"isBinary":false}}}}`
	})
	blob, err := c.ReadDocument(context.Background(), "acme", "app", docsTestCommit, "", "docs/briefs/BRIEF-x.md")
	if err != nil {
		t.Fatalf("ReadDocument: %v", err)
	}
	if !strings.Contains(blob.Text, "status: Accepted") || blob.ByteSize != 25 {
		t.Errorf("blob = %+v", blob)
	}
	if blob.PrevKnown || len(blob.History) != 0 {
		t.Errorf("a read with no history answer gave history %+v, prev known %v", blob.History, blob.PrevKnown)
	}
}

// The history comes back in the same call as the text: one request per
// read, with the merged pull requests' heads and the previous tip's newest
// commit on the path.
func TestReadDocumentHistory(t *testing.T) {
	const prevTip = "1111111111111111111111111111111111111111"
	calls := 0
	c := newGraphQLServer(t, func(vars map[string]any) string {
		calls++
		if vars["tip"] != docsTestCommit || vars["prev"] != prevTip || vars["path"] != "docs/briefs/BRIEF-x.md" {
			t.Errorf("variables = %v", vars)
		}
		return `{"data":{"repository":{
			"object":{"text":"---\nstatus: Accepted\n---\n","byteSize":25,"isBinary":false},
			"history":{"history":{"nodes":[
				{"oid":"c2","associatedPullRequests":{"nodes":[
					{"merged":false,"headRefName":"other","headRefOid":"aa"},
					{"merged":true,"headRefName":"docs/x","headRefOid":"bb"}]}},
				{"oid":"c1","associatedPullRequests":{"nodes":[]}}]}},
			"previous":{"history":{"nodes":[{"oid":"c1"}]}}}}}`
	})
	blob, err := c.ReadDocument(context.Background(), "acme", "app", docsTestCommit, prevTip, "docs/briefs/BRIEF-x.md")
	if err != nil {
		t.Fatalf("ReadDocument: %v", err)
	}
	if calls != 1 {
		t.Errorf("the read made %d calls, want 1", calls)
	}
	if len(blob.History) != 2 || blob.History[0].OID != "c2" || blob.History[1].OID != "c1" {
		t.Fatalf("history = %+v", blob.History)
	}
	if got := blob.History[0].MergedPulls; len(got) != 1 || got[0] != (MergedHead{HeadRef: "docs/x", HeadOID: "bb"}) {
		t.Errorf("merged pulls = %+v, want only the merged one", got)
	}
	if !blob.PrevKnown || blob.PrevPathCommit != "c1" {
		t.Errorf("previous = %q known %v, want c1", blob.PrevPathCommit, blob.PrevKnown)
	}
}

// A previous tip the forge can't resolve leaves the boundary unknown, and a
// path the previous tip didn't have is known with no commit.
func TestReadDocumentPreviousTip(t *testing.T) {
	const prevTip = "1111111111111111111111111111111111111111"
	for _, tc := range []struct {
		name, previous string
		known          bool
	}{
		{"unresolved", `null`, false},
		{"path absent", `{"history":{"nodes":[]}}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newGraphQLServer(t, func(map[string]any) string {
				return `{"data":{"repository":{"object":{"text":"x","byteSize":1,"isBinary":false},"history":null,"previous":` + tc.previous + `}}}`
			})
			blob, err := c.ReadDocument(context.Background(), "acme", "app", docsTestCommit, prevTip, "docs/briefs/BRIEF-x.md")
			if err != nil {
				t.Fatalf("ReadDocument: %v", err)
			}
			if blob.PrevKnown != tc.known || blob.PrevPathCommit != "" {
				t.Errorf("previous = %q known %v, want known %v", blob.PrevPathCommit, blob.PrevKnown, tc.known)
			}
		})
	}
}

func TestGraphQLErrorsAreErrors(t *testing.T) {
	c := newGraphQLServer(t, func(map[string]any) string {
		return `{"data":null,"errors":[{"message":"Could not resolve to a Repository"}]}`
	})
	if _, err := c.ReadDocument(context.Background(), "acme", "app", docsTestCommit, "", "docs/prds/PRD-x.md"); err == nil || !strings.Contains(err.Error(), "Could not resolve") {
		t.Errorf("err = %v, want the GraphQL error", err)
	}
	if _, err := c.ListDocTrees(context.Background(), "acme", "app", docsTestCommit, []string{"notes/specs"}); err == nil {
		t.Error("ListDocTrees succeeded on a GraphQL error")
	}
}
