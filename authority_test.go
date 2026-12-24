package niwa

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authcheck"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/testutil/fixturews"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// authorityOnlyInDocument lists the members of the authority check's document
// that no exported field has, each with the reason. A name that ends in a dot
// stands for every member under it.
var authorityOnlyInDocument = map[string]string{
	"schema":                   "names the document's format, which only a reader of the JSON needs",
	"binding":                  "which record tied the session to its dispatch; the grant is the same whichever did",
	"session.":                 "the session and the instance the caller asked about",
	"parent.":                  "who dispatched the session, which changes nothing it holds",
	"pass_on":                  "MayPassOn says it for each point asked",
	"level_source":             "which layer of the configuration set the level",
	"level_since":              "when the session got its level",
	"level_since_at_or_before": "when the session got its level",
	"grant_ceiling_source":     "which layer of the configuration set the ceiling the grant is already held to",
	"dispatch":                 "whether the session may dispatch, which niwa dispatch checks itself",
	"dispatch_source":          "whether the session may dispatch, which niwa dispatch checks itself",
	"mcp_servers":              "the tool servers the session was launched with, which settle nothing",
	"mcp_servers_source":       "the tool servers the session was launched with, which settle nothing",
	"roles.":                   "what niwa's gate lets a role run, which the gate reads itself",
	"machine.":                 "this host as a machine setting names it, for a person writing one",
	"root_session.":            "the session at the instance's root that asks, for a person writing a machine setting",
	"gate_table":               "why no operations are listed; niwa's gate refuses by itself while its table can't be read",
	"points.operations.":       "the gate's operations under a point; Refused says when it refuses them all",
}

// onlyInDocument is the entry of authorityOnlyInDocument for name.
func onlyInDocument(name string) (entry, reason string) {
	for entry, reason := range authorityOnlyInDocument {
		if entry == name || (strings.HasSuffix(entry, ".") && strings.HasPrefix(name, entry)) {
			return entry, reason
		}
	}
	return "", ""
}

// members adds the name of every member of a decoded JSON document that holds
// no other to names.
func members(v any, name string, names map[string]bool) {
	switch v := v.(type) {
	case map[string]any:
		for key, value := range v {
			members(value, strings.TrimPrefix(name+"."+key, "."), names)
		}
	case []any:
		for _, value := range v {
			members(value, name, names)
		}
	default:
		names[name] = true
	}
}

// Every member of the authority check's document has an exported field or is
// listed as document only.
func TestEveryAuthorityMemberIsProjectedOrListed(t *testing.T) {
	n := 0
	var doc authority.CheckDoc
	fill(reflect.ValueOf(&doc).Elem(), &n)
	// Only a bound answer writes a point's operations, and any value but off
	// excludes the author.
	doc.State, doc.Points[0].AuthorExclusion = authority.StateBound, "off"
	fields := func() string {
		a := *projectAuthority(doc)
		a.doc = authority.CheckDoc{}
		return fmt.Sprintf("%+v", a)
	}
	before := fields()
	used := map[string]bool{}
	judge := func(name string, projected bool) {
		entry, reason := onlyInDocument(name)
		used[entry] = true
		if projected == (reason != "") {
			t.Errorf("the document's member %s: has an exported field is %t, and the reason it has none is %q", name, projected, reason)
		}
	}
	seen := map[string]bool{}
	leaves(reflect.ValueOf(&doc).Elem(), "", func(name string, v reflect.Value) {
		seen[name] = true
		old := reflect.New(v.Type()).Elem()
		old.Set(v)
		if v.Kind() == reflect.Bool {
			v.SetBool(!v.Bool())
		} else {
			fill(v, &n)
		}
		projected := fields() != before
		v.Set(old)
		judge(name, projected)
	})

	// The document also writes what it keeps in unexported fields. One
	// operation of the two isn't refused, so the point stays as it is.
	operations := make([]authority.CheckOperation, 2)
	fill(reflect.ValueOf(&operations).Elem().Index(0), &n)
	fill(reflect.ValueOf(&operations).Elem().Index(1), &n)
	operations[1].Refused = false
	doc.SetOperations(0, operations)
	encoded, err := json.Marshal(doc)
	must(t, err)
	var decoded any
	must(t, json.Unmarshal(encoded, &decoded))
	written := map[string]bool{}
	members(decoded, "", written)
	for name := range written {
		if !seen[name] {
			judge(name, false)
		}
	}
	for name := range seen {
		if !written[name] {
			t.Errorf("the document with every member set doesn't write %s", name)
		}
	}
	for entry, reason := range authorityOnlyInDocument {
		if !used[entry] || reason == "" {
			t.Errorf("authorityOnlyInDocument's entry %s names nothing in the document, or gives no reason", entry)
		}
	}
}

// standing is SessionAuthority's document and error for s in its instance. An
// answer beside an error is an error no caller of standing expects.
func standing(ctx context.Context, s fixturews.Session, points ...string) (string, error) {
	a, err := SessionAuthority(ctx, s.Dir, s.ID, AuthorityOptions{Points: points})
	if err != nil {
		if a != nil {
			err = fmt.Errorf("an answer came with the error %v", err)
		}
		return "", err
	}
	var doc strings.Builder
	err = a.WriteJSON(&doc)
	return doc.String(), err
}

// What the call can't take is refused before the check runs, and with it any
// read of the session's records.
func TestAuthorityRefusals(t *testing.T) {
	w := inside(t)
	t.Chdir(w.Root)
	ran := false
	check := authcheck.Check
	swap(t, &authcheck.Check, func(ctx context.Context, id string, found workspace.FoundInstance, points []string, find authcheck.Finder) (authority.CheckDoc, error) {
		ran = true
		return check(ctx, id, found, points, find)
	})
	repo := w.AddRepository(t, w.Running)
	ask := func(dir, id string, points ...string) error {
		t.Helper()
		_, err := standing(t.Context(), fixturews.Session{Dir: dir, ID: id}, points...)
		return err
	}
	for name, dir := range map[string]string{
		"empty": "", "relative": w.Running.Instance, "inside an instance": repo, "a workspace's root": w.Root, "nothing there": w.Running.Dir + "-absent",
	} {
		if err := ask(dir, w.Running.ID); reasonOf(err) != "not-instance-root" {
			t.Errorf("%s: got %v, want the reason not-instance-root", name, err)
		}
	}
	for _, id := range []string{
		"", "session", strings.ToUpper("abcdefab-0000-4000-8000-000000000001"), w.Running.ID + "\n", "../sessions/" + w.Running.ID, w.Running.ID[:35],
	} {
		if err := ask(w.Running.Dir, id); reasonOf(err) != "session-id-invalid" {
			t.Errorf("the id %q: got %v, want the reason session-id-invalid", id, err)
		}
	}
	for _, point := range []string{"", "Merge PR", "merge_pr", "../close"} {
		if err := ask(w.Running.Dir, w.Running.ID, "close", point); reasonOf(err) != "failed" {
			t.Errorf("the point %q: got %v, want an error", point, err)
		}
	}
	if ran {
		t.Error("a refused call ran the check")
	}
	if err := ask(w.Running.Dir, w.Running.ID, "close"); err != nil || !ran {
		t.Errorf("got %v, and the check ran is %t, so this test shows nothing", err, ran)
	}
}

// A refresh that moves the configuration aside after the call has found the
// instance changes nothing a session holds, and the call doesn't put the
// configuration back. The session mappings move with it, so the lineage entry
// is what ties the session to its dispatch meanwhile.
func TestAuthorityDuringARefresh(t *testing.T) {
	w := inside(t)
	points := []string{"merge-pr", "close"}
	config := filepath.Join(w.Root, ".niwa")
	check, aside := authcheck.Check, false
	swap(t, &authcheck.Check, func(ctx context.Context, id string, found workspace.FoundInstance, points []string, find authcheck.Finder) (authority.CheckDoc, error) {
		if aside {
			must(t, os.Rename(config, config+".prev"))
		}
		return check(ctx, id, found, points, find)
	})
	for _, s := range []fixturews.Session{w.Running, w.Stopped, {Dir: w.Running.Dir, ID: "abcdefab-0000-4000-8000-000000000001"}} {
		aside = false
		want, err := standing(t.Context(), s, points...)
		must(t, err)
		want = strings.Replace(want, `"binding": "mapping"`, `"binding": "lineage"`, 1)
		aside = true
		got, err := standing(t.Context(), s, points...)
		must(t, err)
		if got != want {
			t.Errorf("during a refresh the document is\n%s\nand without one\n%s", got, want)
		}
		if _, err := os.Lstat(config); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("the call put the configuration back: %v", err)
		}
		must(t, os.Rename(config+".prev", config))
	}
}

// ending is a context that ends once it has been looked at left times.
type ending struct {
	context.Context
	left int
}

func (c *ending) Err() error {
	if c.left == 0 {
		return context.Canceled
	}
	c.left--
	return nil
}

// endsAnywhere checks that call gives the context's error and no answer
// wherever in the read its context ends, and an answer once it doesn't.
func endsAnywhere(t *testing.T, call func(context.Context) (answered bool, err error)) {
	t.Helper()
	for looks := range 50 {
		answered, err := call(&ending{t.Context(), looks})
		if err == nil && answered {
			// The first look is before the read, and the last after it.
			if looks < 3 {
				t.Errorf("the call looked at its context %d times", looks)
			}
			return
		}
		if answered || !errors.Is(err, context.Canceled) {
			t.Errorf("ended after %d looks: got an answer is %t, and %v, want the context's error", looks, answered, err)
		}
	}
	t.Error("the call never answered")
}

func TestAuthorityWhoseContextEnds(t *testing.T) {
	w := inside(t)
	for _, id := range []string{w.Running.ID, w.Stopped.ID} {
		endsAnywhere(t, func(ctx context.Context) (bool, error) {
			a, err := SessionAuthority(ctx, w.Running.Dir, id, AuthorityOptions{Points: []string{"merge-pr"}})
			return a != nil, err
		})
	}
}

// Text from a record comes back cleaned, in a field and in an error.
func TestAuthorityTextIsCleaned(t *testing.T) {
	w := inside(t)
	planted := escape + "a " + token
	n := 0
	var doc authority.CheckDoc
	fill(reflect.ValueOf(&doc).Elem(), &n)
	doc.Grant[0].Authority, doc.Grant[0].Sources[0], doc.Grant[0].Reason, doc.Grant[0].ReasonSource = planted, planted, planted, planted
	doc.Points[0].Source = planted
	swap(t, &authcheck.Check, func(context.Context, string, workspace.FoundInstance, []string, authcheck.Finder) (authority.CheckDoc, error) {
		return doc, nil
	})
	a, err := SessionAuthority(t.Context(), w.Running.Dir, w.Running.ID, AuthorityOptions{})
	must(t, err)
	swap(t, &authcheck.Check, func(context.Context, string, workspace.FoundInstance, []string, authcheck.Finder) (authority.CheckDoc, error) {
		return doc, errors.New(planted)
	})
	b, err := SessionAuthority(t.Context(), w.Running.Dir, w.Running.ID, AuthorityOptions{})
	if err == nil || b != nil {
		t.Fatalf("got %v and %v, want an error alone", b, err)
	}
	for what, got := range map[string]string{
		"authority": a.Grant[0].Authority, "source": a.Grant[0].Sources[0], "reason": a.Grant[0].Reason, "reason's source": a.Grant[0].ReasonSource,
		"point's source": a.Points[0].Source, "error": err.Error(),
	} {
		if strings.Contains(got, token) || strings.Contains(got, "\x1b") || !strings.Contains(got, "a [redacted]") {
			t.Errorf("the %s came back as %q", what, got)
		}
	}
}
