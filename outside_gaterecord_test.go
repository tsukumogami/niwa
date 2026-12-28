package niwa_test

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The outside program prints a session's record as niwa gate record --json
// does, after a real check and a real hook call wrote it.
func TestOutsideProgramGateRecord(t *testing.T) {
	p := judged(t)
	s := p.w.Running
	record := func() (string, string) {
		t.Helper()
		file := filepath.Join(t.TempDir(), "fields")
		command := run(t, p.w.Root, niwaEnv(p.w), p.niwa, "gate", "record", "--session", s.ID, "--json")
		program := p.program(t, "-gate-record", s.ID, "-fields", file)
		if command.exit != 0 || command.stderr != "" || program != command {
			t.Fatalf("niwa gate record --json gave %+v\nand the outside program %+v", command, program)
		}
		return command.stdout, string(contents(t, file))
	}
	if doc, _ := record(); !strings.Contains(doc, `"entries":[]`) {
		t.Errorf("with no record the document is\n%s", doc)
	}

	if r := run(t, p.w.Root, niwaEnv(p.w), p.niwa, "authority", "check", "--json", "--session", s.ID, "-C", s.Dir); r.exit != 0 {
		t.Fatalf("niwa authority check gave %+v", r)
	}
	payload, err := json.Marshal(map[string]any{"session_id": s.ID, "tool_name": "Bash", "tool_input": map[string]any{"command": "gh pr merge 12"}, "permission_mode": "default", "cwd": s.Dir})
	must(t, err)
	hook := exec.Command(p.niwa, "gate", "hook", "-C", s.Dir)
	hook.Dir, hook.Env, hook.Stdin = s.Dir, niwaEnv(p.w), strings.NewReader(string(payload))
	if out, err := hook.Output(); err != nil || !strings.Contains(string(out), `"operations":["pr-merge"]`) {
		t.Fatalf("niwa gate hook gave %v and %s", err, out)
	}
	_, fields := record()
	for _, want := range []string{
		`(?m)^sessions \["` + s.ID + `"\] unread 0$`,
		`(?m)^\S+ answer ` + s.ID + ` ` + s.DispatchID + ` ` + s.Instance + `: bound `,
		`(?m)^\S+ call ` + s.ID + `: (none|ask|deny) in state bound, .* disagrees on \[\]$`,
		`(?m)^step pr-merge `,
	} {
		if !regexp.MustCompile(want).MatchString(fields) {
			t.Errorf("the fields are\n%s\nwant a line %s", fields, want)
		}
	}
}
