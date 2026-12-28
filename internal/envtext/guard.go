package envtext

import (
	"cmp"
	"encoding/json"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/tsukumogami/niwa/internal/filelock"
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

type variable struct {
	name string
	has  holds
}

// guarded is the known variables that niwa, or a program it runs, reads as an
// address or a credential. Where two hold the same text, a message names the
// first. The numbered variables of git's configuration are read beside these.
var guarded = []variable{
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
// guard takes out. Many words that niwa's messages are full of, and that a host
// or a user can be called too, are shorter, such as "git", "vault", "proxy" and
// "niwa", and so is the "/api" many addresses end in. The longer ones are in
// words. A host with a domain, such as "t.corp", isn't shorter. A host that is
// still goes where its scheme or its port is with it.
const shortest = 6

// ours is the addresses that stay: those niwa has built in and the name each
// machine has for itself. They say nothing about the person.
var ours = []string{"github.com", "api.github.com", "app.infisical.com", "app.infisical.com/api", "localhost"}

// words is the words of niwa's own messages and switches that a value, or a
// piece of one, can be. One stays where it stands by itself, so a value that is
// one stays too.
var words = []string{
	"github", "infisical", "claude", "secret", "secrets", "server", "internal",
	"always", "enabled", "disabled",
}

// Guard takes the values of the guarded variables, and the pieces of them, out
// of a text, and puts the variable's name there. It's for a message nobody
// thought of. The rest of this package comes first, because a guard misses a
// value that was cut or written in a way it doesn't know. The zero Guard takes
// out nothing.
//
// It leaves a folder's name alone, since a message has to name the folder that
// is there. What it can't tell:
//   - A value anywhere after a slash in the same unbroken text, outside a URL,
//     is taken for a folder and stays, as in "a/b@token" and "/work:token".
//   - A folder with a space in its name that no one gave NewGuard is taken for
//     two texts, so a part of its name that is also a piece of a value goes.
//   - A value in upper case that wasn't, one joined to a word with "_", and a
//     host in its xn-- form stay.
//   - Any other text that equals a piece of a value goes, such as the owner of a
//     repository who has the name of a proxy's user.
type Guard struct {
	forms   []form   // the longest first
	folders []string // those with a character a path could start after
}

type form struct{ text, name string }

// NewGuard is the guard for the variables of environ, given as KEY=VALUE, in a
// call that works in folders. It knows those folders, and the ones that the
// variables of environ it isn't for hold. It takes folders at its caller's word:
// a path somebody gave that isn't there can be a command with a secret in it,
// and is no folder.
func NewGuard(environ []string, folders ...string) Guard {
	values := map[string][]string{}
	for _, kv := range environ {
		if name, value, ok := strings.Cut(kv, "="); ok && !slices.Contains(values[name], value) {
			values[name] = append(values[name], value)
		}
	}
	g := Guard{folders: foldersOf(values, folders)}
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
	for text, name := range names {
		g.forms = append(g.forms, form{text, name})
	}
	slices.SortFunc(g.forms, func(a, b form) int {
		return cmp.Or(len(b.text)-len(a.text), strings.Compare(a.text, b.text))
	})
	return g
}

// foldersOf is each way a message can write the folders given, those the
// variables of values hold, and the folders above them, where the name has a
// character that inFolder would take for the start of a path. A variable's folder
// counts if it's there and the guard isn't for that variable.
func foldersOf(values map[string][]string, given []string) []string {
	var all []string
	for _, folder := range given {
		all = append(all, spellings(folder)...)
	}
	for name, held := range values {
		if strings.HasPrefix(name, "GIT_CONFIG_") {
			continue
		}
		if slices.ContainsFunc(guarded, func(v variable) bool { return v.name == name }) {
			continue
		}
		for _, value := range held {
			for _, folder := range append(filepath.SplitList(value), value) {
				if !filepath.IsAbs(folder) {
					continue
				}
				// A command with a value in its arguments isn't there.
				if _, err := os.Stat(folder); err == nil {
					all = append(all, spellings(folder)...)
				}
			}
		}
	}
	written := map[string]bool{}
	for _, folder := range all {
		for pathStart.MatchString(folder) {
			for _, w := range writtenAs(folder) {
				written[w] = true
			}
			above := filepath.Dir(folder)
			if above == folder {
				break
			}
			folder = above
		}
	}
	return slices.Collect(maps.Keys(written))
}

// spellings is the names a message can have for folder: as it's given, absolute,
// with its links resolved, and with the letter case the file system has for it.
func spellings(folder string) []string {
	if folder == "" {
		return nil
	}
	all := []string{folder, filelock.CanonicalPath(folder)}
	if full, err := filepath.Abs(folder); err == nil {
		all = append(all, full)
		if resolved, err := filepath.EvalSymlinks(full); err == nil {
			all = append(all, resolved)
		}
	}
	return all
}

// Text is s with each form's variable in its place.
func (g Guard) Text(s string) string {
	type span struct {
		end  int
		name string
	}
	inName := make([]bool, len(s)) // what is part of a known folder
	for _, folder := range g.folders {
		for from := 0; ; {
			i := strings.Index(s[from:], folder)
			if i < 0 {
				break
			}
			start, end := from+i, from+i+len(folder)
			from = start + 1
			if stands(s, start, end) {
				for at := start; at < end; at++ {
					inName[at] = true
				}
			}
		}
	}
	taken := slices.Clone(inName)
	spans := map[int]span{}
	for _, f := range g.forms {
		for from := 0; ; {
			i := strings.Index(s[from:], f.text)
			if i < 0 {
				break
			}
			start, end := from+i, from+i+len(f.text)
			from = start + 1
			if slices.Contains(taken[start:end], true) || !stands(s, start, end) || inFolder(s, start, inName) {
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
// and a URL write one, or a terminal's code for a colour, as it is or escaped.
// Its last letter is no part of the word that follows.
var escape = regexp.MustCompile(`(?:\\[abfnrtv]|\\x[0-9a-f]{2}|\\u[0-9a-fA-F]{4}|%[0-9a-fA-F]{2}|(?:\x1b|\\x1b|\\u001b)\[[0-9;:]*[a-zA-Z])$`)

// longestEscape is more characters than a code for a colour has.
const longestEscape = 48

// stands reports whether s[start:end] isn't part of a longer word.
func stands(s string, start, end int) bool {
	inWord := func(c byte) bool {
		return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
	}
	if end < len(s) && inWord(s[end-1]) && inWord(s[end]) {
		return false
	}
	return start == 0 || !inWord(s[start]) || !inWord(s[start-1]) || escape.MatchString(s[max(0, start-longestEscape):start])
}

// pathStart is what stands before a path: a space, a quote, a bracket, or an
// escaped line break.
var pathStart = regexp.MustCompile("[\\s\"'`()<>\\[\\]{},;=|]|\\\\[nrt]")

// inURL is the start of a URL, also one a slash was cleaned out of and one with
// its slashes escaped for JSON.
var inURL = regexp.MustCompile(`:\\?/\\?/|https?:\\?/`)

// inFolder reports whether what stands at start in s is further down a path, and
// so the name of a folder or a file, and not a piece of a URL. A character that
// inName has in a known folder's name starts no path.
func inFolder(s string, start int, inName []bool) bool {
	before := s[:start]
	for _, at := range slices.Backward(pathStart.FindAllStringIndex(before, -1)) {
		if !inName[at[0]] {
			before = before[at[1]:]
			break
		}
	}
	if inURL.MatchString(before) && !strings.Contains(before, "file:") {
		return false
	}
	return strings.Contains(before, "/") || before != "" && s[start] == '/'
}

// formsOf is how a message can write piece. It's none for a piece that stays.
func formsOf(piece string) []string {
	if len(piece) < shortest || isOurs(piece) {
		return nil
	}
	if _, err := strconv.ParseFloat(piece, 64); err == nil {
		return nil
	}
	return writtenAs(piece)
}

// writtenAs is text as it is, in lower case, quoted, and escaped for a URL and
// for JSON.
func writtenAs(text string) []string {
	inQuotes := func(s string) string { return s[1 : len(s)-1] }
	forms := []string{
		text, inQuotes(strconv.Quote(text)), inQuotes(strconv.QuoteToASCII(text)),
		url.QueryEscape(text), url.PathEscape(text), (&url.URL{Path: text}).EscapedPath(),
	}
	if data, err := json.Marshal(text); err == nil {
		forms = append(forms, inQuotes(string(data)), strings.ReplaceAll(inQuotes(string(data)), "/", `\/`))
	}
	for _, f := range forms {
		forms = append(forms, strings.ToLower(f))
	}
	return forms
}

// isOurs reports whether piece is one of words, or one of ours in any of the
// ways to write its address.
func isOurs(piece string) bool {
	piece = strings.ToLower(piece)
	if slices.Contains(words, piece) {
		return true
	}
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
		query, _, _ = strings.Cut(query, "#")
		for _, one := range strings.FieldsFunc(query, func(r rune) bool { return r == '&' || r == ';' }) {
			_, value, _ := strings.Cut(one, "=")
			all = append(all, value, strings.ReplaceAll(value, "+", " "))
		}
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
	// Without its last slash, so that what a message has after it stays a path.
	for i, p := range all {
		all[i] = strings.TrimRight(p, "/")
	}
	// A scheme by itself, as git's settings can have it, is no address.
	return slices.DeleteFunc(all, func(p string) bool { return p == scheme+":" })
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
		// The secret is what follows the header's name, or the kind of login too.
		held := strings.TrimSpace(value[strings.Index(value, ":")+1:])
		return ofKey, []string{value, held, held[strings.LastIndex(held, " ")+1:]}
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
