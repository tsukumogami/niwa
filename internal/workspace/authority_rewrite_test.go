package workspace

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	// The authority package of niwa v0.56.0, the release before niwa
	// authority change, copied unchanged (see its frozen.go).
	old "github.com/tsukumogami/niwa/internal/authority/testdata/v0560"
	// The authority package of niwa v0.60.0, the latest release before the
	// pass-on right, copied unchanged (see its frozen.go).
	v060 "github.com/tsukumogami/niwa/internal/authority/testdata/v0600"
)

const rewriteDispatchID = "3c803591-4c01-486f-a927-f96ec399d6a7"

// goldenRecordFile is the record file a launch writer writes for
// goldenLaunchRecord: internal/authority's goldenV1 document and a newline.
const goldenRecordFile = `{
  "schema": "niwa.authority.record/v1",
  "record": true,
  "dispatch_id": "3c803591-4c01-486f-a927-f96ec399d6a7",
  "parent_session_id": "session_abc-123",
  "parent_dispatch_id": "7f1d2c3b-9a8e-4d6c-b5a4-0e1f2a3b4c5d",
  "parent_dispatch_source": "cwd",
  "level": "strict",
  "level_source": "flag",
  "level_ceiling": "supervised",
  "level_ceiling_source": "workspace",
  "grant_ceiling": [
    "merge-pr",
    "close-issue"
  ],
  "grant_ceiling_source": "machine",
  "roles": [
    "coordinator"
  ],
  "grant": [
    {
      "authority": "merge-pr",
      "sources": [
        "role:coordinator"
      ],
      "reason": "",
      "reason_source": "none"
    },
    {
      "authority": "close-issue",
      "sources": [
        "dispatch",
        "role:coordinator"
      ],
      "reason": "",
      "reason_source": "none"
    }
  ],
  "unknown_grant": [],
  "dispatch": "allowed",
  "dispatch_source": "dispatcher",
  "mcp_servers": [
    "github"
  ],
  "mcp_servers_source": "dispatcher"
}
`

func goldenLaunchRecord(t *testing.T) authority.Record {
	t.Helper()
	rec, err := authority.ParseRecord([]byte(goldenRecordFile))
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

// The launch writers write through the helper's merge over an empty object,
// and their bytes are what they always were.
func TestLaunchWritersWriteTodaysBytes(t *testing.T) {
	rec := goldenLaunchRecord(t)
	inst := authorityInstance(t)
	root := t.TempDir()
	if err := WriteAuthorityRecord(inst, rec); err != nil {
		t.Fatal(err)
	}
	if err := WriteAuthorityCopy(root, rec); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{AuthorityRecordPath(inst), AuthorityCopyPath(root, rewriteDispatchID)} {
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != goldenRecordFile {
			t.Errorf("%s =\n%s\nwant\n%s", path, got, goldenRecordFile)
		}
	}
	// A watch review's record, the root share's, is the marshal and a
	// newline too.
	review := authority.RootRecord(authority.Policy{})
	review.DispatchID = rewriteDispatchID
	review.ParentSessionSource = "none"
	other := authorityInstance(t)
	if err := WriteAuthorityRecord(other, review); err != nil {
		t.Fatal(err)
	}
	want, err := review.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(AuthorityRecordPath(other))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want)+"\n" {
		t.Errorf("review record =\n%s\nwant\n%s", got, want)
	}
}

// A launch writer merges over an empty object, never over the file already
// at the path: a stale change member there doesn't survive.
func TestLaunchWriterDoesNotKeepAStaleFile(t *testing.T) {
	inst := authorityInstance(t)
	stale := strings.Replace(goldenRecordFile, `"mcp_servers_source": "dispatcher"`, `"mcp_servers_source": "dispatcher", "x_stale": true`, 1)
	if err := os.WriteFile(AuthorityRecordPath(inst), []byte(stale), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteAuthorityRecord(inst, goldenLaunchRecord(t)); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(AuthorityRecordPath(inst))
	if string(got) != goldenRecordFile {
		t.Errorf("record =\n%s", got)
	}
}

// rewriteFixture lays down the root copy and the instance copy holding the
// same bytes, and returns the root and the instance.
func rewriteFixture(t *testing.T, data string) (string, string) {
	t.Helper()
	root := t.TempDir()
	inst := authorityInstance(t)
	dir := filepath.Join(root, AuthorityCopyDirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(AuthorityCopyPath(root, rewriteDispatchID), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(AuthorityRecordPath(inst), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return root, inst
}

func readBoth(t *testing.T, root, inst string) (string, string) {
	t.Helper()
	c, err := os.ReadFile(AuthorityCopyPath(root, rewriteDispatchID))
	if err != nil {
		t.Fatal(err)
	}
	i, err := os.ReadFile(AuthorityRecordPath(inst))
	if err != nil {
		t.Fatal(err)
	}
	return string(c), string(i)
}

// futureRecordFile is a changed record carrying two members a later niwa
// wrote: x_future at the top level and x_inner inside change, in the form a
// rewrite writes (members compacted, then indented).
const futureRecordFile = `{
  "schema": "niwa.authority.record/v1",
  "record": true,
  "dispatch_id": "3c803591-4c01-486f-a927-f96ec399d6a7",
  "parent_session_id": "",
  "parent_dispatch_id": "",
  "parent_dispatch_source": "none",
  "x_future": {
    "relation": "peer",
    "weights": [
      1.50,
      2
    ]
  },
  "level": "autonomous",
  "level_source": "workspace",
  "level_ceiling": "autonomous",
  "level_ceiling_source": "workspace",
  "grant_ceiling": [
    "merge-pr",
    "close-issue",
    "cut-release"
  ],
  "grant_ceiling_source": "workspace",
  "roles": [],
  "grant": [
    {
      "authority": "merge-pr",
      "sources": [
        "dispatch"
      ],
      "reason": "",
      "reason_source": "none"
    },
    {
      "authority": "close-issue",
      "sources": [
        "dispatch"
      ],
      "reason": "",
      "reason_source": "none"
    }
  ],
  "unknown_grant": [],
  "dispatch": "allowed",
  "dispatch_source": "root-share",
  "mcp_servers": [],
  "mcp_servers_source": "root-share",
  "change": {
    "roles": [],
    "withheld": [],
    "dispatched": {
      "level": "autonomous",
      "level_source": "workspace",
      "roles": [],
      "grant": [
        {
          "authority": "merge-pr",
          "sources": [
            "dispatch"
          ]
        }
      ]
    },
    "history": [
      {
        "at": "2026-12-15T18:00:00Z",
        "by": {
          "kind": "person"
        },
        "via": "terminal",
        "added": [
          "close-issue"
        ],
        "removed": []
      }
    ],
    "dropped": 0,
    "noticed": 0,
    "x_inner": {
      "keep": "<me>"
    }
  }
}
`

func TestRewriteAuthorityRecord_KeepsUnknownMembersByteForByte(t *testing.T) {
	root, inst := rewriteFixture(t, futureRecordFile)
	identity := func(*authority.Record) error { return nil }
	for i := 0; i < 2; i++ {
		if err := RewriteAuthorityRecord(root, inst, rewriteDispatchID, identity); err != nil {
			t.Fatalf("rewrite %d: %v", i+1, err)
		}
		c, in := readBoth(t, root, inst)
		if c != futureRecordFile || in != futureRecordFile {
			t.Fatalf("rewrite %d changed the record:\n%s", i+1, c)
		}
	}
	// A rewrite that changes something keeps both members' bytes too.
	err := RewriteAuthorityRecord(root, inst, rewriteDispatchID, func(rec *authority.Record) error {
		rec.Change.Noticed = authority.NoticeTotal(*rec)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	c, in := readBoth(t, root, inst)
	want := strings.Replace(futureRecordFile, `"noticed": 0`, `"noticed": 1`, 1)
	if c != want || in != want {
		t.Errorf("record after advancing noticed =\n%s\nwant\n%s", c, want)
	}
}

func TestRewriteAuthorityRecord_RefusesALaterVersion(t *testing.T) {
	v2 := `{"schema": "niwa.authority.record/v2", "dispatch_id": "` + rewriteDispatchID + `", "anything": 1}` + "\n"
	root, inst := rewriteFixture(t, v2)
	past := time.Now().Add(-time.Hour)
	for _, p := range []string{AuthorityCopyPath(root, rewriteDispatchID), AuthorityRecordPath(inst)} {
		if err := os.Chtimes(p, past, past); err != nil {
			t.Fatal(err)
		}
	}
	called := false
	err := RewriteAuthorityRecord(root, inst, rewriteDispatchID, func(*authority.Record) error {
		called = true
		return nil
	})
	if !errors.Is(err, ErrNewerVersionRecord) {
		t.Fatalf("err = %v, want ErrNewerVersionRecord", err)
	}
	if called {
		t.Error("the change function ran on a later version's record")
	}
	c, in := readBoth(t, root, inst)
	if c != v2 || in != v2 {
		t.Errorf("a later version's record was rewritten")
	}
	for _, p := range []string{AuthorityCopyPath(root, rewriteDispatchID), AuthorityRecordPath(inst)} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if !info.ModTime().Equal(past) {
			t.Errorf("%s was touched", p)
		}
	}
}

func TestRewriteAuthorityRecord_AChangeErrorWritesNothing(t *testing.T) {
	root, inst := rewriteFixture(t, futureRecordFile)
	boom := errors.New("refused")
	err := RewriteAuthorityRecord(root, inst, rewriteDispatchID, func(rec *authority.Record) error {
		rec.Level = authority.Strict
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want the change's own error", err)
	}
	c, in := readBoth(t, root, inst)
	if c != futureRecordFile || in != futureRecordFile {
		t.Error("a refused change wrote the record")
	}
}

// The root copy is written before the instance copy: with the instance's
// write failing, the root copy has the change and the instance's doesn't.
func TestRewriteAuthorityRecord_WritesTheRootCopyFirst(t *testing.T) {
	root, inst := rewriteFixture(t, futureRecordFile)
	stateDir := filepath.Join(inst, StateDir)
	if err := os.Chmod(stateDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(stateDir, 0o755) })
	if f, err := os.CreateTemp(stateDir, "probe"); err == nil {
		f.Close()
		t.Skip("the instance's state directory is still writable (running as root?)")
	}
	err := RewriteAuthorityRecord(root, inst, rewriteDispatchID, func(rec *authority.Record) error {
		rec.Change.Noticed = 1
		return nil
	})
	var ice *InstanceCopyError
	if !errors.As(err, &ice) {
		t.Fatalf("err = %v, want an *InstanceCopyError", err)
	}
	c, in := readBoth(t, root, inst)
	if !strings.Contains(c, `"noticed": 1`) {
		t.Error("the root copy wasn't written before the instance copy failed")
	}
	if in != futureRecordFile {
		t.Error("the instance copy changed")
	}
}

// The repair writes the root copy's bytes to an instance copy that differs,
// writes nothing when the two match, and names an instance write it can't
// make as an *InstanceCopyError. A directory in the copy's place stands in
// for a target's .niwa that refuses the write; no rename replaces it, root
// or not.
func TestRepairAuthorityInstanceCopy(t *testing.T) {
	root, inst := rewriteFixture(t, futureRecordFile)
	if repaired, err := RepairAuthorityInstanceCopy(root, inst, rewriteDispatchID); err != nil || repaired {
		t.Fatalf("matching copies: repaired %v, %v", repaired, err)
	}

	p := AuthorityRecordPath(inst)
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(p, "held"), 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := RepairAuthorityInstanceCopy(root, inst, rewriteDispatchID)
	var ice *InstanceCopyError
	if !errors.As(err, &ice) {
		t.Fatalf("blocked copy: err = %v, want an *InstanceCopyError", err)
	}

	if err := os.RemoveAll(p); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(goldenRecordFile), 0o600); err != nil {
		t.Fatal(err)
	}
	if repaired, err := RepairAuthorityInstanceCopy(root, inst, rewriteDispatchID); err != nil || !repaired {
		t.Fatalf("stale copy: repaired %v, %v", repaired, err)
	}
	if c, in := readBoth(t, root, inst); c != in {
		t.Errorf("the repair left the copies different:\n%s\n%s", c, in)
	}
}

func TestRewriteAuthorityRecord_Refusals(t *testing.T) {
	t.Run("missing copy", func(t *testing.T) {
		var re *AuthorityRecordError
		err := RewriteAuthorityRecord(t.TempDir(), "", rewriteDispatchID, func(*authority.Record) error { return nil })
		if !errors.As(err, &re) || re.Class != RecordClassMissing {
			t.Errorf("err = %v, want a missing copy", err)
		}
	})
	t.Run("invalid dispatch id", func(t *testing.T) {
		if err := RewriteAuthorityRecord(t.TempDir(), "", "../x", func(*authority.Record) error { return nil }); err == nil {
			t.Error("an invalid dispatch id was taken")
		}
	})
	t.Run("another dispatch", func(t *testing.T) {
		root, inst := rewriteFixture(t, futureRecordFile)
		other := "7f1d2c3b-9a8e-4d6c-b5a4-0e1f2a3b4c5d"
		if err := os.Rename(AuthorityCopyPath(root, rewriteDispatchID), AuthorityCopyPath(root, other)); err != nil {
			t.Fatal(err)
		}
		var re *AuthorityRecordError
		err := RewriteAuthorityRecord(root, inst, other, func(*authority.Record) error { return nil })
		if !errors.As(err, &re) || re.Class != RecordClassMalformed {
			t.Errorf("err = %v, want malformed", err)
		}
	})
	t.Run("lock held", func(t *testing.T) {
		root, inst := rewriteFixture(t, futureRecordFile)
		prev := authorityRecordLockWait
		authorityRecordLockWait = 100 * time.Millisecond
		t.Cleanup(func() { authorityRecordLockWait = prev })
		release, err := TryFileLock(AuthorityLockPath(root, rewriteDispatchID), "test")
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		err = RewriteAuthorityRecord(root, inst, rewriteDispatchID, func(*authority.Record) error {
			t.Error("the change ran without the lock")
			return nil
		})
		if !errors.Is(err, ErrAuthorityRecordBusy) {
			t.Errorf("err = %v, want ErrAuthorityRecordBusy", err)
		}
	})
	t.Run("too large", func(t *testing.T) {
		root, inst := rewriteFixture(t, futureRecordFile)
		err := RewriteAuthorityRecord(root, inst, rewriteDispatchID, func(rec *authority.Record) error {
			// Unread history entries are written back as stored, so a
			// long run of them grows the record past the limit.
			e := rec.Change.History[0]
			for i := 0; i < 600; i++ {
				rec.Change.History = append(rec.Change.History, e)
			}
			return nil
		})
		if !errors.Is(err, ErrAuthorityRecordTooLarge) {
			t.Fatalf("err = %v, want ErrAuthorityRecordTooLarge", err)
		}
		c, in := readBoth(t, root, inst)
		if c != futureRecordFile || in != futureRecordFile {
			t.Error("a record past the limit was written")
		}
	})
}

// With no instance path the helper writes the root copy alone.
func TestRewriteAuthorityRecord_RootCopyOnly(t *testing.T) {
	root, inst := rewriteFixture(t, futureRecordFile)
	if err := RewriteAuthorityRecord(root, "", rewriteDispatchID, func(rec *authority.Record) error {
		rec.Change.Noticed = 1
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	c, in := readBoth(t, root, inst)
	if !strings.Contains(c, `"noticed": 1`) || in != futureRecordFile {
		t.Error("the root copy alone should have changed")
	}
	if !bytes.HasSuffix([]byte(c), []byte("}\n")) {
		t.Error("the record doesn't end with a newline")
	}
}

// changedThroughTheHelper is the golden launch record after 34 changes made
// through RewriteAuthorityRecord, alternating a removal of both authorities
// with their re-addition and a level move, two entries past the history's
// bound, and with the notice counter advanced to 30: a change member with a
// trimmed history, a dropped count and a noticed count. It returns the root
// and the instance.
func changedThroughTheHelper(t *testing.T) (string, string) {
	t.Helper()
	root, inst := rewriteFixture(t, goldenRecordFile)
	both := []authority.Authority{authority.MergePR, authority.CloseIssue}
	at := time.Date(2026, 12, 15, 18, 0, 0, 0, time.UTC)
	person := authority.Actor{Kind: authority.ActorPerson, Via: authority.ViaTerminal}
	for i := 0; i < authority.MaxHistory+2; i++ {
		err := RewriteAuthorityRecord(root, inst, rewriteDispatchID, func(rec *authority.Record) error {
			req := authority.ChangeRequest{Remove: both, Reason: "rotation & <review>"}
			if i%2 == 1 {
				req = authority.ChangeRequest{Add: both, Level: new(authority.Supervised)}
			}
			_, err := authority.Apply(rec, req, at.Add(time.Duration(i)*time.Minute), person)
			return err
		})
		if err != nil {
			t.Fatalf("change %d: %v", i, err)
		}
	}
	if err := RewriteAuthorityRecord(root, inst, rewriteDispatchID, func(rec *authority.Record) error {
		rec.Change.Noticed = 30
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	c, _ := readBoth(t, root, inst)
	for _, want := range []string{`"dropped": 2`, `"noticed": 30`, `"level_source": "change"`} {
		if !strings.Contains(c, want) {
			t.Fatalf("the changed record has no %s:\n%s", want, c)
		}
	}
	return root, inst
}

func changeMember(t *testing.T, data []byte) []byte {
	t.Helper()
	members, err := objectMembers(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range members {
		if m.key == "change" {
			return m.value
		}
	}
	t.Fatalf("no change member in\n%s", data)
	return nil
}

// A build that predates the change member and rewrites a changed record
// reads it with its own parser, marshals what it read, and merges that over
// the stored bytes, the way RewriteAuthorityRecord does. v0.56.0's marshal
// has no change member, so the merge keeps the stored one: run twice, the
// rewrite leaves the change member, its history, dropped and noticed byte
// for byte, and the rest of the record as well.
func TestAnOlderBuildsRewriteKeepsTheChange(t *testing.T) {
	root, inst := changedThroughTheHelper(t)
	c, _ := readBoth(t, root, inst)
	stored := []byte(c)
	data := stored
	for i := 1; i <= 2; i++ {
		orec, err := old.ParseRecord(data)
		if err != nil {
			t.Fatalf("rewrite %d: the older build reads the record as %v", i, err)
		}
		typed, err := orec.MarshalJSON()
		if err != nil {
			t.Fatal(err)
		}
		members, err := objectMembers(typed)
		if err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(members, func(m jsonMember) bool { return m.key == "change" }) {
			t.Fatal("the older build's marshal writes a change member; the test no longer stands for a build that predates it")
		}
		if data, err = mergeMarshaled(data, typed); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(changeMember(t, data), changeMember(t, stored)) {
			t.Fatalf("rewrite %d changed the change member:\n%s\nwas\n%s", i, changeMember(t, data), changeMember(t, stored))
		}
		// v0.56.0's grant entries predate grant reasons, so its marshal
		// writes each entry without reason and reason_source and the merge
		// takes that: the grant member is the one it changes. Every other
		// member stays byte for byte.
		got, err := objectMembers(data)
		if err != nil {
			t.Fatal(err)
		}
		want, err := objectMembers(stored)
		if err != nil {
			t.Fatal(err)
		}
		notGrant := func(ms []jsonMember) []jsonMember {
			return slices.DeleteFunc(slices.Clone(ms), func(m jsonMember) bool { return m.key == "grant" })
		}
		if !slices.EqualFunc(notGrant(got), notGrant(want), func(a, b jsonMember) bool {
			return a.key == b.key && bytes.Equal(a.value, b.value)
		}) {
			t.Fatalf("rewrite %d changed the record beyond its grant entries:\n%s\nwas\n%s", i, data, stored)
		}
	}
	// The members the older build doesn't own come through unchanged, so
	// this build reads the same history after it.
	rec, err := authority.ParseRecord(data)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Change == nil || len(rec.Change.History) != authority.MaxHistory || rec.Change.Dropped != 2 || rec.Change.Noticed != 30 {
		t.Errorf("after the older rewrite the change reads %+v", rec.Change)
	}
}

// A restored record is the root copy's bytes, so the older build reads it as
// it reads the root copy: valid, at the same level, and holding nothing this
// build doesn't.
func TestAnOlderBuildReadsARestoredRecordAsNoWider(t *testing.T) {
	root, _ := changedThroughTheHelper(t)
	// One more removal, so the restored record has something withheld.
	if err := RewriteAuthorityRecord(root, "", rewriteDispatchID, func(rec *authority.Record) error {
		_, err := authority.Apply(rec, authority.ChangeRequest{Remove: []authority.Authority{authority.MergePR}}, time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC), authority.Actor{Kind: authority.ActorPerson, Via: authority.ViaTerminal})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	restored := authorityInstance(t)
	if ok, err := RestoreAuthorityRecord(root, restored, rewriteDispatchID); err != nil || !ok {
		t.Fatalf("restore = %v, %v", ok, err)
	}
	data, err := os.ReadFile(AuthorityRecordPath(restored))
	if err != nil {
		t.Fatal(err)
	}
	rec, err := authority.ParseRecord(data)
	if err != nil {
		t.Fatal(err)
	}
	orec, err := old.ParseRecord(data)
	if err != nil {
		t.Fatalf("the older build reads the restored record as %v", err)
	}
	if orec.Level.String() != rec.Level.String() {
		t.Errorf("the older build reads level %s, this one %s", orec.Level, rec.Level)
	}
	// Every role grants everything and the root share grants everything,
	// the config that would hand the most back to an older reader.
	all := authority.Authorities()
	p := authority.Policy{BaseCeiling: &all, RootDeclared: true, RootGrant: &all, Roles: map[string][]authority.Authority{"coordinator": all}}
	oall := []old.Authority{old.MergePR, old.CloseIssue, old.CutRelease}
	op := old.Policy{BaseCeiling: &oall, RootDeclared: true, RootGrant: &oall, Roles: map[string][]old.Authority{"coordinator": oall}}
	newer := authority.HeldAuthorities(authority.CurrentGrant(p, rec, nil))
	for _, a := range old.HeldAuthorities(old.CurrentGrant(op, orec, nil)) {
		if a == old.MergePR {
			t.Error("the older build holds the removed merge-pr")
		}
		found := false
		for _, b := range newer {
			found = found || string(b) == string(a)
		}
		if !found {
			t.Errorf("the older build holds %s and this one doesn't (this one holds %v)", a, newer)
		}
	}
}

// passOnCarrierFixture writes a carrier of merge-pr as niwa dispatch
// --pass-on does: the dispatched record to both copies through the launch
// writers, then the pass_on member through RewriteAuthorityRecord, as
// writeDispatchPassOn adds it. It returns the root and the instance.
func passOnCarrierFixture(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	inst := authorityInstance(t)
	rec := goldenLaunchRecord(t)
	rec.Roles, rec.Grant = []string{}, []authority.GrantEntry{}
	if err := WriteAuthorityRecord(inst, rec); err != nil {
		t.Fatal(err)
	}
	if err := WriteAuthorityCopy(root, rec); err != nil {
		t.Fatal(err)
	}
	since := time.Date(2026, 12, 16, 21, 4, 0, 0, time.UTC).Format(time.RFC3339)
	if err := RewriteAuthorityRecord(root, inst, rewriteDispatchID, func(rec *authority.Record) error {
		rec.PassOn = []authority.PassOnEntry{{Authority: authority.MergePR, Since: since}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return root, inst
}

func member(t *testing.T, data []byte, key string) []byte {
	t.Helper()
	members, err := objectMembers(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range members {
		if m.key == key {
			return m.value
		}
	}
	t.Fatalf("no %s member in\n%s", key, data)
	return nil
}

// v0.60.0 has no pass_on member, so when it rewrites a carrier's record its
// marshal leaves the member out and the merge keeps it as stored: run twice,
// the rewrite leaves pass_on byte for byte, and v0.60.0 reads the carrier as
// holding nothing each time.
func TestAnOlderBuildsRewriteKeepsThePassOnRight(t *testing.T) {
	root, inst := passOnCarrierFixture(t)
	c, i := readBoth(t, root, inst)
	if c != i {
		t.Fatalf("the two copies differ:\n%s\n---\n%s", c, i)
	}
	stored := []byte(c)
	passOn := member(t, stored, "pass_on")
	if !bytes.Contains(passOn, []byte(`"merge-pr"`)) {
		t.Fatalf("the carrier's pass_on is %s", passOn)
	}
	data := stored
	for n := 1; n <= 2; n++ {
		orec, err := v060.ParseRecord(data)
		if err != nil {
			t.Fatalf("rewrite %d: v0.60.0 reads the record as %v", n, err)
		}
		if held := v060.RecordedHeld(v060.Policy{}, orec); len(held) != 0 {
			t.Errorf("rewrite %d: v0.60.0 holds %v for the carrier", n, held)
		}
		typed, err := orec.MarshalJSON()
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(typed, []byte(`"pass_on"`)) {
			t.Fatal("v0.60.0's marshal writes pass_on; the test no longer stands for a build that predates it")
		}
		if data, err = mergeMarshaled(data, typed); err != nil {
			t.Fatal(err)
		}
		if got := member(t, data, "pass_on"); !bytes.Equal(got, passOn) {
			t.Fatalf("rewrite %d changed pass_on:\n%s\nwas\n%s", n, got, passOn)
		}
		if !bytes.Equal(data, stored) {
			t.Fatalf("rewrite %d changed the record:\n%s\nwas\n%s", n, data, stored)
		}
	}
	rec, err := authority.ParseRecord(data)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(authority.PassOnAuthorities(rec.PassOn), []authority.Authority{authority.MergePR}) {
		t.Errorf("after v0.60.0's rewrites this build reads the right as %v", rec.PassOn)
	}
}
