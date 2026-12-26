package github

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestListPullsByCommit(t *testing.T) {
	const sha = "0123456789abcdef0123456789abcdef01234567"
	const base = `"base": {"ref": "main", "repo": {"full_name": "acme/widget", "default_branch": "main"}}`
	merged := `{"number": 7, "merged_at": "2026-01-02T03:04:05Z", ` + base + `}`
	for _, c := range []struct {
		name, body string
		status     int
		want       []PullByCommit
		fails      bool
	}{
		{name: "merged and open", body: `[` + merged + `, {"number": 8, "merged_at": null, ` + base + `}]`, want: []PullByCommit{
			{Number: 7, Merged: true, BaseRepo: "acme/widget", BaseRef: "main", BaseDefault: "main"},
			{Number: 8, BaseRepo: "acme/widget", BaseRef: "main", BaseDefault: "main"},
		}},
		{name: "none", body: `[]`},
		{name: "a commit GitHub doesn't know", status: http.StatusUnprocessableEntity, body: `{"message": "No commit found for SHA"}`},
		{name: "not found", status: http.StatusNotFound, body: `{}`, fails: true},
		{name: "no list", body: `null`, fails: true},
		{name: "cut off", body: `[` + merged, fails: true},
		{name: "no base repository", body: `[{"number": 7, "merged_at": "2026-01-02T03:04:05Z", "base": {"ref": "main", "repo": null}}]`, fails: true},
		{name: "no default branch", body: `[{"number": 7, "base": {"ref": "main", "repo": {"full_name": "acme/widget"}}}]`, fails: true},
		{name: "no number", body: `[{` + base + `}]`, fails: true},
		{name: "no base branch", body: `[{"number": 7, "base": {"repo": {"full_name": "acme/widget", "default_branch": "main"}}}]`, fails: true},
		{name: "no repository name", body: `[{"number": 7, "base": {"ref": "main", "repo": {"default_branch": "main"}}}]`, fails: true},
		{name: "a full page", body: `[` + merged + strings.Repeat(`,`+merged, 99) + `]`, fails: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			asked := ""
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				asked = r.URL.RequestURI()
				if c.status != 0 {
					w.WriteHeader(c.status)
				}
				_, _ = io.WriteString(w, c.body)
			}))
			defer srv.Close()
			client := NewAPIClient("token")
			client.BaseURL = srv.URL
			got, err := client.ListPullsByCommit(context.Background(), "acme", "widget", sha)
			if (err != nil) != c.fails {
				t.Fatalf("error %v, want one: %t", err, c.fails)
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("got %+v, want %+v", got, c.want)
			}
			if want := "/repos/acme/widget/commits/" + sha + "/pulls?per_page=100"; asked != want {
				t.Errorf("asked %q, want %q", asked, want)
			}
		})
	}
}

func TestListPullsByCommit_RefusesWhatIsNoCommitId(t *testing.T) {
	for _, sha := range []string{"", "feat", "0123456", "../../../user"} {
		if _, err := NewAPIClient("token").ListPullsByCommit(context.Background(), "acme", "widget", sha); err == nil {
			t.Errorf("%q was asked about", sha)
		}
	}
}
