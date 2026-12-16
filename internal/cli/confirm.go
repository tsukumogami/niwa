package cli

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"strings"
)

// A person's yes to an act that overrides what niwa was told: niwa retire
// over a not-over answer, and later niwa discard. The yes is a code typed on
// the controlling terminal, never a flag, so a program or a session can't
// give it by passing an argument or writing to standard input.

// errNoTerminal is confirmOnTerminal's error when there is no controlling
// terminal to ask on.
var errNoTerminal = errors.New("no controlling terminal")

// errNotConfirmed is confirmOnTerminal's error when the code typed doesn't
// match, or nothing was typed.
var errNotConfirmed = errors.New("the confirmation code didn't match")

// openTerminalFunc opens the controlling terminal for reading and writing. A
// variable so a test can hand the prompt a terminal of its own.
var openTerminalFunc = func() (io.ReadWriteCloser, error) {
	return os.OpenFile("/dev/tty", os.O_RDWR, 0)
}

// confirmCodeFunc makes the code a person types to confirm. A variable so a
// test knows the code.
var confirmCodeFunc = newConfirmCode

// confirmCodeLen is the code's length, and confirmAlphabet the characters it
// is drawn from: lower-case letters and digits, leaving out the ones easily
// misread (0, 1, i, l, o).
const (
	confirmCodeLen  = 8
	confirmAlphabet = "abcdefghjkmnpqrstuvwxyz23456789"
	// maxConfirmLine bounds what is read for the typed code.
	maxConfirmLine = 256
)

// newConfirmCode draws a confirmation code from crypto/rand.
func newConfirmCode() (string, error) {
	var b strings.Builder
	limit := big.NewInt(int64(len(confirmAlphabet)))
	for i := 0; i < confirmCodeLen; i++ {
		n, err := rand.Int(rand.Reader, limit)
		if err != nil {
			return "", err
		}
		b.WriteByte(confirmAlphabet[n.Int64()])
	}
	return b.String(), nil
}

// confirmOnTerminal asks the person at the controlling terminal to confirm
// action. It writes show, when there is any, then "type <code> to <action>: "
// and reads one line. It returns nil only when the line is the code, with
// surrounding space ignored; errNoTerminal when no terminal can be opened;
// errNotConfirmed for any other line, an empty one or end of input included.
func confirmOnTerminal(show, action string) error {
	tty, err := openTerminalFunc()
	if err != nil {
		return fmt.Errorf("%w: %v", errNoTerminal, err)
	}
	defer tty.Close()
	code, err := confirmCodeFunc()
	if err != nil {
		return fmt.Errorf("the confirmation code can't be made: %w", err)
	}
	if show != "" {
		if !strings.HasSuffix(show, "\n") {
			show += "\n"
		}
		if _, err := io.WriteString(tty, show); err != nil {
			return fmt.Errorf("%w: %v", errNoTerminal, err)
		}
	}
	if _, err := fmt.Fprintf(tty, "type %s to %s: ", code, action); err != nil {
		return fmt.Errorf("%w: %v", errNoTerminal, err)
	}
	line := readConfirmLine(tty)
	if strings.TrimSpace(line) != code {
		return errNotConfirmed
	}
	return nil
}

// readConfirmLine reads up to a newline, end of input or maxConfirmLine
// bytes, one byte at a time so nothing past the line is taken from the
// terminal.
func readConfirmLine(r io.Reader) string {
	var b strings.Builder
	buf := make([]byte, 1)
	for i := 0; i < maxConfirmLine; i++ {
		n, err := r.Read(buf)
		if n == 1 {
			if buf[0] == '\n' {
				break
			}
			b.WriteByte(buf[0])
		}
		if err != nil {
			break
		}
	}
	return b.String()
}
