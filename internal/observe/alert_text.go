package observe

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/tsukumogami/niwa/internal/observe/sources"
	"github.com/tsukumogami/niwa/internal/scrub"
)

// An alert's text is built at send time from what the pass read, and dropped
// once the alert is sent: none of it reaches the record, the log or the
// alert store. Everything taken from the session (its label, the pending
// call, the question) is treated as hostile: escape sequences and control
// characters go, secret-shaped values are replaced over the whole text, and
// only then is it cut, so a secret straddling the cut never shows in part.

const (
	// labelMax and detailMax are how many characters of the label and of the
	// detail an alert keeps; cutMark follows cut text and doesn't count.
	labelMax  = 64
	detailMax = 200
	cutMark   = "[cut]"
	redacted  = "[redacted]"

	detailUnreadable = "detail unreadable"
)

var (
	// escapeSeq matches terminal escape sequences (CSI and OSC), removed whole
	// so no parameter bytes are left behind as text.
	escapeSeq = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)?|\x1b[@-_]?`)

	// secretName is a name that marks its value a secret.
	secretName = `[A-Za-z0-9_.\-]*(?i:token|secret|password|passwd|key)[A-Za-z0-9_.\-]*`
	// secretValue is the value that follows: quoted, or up to the next space.
	secretValue = `(?:"[^"]*"|'[^']*'|[^\s"']+)`

	// secretFlag is a --flag value or --flag=value pair whose flag name marks
	// it a secret.
	secretFlag = regexp.MustCompile(`(--?` + secretName + `)(\s+|=)` + secretValue)
	// secretAssign is a NAME=value pair whose name marks it a secret.
	secretAssign = regexp.MustCompile(`(` + secretName + `)=` + secretValue)
	// authHeader is an Authorization header's value: its scheme, when it
	// names a common one, and the credential after it.
	authHeader = regexp.MustCompile(`(?i)(authorization:\s*)(?:(?:bearer|basic|token|digest)\s+)?[^\s"']+`)
	// longRun is any unbroken run of 32 or more characters a key or token is
	// made of.
	longRun = regexp.MustCompile(`[A-Za-z0-9\-_+/=]{32,}`)
)

// cleanText removes escape sequences, control characters and every other
// character that shows as nothing (scrub.Invisible, the table every cleaner
// shares) from s, and keeps at most scrub.MaxMarks combining marks after a
// base. Line breaks and tabs become spaces, so words they separated stay
// apart, and runs of space collapse to one.
func cleanText(s string) string {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "")
	}
	s = escapeSeq.ReplaceAllString(s, "")
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\n', r == '\r', r == '\t', r == '\u2028', r == '\u2029':
			return ' '
		case scrub.Invisible(r):
			return -1
		}
		return r
	}, s)
	return scrub.CapMarks(strings.Join(strings.Fields(s), " "))
}

// redactText replaces secret-shaped values in s with [redacted]: the value
// of a --flag or NAME=value pair whose name holds TOKEN, SECRET, PASSWORD,
// PASSWD or KEY in any case, an Authorization header's value, and any
// unbroken run of 32 or more letters, digits, '-', '_', '+', '/' or '='.
func redactText(s string) string {
	s = secretFlag.ReplaceAllString(s, "${1}${2}"+redacted)
	s = secretAssign.ReplaceAllString(s, "${1}="+redacted)
	s = authHeader.ReplaceAllString(s, "${1}"+redacted)
	return longRun.ReplaceAllString(s, redacted)
}

// cutText keeps the first max characters of s, followed by cutMark when
// anything was cut.
func cutText(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max]) + cutMark
}

// sessionText is session-shaped text made fit for an alert: cleaned,
// redacted over the whole text, then cut to max.
func sessionText(s string, max int) string {
	return cutText(redactText(cleanText(s)), max)
}

// asciiTitle replaces every byte of s outside printable ASCII with '?', so
// the Title header carries nothing a header can't.
func asciiTitle(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= 0x20 && r < 0x7f {
			b.WriteRune(r)
		} else {
			b.WriteByte('?')
		}
	}
	return b.String()
}

// waitWords is how an alert names a wait class.
func waitWords(class Class) string {
	switch class {
	case ClassPermissionPrompt:
		return "permission prompt"
	case ClassQuestionDialog:
		return "question dialog"
	}
	return "person"
}

// alertLabel is the session's label: its launch name, else its working
// directory, cleaned, redacted and cut; "" when it has neither.
func alertLabel(e passEntry) string {
	label := e.name
	if strings.TrimSpace(label) == "" {
		label = e.cwd
	}
	return sessionText(label, labelMax)
}

// personMustAnswer is what an alert adds about a permission prompt niwa
// leaves for as long as a subagent's call is open beside another one. It says
// nothing of what the session wrote, so it goes out withheld too.
const personMustAnswer = "niwa won't act on this one while a subagent's call is open beside another call, however long it waits, so a person has to answer."

// alertText builds an alert's title and body. host is the host's name; the
// detail is read from the transcript only while text is included. With
// withhold, the alert names only the short id, the host, the kind of wait
// and, for a prompt it goes for, personMustAnswer.
func alertText(d alertDue, e passEntry, host string, withhold bool) Alert {
	short := shortID(d.session)
	if host == "" {
		host = "an unnamed host"
	}
	host = cutText(cleanText(host), labelMax)
	who := "Session " + short
	if !withhold {
		if label := alertLabel(e); label != "" {
			who = label + " (" + short + ")"
		}
	}
	where := who + " on " + host
	words := waitWords(d.class)
	var body string
	switch d.kind {
	case AlertCleared:
		body = where + " is no longer waiting on a " + words + "."
	case AlertRepeat:
		body = where + " is still waiting on a " + words + "."
	default:
		body = where + " is waiting on a " + words + "."
	}
	if e.leftToPerson && d.kind != AlertCleared && d.class == ClassPermissionPrompt {
		body += "\n" + personMustAnswer
	}
	if !withhold && d.kind != AlertCleared {
		body += "\n" + alertDetail(d, e)
	}
	title := "niwa: " + where
	switch d.kind {
	case AlertCleared:
		title += " is clear"
	default:
		title += " waits on a " + words
	}
	return Alert{Title: asciiTitle(title), Body: body, Kind: d.kind, Withheld: withhold}
}

// alertDetail is what the session waits on, read from its transcript's
// pending calls: for a permission prompt the call the classifier recorded
// (by id, or the last pending call when no id was read) as its tool and its
// command or input; for a question dialog the question. Anything that can't
// be read is "detail unreadable".
func alertDetail(d alertDue, e passEntry) string {
	if e.transcript == "" {
		return detailUnreadable
	}
	calls, err := e.pending.Read(e.transcript)
	if err != nil || len(calls) == 0 {
		return detailUnreadable
	}
	if d.class == ClassQuestionDialog {
		for i := len(calls) - 1; i >= 0; i-- {
			if q := questionOf(calls[i]); q != "" {
				return sessionText(q, detailMax)
			}
		}
		return detailUnreadable
	}
	call := calls[len(calls)-1]
	if d.callID != "" {
		found := false
		for _, c := range calls {
			if c.ID == d.callID {
				call, found = c, true
			}
		}
		if !found {
			return detailUnreadable
		}
	}
	name := cutText(cleanText(call.Name), labelMax)
	if name == "" {
		return detailUnreadable
	}
	what := commandOf(call)
	if what == "" {
		return name
	}
	return name + ": " + sessionText(what, detailMax)
}

// commandOf is a pending call's command line for Bash, or its input as
// compact JSON for any other tool.
func commandOf(c sources.PendingCall) string {
	if len(c.Input) == 0 {
		return ""
	}
	var in struct {
		Command string `json:"command"`
	}
	if c.Name == "Bash" && json.Unmarshal(c.Input, &in) == nil && in.Command != "" {
		return in.Command
	}
	return string(c.Input)
}

// questionOf is the question a question tool's call puts to a person, or ""
// when the call isn't one or holds none.
func questionOf(c sources.PendingCall) string {
	if !questionTools[c.Name] || len(c.Input) == 0 {
		return ""
	}
	var in struct {
		Questions []struct {
			Question string `json:"question"`
		} `json:"questions"`
		Plan string `json:"plan"`
	}
	if json.Unmarshal(c.Input, &in) != nil {
		return ""
	}
	var qs []string
	for _, q := range in.Questions {
		if q.Question != "" {
			qs = append(qs, q.Question)
		}
	}
	if len(qs) > 0 {
		return strings.Join(qs, " / ")
	}
	if in.Plan != "" {
		return "approve a plan: " + in.Plan
	}
	return ""
}
