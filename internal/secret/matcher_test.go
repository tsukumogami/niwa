package secret

import (
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"
)

// keepAll is a Cleaner that takes nothing out.
func keepAll(s string) (string, []int) { return s, nil }

func redactorOf(values ...string) *Redactor {
	r := NewRedactor()
	for _, v := range values {
		r.Register([]byte(v))
	}
	return r
}

// Values that hold each other, or overlap, are replaced as one, in whatever
// order they were registered.
func TestOverlappingValuesAreReplacedAsOne(t *testing.T) {
	for _, c := range []struct {
		values        []string
		printed, want string
	}{
		{[]string{"made-up-pw", "https://app:made-up-pw@host/made-up-path"}, "at https://app:made-up-pw@host/made-up-path.", "at ***."},
		{[]string{"made-up-one", "one-made-up"}, "at made-up-one-made-up.", "at ***."},
		{[]string{"ababab"}, "at abababab ababab.", "at *** ***."},
		{[]string{"ababab"}, "at abababababab.", "at ***."},
		{[]string{"abcabcd"}, "abcabcabcdabcabcd", "abc******"},
	} {
		for range 2 {
			r := redactorOf(c.values...)
			if got := r.Scrub(c.printed); got != c.want {
				t.Errorf("%q: Scrub = %q, want %q", c.values, got, c.want)
			}
			if got := r.Matcher(keepAll).Replace(c.printed); got != c.want {
				t.Errorf("%q: Replace = %q, want %q", c.values, got, c.want)
			}
			slices.Reverse(c.values)
		}
	}
}

// A Stream passes on what Replace returns, however the text is cut, when no line
// break splits a value.
func TestStreamIsReplaceInPieces(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	text := func(from string, n int) string {
		b := make([]byte, n)
		for i := range b {
			b[i] = from[random.IntN(len(from))]
		}
		return string(b)
	}
	for range 20000 {
		var values []string
		for range 1 + random.IntN(3) {
			values = append(values, text("ab", 6+random.IntN(4)))
		}
		m := redactorOf(values...).Matcher(keepAll)
		s := text("aaabbb.", random.IntN(60))
		stream, got := m.Stream(), ""
		for from := 0; from < len(s); {
			n := min(1+random.IntN(12), len(s)-from)
			got += stream.Add(s[from : from+n])
			from += n
		}
		got += stream.Rest()
		if want := m.Replace(s); got != want {
			t.Fatalf("%q in %q: %q, want %q", values, s, got, want)
		}
	}
}

// Text that repeats what a value repeats costs what any other text does.
func TestRepeatedTextTakesNoLonger(t *testing.T) {
	for name, value := range map[string]string{
		"short": "========", "long": strings.Repeat("=", 64<<10), "almost": strings.Repeat("=", 32<<10) + "x",
	} {
		t.Run(name, func(t *testing.T) {
			r := redactorOf(value)
			s := strings.Repeat("=", 4<<20)
			start := time.Now()
			replaced := r.Matcher(keepAll).Replace(s)
			scrubbed := r.Scrub(s)
			if took := time.Since(start); took > 10*time.Second {
				t.Errorf("took %s", took)
			}
			want := "***"
			if name == "almost" {
				want = s
			}
			if replaced != want || scrubbed != want {
				t.Errorf("%d and %d bytes are left, want %d", len(replaced), len(scrubbed), len(want))
			}
			stream, n := r.Matcher(keepAll).Stream(), 0
			start = time.Now()
			for piece := s; piece != ""; piece = piece[32<<10:] {
				n += len(stream.Add(piece[:32<<10]))
			}
			n += len(stream.Rest())
			if took := time.Since(start); took > 10*time.Second {
				t.Errorf("in pieces it took %s", took)
			}
			if n != len(want) {
				t.Errorf("in pieces %d bytes are left, want %d", n, len(want))
			}
		})
	}
}

// A Stream holds back no more than a fragment and what can stand inside it.
func TestStreamHoldsBackABoundedEnd(t *testing.T) {
	stream := redactorOf("made-up-token").Matcher(keepAll).Stream()
	stream.Add("made-up-")
	for range 100 {
		stream.Add(strings.Repeat("\n", 1<<10))
	}
	if n := len(stream.Rest()); n > maxHeld+100 {
		t.Errorf("%d bytes were held back", n)
	}
}

// A registered value is replaced even when it is the path of a folder. A line of
// a value of several lines isn't.
func TestRedactorReplacesARegisteredPath(t *testing.T) {
	folder := t.TempDir()
	if got := redactorOf(folder).Scrub("in " + folder); got != "in ***" {
		t.Errorf("Scrub = %q", got)
	}
	if got := redactorOf("made-up-one\n" + folder).Scrub("in " + folder + " made-up-one"); got != "in "+folder+" ***" {
		t.Errorf("a line: Scrub = %q", got)
	}
}
