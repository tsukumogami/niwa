package gate

import "testing"

func TestWorkflowName(t *testing.T) {
	for _, tc := range []struct{ text, want string }{
		{"name: CI\non: push\n", "CI"},
		{"# a comment\n\n---\nname: CI\n", "CI"},
		{"on: push\njobs:\n  a:\n    name: Release\nname: CI\n", "CI"},
		{"on:\n- push\n- pull_request\nname: CI\n", "CI"},
		{"name: Prepare Release # cuts it\n", "Prepare Release"},
		{"name: 'Prepare Release'\n", "Prepare Release"},
		{"name: \"Prepare: Release\" # cuts it\n", "Prepare: Release"},
		{"\"name\": CI\n", "CI"},
		{"name:\tCI  \n", "CI"},
		{"name: CI\r\non: push\r\n", "CI"},
		{"name: C#\n", "C#"},
		{"name: 2nd build\n", "2nd build"},
		{"name: Prüfung\n", "Prüfung"},
		{"name: CI", "CI"},
		// A file with no name: GitHub goes by its path.
		{"on: push\njobs:\n  name:\n    runs-on: x\n", ""},
	} {
		if got, ok := WorkflowName(tc.text); !ok || got != tc.want {
			t.Errorf("WorkflowName(%q) = %q, %v; want %q", tc.text, got, ok, tc.want)
		}
	}
	for _, text := range []string{
		"",
		"# only a comment\n",
		"---\n",
		// The name is given twice, or in another case.
		"name: CI\nname: Release\n",
		"name: CI\n\"name\": Release\n",
		"Name: CI\n",
		"name: CI\nNAME: Release\n",
		// It goes on, or isn't there.
		"name: CI\n  and more\n",
		"name: CI\n\n  and more\n",
		"name:\n  CI\n",
		"name:\n",
		"name: >-\n  CI\n",
		"name: |\n  CI\n",
		// It isn't plain text.
		"name: [CI]\n",
		"name: {a: b}\n",
		"name: *other\n",
		"name: &a CI\n",
		"name: !!str CI\n",
		"name: ${{ github.ref }}\n",
		"name: \"\"\n",
		"name: ' CI'\n",
		"name: 'it''s'\n",
		"name: \"C\\u0049\"\n",
		"name: \"CI\n",
		"name: 'CI' x\n",
		"name: \"CI\"#x\n",
		"name: a: b\n",
		"name: a:\n",
		"name: C\u200bI\n",
		// YAML may read it as something other than a string.
		"name: true\n",
		"name: Null\n",
		"name: on\n",
		"name: 12\n",
		"name: 1e3\n",
		"name: 0x1F\n",
		"name: 2026-01-01\n",
		"name: 12:30\n",
		// A key the reader doesn't take: the name could be in it.
		"? name\n: CI\n",
		"\"n\\u0061me\": CI\n",
		"name : CI\n",
		"!!str name: CI\n",
		"<<: *base\non: push\n",
		"{name: CI}\n",
		"name:CI\n",
		// Not one mapping that starts at the margin.
		" name: CI\n",
		"\tname: CI\n",
		"- name: CI\n",
		"on: push\n---\nname: CI\n",
		"on: push\n...\nname: CI\n",
		"%YAML 1.2\n---\nname: CI\n",
		"--- # start\nname: CI\n",
		"on: [\npush\n]\nname: CI\n",
		// Characters another reader could take as a line break or drop.
		"name: CI\rname: Release\n",
		"name: CI\u2028name: Release\n",
		"on: push\u0085name: CI\n",
		"\ufeffname: CI\n",
		"name: CI\x00\n",
		"name: C\xffI\n",
	} {
		if got, ok := WorkflowName(text); ok {
			t.Errorf("WorkflowName(%q) = %q, want refused", text, got)
		}
	}
}
