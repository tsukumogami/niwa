package workspace

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/clidoc"
)

// unreachableCloneMarkers is the text, lowercased, that makes a failed clone
// unreachable: the repository isn't there, or the host refused access to it.
// A missing local path or file:// repository is found by
// missingLocalRepoPattern too.
var unreachableCloneMarkers = []string{
	"does not exist",
	"repository not found",
	"returned error: 401",
	"returned error: 403",
	"returned error: 404",
	"authentication failed",
	"could not read username",
	"could not read password",
	"terminal prompts disabled",
	"permission denied (publickey)",
}

// repositoryNotFoundPattern matches git's "repository '<url>' not found" line.
var repositoryNotFoundPattern = regexp.MustCompile(`repository '[^']*' not found`)

// missingLocalRepoPattern matches the line git's upload-pack prints for a
// path it can't open as a repository, as a file:// URL reaches it. The path
// is the first group. Git prints the same line whether nothing is at the path
// or something that isn't a repository is, so the text alone can't tell a
// missing repository (unreachable) from a wrong path (other); the classifier
// looks at the path itself.
var missingLocalRepoPattern = regexp.MustCompile(`'([^']+)' does not appear to be a git repository`)

// networkCloneMarkers is the text, lowercased, that makes a failed clone a
// network failure: the host couldn't be reached at all.
var networkCloneMarkers = []string{
	"could not resolve host",
	"could not resolve hostname",
	"connection refused",
	"failed to connect",
	"couldn't connect to server",
	"network is unreachable",
	"connection timed out",
}

// userInfoPattern matches a URL's scheme and the user information after it,
// so the user information can be cut while the scheme stays.
var userInfoPattern = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)[^/?#\s]*@`)

// maxCloneDetail is the longest detail a failed clone carries, in bytes.
const maxCloneDetail = 300

// classifyCloneFailure says why a clone failed, as a clone reason word, and
// gives one line of display text about it. It reads the text the clone's
// error carries, which holds git's kept fatal:, error: and warning: lines,
// and matches it case-insensitively: unreachable first, then network, and
// other for anything else, including a path that isn't a repository.
//
// One case reads the disk: git's "'<path>' does not appear to be a git
// repository" is unreachable when the absolute path it names doesn't exist,
// since that is how a file:// URL with nothing there fails, and other when
// it does.
//
// detail is git's last kept line with the user information cut from every
// URL in it, escape sequences, control bytes and format characters removed,
// and cut to 300 bytes. It is "" when nothing is left or clidoc.Clean
// rejects what is. In a run marked by childoutput.Apart it is the last line of
// the error's own message, which holds none of git's words, treated the same
// way. For a repository's folder that held something already, it is niwa's own
// message naming the folder, cleaned the same way.
func classifyCloneFailure(err error) (reason, detail string) {
	if err == nil {
		return clidoc.CloneReasonOther, ""
	}
	text := childoutput.Text(err)
	var occupied *occupiedTargetError
	if errors.As(err, &occupied) {
		// niwa's own message: the path in it could hold any marker's text.
		return clidoc.CloneReasonOther, cloneDetailOf(occupied.Error())
	}
	return cloneReasonOf(text), cloneDetailOf(err.Error())
}

// cloneReasonOf is classifyCloneFailure's reason for an error's text.
func cloneReasonOf(text string) string {
	lower := strings.ToLower(text)
	for _, m := range unreachableCloneMarkers {
		if strings.Contains(lower, m) {
			return clidoc.CloneReasonUnreachable
		}
	}
	if repositoryNotFoundPattern.MatchString(lower) {
		return clidoc.CloneReasonUnreachable
	}
	if m := missingLocalRepoPattern.FindStringSubmatch(text); m != nil && filepath.IsAbs(m[1]) {
		if _, statErr := os.Lstat(m[1]); errors.Is(statErr, fs.ErrNotExist) {
			return clidoc.CloneReasonUnreachable
		}
	}
	for _, m := range networkCloneMarkers {
		if strings.Contains(lower, m) {
			return clidoc.CloneReasonNetwork
		}
	}
	return clidoc.CloneReasonOther
}

// cloneDetailOf is classifyCloneFailure's detail for an error's text.
func cloneDetailOf(text string) string {
	line := ""
	for _, l := range strings.Split(text, "\n") {
		if strings.TrimSpace(l) != "" {
			line = l
		}
	}
	line = stripEscapes(line)
	line = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, line)
	line = scrubUserInfo(line)
	line = strings.TrimSpace(truncateRunes(line, maxCloneDetail))
	cleaned, ok := clidoc.Clean(line)
	if !ok {
		return ""
	}
	return cleaned
}

// scrubUserInfo cuts the user information from every URL in s, leaving the
// scheme: https://user:password@host/ becomes https://host/.
func scrubUserInfo(s string) string {
	return userInfoPattern.ReplaceAllString(s, "$1")
}

// truncateRunes cuts s to at most n bytes without splitting a rune. Bytes
// that aren't valid UTF-8 count one each.
func truncateRunes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := 0
	for cut < len(s) {
		_, size := utf8.DecodeRuneInString(s[cut:])
		if cut+size > n {
			break
		}
		cut += size
	}
	return s[:cut]
}
