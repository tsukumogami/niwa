package gate

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// The guide's section on a role's writes shows one role and two lists of
// command lines: each line of the first is lifted under that role, and each
// of the second is refused by the write rule, read from the guide exactly as
// it shows them.
func TestRoleWritesGuideExamples(t *testing.T) {
	data, err := os.ReadFile("../../docs/guides/gate-policy.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := strings.Cut(string(data), "### Letting a role write under a repository's `.niwa`\n")
	if !ok {
		t.Fatal("the guide has no section on a role's writes")
	}
	section, _, _ = strings.Cut(section, "\n### ")
	m := regexp.MustCompile(`(?m)^writes +=\s+\["([^"]+)"\]$`).FindStringSubmatch(section)
	if m == nil {
		t.Fatal("the section shows no writes entry")
	}
	blocks := regexp.MustCompile("(?s)```bash\n(.*?)```").FindAllStringSubmatch(section, -1)
	if len(blocks) != 2 {
		t.Fatalf("the section has %d bash blocks, want the lifted lines and the refused ones", len(blocks))
	}
	env, inst := roleWritesFixture(t)
	b := holding("config-edit", []string{m[1]})
	for i, want := range []string{VerdictNone, VerdictDeny} {
		n := 0
		for _, cmd := range strings.Split(blocks[i][1], "\n") {
			if cmd == "" || strings.HasPrefix(cmd, "#") {
				continue
			}
			n++
			v := decideWrite(t, cmd, inst, env, b)
			wantVerdict(t, cmd, v, want)
			if want == VerdictDeny && !strings.Contains(v.Reason, "stops the lift") {
				t.Errorf("%s: reason %q, want what stopped the lift", cmd, v.Reason)
			}
			// touch and mkdir aren't read as writes, so they need no lift.
			if want == VerdictNone && v.Rule != "role:config-edit" && !strings.HasPrefix(cmd, "touch ") && !strings.HasPrefix(cmd, "mkdir ") {
				t.Errorf("%s: rule %q, want role:config-edit", cmd, v.Rule)
			}
		}
		if n < 10 {
			t.Errorf("bash block %d holds %d lines", i+1, n)
		}
	}
}
