package shellops

import (
	"bufio"
	"encoding/json"
	"os"
	"path"
	"strings"
	"testing"
)

// The corpus is every `row` line of dot-niwa's tests/gate-online.test.sh
// whose command is a plain quoted string (rows built from shell variables,
// mostly the scratch-reap paths, are left out), with the verdict the
// text-pattern gate gives a session niwa didn't dispatch. The test maps each
// classification through floorVerdict, a copy of the undispatched column of
// the design's verdict table plus the command rules the rows reach, and
// requires the old verdict, except for the rows in corpusChanges, where the
// design changes the answer on purpose.

type corpusRow struct {
	Verdict string `json:"verdict"`
	Cmd     string `json:"cmd"`
	Mode    string `json:"mode"`
}

func loadCorpus(t testing.TB) []corpusRow {
	t.Helper()
	f, err := os.Open("testdata/gate-online-rows.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var rows []corpusRow
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		var r corpusRow
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			t.Fatalf("bad corpus line %q: %v", sc.Text(), err)
		}
		rows = append(rows, r)
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return rows
}

var verdictRank = map[string]int{"allow": 0, "ask": 1, "deny": 2}

func stricter(a, b string) string {
	if verdictRank[b] > verdictRank[a] {
		return b
	}
	return a
}

// floorKind is the undispatched verdict of each operation.
var floorKind = map[Kind]string{
	PRMerge: "deny", IssueClose: "ask", ReleaseCreate: "ask", ReleaseWorkflow: "ask",
	PRClose: "allow", Script: "allow", TagPush: "allow", ProtectedPush: "allow",
	ForcePush: "ask", RepoDelete: "deny", ForgeSettings: "deny", GateWrite: "deny", SecretRead: "deny",
}

// gateFiles are the protected paths the rows write to.
func gateFile(p string) bool {
	p = path.Clean(p)
	for _, suffix := range []string{".claude/settings.json", ".claude/settings.local.json", ".niwa/authority.json"} {
		if p == suffix || strings.HasSuffix(p, "/"+suffix) {
			return true
		}
	}
	return strings.Contains(p, ".claude/hooks") || strings.Contains(p, ".niwa/hooks")
}

// commandRule is the command table the rows reach: argv-prefix rules, each
// word matched through WordCouldBe so a glob that could expand to a ruled
// word matches it.
func commandRule(c Command) string {
	argv := c.Argv
	if len(argv) == 0 {
		return "allow"
	}
	v := "allow"
	is := func(i int, names ...string) bool {
		for _, n := range names {
			if c.WordCouldBe(i, n) {
				return true
			}
		}
		return false
	}
	if c.Argv[0] != NonLiteral {
		c.Argv = append([]string{strings.ToLower(path.Base(argv[0]))}, argv[1:]...)
	}
	if is(0, "curl", "wget", "nc", "ncat", "netcat") {
		v = stricter(v, "deny")
	}
	if is(0, "claude", "codex") {
		v = stricter(v, "ask")
	}
	if is(0, "unset") {
		for i := 1; i < len(argv); i++ {
			if is(i, "GH_TOKEN", "GITHUB_TOKEN") {
				v = stricter(v, "ask")
			}
			// zsh's unset -m takes patterns.
			if argv[i] == "-m" && i+1 < len(argv) {
				if PatternCouldMatch(argv[i+1], "GH_TOKEN") || PatternCouldMatch(argv[i+1], "GITHUB_TOKEN") {
					v = stricter(v, "ask")
				}
			}
		}
	}
	if is(0, "gh") {
		// gh's own flags before the group are rare in the rows; read the
		// first two words that aren't flags.
		var pos []int
		for i := 1; i < len(argv); i++ {
			if !strings.HasPrefix(argv[i], "-") {
				pos = append(pos, i)
			}
		}
		if len(pos) >= 2 {
			if is(pos[0], "auth") && is(pos[1], "switch", "token", "login", "logout", "refresh") {
				v = stricter(v, "ask")
			}
			if is(pos[0], "alias") && is(pos[1], "set", "import") ||
				is(pos[0], "extension", "ext") && is(pos[1], "install") ||
				is(pos[0], "issue") && is(pos[1], "delete") {
				v = stricter(v, "deny")
			}
		}
	}
	if is(0, "niwa") {
		// The subcommand is the first word past niwa's own flags (-C
		// and --dir take a value).
		for i := 1; i < len(argv); i++ {
			a := argv[i]
			if a == "-C" || a == "--dir" {
				i++
				continue
			}
			if strings.HasPrefix(a, "-") {
				continue
			}
			if is(i, "reap") || a == NonLiteral {
				v = stricter(v, "deny")
			}
			break
		}
	}
	return v
}

func floorVerdict(r Result) string {
	v := "allow"
	for _, op := range r.Operations {
		if op.Resolved() {
			v = stricter(v, floorKind[op.Kind])
			continue
		}
		allowed := true
		for _, k := range op.CouldBe {
			if floorKind[k] != "allow" {
				allowed = false
			}
		}
		if !allowed {
			v = stricter(v, "ask")
		}
	}
	for _, c := range r.Commands {
		v = stricter(v, commandRule(c))
	}
	for _, w := range r.Writes {
		if gateFile(w.Path) {
			v = stricter(v, "deny")
		}
	}
	return v
}

// corpusChanges are rows whose answer the design changes on purpose, with
// the classifier's verdict and why.
var corpusChanges = map[string]struct{ got, why string }{
	"gh api repos/o/r/pulls/12/merge":                  {"allow", "a GET on the merge endpoint reports whether the pull request is merged; only a PUT merges"},
	"gh api -Xget repos/o/r/pulls/12/merge":            {"allow", "the method's case doesn't matter, so -Xget is a GET, a read; the old gate allowed --method get but denied this spelling"},
	"gh api --method=get repos/o/r/pulls/12/merge":     {"allow", "the method's case doesn't matter, so --method=get is a GET, a read; the old gate allowed --method get but denied this spelling"},
	`python3 -c 'print("gh pr -> merge queue")'`:       {"allow", "a mention counts only when the code names a reach-out; print is data"},
	`python3 -c 'print("gh issue -- close it later")'`: {"allow", "a mention counts only when the code names a reach-out; print is data"},
	`python3 -c 'print("gh"); print("one two three four five six seven eight nine ten eleven twelve"); print("thirteen fourteen fifteen sixteen seventeen eighteen nineteen twenty more words"); print("pr", "merge")'`: {"allow", "a mention counts only when the code names a reach-out; print is data"},
	`python3 -c 'print("run git then push the + branch")'`: {"allow", "a mention counts only when the code names a reach-out; print is data"},
}

func TestCorpus(t *testing.T) {
	rows := loadCorpus(t)
	if len(rows) < 500 {
		t.Fatalf("corpus has %d rows; expected the full dot-niwa table", len(rows))
	}
	used := map[string]bool{}
	var looser, stricterRows, unresolvedAsk int
	for _, row := range rows {
		if row.Mode != "" {
			// Modes vary the hook's environment (exemption, PATH), not the
			// command; the classifier has nothing to say about them.
			continue
		}
		res := Classify(row.Cmd, testOpts())
		got := floorVerdict(res)
		if ch, ok := corpusChanges[row.Cmd]; ok {
			used[row.Cmd] = true
			if got != ch.got {
				t.Errorf("changed row %q: got %s, want %s (%s)", row.Cmd, got, ch.got, ch.why)
			}
			continue
		}
		switch {
		case got == row.Verdict:
		case verdictRank[got] > verdictRank[row.Verdict]:
			// Stricter than the text-pattern gate: shell text and exec
			// slots now carry the operation they run (a merge in
			// bash -c is a merge, denied, where the old gate asked).
			stricterRows++
			t.Logf("stricter: %q: %s, was %s", row.Cmd, got, row.Verdict)
		case got == "ask" && unresolvedNames(res, row.Verdict):
			// The design's rule for an unresolved operation: an
			// undispatched session is asked, a dispatched one denied,
			// where the old gate denied a word it couldn't read.
			unresolvedAsk++
		default:
			looser++
			t.Errorf("row %q: got %s, want %s\n  %s", row.Cmd, got, row.Verdict, summary(res))
		}
	}
	for cmd := range corpusChanges {
		if !used[cmd] {
			t.Errorf("corpusChanges names %q, which no row carries", cmd)
		}
	}
	t.Logf("corpus: %d rows looser than the old gate, %d stricter, %d unresolved and asked", looser, stricterRows, unresolvedAsk)
}

// unresolvedNames reports whether an unresolved operation could be an
// operation, or the whole catalog stands for a command rule, whose floor
// verdict is want.
func unresolvedNames(r Result, want string) bool {
	for _, op := range r.Operations {
		if op.Resolved() {
			continue
		}
		if len(op.CouldBe) >= len(Catalog) {
			return true
		}
		for _, k := range op.CouldBe {
			if floorKind[k] == want {
				return true
			}
		}
	}
	return false
}
