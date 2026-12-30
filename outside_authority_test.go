package niwa_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/testutil/fixturews"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// points are decision points of each kind: one the fixture's sessions hold,
// one they don't, and one that names no authority.
var points = []string{"merge-pr", "cut-release", "close", "review"}

// unknownID is a session id no fixture record names.
const unknownID = "99999999-0000-4000-8000-000000000009"

// held is what niwa authority check --json and the outside program print for
// the session id in the instance at dir, with extra added to the environment
// of both, and the fields the program read.
func (p pair) held(t *testing.T, extra []string, dir, id string, points ...string) (command, program result, fields string) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "fields")
	check := []string{"authority", "check", "--json", "--session", id, "-C", dir}
	ask := []string{"-authority", dir, "-session", id, "-fields", file}
	for _, point := range points {
		check, ask = append(check, "--point", point), append(ask, "-point", point)
	}
	command = run(t, p.w.Root, append(niwaEnv(p.w), extra...), p.niwa, check...)
	program = run(t, filepath.Dir(p.w.Root), append(p.w.Env(), extra...), p.outside, ask...)
	if program.exit == 0 {
		fields = string(contents(t, file))
	}
	return command, program, fields
}

// same fails unless both printed one document and nothing else, and returns
// it.
func same(t *testing.T, command, program result) authority.CheckDoc {
	t.Helper()
	if command.exit != 0 || command.stderr != "" || program != command {
		t.Fatalf("niwa authority check --json gave %+v\nand the outside program %+v", command, program)
	}
	var doc authority.CheckDoc
	must(t, json.Unmarshal([]byte(command.stdout), &doc))
	return doc
}

// The outside program prints what a session holds as the command does.
func TestOutsideProgramAuthority(t *testing.T) {
	p := judged(t)
	// A session started by hand has a mapping no dispatch wrote.
	byHand := fixturews.Session{ID: "88888888-0000-4000-8000-000000000008", Instance: "fixture-by-hand"}
	byHand.Dir = p.w.AddInstance(t, p.w.Root, byHand.Instance)
	must(t, workspace.WriteSessionMapping(p.w.Root, workspace.SessionMapping{
		SessionID: byHand.ID, InstanceName: byHand.Instance, InstancePath: byHand.Dir, Created: fixturews.Created, Agent: "claude",
	}))
	for _, c := range []struct {
		name  string
		s     fixturews.Session
		extra []string
		state authority.CheckState
	}{
		{"the running session", p.w.Running, nil, authority.StateBound},
		{"the stopped session", p.w.Stopped, nil, authority.StateBound},
		{"another workspace's session", p.w.OtherSession, nil, authority.StateBound},
		{"another instance's session", fixturews.Session{ID: p.w.Stopped.ID, Dir: p.w.Running.Dir}, nil, authority.StateNotDispatched},
		{"an id the workspace doesn't hold", fixturews.Session{ID: unknownID, Dir: p.w.Running.Dir}, nil, authority.StateNotDispatched},
		{"a session niwa didn't dispatch", byHand, nil, authority.StateNotDispatched},
		{"a session niwa didn't dispatch, asked from a dispatched one", byHand, []string{"NIWA_DISPATCH_MODE=auto"}, authority.StateNotDispatched},
	} {
		for _, points := range [][]string{nil, points} {
			command, program, fields := p.held(t, c.extra, c.s.Dir, c.s.ID, points...)
			doc := same(t, command, program)
			if doc.State != c.state || len(doc.Points) != len(points) {
				t.Errorf("%s: the document has the state %s and %d points, want %s and %d", c.name, doc.State, len(doc.Points), c.state, len(points))
			}
			if !strings.HasPrefix(fields, "state "+string(c.state)+"\n") || strings.Count(fields, "\npoint ") != len(points) {
				t.Errorf("%s: the fields are\n%s", c.name, fields)
			}
			if held := strings.Contains(fields, "\ngrant merge-pr from [\"dispatch\"]"); held != (c.state == authority.StateBound && c.s.Root == p.w.Root) {
				t.Errorf("%s: the fields hold merge-pr is %t:\n%s", c.name, held, fields)
			}
			untold := "\nuntold changes unknown\n"
			if c.state == authority.StateBound {
				untold = "\nuntold changes 0\n"
			}
			if !strings.Contains(fields, untold) {
				t.Errorf("%s: the fields are\n%s\nwant them to hold %q", c.name, fields, untold)
			}
			// This host's identity and the instance's age are left out of a
			// dispatched session's context.
			if c.state == authority.StateNotDispatched && c.s.Dir == byHand.Dir && (doc.Machine == nil) != (c.extra != nil) {
				t.Errorf("%s: the document's machine is %+v", c.name, doc.Machine)
			}
		}
	}

	command, program, _ := p.held(t, nil, p.w.Running.Dir, p.w.Running.ID, "close", "Merge PR")
	if command.exit == 0 || command.stdout != "" || program.exit != 1 || program.stdout != "" || !strings.HasPrefix(program.stderr, "failed: ") {
		t.Errorf("for a point no niwa has, the command gave %+v and the outside program %+v, want an error alone from both", command, program)
	}
}

// The two permission fields hold what the document says of the launch.
func TestOutsideProgramPermissionMode(t *testing.T) {
	p := judged(t)
	modes := func(id string) (mode, source string) {
		t.Helper()
		command, program, fields := p.held(t, nil, p.w.Running.Dir, id)
		same(t, command, program)
		var doc struct {
			Mode   string `json:"permission_mode"`
			Source string `json:"permission_mode_source"`
		}
		must(t, json.Unmarshal([]byte(command.stdout), &doc))
		if want := "\npermission mode " + doc.Mode + "\npermission mode source " + doc.Source + "\n"; !strings.Contains(fields, want) {
			t.Errorf("the fields are\n%s\nwant them to hold %q", fields, want)
		}
		return doc.Mode, doc.Source
	}
	path := fixturews.LaunchPath(p.w.Running)
	launched := string(contents(t, path))
	for _, mode := range []string{"auto", "dontAsk"} {
		body := strings.Replace(launched, `"permission_mode": "default"`, fmt.Sprintf(`"permission_mode": %q`, mode), 1)
		if body == launched {
			t.Fatalf("the launch record doesn't say it was launched in the default mode:\n%s", launched)
		}
		replace(t, path, body)
		if got, source := modes(p.w.Running.ID); got != mode || source == "" {
			t.Errorf("launched in %s, the document gives %q from %q", mode, got, source)
		}
	}
	must(t, os.Remove(path))
	if got, source := modes(p.w.Running.ID); got != "" || source == "" {
		t.Errorf("with no launch record, the document gives %q from %q", got, source)
	}
	if got, source := modes(unknownID); got != "" || source != "" {
		t.Errorf("for a session niwa doesn't know, the document gives %q from %q", got, source)
	}
}

// word is a run of text long enough to tell where it is from.
var word = regexp.MustCompile(`[A-Za-z0-9_-]{6,}`)

// With a damaged record, both give one document or both refuse, and the
// library's error repeats nothing of the file that the command's doesn't.
func TestOutsideProgramAuthorityWithADamagedRecord(t *testing.T) {
	records := map[string]func(fixturews.Session) string{
		"session mapping":              fixturews.MappingPath,
		"session state":                fixturews.SessionStatePath,
		"lineage entry":                fixturews.LineagePath,
		"launch record":                fixturews.LaunchPath,
		"authority record":             func(s fixturews.Session) string { return workspace.AuthorityRecordPath(s.Dir) },
		"workspace's authority record": func(s fixturews.Session) string { return workspace.AuthorityCopyPath(s.Root, s.DispatchID) },
		"workspace configuration":      func(s fixturews.Session) string { return filepath.Join(s.Root, ".niwa", "workspace.toml") },
	}
	damages := map[string]func(body string) string{
		"not JSON":  func(string) string { return "planted_text isn't JSON" },
		"null":      func(string) string { return "null" },
		"truncated": func(body string) string { return body[:len(body)/2] },
	}
	p := judged(t)
	refused := 0
	for record, path := range records {
		path := path(p.w.Running)
		whole := string(contents(t, path))
		for damage, by := range damages {
			body := by(whole)
			replace(t, path, body)
			for _, points := range [][]string{nil, points} {
				command, program, _ := p.held(t, nil, p.w.Running.Dir, p.w.Running.ID, points...)
				if command.exit == 0 {
					doc := same(t, command, program)
					t.Logf("%s, %s: both answer %s", record, damage, doc.State)
					continue
				}
				refused++
				if command.stdout != "" || program.exit != 1 || program.stdout != "" || !strings.HasPrefix(program.stderr, "failed: ") {
					t.Errorf("%s, %s: the command gave %+v and the outside program %+v", record, damage, command, program)
				}
				for _, w := range word.FindAllString(body, -1) {
					if strings.Contains(program.stderr, w) && !strings.Contains(command.stderr, w) {
						t.Errorf("%s, %s: the library's error repeats %q, and the command's doesn't:\n%s\n%s", record, damage, w, program.stderr, command.stderr)
					}
				}
			}
		}
		replace(t, path, whole)
	}
	if refused == 0 {
		t.Error("no damage made the command refuse, so no error was compared")
	}
}

// stamped is tree with the time each directory last gained or lost an entry.
func stamped(t *testing.T, w *fixturews.Workspace) map[string]string {
	t.Helper()
	all := tree(t, w)
	for path := range all {
		info, err := os.Lstat(path)
		must(t, err)
		if info.IsDir() {
			all[path] += info.ModTime().String()
		}
	}
	return all
}

// Listing the sessions, reading the launch records and reading what each
// session holds change nothing on disk.
func TestOutsideProgramReadsWriteNothing(t *testing.T) {
	p := judged(t)
	before := stamped(t, p.w)
	for _, args := range [][]string{
		{},
		{"-launches", p.w.Root},
		{"-authority", p.w.Running.Dir, "-session", p.w.Running.ID, "-point", "merge-pr"},
		{"-authority", p.w.Stopped.Dir, "-session", p.w.Stopped.ID, "-point", "merge-pr"},
	} {
		if r := p.program(t, args...); r.exit != 0 || r.stderr != "" || r.stdout == "" {
			t.Errorf("%q gave %+v", args, r)
		}
	}
	if changed := changes(before, stamped(t, p.w), p.w); len(changed) != 0 {
		t.Errorf("the reads left\n%s", strings.Join(changed, "\n"))
	}
}

// The outside program prints a record for each dispatch, and names a file
// that holds none.
func TestOutsideProgramLaunchRecords(t *testing.T) {
	type record struct{ DispatchID, Instance, Agent, SessionID string }
	type unread struct {
		Name, Reason string
		LaterNiwa    bool
	}
	p := judged(t)
	read := func() (l struct {
		Records []record
		Unread  []unread
	}) {
		t.Helper()
		r := p.program(t, "-launches", p.w.Root)
		if r.exit != 0 || r.stderr != "" {
			t.Fatalf("got %+v", r)
		}
		must(t, json.Unmarshal([]byte(r.stdout), &l))
		return l
	}
	var want []record
	for _, s := range []fixturews.Session{p.w.Running, p.w.Stopped} {
		want = append(want, record{s.DispatchID, s.Instance, "claude", s.ID})
	}
	if l := read(); !slices.Equal(l.Records, want) || len(l.Unread) != 0 {
		t.Errorf("got %+v, want the records %+v", l, want)
	}
	const added = "a0000000-0000-4000-8000-000000000001.json"
	replace(t, filepath.Join(workspace.LaunchDir(p.w.Root), added), "not JSON")
	if l := read(); !slices.Equal(l.Records, want) || !reflect.DeepEqual(l.Unread, []unread{{Name: added, Reason: "malformed"}}) {
		t.Errorf("with a damaged file, got %+v", l)
	}
}
