package shellops

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// FuzzClassify feeds arbitrary text to Classify. It checks the properties
// that hold for any input: no panic (the recovered panic is reported, not
// hidden by the fail-closed answer), every operation's kind is in the
// catalog, every unresolved operation names what it could be, and the
// output stays inside the limits.
func FuzzClassify(f *testing.F) {
	for _, row := range loadCorpus(f) {
		f.Add(row.Cmd)
	}
	for _, s := range differentialCases {
		f.Add(s)
	}
	f.Add(`ls *(e:'gh pr merge 12':)`)
	f.Add(`echo {a,b{c,d}}{1..3}`)
	f.Add(`gh api graphql -f query='mutation { mergePullRequest(input: {}) { clientMutationId } }'`)
	known := map[Kind]bool{}
	for _, k := range Catalog {
		known[k] = true
	}
	f.Fuzz(func(t *testing.T, cmd string) {
		onPanic = func(r any) { panic(fmt.Sprintf("Classify panicked on %q: %v", cmd, r)) }
		defer func() { onPanic = nil }()
		r := Classify(cmd, testOpts())
		if len(r.Operations) > MaxOperations+len(Catalog) {
			t.Fatalf("%d operations for %q", len(r.Operations), cmd)
		}
		for _, op := range r.Operations {
			if op.Resolved() {
				if !known[op.Kind] {
					t.Fatalf("unknown kind %q for %q", op.Kind, cmd)
				}
				continue
			}
			if len(op.CouldBe) == 0 {
				t.Fatalf("unresolved operation with no could_be for %q", cmd)
			}
			for _, k := range op.CouldBe {
				if !known[k] {
					t.Fatalf("unknown could_be kind %q for %q", k, cmd)
				}
			}
		}
	})
}

// BenchmarkClassifyLargest classifies the largest input the classifier
// reads: the corpus's rows joined into one line, repeated up to MaxInput.
func BenchmarkClassifyLargest(b *testing.B) {
	var sb strings.Builder
	rows := loadCorpus(b)
	for sb.Len() < MaxInput {
		for _, row := range rows {
			if strings.ContainsAny(row.Cmd, "\n'\"") {
				continue
			}
			if sb.Len()+len(row.Cmd)+2 > MaxInput {
				break
			}
			sb.WriteString(row.Cmd)
			sb.WriteString("; ")
		}
		if sb.Len()+64 > MaxInput {
			break
		}
	}
	input := sb.String()
	b.SetBytes(int64(len(input)))
	b.ResetTimer()
	for b.Loop() {
		Classify(input, testOpts())
	}
}

// TestDeepNestingIsBounded nests as deep as the input limit allows, in each
// construct the parser recurses on, and checks Classify returns (a Go stack
// overflow can't be recovered) with an answer that covers the merge inside.
func TestDeepNestingIsBounded(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	wraps := []struct{ open, close string }{
		{"$(", ")"}, {"(", ")"}, {"{ ", "; }"}, {"`", "`"}, {"\"$(", ")\""},
		{"if true; then ", "; fi"}, {"bash -c '", "'"}, {"$((", "))"},
	}
	for _, w := range wraps {
		n := (MaxInput - 32) / (len(w.open) + len(w.close))
		src := strings.Repeat(w.open, n) + "gh pr merge 12" + strings.Repeat(w.close, n)
		start := time.Now()
		r := Classify(src, testOpts())
		if d := time.Since(start); d > 10*time.Second {
			t.Errorf("%q nested %d deep took %v", w.open, n, d)
		}
		if !r.Unresolved() && !hasKind(r, PRMerge) {
			t.Errorf("%q nested %d deep: %s, want the merge or an unresolved answer", w.open, n, summary(r))
		}
	}
}

func hasKind(r Result, k Kind) bool {
	for _, got := range r.Kinds() {
		if got == k {
			return true
		}
	}
	return false
}

// TestLargestInputIsBounded is the benchmark's input as a test: one
// classification of the largest input finishes well inside the hook's
// budget on any runner, and answers (fully, or by tripping a limit).
func TestLargestInputIsBounded(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	big := strings.Repeat("gh pr view 1; git status; ", MaxInput/26)
	start := time.Now()
	r := Classify(big, testOpts())
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("largest input took %v", d)
	}
	if len(r.Operations) == 0 && len(r.Commands) == 0 {
		t.Fatal("largest input gave no answer")
	}
}
