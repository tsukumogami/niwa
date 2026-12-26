package config

import (
	"errors"
	"fmt"
	"io/fs"
	"testing"

	"github.com/tsukumogami/niwa/internal/tomlread"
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
		{"without a line", fmt.Errorf("parsing: %w", &tomlread.ParseError{Source: "/some/folder/some.toml"}), "some.toml could not be parsed"},
		{"another error", other, "permission denied"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := ParseProblem("some.toml", c.err)
			if got.Error() != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
			if errors.As(got, new(*tomlread.ParseError)) {
				t.Error("the longer error can still be unwrapped")
			}
		})
	}
	if ParseProblem("some.toml", nil) != nil {
		t.Error("no error became one")
	}
}

func TestPathLastSaysTheCauseFirst(t *testing.T) {
	missing := fmt.Errorf("reading: %w", &fs.PathError{Op: "open", Path: "/some/file.toml", Err: fs.ErrNotExist})
	got := PathLast(missing)
	if want := "file does not exist (/some/file.toml)"; got.Error() != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if !errors.Is(got, fs.ErrNotExist) {
		t.Error("the cause can't be unwrapped")
	}
	if other := errors.New("no home directory"); PathLast(other) != other {
		t.Error("an error without a path changed")
	}
	if PathLast(nil) != nil {
		t.Error("no error became one")
	}
}
