package config

import (
	"errors"
	"fmt"
	"testing"

	"github.com/BurntSushi/toml"
)

func TestParseProblemNamesFileAndLineOnly(t *testing.T) {
	_, parseErr := Parse([]byte("[workspace]\nname = wombatgiraffe\n"))
	if parseErr == nil {
		t.Fatal("an unquoted value parsed")
	}
	other := errors.New("permission denied")
	for _, c := range []struct {
		name string
		err  error
		want string
	}{
		{"with a line", parseErr, "some.toml could not be parsed (line 2)"},
		{"without a line", fmt.Errorf("parsing: %w", toml.ParseError{Message: "found wombatgiraffe"}), "some.toml could not be parsed"},
		{"another error", other, "permission denied"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := ParseProblem("some.toml", c.err)
			if got.Error() != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
			if errors.As(got, new(toml.ParseError)) {
				t.Error("the parser's error can still be unwrapped")
			}
		})
	}
	if ParseProblem("some.toml", nil) != nil {
		t.Error("no error became one")
	}
}
