// Package brokentoml holds TOML that can't be read, for tests that niwa's
// errors don't repeat what is in a file. Every value is made up.
package brokentoml

// Case is content with a mistake on its second line.
type Case struct {
	Name    string
	Content string
	// Value is the text no output may hold. It is what the parser itself
	// quotes, which can be only the start of the value in Content.
	Value string
}

// Cases are mistakes for which the parser's own error quotes a value.
var Cases = []Case{
	{"no quotes", "# made up\nmade_up = fakevalue-9d2e\n", "fakevalue"},
	{"no opening quote", "# made up\nmade_up = fakevalue\"\n", "fakevalue"},
	{"only digits", "# made up\nmade_up = 98765432109876543210\n", "98765432"},
	{"only digits, from zero", "# made up\nmade_up = 0481516234299\n", "0481516"},
	{"like a date", "# made up\nmade_up = 12345678-9d2e-fake\n", "12345678"},
	{"as a key name", "fakevalue9d2e = 1\nfakevalue9d2e = 2\n", "fakevalue"},
}
