package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// roleFilterManagerID is the session dispatched as a manager beside the
// staged review.
const roleFilterManagerID = "b1b1b1b1-0000-4000-8000-000000000031"

// roleFilterSeed writes a registered workspace holding one staged review and
// one session dispatched as a manager.
func roleFilterSeed(t *testing.T) {
	t.Helper()
	sessionsHome(t)
	root := probeWorkspace(t)
	probeRegistry(t, probeEntry("ws", root))
	sessionsMapping(t, root, workspace.SessionMapping{
		SessionID:    roleFilterManagerID,
		InstanceName: "rf+manager",
		InstancePath: filepath.Join(root, "rf+manager"),
		Agent:        string(agent.AgentClaude),
		Origin:       workspace.MappingOriginDispatch,
		SessionName:  "lane-b",
		DispatchRole: clidoc.DispatchRoleManager,
	})
	inst := filepath.Join(root, "ws-review")
	if err := os.MkdirAll(inst, 0o755); err != nil {
		t.Fatal(err)
	}
	writeReviewDraft(t, inst, "LGTM", time.Now())
	if err := watch.SaveStagedRecord(root, reviewRowRecord(inst)); err != nil {
		t.Fatal(err)
	}
}

// roleFilterJSON runs the listing with --json and the given arguments and
// returns its rows' session ids, sorted, and their session roles by id.
func roleFilterJSON(t *testing.T, args ...string) ([]string, map[string]string) {
	t.Helper()
	out, _, err := runSessionsCommand(t, append([]string{"--json"}, args...)...)
	if err != nil {
		t.Fatalf("sessions %v: %v", args, err)
	}
	var doc sessionlist.Document
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("document: %v\n%s", err, out)
	}
	if len(doc.Workspaces) != 1 {
		t.Fatalf("workspaces = %+v, want the one workspace listed whatever the filter", doc.Workspaces)
	}
	ids := []string{}
	roles := map[string]string{}
	for _, r := range doc.Sessions {
		id := sessionlist.FirstNonEmpty(r.Session.ShortID, r.Session.SessionID)
		ids = append(ids, id)
		roles[id] = r.SessionRole
	}
	sort.Strings(ids)
	return ids, roles
}

// roleFilterText runs the text listing with the given arguments and returns
// its session table's rows by their first column, sorted ids, and the header.
func roleFilterText(t *testing.T, args ...string) ([]string, map[string]string, string) {
	t.Helper()
	out, _, err := runSessionsCommand(t, args...)
	if err != nil {
		t.Fatalf("sessions %v: %v", args, err)
	}
	ids := []string{}
	rows := map[string]string{}
	header := ""
	inSessions := false
	for _, l := range strings.Split(out, "\n") {
		f := strings.Fields(l)
		switch {
		case len(f) == 0:
			continue
		case f[0] == "SESSION":
			header, inSessions = l, true
		case inSessions:
			ids = append(ids, f[0])
			rows[f[0]] = l
		}
	}
	sort.Strings(ids)
	return ids, rows, header
}

// --session-role keeps exactly the rows of the roles named, the same rows in
// text and in --json.
func TestSessionsSessionRoleFilter(t *testing.T) {
	roleFilterSeed(t)
	review, manager := testConvID[:8], roleFilterManagerID
	for _, c := range []struct {
		name string
		args []string
		want []string
	}{
		{"none given", nil, []string{manager, review}},
		{"pr-reviewer", []string{"--session-role", clidoc.SessionRolePRReviewer}, []string{review}},
		{"none", []string{"--session-role", clidoc.SessionRoleNone}, []string{manager}},
		{"both", []string{"--session-role", clidoc.SessionRolePRReviewer, "--session-role", clidoc.SessionRoleNone}, []string{manager, review}},
		{"the same word twice", []string{"--session-role", clidoc.SessionRoleNone, "--session-role", clidoc.SessionRoleNone}, []string{manager}},
	} {
		t.Run(c.name, func(t *testing.T) {
			sort.Strings(c.want)
			ids, roles := roleFilterJSON(t, c.args...)
			if strings.Join(ids, " ") != strings.Join(c.want, " ") {
				t.Fatalf("--json rows = %v, want %v", ids, c.want)
			}
			textIDs, _, _ := roleFilterText(t, c.args...)
			if strings.Join(textIDs, " ") != strings.Join(ids, " ") {
				t.Fatalf("text rows = %v, --json rows = %v", textIDs, ids)
			}
			for _, id := range ids {
				want := clidoc.SessionRoleNone
				if id == review {
					want = clidoc.SessionRolePRReviewer
				}
				if roles[id] != want {
					t.Errorf("row %s session_role = %q, want %q", id, roles[id], want)
				}
			}
		})
	}
}

// The ROLE column reads pr-reviewer for the review and the dispatched
// session's own dispatch role for the other, and the review row prints its
// request and title.
func TestSessionsRoleColumn(t *testing.T) {
	roleFilterSeed(t)
	_, rows, header := roleFilterText(t)
	if f := strings.Fields(header); len(f) < 2 || f[1] != "ROLE" {
		t.Fatalf("header = %q, want ROLE after SESSION", header)
	}
	if f := strings.Fields(rows[testConvID[:8]]); len(f) < 2 || f[1] != clidoc.SessionRolePRReviewer {
		t.Errorf("review row = %q, want ROLE pr-reviewer", rows[testConvID[:8]])
	}
	if !strings.Contains(rows[testConvID[:8]], "acme/widget#7 Fix the widget") {
		t.Errorf("review row = %q, want its request and title", rows[testConvID[:8]])
	}
	if f := strings.Fields(rows[roleFilterManagerID]); len(f) < 2 || f[1] != clidoc.DispatchRoleManager {
		t.Errorf("manager row = %q, want ROLE manager", rows[roleFilterManagerID])
	}
}

// The help names --session-role and both its words, and holds neither
// passage written before reviews were listed.
func TestSessionsHelpNamesSessionRole(t *testing.T) {
	cmd := newSessionsCmd()
	f := cmd.Flags().Lookup(sessionsRoleFlag)
	if f == nil {
		t.Fatal("no --session-role flag")
	}
	help := strings.Join(strings.Fields(cmd.Long+" "+cmd.Use+" "+f.Usage), " ")
	if !strings.Contains(help, "--session-role") {
		t.Errorf("the help doesn't name --session-role")
	}
	for _, w := range clidoc.SessionRoles() {
		if !strings.Contains(f.Usage, w) || !strings.Contains(cmd.Long, "--session-role "+w) {
			t.Errorf("the help doesn't name the word %s", w)
		}
	}
	for _, p := range clidoc.StalePassagesAboutReviews {
		if strings.Contains(help, strings.Join(strings.Fields(strings.ReplaceAll(p, "`", "")), " ")) {
			t.Errorf("the help still holds %q", p)
		}
	}
}

// A session dispatched with no role reads a dash in ROLE.
func TestListRoleCell(t *testing.T) {
	for _, c := range []struct {
		row  sessionlist.Row
		want string
	}{
		{sessionlist.Row{SessionRole: clidoc.SessionRolePRReviewer, DispatchRole: clidoc.DispatchRoleNone}, clidoc.SessionRolePRReviewer},
		{sessionlist.Row{SessionRole: clidoc.SessionRoleNone, DispatchRole: clidoc.DispatchRoleWorker}, clidoc.DispatchRoleWorker},
		{sessionlist.Row{SessionRole: clidoc.SessionRoleNone, DispatchRole: clidoc.DispatchRoleNone}, "-"},
		{sessionlist.Row{SessionRole: clidoc.SessionRoleNone}, "-"},
	} {
		if got := listRoleCell(c.row); got != c.want {
			t.Errorf("listRoleCell(%+v) = %q, want %q", c.row, got, c.want)
		}
	}
}

// A word that isn't a session role, an empty one, or the flag with a target
// is a usage error, exit 2, and no row is printed in either form.
func TestSessionsSessionRoleRefusals(t *testing.T) {
	roleFilterSeed(t)
	for _, c := range []struct {
		name      string
		args      []string
		namesBoth bool
	}{
		{"a dispatch role", []string{"--session-role", "worker"}, true},
		{"empty", []string{"--session-role", ""}, true},
		{"one bad word of two", []string{"--session-role", clidoc.SessionRolePRReviewer, "--session-role", "bogus"}, true},
		{"with a target", []string{"--session-role", clidoc.SessionRolePRReviewer, roleFilterManagerID}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, _, err := runSessionsCommand(t, c.args...)
			if wsExitCode(err) != 2 || out != "" {
				t.Fatalf("exit %d, output %q; want exit 2 and nothing printed", wsExitCode(err), out)
			}
			if c.namesBoth && (!strings.Contains(err.Error(), clidoc.SessionRolePRReviewer) || !strings.Contains(err.Error(), clidoc.SessionRoleNone)) {
				t.Errorf("error %q doesn't name both accepted words", err.Error())
			}
			out, _, err = runSessionsCommand(t, append([]string{"--json"}, c.args...)...)
			if wsExitCode(err) != 2 {
				t.Fatalf("--json exit %d", wsExitCode(err))
			}
			var doc map[string]any
			if jerr := json.Unmarshal([]byte(out), &doc); jerr != nil {
				t.Fatalf("--json output: %v\n%s", jerr, out)
			}
			if doc["schema"] != clidoc.KindRefusal || doc["reason"] != clidoc.ReasonUsage {
				t.Errorf("--json document = %v, want a usage refusal", doc)
			}
			if _, ok := doc["sessions"]; ok {
				t.Errorf("the refusal carries rows: %v", doc)
			}
		})
	}
}

// In a workspace where no review was ever staged, the listing and the
// pr-reviewer filter exit 0, and the filter lists no row.
func TestSessionsSessionRoleNoReviews(t *testing.T) {
	sessionsHome(t)
	root := probeWorkspace(t)
	probeRegistry(t, probeEntry("ws", root))
	sessionsMapping(t, root, workspace.SessionMapping{
		SessionID:    roleFilterManagerID,
		InstanceName: "rf+manager",
		InstancePath: filepath.Join(root, "rf+manager"),
		Agent:        string(agent.AgentClaude),
		Origin:       workspace.MappingOriginDispatch,
		DispatchRole: clidoc.DispatchRoleManager,
	})
	if ids, _ := roleFilterJSON(t); len(ids) != 1 {
		t.Fatalf("listing rows = %v, want the dispatched session", ids)
	}
	if ids, _ := roleFilterJSON(t, "--session-role", clidoc.SessionRolePRReviewer); len(ids) != 0 {
		t.Fatalf("pr-reviewer rows = %v, want none", ids)
	}
	out, _, err := runSessionsCommand(t, "--session-role", clidoc.SessionRolePRReviewer)
	if err != nil {
		t.Fatalf("text: %v", err)
	}
	if !strings.Contains(out, "No sessions.") {
		t.Errorf("text listing = %q, want No sessions.", out)
	}
}
