package config

import (
	"strings"
	"testing"
)

// The setting names commands from a closed set, each on its own: naming one
// lets no other through, and a list with any name outside the set names
// nothing at all.
func TestUnattendedPersonCommand(t *testing.T) {
	all := []string{"destroy", "reset", "dispatch", "watch decide"}
	for _, tc := range []struct {
		name  string
		value string
		want  []string
		fails bool
	}{
		{name: "unset"},
		{name: "empty list", value: `[]`},
		{name: "destroy", value: `["destroy"]`, want: []string{"destroy"}},
		{name: "dispatch", value: `["dispatch"]`, want: []string{"dispatch"}},
		{name: "watch decide", value: `["watch decide"]`, want: []string{"watch decide"}},
		{name: "every name", value: `["destroy", "reset", "dispatch", "watch decide"]`, want: all},
		{name: "a name outside the set", value: `["dispatch", "cleanup"]`, fails: true},
		{name: "watch alone", value: `["watch"]`, fails: true},
		{name: "not a list", value: `"dispatch"`, fails: true},
		{name: "not a name", value: `[true]`, fails: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := "[global]\n"
			if tc.value != "" {
				doc += "unattended_person_commands = " + tc.value + "\n"
			}
			cfg, err := ParseGlobalConfig([]byte(doc))
			if err != nil {
				t.Fatalf("ParseGlobalConfig: %v", err)
			}
			for _, command := range all {
				got, err := cfg.UnattendedPersonCommand(command)
				if (err != nil) != tc.fails {
					t.Fatalf("%s: err = %v, want an error: %v", command, err, tc.fails)
				}
				if err != nil && !strings.Contains(err.Error(), UnattendedPersonKey) {
					t.Errorf("%s: error %q doesn't name the key", command, err)
				}
				want := false
				for _, w := range tc.want {
					want = want || w == command
				}
				if got != want {
					t.Errorf("%s: named = %v, want %v", command, got, want)
				}
			}
		})
	}
}
