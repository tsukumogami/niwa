package shellops

import (
	"strconv"
	"strings"
)

// Brace expansion. mvdan/sh leaves braces in a word's literal text, so the
// classifier expands them itself, as bash and zsh do before globbing:
// {a,b} makes one word per alternative and {1..3} or {a..c} a sequence.
// Only active braces (unquoted, unescaped) expand. An expansion that would
// make more than maxBraceWords words is not expanded; the caller treats the
// word as a non-literal glob.

const maxBraceWords = 64

type braceAlt struct {
	s      string
	active []bool
}

// hasBraceExpansion reports whether a word holds an active brace expansion.
func hasBraceExpansion(v string, active []bool) bool {
	_, _, _, ok := findBrace(v, active)
	return ok
}

// expandBraces expands every active brace expansion in v. It returns false
// when there is none, or when the expansion passes maxBraceWords (alts is
// then nil).
func expandBraces(v string, active []bool) ([]braceAlt, bool) {
	out := []braceAlt{}
	work := []braceAlt{{v, active}}
	for first := true; len(work) > 0; first = false {
		cur := work[len(work)-1]
		work = work[:len(work)-1]
		i, j, alts, ok := findBrace(cur.s, cur.active)
		if !ok {
			if first {
				return nil, false // v itself has no brace expansion
			}
			out = append(out, cur)
			if len(out) > maxBraceWords {
				return nil, false
			}
			continue
		}
		if len(work)+len(alts)+len(out) > maxBraceWords {
			return nil, false
		}
		// Push in reverse so the words come out in the shell's order.
		for k := len(alts) - 1; k >= 0; k-- {
			a := alts[k]
			s := cur.s[:i] + a.s + cur.s[j+1:]
			m := make([]bool, 0, len(s))
			m = append(m, cur.active[:i]...)
			m = append(m, a.active...)
			m = append(m, cur.active[j+1:]...)
			work = append(work, braceAlt{s, m})
		}
	}
	return out, true
}

// maxSequenceBody bounds the text between the braces of a sequence: two
// 20-digit numbers, a step and the dots fit well inside it.
const maxSequenceBody = 80

// findBrace finds the first active {...} that is an expansion, returning
// its bounds and alternatives.
//
// One pass with a stack pairs every active { with its } and gives each the
// commas directly inside it, so a line of unmatched { stays linear. A {
// left on the stack at the end is unmatched and stays as text; a later one
// may still expand (x{{a,b}).
func findBrace(v string, active []bool) (int, int, []braceAlt, bool) {
	if strings.IndexByte(v, '{') < 0 {
		return 0, 0, nil, false
	}
	match := map[int]int{}
	commas := map[int][]int{}
	var stack []int
	for k := 0; k < len(v); k++ {
		if !active[k] {
			continue
		}
		switch v[k] {
		case '{':
			stack = append(stack, k)
		case '}':
			if len(stack) > 0 {
				match[stack[len(stack)-1]] = k
				stack = stack[:len(stack)-1]
			}
		case ',':
			if len(stack) > 0 {
				top := stack[len(stack)-1]
				commas[top] = append(commas[top], k)
			}
		}
	}
	for i := 0; i < len(v); i++ {
		j, ok := match[i]
		if !ok {
			continue
		}
		if cs := commas[i]; len(cs) > 0 {
			var alts []braceAlt
			start := i + 1
			for _, cpos := range append(cs, j) {
				alts = append(alts, braceAlt{v[start:cpos], active[start:cpos]})
				start = cpos + 1
			}
			return i, j, alts, true
		}
		if j-i-1 <= maxSequenceBody {
			if alts, ok := braceSequence(v[i+1:j], active[i+1:j]); ok {
				return i, j, alts, true
			}
		}
	}
	return 0, 0, nil, false
}

// braceSequence expands {x..y[..step]} for integers or single letters.
func braceSequence(body string, active []bool) ([]braceAlt, bool) {
	for _, a := range active {
		if !a {
			return nil, false
		}
	}
	parts := strings.Split(body, "..")
	if len(parts) != 2 && len(parts) != 3 {
		return nil, false
	}
	step := 1
	if len(parts) == 3 {
		n, err := strconv.Atoi(parts[2])
		if err != nil {
			return nil, false
		}
		if n < 0 {
			n = -n
		}
		if n == 0 {
			n = 1
		}
		step = n
	}
	var vals []string
	x, err1 := strconv.Atoi(parts[0])
	y, err2 := strconv.Atoi(parts[1])
	switch {
	case err1 == nil && err2 == nil:
		if x <= y {
			for n := x; n <= y; n += step {
				vals = append(vals, strconv.Itoa(n))
				if len(vals) > maxBraceWords {
					return nil, false
				}
			}
		} else {
			for n := x; n >= y; n -= step {
				vals = append(vals, strconv.Itoa(n))
				if len(vals) > maxBraceWords {
					return nil, false
				}
			}
		}
	case len(parts[0]) == 1 && len(parts[1]) == 1 && isLetter(parts[0][0]) && isLetter(parts[1][0]):
		a, b := int(parts[0][0]), int(parts[1][0])
		if a <= b {
			for n := a; n <= b; n += step {
				vals = append(vals, string(rune(n)))
			}
		} else {
			for n := a; n >= b; n -= step {
				vals = append(vals, string(rune(n)))
			}
		}
		if len(vals) > maxBraceWords {
			return nil, false
		}
	default:
		return nil, false
	}
	alts := make([]braceAlt, len(vals))
	for k, s := range vals {
		m := make([]bool, len(s))
		for q := range m {
			m[q] = true
		}
		alts[k] = braceAlt{s, m}
	}
	return alts, true
}

func isLetter(b byte) bool { return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' }
