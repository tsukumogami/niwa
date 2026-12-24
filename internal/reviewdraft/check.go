package reviewdraft

import (
	"fmt"
	"html"
	"math"
	"regexp"
	"strings"
)

// Check is the "check before sending" block: everything in a review's text
// that does more on GitHub than its words show, listed apart from the text
// so a person can look at each one. Every string in it is built by niwa from
// a narrow pattern (a host in ASCII, a login, a number), never copied from
// the text as it is, so it is safe to show as it is.
//
// It over-reports rather than under-reports: it reads the text line by line
// and doesn't parse markdown, so something inside a code span is listed too.
type Check struct {
	Links         []CheckLink    `json:"links"`
	Mentions      []CheckName    `json:"mentions"`
	References    []CheckName    `json:"references"`
	Hidden        []CheckHidden  `json:"hidden"`
	Suggestions   []CheckPlace   `json:"suggestions"`
	SlashCommands []CheckName    `json:"slash_commands"`
	HighEntropy   []CheckEntropy `json:"high_entropy"`
	// ConfirmEntropy is true when HighEntropy lists anything: sending asks
	// the person to confirm those runs on their own, apart from the code.
	ConfirmEntropy bool `json:"confirm_entropy"`
}

// CheckPlace is where an item is: Where names the text ("body", or
// "comments[2]" for the third comment) and Line its line, from 1.
type CheckPlace struct {
	Where string `json:"where"`
	Line  int    `json:"line"`
}

// The kinds of link. An image is fetched when the review is shown, so its
// URL can carry data out without anyone clicking.
const (
	LinkKindLink  = "link"
	LinkKindImage = "image"
)

// CheckLink is a link or an image. Host is the host it points at, in ASCII
// (see asciiHost); a scheme with no host, such as mailto: or data:, is shown
// as that scheme with its colon, and a relative link as github.com, where
// GitHub resolves it. Host is empty when niwa can't read a host it can show.
type CheckLink struct {
	CheckPlace
	Kind string `json:"kind"`
	Host string `json:"host"`
}

// CheckName is a mention ("@login", or "@org/team" with Team true), a
// cross-reference ("#12", "GH-12" or "owner/repo#12") or a slash command
// ("/lgtm").
type CheckName struct {
	CheckPlace
	Name string `json:"name"`
	Team bool   `json:"team,omitempty"`
}

// The kinds of hidden block: an HTML comment, a collapsed details block and
// a link reference definition, none of which GitHub shows as written.
const (
	HiddenHTMLComment    = "html-comment"
	HiddenDetails        = "details"
	HiddenLinkDefinition = "link-definition"
)

// CheckHidden is a block GitHub would hide.
type CheckHidden struct {
	CheckPlace
	Kind string `json:"kind"`
}

// CheckEntropy is a long run of high-entropy characters: Column is where it
// starts, in characters from 1, and Length its length in characters. The run
// itself isn't copied.
type CheckEntropy struct {
	CheckPlace
	Column int `json:"column"`
	Length int `json:"length"`
}

// Empty reports whether c lists nothing.
func (c Check) Empty() bool {
	return len(c.Links)+len(c.Mentions)+len(c.References)+len(c.Hidden)+
		len(c.Suggestions)+len(c.SlashCommands)+len(c.HighEntropy) == 0
}

// The entropy rule: a run of at least minEntropyRun characters from the
// base64 and hex alphabets, mixing at least two of upper case, lower case
// and digits, whose Shannon entropy is at least minEntropyBits bits per
// character. A full commit id is such a run.
const (
	minEntropyRun  = 32
	minEntropyBits = 3.5
)

var (
	// A markdown link or image destination: the "](dest" of [text](dest) or
	// ![alt](dest), with dest either in angle brackets or bare. Matching on
	// "](" alone keeps the outer link of a nested [![alt](img)](dest). An
	// unclosed "<" is dropped, so "](<https://host" still names host.
	mdDestPattern = regexp.MustCompile(`\]\(\s*(?:<([^>\n]*)>|<?([^\s)]*))`)
	// An HTML attribute that names a URL, its value quoted or bare. A quoted
	// value runs to its closing quote, tabs and spaces included.
	htmlAttrPattern = regexp.MustCompile(`(?i)\b(src|srcset|poster|background|data|href|action|formaction|cite)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^"'\s>]+))`)
	// A link reference definition: [label]: dest, also inside a block quote
	// or a list item.
	linkDefPattern = regexp.MustCompile(`^(?:[\s>]|[-*+]\s|[0-9]{1,9}[.)]\s)*\[[^\]]+\]:\s*<?([^\s>]+)`)
	// A URL GitHub links on its own: any scheme://, or www.
	bareURLPattern = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]{0,31}://[^\s<>"'` + "`" + `]+|\bwww\.[^\s<>"'` + "`" + `]+`)
	// A CommonMark autolink, <scheme:dest>. It needs no "//", and whether a
	// browser follows <https:host> to host or reads it as a path depends on
	// the page it's on, so it is listed with the host it names.
	autolinkPattern = regexp.MustCompile(`(?i)<([a-z][a-z0-9+.-]{1,31}:[^\s<>]*)>`)
	schemePattern   = regexp.MustCompile(`^(?i)([a-z][a-z0-9+.-]{0,31}):`)

	mentionPattern  = regexp.MustCompile(`(?:^|[^A-Za-z0-9_` + "`" + `/.-])@([A-Za-z0-9](?:[A-Za-z0-9-]{0,38}))(?:/([A-Za-z0-9][A-Za-z0-9_.-]{0,99}))?`)
	repoRefPattern  = regexp.MustCompile(`(?:^|[^A-Za-z0-9_/.-])([A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9._-]{1,100})#([0-9]{1,10})\b`)
	shortRefPattern = regexp.MustCompile(`(?:^|[^A-Za-z0-9_/&#])(#|(?i:gh)-)([0-9]{1,10})\b`)
	slashPattern    = regexp.MustCompile(`^\s*/([A-Za-z][A-Za-z0-9_-]{0,63})(?:\s|$)`)
	// A suggestion fence: three or more backticks or tildes, at any indent
	// or behind block quote and list markers, so a fence inside a list item
	// or on its marker's line counts.
	suggestPattern = regexp.MustCompile("^(?:[\\s>]|[-*+]\\s|[0-9]{1,9}[.)]\\s)*(?:`{3,}|~{3,})\\s*(?i:suggestion)\\b")
	// An HTML comment, or the other markup GitHub drops from view:
	// <!DOCTYPE>, <![CDATA[ and <?...?>. All are listed as html-comment.
	commentPattern = regexp.MustCompile(`<!|<\?`)
	detailsPattern = regexp.MustCompile(`(?i)<\s*details\b`)
	entropyPattern = regexp.MustCompile(fmt.Sprintf(`[A-Za-z0-9+/=_-]{%d,}`, minEntropyRun))
)

// CheckText builds the check block of a body and its comments.
func CheckText(body string, comments []Comment) Check {
	c := Check{
		Links: []CheckLink{}, Mentions: []CheckName{}, References: []CheckName{},
		Hidden: []CheckHidden{}, Suggestions: []CheckPlace{}, SlashCommands: []CheckName{},
		HighEntropy: []CheckEntropy{},
	}
	c.add("body", body)
	for i, cm := range comments {
		c.add(fmt.Sprintf("comments[%d]", i), cm.Body)
	}
	c.ConfirmEntropy = len(c.HighEntropy) > 0
	return c
}

func (c *Check) add(where, text string) {
	for n, line := range strings.Split(text, "\n") {
		at := CheckPlace{Where: where, Line: n + 1}
		c.addLinks(at, line)
		c.addNames(at, line)
		if commentPattern.MatchString(line) {
			c.Hidden = append(c.Hidden, CheckHidden{CheckPlace: at, Kind: HiddenHTMLComment})
		}
		if detailsPattern.MatchString(line) {
			c.Hidden = append(c.Hidden, CheckHidden{CheckPlace: at, Kind: HiddenDetails})
		}
		if linkDefPattern.MatchString(line) {
			c.Hidden = append(c.Hidden, CheckHidden{CheckPlace: at, Kind: HiddenLinkDefinition})
		}
		if suggestPattern.MatchString(line) {
			c.Suggestions = append(c.Suggestions, at)
		}
		if m := slashPattern.FindStringSubmatch(line); m != nil {
			c.SlashCommands = append(c.SlashCommands, CheckName{CheckPlace: at, Name: "/" + m[1]})
		}
		c.addEntropy(at, line)
	}
}

// addLinks lists every link and image destination on line once: markdown
// destinations, HTML attributes and link definitions first, then autolinks
// and the bare URLs. An autolink or a bare URL inside a destination already
// listed is skipped when the destination was read as the same host or as
// another site's host; one read as relative, unreadable or a bare scheme
// never hides a host those passes find. Each candidate of a srcset is a
// destination of its own.
func (c *Check) addLinks(at CheckPlace, line string) {
	type span struct {
		start, end int
		host       string
	}
	var covered []span
	take := func(kind, dest string, start, end int) {
		host := linkHost(dest)
		covered = append(covered, span{start, end, host})
		if host == "-" {
			return
		}
		c.Links = append(c.Links, CheckLink{CheckPlace: at, Kind: kind, Host: host})
	}
	for _, m := range mdDestPattern.FindAllStringSubmatchIndex(line, -1) {
		kind := LinkKindLink
		if open := openingBracket(line, m[0]); open > 0 && line[open-1] == '!' {
			kind = LinkKindImage
		}
		s, e := firstGroup(m, 1, 2)
		take(kind, html.UnescapeString(mdUnescape(line[s:e])), s, e)
	}
	for _, m := range htmlAttrPattern.FindAllStringSubmatchIndex(line, -1) {
		kind := LinkKindImage
		switch strings.ToLower(line[m[2]:m[3]]) {
		case "href", "action", "formaction", "cite":
			kind = LinkKindLink
		}
		s, e := firstGroup(m, 2, 3, 4)
		if strings.EqualFold(line[m[2]:m[3]], "srcset") {
			for from, part := s, ""; from < e; from += len(part) + 1 {
				part = line[from:e]
				if i := strings.IndexByte(part, ','); i >= 0 {
					part = part[:i]
				}
				fields := strings.Fields(html.UnescapeString(part))
				if len(fields) > 0 {
					take(kind, fields[0], from, from+len(part))
				}
			}
			continue
		}
		take(kind, html.UnescapeString(line[s:e]), s, e)
	}
	if m := linkDefPattern.FindStringSubmatchIndex(line); m != nil {
		take(LinkKindLink, html.UnescapeString(mdUnescape(line[m[2]:m[3]])), m[2], m[3])
	}
	// takeNew lists a link unless a destination it lies in already does.
	takeNew := func(dest string, start, end int) {
		host := linkHost(dest)
		for _, s := range covered {
			if start >= s.start && start < s.end && (s.host == host || offSite(s.host)) {
				return
			}
		}
		take(LinkKindLink, dest, start, end)
	}
	for _, m := range autolinkPattern.FindAllStringSubmatchIndex(line, -1) {
		takeNew(html.UnescapeString(line[m[2]:m[3]]), m[2], m[3])
	}
	for _, m := range bareURLPattern.FindAllStringIndex(line, -1) {
		takeNew(line[m[0]:m[1]], m[0], m[1])
	}
}

// openingBracket is the index of the "[" that the "]" at close ends,
// counting nested brackets, or -1 when the line has none.
func openingBracket(line string, close int) int {
	depth := 0
	for i := close - 1; i >= 0; i-- {
		switch line[i] {
		case ']':
			depth++
		case '[':
			if depth == 0 {
				return i
			}
			depth--
		}
	}
	return -1
}

// offSite says whether host, as linkHost gives it, names another site:
// not GitHub's own, not unreadable, not empty and not a bare scheme.
func offSite(host string) bool {
	return host != "github.com" && host != "" && host != "-" && !strings.HasSuffix(host, ":")
}

// mdUnescape drops markdown's backslash before ASCII punctuation, as GitHub
// does in a destination, so "https\://host" reads as a link to host. It
// keeps "\\" and "\/" as they are: linkHost counts a backslash as a slash,
// and keeping both errs toward naming a host.
func mdUnescape(dest string) string {
	var b strings.Builder
	for i := 0; i < len(dest); i++ {
		if dest[i] == '\\' && i+1 < len(dest) && dest[i+1] != '\\' && dest[i+1] != '/' &&
			strings.IndexByte("!\"#$%&'()*+,-.:;<=>?@[]^_`{|}~", dest[i+1]) >= 0 {
			continue
		}
		b.WriteByte(dest[i])
	}
	return b.String()
}

// firstGroup is the span of the first of the numbered groups that took
// part in match m.
func firstGroup(m []int, groups ...int) (int, int) {
	for _, g := range groups {
		if m[2*g] >= 0 {
			return m[2*g], m[2*g+1]
		}
	}
	return m[1], m[1]
}

// specialSchemes are the schemes a browser parses with an authority even
// without "//", and in which it reads "\" as "/".
var specialSchemes = map[string]bool{"http": true, "https": true, "ws": true, "wss": true, "ftp": true}

// linkHost is the host a destination points at, as CheckLink.Host says, or
// "-" for an empty destination, which links nowhere. It reads the
// destination as a browser would, erring toward naming a host: tabs and
// newlines are dropped, "\" counts as "/" where a browser counts it, and
// a destination starting with two slashes of either kind is off-site.
func linkHost(dest string) string {
	dest = strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' || r == '\r' {
			return -1
		}
		return r
	}, strings.TrimSpace(dest))
	if dest == "" {
		return "-"
	}
	var authority string
	if m := schemePattern.FindStringSubmatch(dest); m != nil {
		scheme := strings.ToLower(m[1])
		rest := dest[len(m[0]):]
		switch {
		case specialSchemes[scheme]:
			authority = strings.TrimLeft(rest, `/\`)
		case strings.HasPrefix(rest, "//"):
			authority = rest[2:]
		default:
			return scheme + ":"
		}
	} else if strings.HasPrefix(strings.ToLower(dest), "www.") {
		authority = dest
	} else if len(dest) >= 2 && strings.ContainsRune(`/\`, rune(dest[0])) && strings.ContainsRune(`/\`, rune(dest[1])) {
		authority = strings.TrimLeft(dest, `/\`)
	} else {
		// A relative link: GitHub resolves it on its own site.
		return "github.com"
	}
	if i := strings.IndexAny(authority, "/?#\\"); i >= 0 {
		authority = authority[:i]
	}
	if i := strings.LastIndex(authority, "@"); i >= 0 {
		authority = authority[i+1:]
	}
	if strings.HasPrefix(authority, "[") {
		if i := strings.Index(authority, "]"); i >= 0 {
			authority = authority[:i+1]
		}
	} else if i := strings.LastIndex(authority, ":"); i >= 0 {
		authority = authority[:i]
	}
	authority = strings.TrimRight(authority, ".,;:!?)'\"")
	host, ok := asciiHost(authority)
	if !ok {
		return ""
	}
	return host
}

func (c *Check) addNames(at CheckPlace, line string) {
	for _, m := range mentionPattern.FindAllStringSubmatch(line, -1) {
		if m[2] != "" {
			c.Mentions = append(c.Mentions, CheckName{CheckPlace: at, Name: "@" + m[1] + "/" + m[2], Team: true})
		} else {
			c.Mentions = append(c.Mentions, CheckName{CheckPlace: at, Name: "@" + m[1]})
		}
	}
	for _, m := range repoRefPattern.FindAllStringSubmatch(line, -1) {
		c.References = append(c.References, CheckName{CheckPlace: at, Name: m[1] + "#" + m[2]})
	}
	for _, m := range shortRefPattern.FindAllStringSubmatch(line, -1) {
		prefix := m[1]
		if prefix != "#" {
			prefix = "GH-"
		}
		c.References = append(c.References, CheckName{CheckPlace: at, Name: prefix + m[2]})
	}
}

func (c *Check) addEntropy(at CheckPlace, line string) {
	for _, m := range entropyPattern.FindAllStringIndex(line, -1) {
		run := line[m[0]:m[1]]
		if !highEntropy(run) {
			continue
		}
		// The run is ASCII, so its length in characters is its length in
		// bytes; the column counts the characters before it.
		c.HighEntropy = append(c.HighEntropy, CheckEntropy{
			CheckPlace: at, Column: len([]rune(line[:m[0]])) + 1, Length: len(run),
		})
	}
}

// highEntropy applies the entropy rule to run, which is ASCII and at least
// minEntropyRun long.
func highEntropy(run string) bool {
	var upper, lower, digit bool
	var counts [128]int
	for i := 0; i < len(run); i++ {
		ch := run[i]
		counts[ch]++
		switch {
		case ch >= 'A' && ch <= 'Z':
			upper = true
		case ch >= 'a' && ch <= 'z':
			lower = true
		case ch >= '0' && ch <= '9':
			digit = true
		}
	}
	classes := 0
	for _, b := range []bool{upper, lower, digit} {
		if b {
			classes++
		}
	}
	if classes < 2 {
		return false
	}
	bits := 0.0
	n := float64(len(run))
	for _, k := range counts {
		if k > 0 {
			p := float64(k) / n
			bits -= p * math.Log2(p)
		}
	}
	return bits >= minEntropyBits
}
