// Package shownurl writes a repository URL as a message shows it: without the
// login, the query and the fragment.
//
// niwa's own messages that name a configured, recorded or remote URL take their
// text from here. What git is given, and what a file or a program's JSON output
// records, is the URL as it is.
//
// It is a leaf package, so that any package can import it.
package shownurl

import (
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ConfiguredSource stands for a URL that can't be taken apart where a message
// knows no better name for it.
const ConfiguredSource = "the configured source"

// Source is Or with ConfiguredSource as the name.
func Source(raw string) string { return Or(raw, ConfiguredSource) }

// Or returns raw as a message shows it, or name when raw can't be taken
// apart. name is what the message is about: a remote's or a repository's name.
func Or(raw, name string) string {
	if shown, ok := Show(raw); ok {
		return shown
	}
	return name
}

// Show returns raw as a message shows it. ok is false when raw can't be taken
// apart: the message then names what the URL belongs to, and holds neither the
// text nor a parser's error, which can repeat it.
//
// Over ssh, and in git's short form user@host:path, the user name stays, since
// it names an account there, and a password goes. Everywhere else all that
// stands before the @ goes. The login is what git and curl take for it: it ends
// at the last @ before the first /, ? or # after the scheme. Nothing in it is
// decoded to find that end.
//
// A URL with no login, query or fragment comes back byte for byte, and so do a
// path, a file URL and an org/repo[:subpath][@ref] slug. A text that is none of
// these and holds an @ that could end a login can't be taken apart.
func Show(raw string) (shown string, ok bool) {
	scheme, rest, found := strings.Cut(raw, "://")
	if !found || !isScheme(scheme) {
		return showShort(raw)
	}
	if !printable(raw) {
		return "", false
	}
	name := schemeName(scheme)
	end := len(rest)
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		end = i
	}
	authority, path := rest[:end], rest[end:]
	login := ""
	if at := strings.LastIndex(authority, "@"); at >= 0 {
		login, authority = authority[:at], authority[at+1:]
		if user := accountName(login); isSSH(name) && user != "" {
			login = user + "@"
		} else {
			login = ""
		}
	}
	if name == "file" {
		// A ? or a # is part of a file's name, after the slash that starts it.
		if path != "" && (path[0] != '/' && strings.Contains(path, "@") || strings.Contains(path, "://") && holdsLogin(path)) {
			return "", false
		}
		return scheme + "://" + login + authority + path, true
	}
	if !isHost(authority) || holdsLogin(path) {
		return "", false
	}
	return scheme + "://" + login + authority + cutQuery(path), true
}

// holdsLogin reports whether a URL's path has an @ after a colon, as it has when
// another URL or a login@host stands in it.
func holdsLogin(path string) bool {
	_, rest, _ := strings.Cut(path, ":")
	return strings.Contains(rest, "@")
}

// showShort is Show for a text without a scheme: git's short form, a slug, a
// path, or a URL whose scheme was left out or can't be read.
//
// An @ in such a text can end a login. It's taken for a part of a path, of a
// slug's ref or of git's short form only where the whole text has that form.
func showShort(raw string) (string, bool) {
	if isPath(raw) {
		return raw, true
	}
	head, _, _ := strings.Cut(raw, "/")
	if helper, _, found := strings.Cut(head, "::"); found && isScheme(strings.Trim(helper, " \t\"'")) {
		// What follows a helper's name is the helper's to read.
		return "", false
	}
	for _, scheme := range []string{"http:", "https:", "ftp:", "ftps:"} {
		if len(raw) >= len(scheme) && strings.EqualFold(raw[:len(scheme)], scheme) {
			return "", false
		}
	}
	if !strings.Contains(raw, "@") {
		return cutSlugQuery(raw), true
	}
	if !printable(raw) {
		return "", false
	}
	if !strings.Contains(head, "@") {
		return showRef(raw)
	}
	first, colon := strings.Index(head, "@"), strings.Index(head, ":")
	last := strings.LastIndex(head, "@")
	switch {
	case colon < 0 && last < len(head)-1 && len(head) < len(raw):
		// login@host/path, with the scheme left out.
		return showRef(raw[last+1:])
	case colon < 0:
		return "", false
	case first < colon && last == first && first > 0 && first+1 < colon:
		// user@host:path, as git reads it.
		path, ok := showRepoPath(raw[colon+1:])
		if !ok {
			return "", false
		}
		return raw[:colon+1] + path, true
	case first < colon && first > 0 && first+1 == colon && !strings.ContainsAny(raw[colon+1:], "@:"):
		// user@:path, with no host. Another @ or colon could be a login's.
		return raw[:colon+1] + cutQuery(raw[colon+1:]), true
	case first < colon:
		// An account's name or a path's first segment with an @ in it can't be
		// told from a login, and neither can a form with a part left out.
		return "", false
	}
	// A colon stands before the @, so there's a password.
	user := accountName(head[:last])
	host, _, short := strings.Cut(head[last+1:], ":")
	if host == "" || user == "" {
		return "", false
	}
	if short {
		path, ok := showRepoPath(raw[last+1+len(host)+1:])
		if !ok {
			return "", false
		}
		return user + "@" + host + ":" + path, true
	}
	if len(head) == len(raw) {
		return "", false
	}
	return showRef(raw[last+1:])
}

// cutSlugQuery is s, a text with no @, without its query and fragment. A # in a
// slug's subpath is part of a folder's name.
func cutSlugQuery(s string) string {
	s, _, _ = strings.Cut(s, "?")
	names, subpath, found := strings.Cut(s, ":")
	if found && strings.Contains(names, "/") && !strings.HasPrefix(subpath, "//") && !strings.Contains(names, "#") {
		return s
	}
	return cutQuery(s)
}

// showRef is s, a slug or a host and path, without its query. ok is false when
// s holds an @ that isn't a slug's.
func showRef(s string) (string, bool) {
	if !strings.Contains(s, "@") {
		return cutQuery(s), true
	}
	if !isSlug(s) {
		return "", false
	}
	// A # can be part of a ref; a ? can't.
	before, _, _ := strings.Cut(s, "?")
	return before, true
}

// showRepoPath is the path of git's short form without its query. ok is false
// when it holds an @ that isn't a path's or a slug's.
func showRepoPath(path string) (string, bool) {
	if strings.Contains(path, "@") && !isPath(path) && !isSlug(path) {
		return "", false
	}
	return cutQuery(path), true
}

// isPath reports whether s can only be a path. Two slashes at the start can be a
// URL's whose scheme was left out.
func isPath(s string) bool {
	if s == "" {
		return true
	}
	if strings.HasPrefix(s, "//") {
		return false
	}
	if !strings.Contains(s, "@") {
		return s[0] == '/' || s[0] == '.' || s[0] == '~'
	}
	for _, start := range []string{"/", "./", "../", "~/"} {
		if strings.HasPrefix(s, start) {
			return !strings.Contains(s, "://")
		}
	}
	return false
}

// isSlug reports whether s, which holds an @, has the form
// [host/]org/repo[:subpath]@ref.
func isSlug(s string) bool {
	before, ref, _ := strings.Cut(s, "@")
	names, subpath, _ := strings.Cut(before, ":")
	if strings.Contains(ref, "@") || strings.ContainsAny(subpath, ":?") || strings.HasPrefix(subpath, "/") {
		return false
	}
	parts := strings.Split(names, "/")
	for _, part := range parts {
		if part == "" || strings.ContainsFunc(part, notInName) {
			return false
		}
	}
	return len(parts) > 1
}

// notInName reports whether c can't be part of a host's, an account's or a
// repository's name.
func notInName(c rune) bool {
	return !unicode.IsLetter(c) && !unicode.IsDigit(c) && !strings.ContainsRune("._~+-", c)
}

// Marketplace returns a marketplace's source as a message shows it: an org/repo,
// or repo:<name>/<path> for a file in a repository of the workspace.
func Marketplace(source string) string {
	if ref, found := strings.CutPrefix(source, "repo:"); found {
		const form = "<name>/<path>"
		shown := Or(ref, form)
		if holdsLogin(shown) {
			// A path has no ref, so this @ can be a login's.
			shown = form
		}
		return "repo:" + shown
	}
	return Or(source, ConfiguredSource)
}

// Repo returns a repository's owner and name as a message shows them: a source
// read from a URL keeps the query with the name.
func Repo(owner, name string) string {
	return Or(owner+"/"+name, "the configured repository")
}

// Host returns the host of a source as a message shows it: a source read from a
// URL keeps the login with the host.
func Host(host string) string {
	if strings.Contains(host, "://") {
		return Source(host)
	}
	return host[strings.LastIndex(host, "@")+1:]
}

// accountName is the user name of a login over ssh, or "" when it can't be told
// from the password: git decodes the login before ssh gets it, so an escaped
// colon or @ separates there too.
func accountName(login string) string {
	user, _, _ := strings.Cut(login, ":")
	decoded, err := url.PathUnescape(user)
	if err != nil || strings.ContainsAny(decoded, ":@/") || !printable(decoded) {
		return ""
	}
	return user
}

// isSSH reports whether git speaks ssh for the scheme.
func isSSH(name string) bool {
	return name == "ssh" || name == "git+ssh" || name == "ssh+git"
}

// schemeName is the scheme without the name of a helper before it, as in
// https::https://host.
func schemeName(scheme string) string {
	return strings.ToLower(scheme[strings.LastIndex(scheme, ":")+1:])
}

// isScheme reports whether s is a scheme's name, with helpers' names before it
// or not.
func isScheme(s string) bool {
	for _, name := range strings.Split(s, "::") {
		if name == "" {
			return false
		}
		for i, c := range name {
			letter := 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z'
			if !letter && (i == 0 || !strings.ContainsRune("0123456789+-.", c)) {
				return false
			}
		}
	}
	return true
}

// isHost reports whether s is a host, or an address in brackets, with a port or
// not. A port that isn't a number means the text was cut in the wrong place: a
// login that holds a slash reads as a host and a port.
func isHost(s string) bool {
	host, port, _ := strings.Cut(s, ":")
	if strings.HasPrefix(s, "[") {
		end := strings.Index(s, "]")
		if end < 0 {
			return false
		}
		host, port = s[:end], s[end+1:]
		if port != "" && port[0] != ':' {
			return false
		}
		port = strings.TrimPrefix(port, ":")
	}
	return host != "" && !strings.ContainsAny(host, " \\") && strings.Trim(port, "0123456789") == ""
}

// cutQuery returns path without its query and fragment.
func cutQuery(path string) string {
	if i := strings.IndexAny(path, "?#"); i >= 0 {
		return path[:i]
	}
	return path
}

// printable reports whether s is text with no control character.
func printable(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsFunc(s, unicode.IsControl)
}
