package github

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// DocDirs are the directories the document source lists at a commit, in one
// GraphQL query: the two watched directories (briefs and PRDs) and the
// directories a later stage's document lives in, which the next-stage check
// reads.
var DocDirs = []string{
	"docs/briefs",
	"docs/prds",
	"docs/designs",
	"docs/designs/current",
	"docs/plans",
}

// docDirAliases are the GraphQL aliases the listing query gives each of
// DocDirs, in the same order.
var docDirAliases = []string{"briefs", "prds", "designs", "designsCurrent", "plans"}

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
}

// graphQLResponseLimit bounds a GraphQL response body. A listing of five
// directories and a document capped well under this both fit; a larger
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
		return fmt.Errorf("github: building GraphQL request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	c.applyAuth(req)
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("github: GraphQL request failed: %w", err)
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

// listDocTreesQuery lists every directory of DocDirs at one commit. A
// directory that doesn't exist at the commit comes back null.
const listDocTreesQuery = `query($owner: String!, $name: String!, $briefs: String!, $prds: String!, $designs: String!, $designsCurrent: String!, $plans: String!) {
  repository(owner: $owner, name: $name) {
    briefs: object(expression: $briefs) { ...entries }
    prds: object(expression: $prds) { ...entries }
    designs: object(expression: $designs) { ...entries }
    designsCurrent: object(expression: $designsCurrent) { ...entries }
    plans: object(expression: $plans) { ...entries }
  }
}
fragment entries on GitObject { ... on Tree { entries { name type oid } } }`

// ListDocTrees lists the entries of every directory in DocDirs at commit, in
// one forge call. The result maps each directory to its entries; a directory
// missing at the commit maps to no entries.
func (c *APIClient) ListDocTrees(ctx context.Context, owner, repo, commit string) (map[string][]TreeEntry, error) {
	if owner == "" || repo == "" || commit == "" {
		return nil, fmt.Errorf("github: ListDocTrees requires owner, repo and commit")
	}
	vars := map[string]any{"owner": owner, "name": repo}
	for i, dir := range DocDirs {
		vars[docDirAliases[i]] = commit + ":" + dir
	}
	var data struct {
		Repository map[string]*struct {
			Entries []TreeEntry `json:"entries"`
		} `json:"repository"`
	}
	if err := c.graphQL(ctx, listDocTreesQuery, vars, &data); err != nil {
		return nil, err
	}
	if data.Repository == nil {
		return nil, fmt.Errorf("github: repository %s/%s not found", owner, repo)
	}
	out := make(map[string][]TreeEntry, len(DocDirs))
	for i, dir := range DocDirs {
		if tree := data.Repository[docDirAliases[i]]; tree != nil {
			out[dir] = tree.Entries
		}
	}
	return out, nil
}

// readDocQuery reads one blob at "<commit>:<path>".
const readDocQuery = `query($owner: String!, $name: String!, $expr: String!) {
  repository(owner: $owner, name: $name) {
    object(expression: $expr) { ... on Blob { text byteSize isBinary } }
  }
}`

// ReadDocument reads the watched document at path in commit, in one forge
// call.
func (c *APIClient) ReadDocument(ctx context.Context, owner, repo, commit, path string) (DocBlob, error) {
	var blob DocBlob
	if owner == "" || repo == "" || commit == "" || path == "" {
		return blob, fmt.Errorf("github: ReadDocument requires owner, repo, commit and path")
	}
	vars := map[string]any{"owner": owner, "name": repo, "expr": commit + ":" + path}
	var data struct {
		Repository *struct {
			Object *struct {
				Text     *string `json:"text"`
				ByteSize int     `json:"byteSize"`
				IsBinary bool    `json:"isBinary"`
			} `json:"object"`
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
	return blob, nil
}
