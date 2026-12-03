package observe

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// designPath is the design the class table has to match.
var designPath = filepath.Join("..", "..", "docs", "designs", "DESIGN-session-watcher.md")

// section returns the lines of doc from the heading that starts with heading
// up to the next heading of the same or a higher level.
func section(t *testing.T, doc, heading string) []string {
	t.Helper()
	lines := strings.Split(doc, "\n")
	level := len(heading) - len(strings.TrimLeft(heading, "#"))
	for i, l := range lines {
		if !strings.HasPrefix(l, heading) {
			continue
		}
		var out []string
		for _, next := range lines[i+1:] {
			if n := len(next) - len(strings.TrimLeft(next, "#")); n > 0 && n <= level && strings.HasPrefix(next[n:], " ") {
				break
			}
			out = append(out, next)
		}
		return out
	}
	t.Fatalf("the design has no section %q", heading)
	return nil
}

// table returns the body rows of the markdown table in lines whose header row
// starts with header, each split into trimmed cells.
func table(t *testing.T, lines []string, header string) [][]string {
	t.Helper()
	for i, l := range lines {
		if !strings.HasPrefix(l, header) {
			continue
		}
		var rows [][]string
		for _, row := range lines[i+2:] {
			if !strings.HasPrefix(row, "|") {
				break
			}
			cells := strings.Split(strings.Trim(row, "|"), "|")
			for j := range cells {
				cells[j] = strings.TrimSpace(cells[j])
			}
			rows = append(rows, cells)
		}
		if len(rows) == 0 {
			t.Fatalf("the table %q has no rows", header)
		}
		return rows
	}
	t.Fatalf("the design has no table starting %q", header)
	return nil
}

// splitRule reads a class-list row whose evidence splits the class in two,
// "split by `x` into A and B", and gives the two record names.
var splitRule = regexp.MustCompile("split by `[^`]+` into ([a-z]+) and ([a-z]+)")

// designClasses reads Decision 2's class list, with each split class written
// as its two splits.
func designClasses(t *testing.T, dec2 []string) []Class {
	t.Helper()
	var classes []Class
	for _, row := range table(t, dec2, "| Class | Evidence |") {
		name := row[0]
		if m := splitRule.FindStringSubmatch(row[1]); m != nil {
			classes = append(classes, Class(name+", "+m[1]), Class(name+", "+m[2]))
			continue
		}
		classes = append(classes, Class(name))
	}
	return classes
}

// resolve finds the classes a mapping-table item names. The table shortens
// some names, and each shortening it uses is read by one rule here, which
// must pick out at least one class:
//   - the class's full name;
//   - "<name> (both splits)", both splits of a split class;
//   - "both <x> kinds", every class whose name starts with x, a hyphen in x
//     read as a space ("both stopped-by kinds");
//   - the leading words of exactly one class's name ("retired").
func resolve(item string, classes []Class) []Class {
	if slices.Contains(classes, Class(item)) {
		return []Class{Class(item)}
	}
	var prefix string
	switch {
	case strings.HasSuffix(item, " (both splits)"):
		prefix = strings.TrimSuffix(item, " (both splits)") + ", "
	case strings.HasPrefix(item, "both ") && strings.HasSuffix(item, " kinds"):
		prefix = strings.ReplaceAll(strings.TrimSuffix(strings.TrimPrefix(item, "both "), " kinds"), "-", " ") + " "
	default:
		prefix = item + " "
	}
	var out []Class
	for _, c := range classes {
		if strings.HasPrefix(string(c), prefix) {
			out = append(out, c)
		}
	}
	if !strings.Contains(item, "both") && len(out) != 1 {
		return nil
	}
	if strings.Contains(item, "both") && len(out) != 2 {
		return nil
	}
	return out
}

func TestClassTableMatchesTheDesign(t *testing.T) {
	data, err := os.ReadFile(designPath)
	if err != nil {
		t.Fatal(err)
	}
	doc := string(data)
	dec2 := section(t, doc, "### Decision 2")

	// The class list: same names, same order.
	want := designClasses(t, dec2)
	if got := DispatchedClasses(); !slices.Equal(got, want) {
		t.Fatalf("the class table and the design's class list differ:\n code:   %q\n design: %q", got, want)
	}

	// The mapping to the koto-derived states: every class named once, with
	// the code's state.
	seen := map[Class]bool{}
	for _, row := range table(t, dec2, "| Class | koto-derived state |") {
		state := State(row[1])
		if strings.HasPrefix(row[1], "none") {
			state = StateNone
		}
		for _, item := range strings.Split(row[0], ", ") {
			named := resolve(item, want)
			if len(named) == 0 {
				t.Errorf("the mapping table's %q names no class in the class list", item)
				continue
			}
			for _, c := range named {
				if seen[c] {
					t.Errorf("the mapping table names %q twice", c)
				}
				seen[c] = true
				if c.State() != state {
					t.Errorf("%q: the code's state is %q, the design's is %q", c, c.State(), state)
				}
			}
		}
	}
	for _, c := range want {
		if !seen[c] {
			t.Errorf("the mapping table doesn't name %q", c)
		}
	}

	// The would-have actions: the code's closed list is the design's.
	var bullet []string
	for _, l := range section(t, doc, "### Key Interfaces") {
		if strings.HasPrefix(l, "- Would-have actions") || (len(bullet) > 0 && strings.HasPrefix(l, "  ")) {
			bullet = append(bullet, l)
		} else if len(bullet) > 0 {
			break
		}
	}
	if len(bullet) == 0 {
		t.Fatal("the design's Key Interfaces has no would-have actions bullet")
	}
	text := strings.Join(bullet, " ")
	var designWoulds []Would
	// Each action is a backticked name followed by the classes it covers in
	// parentheses.
	for _, m := range regexp.MustCompile("`([a-z-]+)` \\(([^)]*)\\)").FindAllStringSubmatch(text, -1) {
		w := Would(m[1])
		designWoulds = append(designWoulds, w)
		// Every class the parentheses name by a part of its name must carry
		// this action in the code. Shortenings that name no class by a part
		// of its name ("both dialog classes") are left to the state check
		// above.
		for _, item := range regexp.MustCompile(`[,;]`).Split(m[2], -1) {
			item = strings.TrimSpace(item)
			for _, c := range want {
				if item != "" && strings.Contains(string(c), item) && c.Would() != w {
					t.Errorf("%q: the code's would-have action is %q, the design lists it under %q", c, c.Would(), w)
				}
			}
		}
	}
	if !slices.Equal(Woulds(), designWoulds) {
		t.Fatalf("the would-have actions differ:\n code:   %q\n design: %q", Woulds(), designWoulds)
	}
	for _, c := range Classes() {
		if !slices.Contains(woulds, c.Would()) {
			t.Errorf("%q has a would-have action outside the closed list: %q", c, c.Would())
		}
	}
}

// TestUnwatchedClassesMatchDecision5 holds the two classes of a session niwa
// didn't dispatch to the design's Decision 5: each is named there in quotes
// with its koto-derived state, and both are left alone.
func TestUnwatchedClassesMatchDecision5(t *testing.T) {
	data, err := os.ReadFile(designPath)
	if err != nil {
		t.Fatal(err)
	}
	dec5 := strings.Join(section(t, string(data), "### Decision 5"), " ")
	dec5 = strings.Join(strings.Fields(dec5), " ")
	for c, state := range map[Class]string{
		ClassWaitingOnPerson:    "stopped at a prompt for a person",
		ClassNotWaitingOnPerson: "none",
	} {
		if !strings.Contains(dec5, `"`+string(c)+`" (koto-derived state: `+state) {
			t.Errorf("Decision 5 doesn't name %q with the state %q", c, state)
		}
		want := State(state)
		if state == "none" {
			want = StateNone
		}
		if c.State() != want {
			t.Errorf("%q: the code's state is %q, Decision 5's is %q", c, c.State(), state)
		}
		if c.Would() != WouldLeaveAlone {
			t.Errorf("%q: the code's would-have action is %q, Decision 5 says leave alone", c, c.Would())
		}
	}
	if !strings.Contains(dec5, `The would-have action is always "leave alone"`) {
		t.Error("Decision 5 no longer says its classes are always left alone")
	}
	if got := len(Classes()) - len(DispatchedClasses()); got != 2 {
		t.Errorf("%d classes outside Decision 2's list, want the 2 of Decision 5", got)
	}
}

func TestStateNames(t *testing.T) {
	if ClassCantTell.State().String() != "unknown" || ClassWorking.State().String() != "working" {
		t.Fatal("state names")
	}
	if Class("no such class").Known() || Class("no such class").Would() != WouldLeaveAlone {
		t.Fatal("a class outside the table")
	}
}
