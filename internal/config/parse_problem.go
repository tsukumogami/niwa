package config

import (
	"errors"
	"fmt"

	"github.com/BurntSushi/toml"
)

// ParseProblem is err for output and records that may be kept: when err holds a
// TOML parser's error, the result says only that file couldn't be parsed, and
// on which line when the parser gives one. The parser's own text can quote the
// value it stopped at, such as a secret pasted without its quotes, so none of
// it is passed on or wrapped. Any other error is returned as it is.
func ParseProblem(file string, err error) error {
	var perr toml.ParseError
	if !errors.As(err, &perr) {
		return err
	}
	if perr.Position.Line > 0 {
		return fmt.Errorf("%s could not be parsed (line %d)", file, perr.Position.Line)
	}
	return fmt.Errorf("%s could not be parsed", file)
}
