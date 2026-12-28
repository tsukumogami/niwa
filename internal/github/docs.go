package github

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/tsukumogami/niwa/internal/config"
)

// TreeEntry is one entry of a listed directory: its name, its git object type
// ("blob", "tree", ...) and its object id.
type TreeEntry struct {
	Name string `json:"name"`
	Type string `json:"type"`
	OID  string `json:"oid"`
}

// DocBlob is a watched document read at a commit. Text is empty when the
// blob is binary or larger than the forge returns text for; ByteSize is the
// blob's size either way, so the caller can refuse an oversized document.
type DocBlob struct {
	Text     string
	ByteSize int
	IsBinary bool
	// History is the two newest commits touching the path as of the commit
	// read, newest first, each with the merged pull requests the forge
	// associates with it. PrevPathCommit is the newest commit touching the
	// path as of the previous tip, empty when the path didn't exist there.
	// PrevKnown is false when no previous tip was given or the forge
	// couldn't resolve it, so the caller can't tell which commits are new.
	History        []DocCommit
	PrevPathCommit string
	PrevKnown      bool
}

// DocCommit is one commit of a document's history and the merged pull
// requests the forge associates with it.
type DocCommit struct {
	OID         string
	MergedPulls []MergedHead
}

// MergedHead is a merged pull request's head branch name and head commit,
// as the forge reports them. Both are forge-supplied text; a caller
// validates them before any use.
type MergedHead struct {
	HeadRef string
	HeadOID string
}

// graphQLResponseLimit bounds a GraphQL response body. A listing of the
// directories a layout names and a document capped well under this both fit; a larger
// response is refused rather than read.
const graphQLResponseLimit = 4 << 20

// graphQL posts one query to the forge's GraphQL endpoint and decodes its
// data into out. A response with errors is an error, so a partial answer is
// never read as a complete one.
func (c *APIClient) graphQL(ctx context.Context, query string, vars map[string]any, out any) error {
	body, err := json.Marshal(map[string]any{"query": query, "variables": vars})
	if err != nil {
		return fmt.Errorf("github: encoding GraphQL request: %w", err)
	}
	url := strings.TrimRight(c.BaseURL, "/") + "/graphql"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("github: building GraphQL request: %w", requestError(err))
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	c.applyAuth(req)
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("github: GraphQL request failed: %w", requestError(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return &StatusError{
			StatusCode: resp.StatusCode,
			URL:        url,
			Message:    fmt.Sprintf("github: GraphQL returned %d", resp.StatusCode),
		}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, graphQLResponseLimit+1))
	if err != nil {
		return fmt.Errorf("github: reading GraphQL response: %w", err)
	}
	if len(data) > graphQLResponseLimit {
		return fmt.Errorf("github: GraphQL response is larger than %d bytes", graphQLResponseLimit)
	}
	var envelope struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return fmt.Errorf("github: decoding GraphQL response: %w", err)
	}
	if len(envelope.Errors) > 0 {
		return fmt.Errorf("github: GraphQL returned %d error(s), the first: %s", len(envelope.Errors), envelope.Errors[0].Message)
	}
	if len(envelope.Data) == 0 || string(envelope.Data) == "null" {
		return fmt.Errorf("github: GraphQL returned no data")
	}
	if err := json.Unmarshal(envelope.Data, out); err != nil {
		return fmt.Errorf("github: decoding GraphQL data: %w", err)
	}
	return nil
}

// MaxDocTreeDirs bounds how many directories one ListDocTrees call lists. It
// is the workspace config's own cap on distinct document directories, so a
// pass can always list every directory a config that loaded names.
const MaxDocTreeDirs = config.MaxDocumentDirs

// listDocTreesQuery builds the query that lists n directories at one
// commit. Each directory is the aliased field d<i> and its expression the
// variable $d<i>, so the query text holds only indexes; the directory names
// travel as variables. A directory that doesn't exist at the commit comes
// back null.
func listDocTreesQuery(n int) string {
	var vars, fields strings.Builder
	for i := 0; i < n; i++ {
		fmt.Fprintf(&vars, ", $d%d: String!", i)
		fmt.Fprintf(&fields, "    d%d: object(expression: $d%d) { ...entries }\n", i, i)
	}
	return "query($owner: String!, $name: String!" + vars.String() + ") {\n" +
		"  repository(owner: $owner, name: $name) {\n" +
		fields.String() +
		"  }\n}\n" +
		"fragment entries on GitObject { ... on Tree { entries { name type oid } } }"
}

// ListDocTrees lists the entries of every directory in dirs at commit, in
// one forge call. The result maps each directory to its entries; a directory
// missing at the commit maps to no entries. dirs must hold between one and
// MaxDocTreeDirs directories, none given twice; the caller checks their form.
func (c *APIClient) ListDocTrees(ctx context.Context, owner, repo, commit string, dirs []string) (map[string][]TreeEntry, error) {
	if owner == "" || repo == "" || commit == "" {
		return nil, fmt.Errorf("github: ListDocTrees requires owner, repo and commit")
	}
	if len(dirs) == 0 || len(dirs) > MaxDocTreeDirs {
		return nil, fmt.Errorf("github: ListDocTrees lists between 1 and %d directories, not %d", MaxDocTreeDirs, len(dirs))
	}
	vars := map[string]any{"owner": owner, "name": repo}
	seen := make(map[string]bool, len(dirs))
	for i, dir := range dirs {
		if dir == "" || seen[dir] {
			return nil, fmt.Errorf("github: ListDocTrees was given an empty or repeated directory")
		}
		seen[dir] = true
		vars[fmt.Sprintf("d%d", i)] = commit + ":" + dir
	}
	var data struct {
		Repository map[string]*struct {
			Entries []TreeEntry `json:"entries"`
		} `json:"repository"`
	}
	if err := c.graphQL(ctx, listDocTreesQuery(len(dirs)), vars, &data); err != nil {
		return nil, err
	}
	if data.Repository == nil {
		return nil, fmt.Errorf("github: repository %s/%s not found", owner, repo)
	}
	out := make(map[string][]TreeEntry, len(dirs))
	for i, dir := range dirs {
		if tree := data.Repository[fmt.Sprintf("d%d", i)]; tree != nil {
			out[dir] = tree.Entries
		}
	}
	return out, nil
}

// readDocQuery reads one blob at "<commit>:<path>", and in the same call the
// path's two newest commits as of the commit, each with its merged pull
// requests' heads, and the path's newest commit as of the previous tip. GraphQL
// history can't stop at a commit, so the previous tip's newest path commit is
// what tells the caller where the new commits end.
const readDocQuery = `query($owner: String!, $name: String!, $expr: String!, $tip: String!, $prev: String!, $path: String!) {
  repository(owner: $owner, name: $name) {
    object(expression: $expr) { ... on Blob { text byteSize isBinary } }
    history: object(expression: $tip) { ... on Commit { history(first: 2, path: $path) { nodes { oid associatedPullRequests(first: 5) { nodes { merged headRefName headRefOid } } } } } }
    previous: object(expression: $prev) { ... on Commit { history(first: 1, path: $path) { nodes { oid } } } }
  }
}`

// docHistory is the history part of readDocQuery's answer.
type docHistory struct {
	History *struct {
		Nodes []struct {
			OID                    string `json:"oid"`
			AssociatedPullRequests *struct {
				Nodes []struct {
					Merged      bool   `json:"merged"`
					HeadRefName string `json:"headRefName"`
					HeadRefOID  string `json:"headRefOid"`
				} `json:"nodes"`
			} `json:"associatedPullRequests"`
		} `json:"nodes"`
	} `json:"history"`
}

// ReadDocument reads the watched document at path in commit, with the
// path's history since prev, in one forge call. prev is the previous tip,
// empty on a repository's first poll; then no history boundary is known.
func (c *APIClient) ReadDocument(ctx context.Context, owner, repo, commit, prev, path string) (DocBlob, error) {
	var blob DocBlob
	if owner == "" || repo == "" || commit == "" || path == "" {
		return blob, fmt.Errorf("github: ReadDocument requires owner, repo, commit and path")
	}
	// With no previous tip the query still needs an expression; the commit
	// itself stands in, and PrevKnown stays false.
	prevExpr := prev
	if prevExpr == "" {
		prevExpr = commit
	}
	vars := map[string]any{"owner": owner, "name": repo, "expr": commit + ":" + path, "tip": commit, "prev": prevExpr, "path": path}
	var data struct {
		Repository *struct {
			Object *struct {
				Text     *string `json:"text"`
				ByteSize int     `json:"byteSize"`
				IsBinary bool    `json:"isBinary"`
			} `json:"object"`
			History  *docHistory `json:"history"`
			Previous *docHistory `json:"previous"`
		} `json:"repository"`
	}
	if err := c.graphQL(ctx, readDocQuery, vars, &data); err != nil {
		return blob, err
	}
	if data.Repository == nil || data.Repository.Object == nil {
		return blob, fmt.Errorf("github: %s not found in %s/%s at %s", path, owner, repo, commit)
	}
	obj := data.Repository.Object
	blob.ByteSize = obj.ByteSize
	blob.IsBinary = obj.IsBinary
	if obj.Text != nil {
		blob.Text = *obj.Text
	}
	if h := data.Repository.History; h != nil && h.History != nil {
		for _, n := range h.History.Nodes {
			dc := DocCommit{OID: n.OID}
			if n.AssociatedPullRequests != nil {
				for _, pr := range n.AssociatedPullRequests.Nodes {
					if pr.Merged {
						dc.MergedPulls = append(dc.MergedPulls, MergedHead{HeadRef: pr.HeadRefName, HeadOID: pr.HeadRefOID})
					}
				}
			}
			blob.History = append(blob.History, dc)
		}
	}
	if p := data.Repository.Previous; prev != "" && p != nil && p.History != nil {
		blob.PrevKnown = true
		if len(p.History.Nodes) > 0 {
			blob.PrevPathCommit = p.History.Nodes[0].OID
		}
	}
	return blob, nil
}
