package paste

import "testing"

// TestOperand pins that an operand is a Word that doesn't start with a dash:
// quoting a leading dash doesn't stop the program reading it as an option.
// The rest of Word's cases are in cli's paste_command_test.go.
func TestOperand(t *testing.T) {
	cases := []struct {
		in, want string
		ok       bool
	}{
		{"tsuku-3", "tsuku-3", true},
		{"a;b", "'a;b'", true},
		{"x-", "x-", true},
		{"-x", "", false},
		{"--force", "", false},
		{"'-x'", `''\''-x'\'''`, true},
		{"", "", false},
		{"a\u200bb", "", false},
	}
	for _, c := range cases {
		got, ok := Operand(c.in)
		if got != c.want || ok != c.ok {
			t.Errorf("Operand(%q) = %q, %v; want %q, %v", c.in, got, ok, c.want, c.ok)
		}
	}
}
