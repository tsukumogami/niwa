package shellword

import "testing"

func TestQuote(t *testing.T) {
	for in, want := range map[string]string{
		"/opt/a-b_c.d/x+y@1,2:3": "/opt/a-b_c.d/x+y@1,2:3",
		"a=b":                    "a=b",
		"=b":                     "'=b'",
		"":                       "''",
		"~/bin":                  "'~/bin'",
		"a b;$x`y`":              "'a b;$x`y`'",
		"it's":                   `'it'\''s'`,
		"caf\u00e9":              "'caf\u00e9'",
	} {
		if got := Quote(in); got != want {
			t.Errorf("Quote(%q) = %s, want %s", in, got, want)
		}
	}
}
