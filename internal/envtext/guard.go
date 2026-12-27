package envtext

import (
	"cmp"
	"encoding/json"
	"maps"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// holds is what a guarded variable has in it.
type holds int

const (
	// anAddress is a URL, or a host with or without a port.
	anAddress holds = iota
	// addresses is several of them with commas between.
	addresses
	// aCredential is a secret, or a name to log in with.
	aCredential
)

// guarded is the variables that niwa, or a program it runs, reads as an address
// or a credential. Where two hold the same text, a message names the first. The
// numbered variables of git's configuration are read beside these.
var guarded = []struct {
	name string
	has  holds
}{
	{"NIWA_GITHUB_API_URL", anAddress},    // niwa: GitHub's API
	{"NIWA_INFISICAL_API_URL", anAddress}, // niwa: the login to a secret store
	{"INFISICAL_API_URL", anAddress},      // infisical: the store
	{"INFISICAL_DOMAIN", anAddress},       // infisical: the same, by another name
	{"HTTPS_PROXY", anAddress},            // niwa, git, gh, infisical and claude: the proxies
	{"https_proxy", anAddress},
	{"HTTP_PROXY", anAddress},
	{"http_proxy", anAddress},
	{"ALL_PROXY", anAddress},
	{"all_proxy", anAddress},
	{"NO_PROXY", addresses}, // the same programs: the hosts that need no proxy
	{"no_proxy", addresses},
	{"GH_HOST", anAddress},            // gh: the GitHub it asks
	{"ANTHROPIC_BASE_URL", anAddress}, // claude: its API

	{"GH_TOKEN", aCredential}, // niwa and gh
	{"GITHUB_TOKEN", aCredential},
	{"GH_ENTERPRISE_TOKEN", aCredential}, // gh
	{"GITHUB_ENTERPRISE_TOKEN", aCredential},
	{"INFISICAL_TOKEN", aCredential}, // niwa and infisical
	{"INFISICAL_UNIVERSAL_AUTH_ACCESS_TOKEN", aCredential},
	{"INFISICAL_UNIVERSAL_AUTH_CLIENT_ID", aCredential}, // infisical
	{"INFISICAL_UNIVERSAL_AUTH_CLIENT_SECRET", aCredential},
	{"NIWA_INFISICAL_OPERATOR_TOKEN", aCredential}, // niwa's onboarding
	{"NIWA_CALLER_KEY", aCredential},               // niwa: which session a command runs in
	{"ANTHROPIC_API_KEY", aCredential},             // claude
	{"ANTHROPIC_AUTH_TOKEN", aCredential},
	{"CLAUDE_CODE_OAUTH_TOKEN", aCredential},
}

// shortest is the fewest characters of a value, or of a piece of one, that the
// guard takes out. The words niwa's messages are full of and a host or a user
// is often called too, such as "git", "vault", "proxy" and "niwa", are shorter,
// and so is the "/api" many addresses end in. A host with a domain, such as
// "t.corp", isn't. A shorter host still goes where its scheme or its port is
// with it.
const shortest = 6

// ours is what stays although it's six characters or more: the addresses niwa
// has built in and the name each machine has for itself, which say nothing about
// the person, and words of niwa's own messages and switches a value can be.
var ours = []string{
	"github.com", "api.github.com", "app.infisical.com", "app.infisical.com/api", "localhost",
	"github", "infisical",
	"always", "enabled", "disabled",
}

// Guard takes the values of the guarded variables, and the pieces of them, out
// of a text, and puts the variable's name there. It's for a message nobody
// thought of. The rest of this package comes first, because a guard misses a
// value that was cut or written in a way it doesn't know. The zero Guard takes
// out nothing.
type Guard struct {
	forms []form // the longest first
}

type form struct{ text, name string }

// NewGuard is the guard for the variables of environ, given as KEY=VALUE.
func NewGuard(environ []string) Guard {
	values := map[string][]string{}
	for _, kv := range environ {
		if name, value, ok := strings.Cut(kv, "="); ok && !slices.Contains(values[name], value) {
			values[name] = append(values[name], value)
		}
	}
	names := map[string]string{} // by form
	add := func(name string, pieces ...string) {
		for _, p := range pieces {
			for _, f := range formsOf(p) {
				if _, has := names[f]; !has {
					names[f] = name
				}
			}
		}
	}
	for _, v := range guarded {
		for _, value := range values[v.name] {
			switch v.has {
			case anAddress:
				add(v.name, pieces(value)...)
			case addresses:
				for host := range strings.SplitSeq(value, ",") {
					add(v.name, pieces(strings.TrimLeft(strings.TrimSpace(host), "*."))...)
				}
			case aCredential:
				add(v.name, value, strings.TrimSpace(value))
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(values)) {
		n, isKey := strings.CutPrefix(name, "GIT_CONFIG_KEY_")
		for _, key := range values[name] {
			if name == "GIT_CONFIG_PARAMETERS" {
				add(name, key)
				for _, m := range parameter.FindAllStringSubmatch(key, -1) {
					k, v := unquoted(m[1]), unquoted(m[2])
					if m[2] == "" {
						k, v, _ = strings.Cut(k, "=")
					}
					ofKey, ofValue := ofGit(k, v)
					add(name, slices.Concat(ofKey, ofValue)...)
				}
			}
			if !isKey {
				continue
			}
			ofKey, _ := ofGit(key, "")
			add(name, ofKey...)
			for _, value := range values["GIT_CONFIG_VALUE_"+n] {
				_, ofValue := ofGit(key, value)
				add("GIT_CONFIG_VALUE_"+n, ofValue...)
			}
		}
	}
	var g Guard
	for text, name := range names {
		g.forms = append(g.forms, form{text, name})
	}
	slices.SortFunc(g.forms, func(a, b form) int {
		return cmp.Or(len(b.text)-len(a.text), strings.Compare(a.text, b.text))
	})
	return g
}

// Text is s with each form's variable in its place.
func (g Guard) Text(s string) string {
	type span struct {
		end  int
		name string
	}
	taken := make([]bool, len(s))
	spans := map[int]span{}
	for _, f := range g.forms {
		for from := 0; ; {
			i := strings.Index(s[from:], f.text)
			if i < 0 {
				break
			}
			start, end := from+i, from+i+len(f.text)
			from = start + 1
			if slices.Contains(taken[start:end], true) || !stands(s, start, end) || inFolder(s, start) {
				continue
			}
			for at := start; at < end; at++ {
				taken[at] = true
			}
			spans[start] = span{end, f.name}
			from = end
		}
	}
	var b strings.Builder
	last := 0
	for _, start := range slices.Sorted(maps.Keys(spans)) {
		b.WriteString(s[last:start] + spans[start].name)
		last = spans[start].end
	}
	return b.String() + s[last:]
}

// escape is an escaped character at the end of a text, as strconv.Quote, JSON
// and a URL write one. Its last letter is no part of the word that follows.
var escape = regexp.MustCompile(`(?:\\[abfnrtv]|\\x[0-9a-f]{2}|\\u[0-9a-fA-F]{4}|%[0-9a-fA-F]{2})$`)

// stands reports whether s[start:end] isn't part of a longer word.
func stands(s string, start, end int) bool {
	inWord := func(c byte) bool {
		return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
	}
	if end < len(s) && inWord(s[end-1]) && inWord(s[end]) {
		return false
	}
	return start == 0 || !inWord(s[start]) || !inWord(s[start-1]) || escape.MatchString(s[max(0, start-6):start])
}

// pathStart is what stands before a path: a space, a quote, a bracket, or an
// escaped line break.
var pathStart = regexp.MustCompile("[\\s\"'`()<>\\[\\]{},;=|]|\\\\[nrt]")

// inURL is the start of a URL, also one a slash was cleaned out of and one with
// its slashes escaped for JSON.
var inURL = regexp.MustCompile(`:\\?/\\?/|https?:\\?/`)

// inFolder reports whether what stands at start in s is further down a path, and
// so the name of a folder or a file, and not a piece of a URL.
func inFolder(s string, start int) bool {
	before := s[:start]
	if all := pathStart.FindAllStringIndex(before, -1); all != nil {
		before = before[all[len(all)-1][1]:]
	}
	if inURL.MatchString(before) && !strings.Contains(before, "file:") {
		return false
	}
	return strings.Contains(before, "/") || before != "" && s[start] == '/'
}

// formsOf is how a message can write piece: as it is, in lower case, quoted, and
// escaped for a URL and for JSON. It's none for a piece that stays.
func formsOf(piece string) []string {
	if len(piece) < shortest || isOurs(piece) {
		return nil
	}
	if _, err := strconv.ParseFloat(piece, 64); err == nil {
		return nil
	}
	inQuotes := func(s string) string { return s[1 : len(s)-1] }
	forms := []string{
		piece, inQuotes(strconv.Quote(piece)), inQuotes(strconv.QuoteToASCII(piece)),
		url.QueryEscape(piece), url.PathEscape(piece), (&url.URL{Path: piece}).EscapedPath(),
	}
	if data, err := json.Marshal(piece); err == nil {
		forms = append(forms, inQuotes(string(data)), strings.ReplaceAll(inQuotes(string(data)), "/", `\/`))
	}
	for _, f := range forms {
		forms = append(forms, strings.ToLower(f))
	}
	return forms
}

// isOurs reports whether piece is one of ours, or an address of one of them.
func isOurs(piece string) bool {
	piece = strings.ToLower(piece)
	if _, rest, ok := strings.Cut(piece, "://"); ok {
		piece = rest
	}
	piece = strings.TrimSuffix(strings.TrimRight(strings.TrimPrefix(piece, "git@"), "/:"), ":443")
	return slices.Contains(ours, piece)
}

// pieces is an address and each part of it a message can show by itself. It's
// taken apart by hand, since a message also shows an address that doesn't parse.
func pieces(address string) []string {
	trimmed := strings.TrimSpace(address)
	all := []string{address, trimmed, strings.TrimRight(trimmed, "/")}
	scheme, rest, ok := strings.Cut(trimmed, "://")
	if !ok {
		scheme, rest = "", trimmed
	}
	part := func(login, after string) {
		end := strings.IndexAny(after+"/", "/?#")
		at, path := after[:end], after[end:]
		host := at
		if i := strings.LastIndex(at, ":"); i >= 0 && !strings.Contains(at[i:], "]") {
			host = at[:i]
		}
		user, password, _ := strings.Cut(login, ":")
		plain, query, _ := strings.Cut(path, "?")
		all = append(all, at+path, at+plain, at, host, strings.Trim(host, "[]"), login, user, password, query)
		if scheme != "" {
			all = append(all, scheme+"://"+at+path, scheme+"://"+at, scheme+"://"+host)
		}
		if scheme == "file" {
			return // its path is a folder
		}
		for _, p := range []string{path, plain, strings.TrimRight(plain, "/")} {
			// One that is a folder of this machine starts the paths below it.
			if _, err := os.Stat(p); err != nil {
				all = append(all, p)
			}
		}
	}
	// The login ends at the last @ before the first slash, or, when someone
	// wrote a password with a slash in it, at the last one of all.
	for _, within := range []string{rest[:strings.IndexAny(rest+"/", "/?#")], rest} {
		if i := strings.LastIndex(within, "@"); i >= 0 {
			part(rest[:i], rest[i+1:])
		} else {
			part("", rest)
		}
	}
	for _, p := range all {
		if plain, err := url.PathUnescape(p); err == nil && plain != p {
			all = append(all, plain)
		}
	}
	return all
}

// parameter is one setting in GIT_CONFIG_PARAMETERS: 'key'='value', or
// 'key=value' as an older git wrote it.
var parameter = regexp.MustCompile(`'((?:[^']|'\\'')*)'(?:='((?:[^']|'\\'')*)')?`)

func unquoted(s string) string { return strings.ReplaceAll(s, `'\''`, "'") }

// ofGit is the pieces of the addresses and credentials in one setting of git's:
// those its key holds, such as url.<address>.insteadOf, and those its value does.
func ofGit(key, value string) (ofKey, ofValue []string) {
	section, rest, _ := strings.Cut(key, ".")
	last := rest
	if i := strings.LastIndex(rest, "."); i >= 0 {
		last = rest[i+1:]
		switch about := rest[:i]; {
		case isFolder(about):
		case slices.Contains([]string{"url", "http", "credential"}, strings.ToLower(section)), strings.Contains(about, "://"):
			ofKey = pieces(about)
		}
	}
	switch last = strings.ToLower(last); {
	case last == "extraheader":
		// The secret is what follows the header's name and the kind of login.
		return ofKey, []string{value, value[strings.LastIndex(value, " ")+1:]}
	case last == "username", last == "password":
		return ofKey, []string{value}
	case isFolder(value):
	case slices.Contains([]string{"proxy", "url", "pushurl", "insteadof", "pushinsteadof"}, last), strings.Contains(value, "://"):
		ofValue = pieces(value)
	}
	return ofKey, ofValue
}

func isFolder(s string) bool {
	return strings.HasPrefix(s, "/") || strings.HasPrefix(s, "~") || strings.HasPrefix(s, ".") || strings.HasPrefix(s, "file:")
}
