package shellops

import "strings"

// gqlMutations maps the GraphQL mutations the catalog names to their kind.
// updatePullRequest and updateIssue count only with a literal state: CLOSED
// and createRef only for a name under refs/tags/; gqlConditional handles
// those.
var gqlMutations = map[string]Kind{
	"mergepullrequest":           PRMerge,
	"mergebranch":                PRMerge,
	"enablepullrequestautomerge": PRMerge,
	"enqueuepullrequest":         PRMerge,
	"closepullrequest":           PRClose,
	"deleteref":                  PRClose,
	"closeissue":                 IssueClose,
	"transferissue":              IssueClose,
	"createrepositoryruleset":    ForgeSettings,
	"updaterepositoryruleset":    ForgeSettings,
	"deleterepositoryruleset":    ForgeSettings,
	"createbranchprotectionrule": ForgeSettings,
	"updatebranchprotectionrule": ForgeSettings,
	"deletebranchprotectionrule": ForgeSettings,
	"updaterepository":           ForgeSettings,
	"archiverepository":          ForgeSettings,
	"updateref":                  ForcePush,
	"updaterefs":                 ForcePush,
	"addcomment":                 Posting,
	"addpullrequestreview":       Posting,
	"addpullrequestreviewthread": Posting,
}

var gqlConditional = map[string]Kind{
	"updatepullrequest": PRClose,
	"updateissue":       IssueClose,
	"createref":         TagPush,
}

// gqlRefKinds is what a createRef whose name the classifier can't read
// could be: a tag, or a branch, a protected one among them.
var gqlRefKinds = []Kind{TagPush, ProtectedPush}

// gqlInputKinds is what a query the classifier can't read could be: any
// mutation the tables above name, and a branch createRef or updateRef moves.
// It is built from the tables so an entry added there is covered here: a
// grant decides an unresolved operation only when this list is complete.
func gqlInputKinds() []Kind {
	set := map[Kind]bool{ProtectedPush: true}
	for _, k := range gqlMutations {
		set[k] = true
	}
	for _, k := range gqlConditional {
		set[k] = true
	}
	return sortedKinds(set)
}

// gqlToken is one GraphQL token: a name, a punctuator, or a string value.
type gqlToken struct {
	text string
	str  bool // a string value; text is its contents
	name bool
}

// gqlLex splits a GraphQL document into tokens, dropping comments, commas
// and white space. It never fails: an unterminated string runs to the end.
func gqlLex(q string) []gqlToken {
	var out []gqlToken
	i := 0
	for i < len(q) {
		ch := q[i]
		switch {
		case ch == '#':
			for i < len(q) && q[i] != '\n' {
				i++
			}
		case ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r' || ch == ',' || ch == 0xEF || ch == 0xBB || ch == 0xBF:
			i++
		case strings.HasPrefix(q[i:], `"""`):
			j := strings.Index(q[i+3:], `"""`)
			if j < 0 {
				out = append(out, gqlToken{text: q[i+3:], str: true})
				return out
			}
			out = append(out, gqlToken{text: q[i+3 : i+3+j], str: true})
			i += 3 + j + 3
		case ch == '"':
			var b strings.Builder
			j := i + 1
			for j < len(q) && q[j] != '"' && q[j] != '\n' {
				if q[j] == '\\' && j+1 < len(q) {
					b.WriteByte(q[j+1])
					j += 2
					continue
				}
				b.WriteByte(q[j])
				j++
			}
			out = append(out, gqlToken{text: b.String(), str: true})
			i = j + 1
		case ch == '_' || ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z':
			j := i
			for j < len(q) && (q[j] == '_' || q[j] >= 'a' && q[j] <= 'z' || q[j] >= 'A' && q[j] <= 'Z' || q[j] >= '0' && q[j] <= '9') {
				j++
			}
			out = append(out, gqlToken{text: q[i:j], name: true})
			i = j
		default:
			out = append(out, gqlToken{text: string(ch)})
			i++
		}
	}
	return out
}

// ghGraphQL reads a gh api graphql call's query for the mutations the
// catalog names. The query must be literal text in a query field; a query
// read from a file, standard input or --input is unresolved.
func (c *classifier) ghGraphQL(fields []apiField, fieldsKnown bool, argvW []string, sc *scope, via string) {
	inputKinds := gqlInputKinds()
	var query *apiField
	for i := range fields {
		if fields[i].key == "query" {
			query = &fields[i]
		}
	}
	if query == nil {
		if !fieldsKnown {
			c.unresolved(ReasonGraphQLInput, inputKinds, argvW, sc, via)
		}
		return
	}
	// A query naming a file (@file, or @- for standard input) is unresolved
	// whether -f or -F carried it: either way the text that reaches GitHub
	// isn't on the line.
	if !query.literal || strings.Contains(query.val, NonLiteral) || strings.HasPrefix(query.val, "@") {
		c.unresolved(ReasonGraphQLInput, inputKinds, argvW, sc, via)
		return
	}
	toks := gqlLex(query.val)
	// Only a mutation operation changes anything.
	isMutation := false
	for _, t := range toks {
		if t.name && t.text == "mutation" {
			isMutation = true
			break
		}
	}
	if !isMutation {
		return
	}
	for i, t := range toks {
		if !t.name {
			continue
		}
		// A field name is followed by '(' (its arguments). An alias puts
		// "alias :" before it, which the scan passes over.
		if i+1 >= len(toks) || toks[i+1].text != "(" {
			continue
		}
		name := strings.ToLower(t.text)
		if k, ok := gqlMutations[name]; ok {
			c.addOp(Operation{Kind: k, Argv: argvW, Dir: sc.dirOrEmpty(), Via: via})
			continue
		}
		k, ok := gqlConditional[name]
		if !ok {
			continue
		}
		args := gqlArgs(toks[i+1:])
		switch name {
		case "updatepullrequest", "updateissue":
			v, found := gqlArg(args, "state")
			switch {
			case !found:
				if !fieldsKnown {
					c.unresolved(ReasonGraphQLInput, []Kind{k}, argvW, sc, via)
				}
				if vi, ok := gqlArg(args, "input"); ok && vi.text == "$" {
					c.unresolved(ReasonGraphQLInput, []Kind{k}, argvW, sc, via)
				}
			case v.text == "$":
				c.unresolved(ReasonGraphQLInput, []Kind{k}, argvW, sc, via)
			case strings.EqualFold(v.text, "CLOSED"):
				c.addOp(Operation{Kind: k, Argv: argvW, Dir: sc.dirOrEmpty(), Via: via})
			}
		case "createref":
			v, found := gqlArg(args, "name")
			switch {
			case found && v.str:
				if strings.HasPrefix(v.text, "refs/tags/") {
					c.addOp(Operation{Kind: k, Argv: argvW, Dir: sc.dirOrEmpty(), Via: via})
				}
				if b, ok := strings.CutPrefix(v.text, "refs/heads/"); ok && c.prot[b] {
					c.addOp(Operation{Kind: ProtectedPush, Argv: argvW, Dir: sc.dirOrEmpty(), Via: via})
				}
			default:
				c.unresolved(ReasonGraphQLInput, gqlRefKinds, argvW, sc, via)
			}
		}
	}
}

// gqlArgs returns the tokens of a balanced argument list starting at '('.
func gqlArgs(toks []gqlToken) []gqlToken {
	depth := 0
	for i, t := range toks {
		if t.str {
			continue
		}
		switch t.text {
		case "(":
			depth++
		case ")":
			depth--
			if depth == 0 {
				return toks[:i+1]
			}
		}
	}
	return toks
}

// gqlArg finds "name :" anywhere in the argument tokens (input objects nest)
// and returns the value token after it. A variable value returns a token
// whose text is "$".
func gqlArg(args []gqlToken, name string) (gqlToken, bool) {
	for i := 0; i+2 < len(args); i++ {
		if args[i].name && strings.EqualFold(args[i].text, name) && args[i+1].text == ":" {
			return args[i+2], true
		}
	}
	return gqlToken{}, false
}
