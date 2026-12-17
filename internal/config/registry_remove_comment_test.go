package config

import (
	"os"
	"testing"
)

// A comment block written directly above a removed entry's header describes
// that entry, so it goes with it. Only a block that is clearly attached goes:
// no blank line between it and the header, and it starts right after a blank
// line or right after the previous table's last key. Anything else may
// describe the registry or the file, and stays.
func TestRemoveRegistryEntryCommentAboveTheHeader(t *testing.T) {
	cases := []struct {
		name   string
		before string
		want   string
	}{
		{
			name: "an attached block after a blank line goes",
			before: `[registry.alpha]
  root = "/ws/alpha"

# my laptop's checkout of gone
# kept until the move finishes
[registry.gone]
  root = "/ws/gone"

[registry.keep]
  root = "/ws/keep"
`,
			want: `[registry.alpha]
  root = "/ws/alpha"

[registry.keep]
  root = "/ws/keep"
`,
		},
		{
			name: "a block right after the previous table's keys goes",
			before: `[registry.alpha]
  root = "/ws/alpha"
  # about gone
[registry.gone]
  root = "/ws/gone"
[registry.keep]
  root = "/ws/keep"
`,
			want: `[registry.alpha]
  root = "/ws/alpha"
[registry.keep]
  root = "/ws/keep"
`,
		},
		{
			name: "the file's leading comment stays",
			before: `# niwa machine config
[registry.gone]
  root = "/ws/gone"
[registry.keep]
  root = "/ws/keep"
`,
			want: `# niwa machine config
[registry.keep]
  root = "/ws/keep"
`,
		},
		{
			name: "a leading comment after a blank line stays",
			before: `# niwa machine config

# hand-edited entries
[registry.gone]
  root = "/ws/gone"
[registry.keep]
  root = "/ws/keep"
`,
			want: `# niwa machine config

# hand-edited entries
[registry.keep]
  root = "/ws/keep"
`,
		},
		{
			name: "a comment separated by a blank line stays",
			before: `[registry.alpha]
  root = "/ws/alpha"

# registry notes

[registry.gone]
  root = "/ws/gone"
[registry.keep]
  root = "/ws/keep"
`,
			want: `[registry.alpha]
  root = "/ws/alpha"

# registry notes

[registry.keep]
  root = "/ws/keep"
`,
		},
		{
			name: "a comment under a header with no keys stays",
			before: `[global]
  clone_protocol = "ssh"

[registry]
# the entries below are mine
[registry.gone]
  root = "/ws/gone"
[registry.keep]
  root = "/ws/keep"
`,
			want: `[global]
  clone_protocol = "ssh"

[registry]
# the entries below are mine
[registry.keep]
  root = "/ws/keep"
`,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := writeConfig(t, c.before)
			if _, err := RemoveRegistryEntriesFrom(path, byName("gone")); err != nil {
				t.Fatalf("RemoveRegistryEntriesFrom: %v", err)
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != c.want {
				t.Errorf("config after removal:\n%s\nwant:\n%s", got, c.want)
			}
		})
	}
}
