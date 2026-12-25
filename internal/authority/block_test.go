package authority_test

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/authority/blocktest"
)

var updateBlockGolden = flag.Bool("update-block-golden", false, "rewrite testdata/authority-block from the renderer's output")

const (
	blockDispatch = "3c803591-4c01-486f-a927-f96ec399d6a7"
	blockParentID = "e0a4d8b2-61c3-4f0e-b7a9-3d2c1f5e8a40"
	blockParentDp = "9f0c2a11-77b2-4d0e-8a51-0c1d2e3f4a5b"
	blockParentNm = "plugin_coordinator-1a2b3c4d"
)

// blockRecord is a bound record holding all three authorities: merge-pr with
// a role reason, close-issue with a dispatch reason, cut-release with none.
func blockRecord() authority.Record {
	return authority.Record{
		Schema:      authority.SchemaV1,
		Present:     true,
		DispatchID:  blockDispatch,
		Level:       authority.Autonomous,
		LevelSource: authority.LayerWorkspace,
		Principal:   &authority.PrincipalDoc{Name: "dana", Source: "declared", Trust: "observed"},
		Grant: []authority.GrantEntry{
			{Authority: authority.MergePR, Sources: []authority.Source{authority.RoleSource("coordinator")},
				Reason: authority.GrantReason{Text: "lands its lane's reviewed pull requests", Source: authority.ReasonRole}},
			{Authority: authority.CloseIssue, Sources: []authority.Source{authority.SourceDispatch},
				Reason: authority.GrantReason{Text: "closes the issues its pull requests fix", Source: authority.ReasonDispatch}},
			{Authority: authority.CutRelease, Sources: []authority.Source{authority.RoleSource("coordinator")}},
		},
	}
}

func addressParent() *authority.CheckParent {
	yes := true
	return &authority.CheckParent{DispatchID: blockParentDp, DispatchSource: "observed", SessionID: blockParentID,
		SessionSource: "observed", SessionName: blockParentNm, AcceptsSessionMessages: &yes}
}

func bound(rec authority.Record, parent *authority.CheckParent) authority.CheckDoc {
	return authority.CheckBound(authority.BindingMapping, rec, parent, authority.LaunchPermission{}, nil)
}

// golden compares got with testdata/authority-block/<name>.golden, or
// rewrites it under -update-block-golden.
func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", "authority-block", name+".golden")
	if *updateBlockGolden {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s (run with -update-block-golden to write it): %v", path, err)
	}
	if got != string(want) {
		t.Errorf("%s differs:\n--- got\n%s--- want\n%s", path, got, want)
	}
}

func statementsText() string {
	return strings.Join(authority.BlockStatements, "\n") + "\n"
}

// TestBlockGoldens fixes the block's text for each labelled line and each
// state, for the guide to quote.
func TestBlockGoldens(t *testing.T) {
	noGrant := blockRecord()
	noGrant.Grant = nil
	noPrincipal := blockRecord()
	noPrincipal.Principal = nil
	unknownOnly := blockRecord()
	unknownOnly.Grant = []authority.GrantEntry{{Authority: "deploy-prod", Sources: []authority.Source{authority.SourceDispatch},
		Reason: authority.GrantReason{Text: "never printed", Source: authority.ReasonDispatch}}}
	supervised := blockRecord()
	supervised.Level = authority.Supervised
	for _, tc := range []struct {
		name string
		got  string
	}{
		{"statements", statementsText()},
		{"bound-full", authority.RenderBlock(bound(blockRecord(), addressParent()), "acceptEdits")},
		{"bound-supervised", authority.RenderBlock(bound(supervised, addressParent()), "acceptEdits")},
		{"no-principal-no-mode", authority.RenderBlock(bound(noPrincipal, nil), "")},
		{"no-grant", authority.RenderBlock(bound(noGrant, nil), "")},
		{"unknown-authority-only", authority.RenderBlock(bound(unknownOnly, nil), "")},
		{"unreadable", authority.RenderBlock(authority.CheckRecordUnusable(blockDispatch, authority.ReasonRecordMalformed, nil), "acceptEdits")},
		{"not-dispatched", authority.RenderBlock(authority.CheckNotDispatched(authority.ReasonNoMapping, nil), "")},
		{"codex", authority.RenderBlock(bound(blockRecord(), nil), "workspace-write") + authority.CodexReadBackLine},
		{"parent-address", authority.RenderBlock(bound(blockRecord(), addressParent()), "")},
		{"parent-no-address", authority.RenderBlock(bound(blockRecord(), &authority.CheckParent{DispatchID: blockParentDp, SessionID: blockParentID, SessionSource: "handed"}), "")},
		{"parent-stripped", authority.RenderBlock(bound(blockRecord(), &authority.CheckParent{SessionSource: "stripped"}), "")},
		{"parent-dispatch-stripped", authority.RenderBlock(bound(blockRecord(), &authority.CheckParent{DispatchID: blockParentDp, DispatchSource: "observed"}), "")},
		{"parent-none", authority.RenderBlock(bound(blockRecord(), nil), "")},
	} {
		t.Run(tc.name, func(t *testing.T) { golden(t, tc.name, tc.got) })
	}
}

// TestBlockParentForms pins the Parent and Escalation target lines for the
// four parent forms, and that a link source niwa doesn't define prints as
// unknown.
func TestBlockParentForms(t *testing.T) {
	unverifiedAddress := addressParent()
	unverifiedAddress.SessionSource = "unverified"
	for _, tc := range []struct {
		name               string
		parent             *authority.CheckParent
		parentLine, target string
	}{
		{"address", addressParent(),
			`Parent: "plugin_coordinator-1a2b3c4d" (session "` + blockParentID + `", link observed)`, `Escalation target: "plugin_coordinator-1a2b3c4d"`},
		{"no address", &authority.CheckParent{SessionID: blockParentID, SessionSource: "handed"},
			`Parent: session "` + blockParentID + `" (link handed), no address recorded`, `Escalation target: session "` + blockParentID + `"`},
		{"unknown source", &authority.CheckParent{SessionID: blockParentID, SessionSource: "Obs\x1b[2J"},
			`Parent: session "` + blockParentID + `" (link unknown), no address recorded`, `Escalation target: session "` + blockParentID + `"`},
		{"no source", &authority.CheckParent{SessionID: blockParentID},
			`Parent: session "` + blockParentID + `" (link unknown), no address recorded`, `Escalation target: session "` + blockParentID + `"`},
		// An unverified link names no session as the escalation target.
		{"unverified", &authority.CheckParent{DispatchID: blockParentDp, SessionID: blockParentID, SessionSource: "unverified"},
			`Parent: session "` + blockParentID + `" (link unverified), no address recorded`, `Escalation target: an unrecorded session`},
		{"unverified, with an address", unverifiedAddress,
			`Parent: "plugin_coordinator-1a2b3c4d" (session "` + blockParentID + `", link unverified)`, `Escalation target: an unrecorded session`},
		{"stripped", &authority.CheckParent{SessionSource: "stripped"},
			`Parent: an unrecorded session`, `Escalation target: an unrecorded session`},
		{"none", nil, `Parent: the person who ran the dispatch`, `Escalation target: the person who ran the dispatch`},
		// A parent dispatch with no session recorded means a dispatched
		// session ran this dispatch but its link was stripped: it is never
		// the person, or statement 8 would send escalation past the
		// dispatcher.
		{"dispatch only", &authority.CheckParent{DispatchID: blockParentDp, DispatchSource: "observed"},
			`Parent: an unrecorded session`, `Escalation target: an unrecorded session`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			block := authority.RenderBlock(bound(blockRecord(), tc.parent), "")
			if !hasBlockLine(block, tc.parentLine) || !hasBlockLine(block, tc.target) {
				t.Errorf("want lines\n%s\n%s\nin\n%s", tc.parentLine, tc.target, block)
			}
		})
	}
}

func hasBlockLine(block, line string) bool {
	for _, l := range strings.Split(block, "\n") {
		if l == line {
			return true
		}
	}
	return false
}

// TestBlockAuthorityLines: exactly the held authorities niwa knows, in answer
// order, each with its reason line; a reason with no text or an unknown
// source reads as not given.
func TestBlockAuthorityLines(t *testing.T) {
	rec := blockRecord()
	rec.Grant = append(rec.Grant, authority.GrantEntry{Authority: "deploy-prod", Sources: []authority.Source{authority.SourceDispatch}})
	ans := bound(rec, nil)
	block := authority.RenderBlock(ans, "")
	var got []string
	for _, l := range strings.Split(block, "\n") {
		if strings.HasPrefix(l, "Authority: ") {
			got = append(got, l)
		}
	}
	want := []string{
		`Authority: merge-pr -- reason (operator text, from role): "lands its lane's reviewed pull requests"`,
		`Authority: close-issue -- reason (operator text, from dispatch): "closes the issues its pull requests fix"`,
		`Authority: cut-release -- reason: not given`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("authority lines:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if len(got) != len(ans.Held()) {
		t.Errorf("%d authority lines for %d held authorities", len(got), len(ans.Held()))
	}
}

// TestBlockMissingReasonChangesNothingElse: a grant whose entries carry no
// reason renders the same block but for the reason text.
func TestBlockMissingReasonChangesNothingElse(t *testing.T) {
	with := blockRecord()
	without := blockRecord()
	for i := range without.Grant {
		without.Grant[i].Reason = authority.GrantReason{}
	}
	a := strings.Split(authority.RenderBlock(bound(with, addressParent()), "plan"), "\n")
	b := strings.Split(authority.RenderBlock(bound(without, addressParent()), "plan"), "\n")
	if len(a) != len(b) {
		t.Fatalf("line counts differ: %d and %d", len(a), len(b))
	}
	for i := range a {
		if a[i] != b[i] && !strings.HasPrefix(a[i], "Authority: ") {
			t.Errorf("line %d differs: %q and %q", i, a[i], b[i])
		}
	}
}

// TestBlockPermissionMode: none passed for an empty or "none" mode, a mode of
// the expected shape as given, and anything else through the sanitiser.
func TestBlockPermissionMode(t *testing.T) {
	for mode, want := range map[string]string{
		"":                  "Permission mode: none passed",
		"none":              "Permission mode: none passed",
		"bypassPermissions": "Permission mode: bypassPermissions",
		"workspace-write":   "Permission mode: workspace-write",
		"x\x1b[2J\ny":       `Permission mode: "x[2J y"`,
	} {
		if block := authority.RenderBlock(bound(blockRecord(), nil), mode); !hasBlockLine(block, want) {
			t.Errorf("mode %q: no line %q in\n%s", mode, want, block)
		}
	}
}

// TestBlockHostileInput feeds every hostile value through each interpolated
// field and checks the layout rules on the result, with a golden per field.
func TestBlockHostileInput(t *testing.T) {
	channels := []struct {
		name string
		set  func(v string) authority.CheckDoc
	}{
		{"reason", func(v string) authority.CheckDoc {
			rec := blockRecord()
			rec.Grant[0].Reason = authority.GrantReason{Text: v, Source: authority.ReasonRole}
			return bound(rec, addressParent())
		}},
		{"principal", func(v string) authority.CheckDoc {
			rec := blockRecord()
			rec.Principal = &authority.PrincipalDoc{Name: v}
			return bound(rec, addressParent())
		}},
		{"parent-name", func(v string) authority.CheckDoc {
			p := addressParent()
			p.SessionName = v
			return bound(blockRecord(), p)
		}},
		{"parent-id", func(v string) authority.CheckDoc {
			p := addressParent()
			p.SessionID = v
			return bound(blockRecord(), p)
		}},
	}
	for _, ch := range channels {
		var all strings.Builder
		for _, c := range blocktest.Hostile {
			block := authority.RenderBlock(ch.set(c.Value), "acceptEdits")
			for _, e := range blocktest.Check(block, authority.BlockHeader, authority.BlockStatements) {
				t.Errorf("%s through the %s: %s", c.Name, ch.name, e)
			}
			if n := strings.Count(block, "\n"); n != 1+len(blocktest.Labels)+3+len(authority.BlockStatements) {
				t.Errorf("%s through the %s: %d lines", c.Name, ch.name, n)
			}
			all.WriteString("=== " + c.Name + "\n" + block)
		}
		t.Run(ch.name, func(t *testing.T) { golden(t, "hostile-"+ch.name, all.String()) })
	}
}

// TestSanitize pins the sanitiser's rules one at a time.
func TestSanitize(t *testing.T) {
	for in, want := range map[string]string{
		"":                          `""`,
		"plain":                     `"plain"`,
		"  two   spaces  ":          `"two spaces"`,
		"a\nb\r\nc\rd":              `"a b c d"`,
		"a\u2028b\u2029c\u0085d":    `"a b c d"`,
		"tab\there":                 `"tab here"`,
		"\x1b[31mred\x1b[0m":        `"[31mred[0m"`,
		"\u202eabc\u202c":           `"abc"`,
		"zero\u200bwidth":           `"zerowidth"`,
		"tag\U000E0041":             `"tag"`,
		`say "hi" \ there`:          `"say \"hi\" \\ there"`,
		"\x00\x07\x7f":              `""`,
		"word\x1b\nword":            `"word word"`,
		"\n\n leading and trailing": `"leading and trailing"`,
	} {
		if got := authority.Sanitize(in); got != want {
			t.Errorf("Sanitize(%q) = %s, want %s", in, got, want)
		}
	}
}

// TestSanitizeCap: the quoted content never passes 200 runes, escapes
// included, and a cut never leaves half an escape.
func TestSanitizeCap(t *testing.T) {
	for _, in := range []string{
		strings.Repeat("a", 500),
		strings.Repeat(`"`, 500),
		strings.Repeat(`\`, 500),
		strings.Repeat("a", 199) + `"tail`,
		strings.Repeat("\u4e2d", 500),
	} {
		got := authority.Sanitize(in)
		inner := strings.TrimSuffix(strings.TrimPrefix(got, `"`), `"`)
		if n := utf8.RuneCountInString(inner); n > authority.SanitizeMaxRunes {
			t.Errorf("Sanitize(%.20q...) holds %d runes", in, n)
		}
		if n := utf8.RuneCountInString(inner); n < authority.SanitizeMaxRunes-1 {
			t.Errorf("Sanitize(%.20q...) cut short at %d runes", in, n)
		}
		trailing := len(inner) - len(strings.TrimRight(inner, `\`))
		if trailing%2 != 0 {
			t.Errorf("Sanitize(%.20q...) ends in a dangling escape: %s", in, got)
		}
		for _, r := range got {
			if unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r) {
				t.Errorf("control or format rune %U survived", r)
			}
		}
	}
}

// TestBlockStatementsAreLast: in every state that carries them, the nine
// statements are the block's last lines, unchanged and in order.
func TestBlockStatementsAreLast(t *testing.T) {
	if len(authority.BlockStatements) != 9 {
		t.Fatalf("%d statements, want 9", len(authority.BlockStatements))
	}
	for i, s := range authority.BlockStatements {
		if !strings.HasPrefix(s, string(rune('1'+i))+". ") {
			t.Errorf("statement %d is numbered wrong: %q", i+1, s)
		}
	}
	for name, d := range map[string]authority.CheckDoc{
		"bound":      bound(blockRecord(), addressParent()),
		"unreadable": authority.CheckRecordUnusable(blockDispatch, authority.ReasonRecordMissing, nil),
		"unknown":    {State: "later-state"},
	} {
		if block := authority.RenderBlock(d, ""); !strings.HasSuffix(block, "\n"+statementsText()) {
			t.Errorf("%s: the statements aren't last:\n%s", name, block)
		}
	}
}

// TestBlockUnreadableNamesTheCheck: a record that can't be read gives a block
// saying so and naming niwa authority check, with no grant line.
func TestBlockUnreadableNamesTheCheck(t *testing.T) {
	block := authority.RenderBlock(authority.CheckRecordUnusable(blockDispatch, authority.ReasonRecordMalformed, nil), "plan")
	if !strings.Contains(block, "couldn't be read") || !strings.Contains(block, "run niwa authority check") {
		t.Errorf("unreadable block:\n%s", block)
	}
	if strings.Contains(block, "Authority: ") || strings.Contains(block, "Level: ") {
		t.Errorf("unreadable block claims a grant or a level:\n%s", block)
	}
}

// TestCodexReadBackLine: the Codex line names the read-back command.
func TestCodexReadBackLine(t *testing.T) {
	if !strings.Contains(authority.CodexReadBackLine, "niwa authority check --json") || !strings.HasSuffix(authority.CodexReadBackLine, "\n") ||
		strings.Count(authority.CodexReadBackLine, "\n") != 1 {
		t.Errorf("CodexReadBackLine = %q", authority.CodexReadBackLine)
	}
}
