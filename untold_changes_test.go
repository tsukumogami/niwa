package niwa

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authcheck"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/testutil/fixturews"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// untoldMembers are the document's two members about untold changes.
type untoldMembers struct {
	State string `json:"untold_changes_state"`
	Count *int   `json:"untold_changes"`
}

// untold is what the library says of the changes s hasn't been told about, in
// its field and in its document, and the state and reason of the answer.
func untold(t *testing.T, s fixturews.Session) (count *int, doc untoldMembers, state, reason string) {
	t.Helper()
	a, err := SessionAuthority(t.Context(), s.Dir, s.ID, AuthorityOptions{})
	must(t, err)
	var body strings.Builder
	must(t, a.WriteJSON(&body))
	must(t, json.Unmarshal([]byte(body.String()), &doc))
	return a.UntoldChanges, doc, a.State, a.Reason
}

// files is every file under w's folders, with its content and its times.
func files(t *testing.T, w *fixturews.Workspace) map[string]string {
	t.Helper()
	all := map[string]string{}
	must(t, filepath.WalkDir(filepath.Dir(w.Root), func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		all[path] = info.ModTime().String()
		if info.Mode().IsRegular() {
			body, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			all[path] += string(body)
		}
		return nil
	}))
	return all
}

// The number is the one of the workspace root's copy of the record, and where
// that copy can't give one the answer says unknown and has no number.
func TestUntoldChangesOfASession(t *testing.T) {
	// changed is s's record after a number of changes, told of them noticed.
	changed := func(t *testing.T, s fixturews.Session, changes, noticed int) authority.Record {
		t.Helper()
		rec, _, err := workspace.ReadAuthorityCopy(s.Root, s.DispatchID)
		must(t, err)
		for i := range changes {
			req := authority.ChangeRequest{Add: []authority.Authority{authority.CloseIssue}}
			if i%2 == 1 {
				req = authority.ChangeRequest{Remove: []authority.Authority{authority.CloseIssue}}
			}
			_, err := authority.Apply(&rec, req, time.Date(2026, 12, 15, 18, 0, 0, 0, time.UTC), authority.Actor{Kind: authority.ActorPerson, Via: authority.ViaTerminal})
			must(t, err)
			rec.Change.Noticed = noticed
		}
		return rec
	}
	atRoot := func(changes, noticed int) func(*testing.T, *fixturews.Workspace) {
		return func(t *testing.T, w *fixturews.Workspace) {
			must(t, workspace.WriteAuthorityCopy(w.Root, changed(t, w.Running, changes, noticed)))
		}
	}
	inInstance := func(t *testing.T, s fixturews.Session, rec authority.Record) {
		must(t, workspace.WriteAuthorityRecord(s.Dir, rec))
	}
	rootCopy := func(s fixturews.Session) string { return workspace.AuthorityCopyPath(s.Root, s.DispatchID) }
	overRoot := func(body string) func(*testing.T, *fixturews.Workspace) {
		return func(t *testing.T, w *fixturews.Workspace) {
			must(t, os.WriteFile(rootCopy(w.Running), []byte(body), 0o600))
		}
	}
	const unknown = -1
	for name, c := range map[string]struct {
		setup         func(*testing.T, *fixturews.Workspace)
		want          int
		state, reason string
	}{
		"no change":              {func(*testing.T, *fixturews.Workspace) {}, 0, AuthorityBound, ""},
		"one untold":             {atRoot(1, 0), 1, AuthorityBound, ""},
		"several untold":         {atRoot(3, 0), 3, AuthorityBound, ""},
		"all told":               {atRoot(3, 3), 0, AuthorityBound, ""},
		"one told and two not":   {atRoot(3, 1), 2, AuthorityBound, ""},
		"more told than changes": {atRoot(1, 2), unknown, AuthorityBound, ""},
		"another number in the instance's copy": {func(t *testing.T, w *fixturews.Workspace) {
			atRoot(2, 0)(t, w)
			inInstance(t, w.Running, changed(t, w.Running, 0, 2))
		}, 2, AuthorityBound, ""},
		"an unusable copy in the instance": {func(t *testing.T, w *fixturews.Workspace) {
			atRoot(2, 0)(t, w)
			must(t, os.WriteFile(workspace.AuthorityRecordPath(w.Running.Dir), []byte("not JSON"), 0o600))
		}, 2, AuthorityBound, ""},
		"only the instance's copy": {func(t *testing.T, w *fixturews.Workspace) {
			inInstance(t, w.Running, changed(t, w.Running, 2, 0))
			must(t, os.Remove(rootCopy(w.Running)))
		}, unknown, AuthorityRecordUnusable, authority.ReasonRootCopyMissing},
		"no copy": {func(t *testing.T, w *fixturews.Workspace) {
			must(t, os.Remove(workspace.AuthorityRecordPath(w.Running.Dir)))
			must(t, os.Remove(rootCopy(w.Running)))
		}, unknown, AuthorityRecordUnusable, authority.ReasonRecordMissing},
		"a copy that isn't JSON": {overRoot("not JSON"), unknown, AuthorityRecordUnusable, authority.ReasonRecordMalformed},
		"a copy of a later niwa": {func(t *testing.T, w *fixturews.Workspace) {
			overRoot(`{"schema": "niwa.authority.record/v2", "dispatch_id": "`+w.Running.DispatchID+`"}`)(t, w)
		}, unknown, AuthorityBound, ""},
		"changes that can't be read": {func(t *testing.T, w *fixturews.Workspace) {
			body, err := os.ReadFile(rootCopy(w.Running))
			must(t, err)
			var members map[string]any
			must(t, json.Unmarshal(body, &members))
			members["change"] = "not an object"
			body, err = json.Marshal(members)
			must(t, err)
			overRoot(string(body))(t, w)
		}, unknown, AuthorityBound, ""},
	} {
		t.Run(name, func(t *testing.T) {
			w := inside(t)
			c.setup(t, w)
			before := files(t, w)
			count, doc, state, reason := untold(t, w.Running)
			if state != c.state || reason != c.reason {
				t.Errorf("the answer is %s (%s), want %s (%s)", state, reason, c.state, c.reason)
			}
			if c.want == unknown {
				if count != nil || doc.Count != nil || doc.State != "unknown" {
					t.Errorf("the field is %v and the document has %+v, want no number and unknown", count, doc)
				}
			} else if count == nil || *count != c.want || doc.Count == nil || *doc.Count != c.want || doc.State != "counted" {
				t.Errorf("the field is %v and the document has %+v, want %d in both", count, doc, c.want)
			}

			// A second read finds what the first found: it told the session
			// nothing and wrote nothing.
			untold(t, w.Running)
			after := files(t, w)
			for path := range before {
				if after[path] != before[path] {
					t.Errorf("the read changed or removed %s", path)
				}
			}
			if len(after) != len(before) {
				t.Errorf("the read left %d files and folders, and there were %d", len(after), len(before))
			}
		})
	}
}

// niwa has no record to count from for a session it didn't dispatch here, so it
// doesn't say there are none.
func TestUntoldChangesOfASessionNotDispatchedHere(t *testing.T) {
	w := inside(t)
	for name, s := range map[string]fixturews.Session{
		"an id the workspace doesn't hold": {Dir: w.Running.Dir, ID: "abcdefab-0000-4000-8000-000000000001"},
		"another instance's session":       {Dir: w.Running.Dir, ID: w.Stopped.ID},
	} {
		if count, doc, state, _ := untold(t, s); state != AuthorityNotDispatched || count != nil || doc.Count != nil || doc.State != "unknown" {
			t.Errorf("%s: the answer is %s, the field %v and the document has %+v, want no number and unknown", name, state, count, doc)
		}
	}
}

// Registering a session writes no authority record, so its number is unknown.
func TestUntoldChangesOfARegisteredSession(t *testing.T) {
	w := inside(t)
	inst := registrable(t, w, "fixture-registered", "d0000000-0000-4000-8000-0000000000aa")
	_, err := RegisterSession(t.Context(), inst, besideOptions())
	must(t, err)
	count, doc, state, reason := untold(t, fixturews.Session{Dir: inst.Path, ID: besideSession})
	if state != AuthorityRecordUnusable || reason != authority.ReasonRecordMissing {
		t.Errorf("the answer is %s (%s)", state, reason)
	}
	if count != nil || doc.Count != nil || doc.State != "unknown" {
		t.Errorf("the field is %v and the document has %+v, want no number and unknown", count, doc)
	}
}

// The gate and the other readers of the bare answer aren't given the number.
func TestTheBareAnswerHasNoUntoldChanges(t *testing.T) {
	w := inside(t)
	found, err := workspace.InstanceRoot(w.Running.Dir)
	must(t, err)
	doc, err := authcheck.Answer(t.Context(), w.Running.ID, found, nil)
	must(t, err)
	body, err := json.Marshal(doc)
	must(t, err)
	if doc.State != authority.StateBound || strings.Contains(string(body), "untold") {
		t.Errorf("the answer is\n%s", body)
	}
}
