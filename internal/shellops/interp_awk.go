package shellops

import (
	"slices"
	"strings"
)

// awkReading is what readAwk finds in the words of an awk command.
type awkReading struct {
	code     []arg // program text
	progFile bool  // a program file is named
	inPlace  bool  // the operands are edited in place
	operands []arg // the words after the options and the program
}

// awkLong gives awk's long options that take a value their short letter.
var awkLong = map[string]byte{
	"assign": 'v', "exec": 'E', "field-separator": 'F', "file": 'f', "include": 'i', "load": 'l', "source": 'e',
}

// readAwk reads the words after awk by awk's own rules, as POSIX and the
// manuals of gawk, mawk and the BSD awk give them:
//
//   - -F, -v, -f, -e, -E, -i, -l and -W take the rest of their word as their
//     value, or the next word when nothing is left. Letters that take none
//     can stand in front of them (-bf prog.awk).
//   - -d, -D, -L, -o and -p take the rest of their word, never the next.
//   - -W's value is a long option (-W exec prog.awk).
//   - A long option's value follows = or is the next word, and its name can be
//     cut short.
//   - -E ends the options, as -- and the first operand do.
//   - -safe is one word.
//
// Without -e, -f or -E the first operand is the program.
//
// A new rule goes here, not in interpTable's awk row, which stays as it is
// (see awkOwn). It gets a row in TestAwkOptions, or in TestAwkOptionEnds when
// it says where an option ends, and one in TestRealAwkOptions, in
// test/functional.
func readAwk(rest []arg) awkReading {
	var out awkReading
	i := 0
	for i < len(rest) {
		a := rest[i]
		if a.val == "-" || !strings.HasPrefix(a.val, "-") {
			break
		}
		i++
		if a.val == "--" {
			break
		}
		letter, value, attached := awkOption(a.val)
		val := arg{val: value, literal: a.literal}
		next := func() {
			if !attached && i < len(rest) {
				val = rest[i]
				i++
			}
		}
		if letter == 'W' {
			next()
			letter, val.val, attached = awkOption("--" + val.val)
		}
		if letter != 0 {
			next()
		}
		switch letter {
		case 'e':
			out.code = append(out.code, val)
		case 'f', 'E':
			out.progFile = true
		case 'i':
			out.inPlace = out.inPlace || val.val == "inplace"
		}
		if letter == 'E' {
			break
		}
	}
	out.operands = rest[i:]
	if len(out.code) == 0 && !out.progFile && len(out.operands) > 0 {
		out.code, out.operands = out.operands[:1], out.operands[1:]
	}
	return out
}

// awkOption returns the letter of the option in w that takes a value, and the
// value when it is attached. The letter is 0 when w holds no such option.
func awkOption(w string) (letter byte, value string, attached bool) {
	if long, ok := strings.CutPrefix(w, "--"); ok {
		name, value, attached := strings.Cut(long, "=")
		for full, l := range awkLong {
			if strings.HasPrefix(full, name) {
				if letter != 0 {
					return 0, "", false // the name could be either's
				}
				letter = l
			}
		}
		return letter, value, attached
	}
	if w == "-safe" {
		return 0, "", false
	}
	for j := 1; j < len(w); j++ {
		switch w[j] {
		case 'F', 'v', 'f', 'e', 'E', 'i', 'l', 'W':
			return w[j], w[j+1:], j+1 < len(w)
		case 'd', 'D', 'L', 'o', 'p':
			return 0, "", false
		}
	}
	return 0, "", false
}

// awkOwn records what awk's own reading of its words finds, beside what the
// reading it shares with the other interpreters does; shared is the program
// text that one found. Awks differ in which options they know. So the gate
// checks what either reading finds. The shared reading stays as it is, so a
// line it refuses is still refused.
func (c *classifier) awkOwn(rest, shared []arg, argvW []string, sc *scope, via string) {
	own := readAwk(rest)
	if own.inPlace {
		c.editedInPlace(own.operands, own.code, sc, via)
	}
	if own.progFile {
		c.interpreterArgs(own.operands, sc, ViaInterpreterCode)
	}
	if !slices.Equal(own.code, shared) {
		c.readCode("awk", own.code, argvW, sc, via)
	}
}
