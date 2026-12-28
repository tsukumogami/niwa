package gate

import (
	"encoding/json"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/scrub"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// Verdict log bounds.
const (
	// MaxLogLine bounds one log line, newline included. A single
	// O_APPEND write of less than this lands whole even when hooks run in
	// parallel.
	MaxLogLine = 4 << 10
	// LogRotateSize is the size at which the log is renamed to
	// <path>.1 before the next append.
	LogRotateSize = 4 << 20
	// maxLogField bounds each free-form field: the session id, instance
	// and tool name come from the payload or the host, not from niwa.
	maxLogField = 128
)

// The calls a log line records.
const (
	LogCallHook    = "hook"
	LogCallExplain = "explain"
)

// LogEntry is one verdict log line. It carries no command text and no
// argument: Reason (a Verdict's LogReason) and Rule come from niwa's own
// vocabularies and the workspace's [gate] entry names, never from the
// command, and the rest names the session, the instance's base name and the tool.
type LogEntry struct {
	Time       time.Time
	Call       string
	Session    string
	Instance   string
	Tool       string
	Verdict    string
	Rule       string
	Reason     string
	Operations []shellops.Kind
	Failure    string
	// Cause is a failure's cause (see FailureDocCause): niwa's own error
	// text about the config, or a timeout's wait, never the command.
	Cause string
}

type logLine struct {
	Time       string   `json:"time"`
	Call       string   `json:"call"`
	Session    string   `json:"session,omitempty"`
	Instance   string   `json:"instance,omitempty"`
	Tool       string   `json:"tool,omitempty"`
	Verdict    string   `json:"verdict"`
	Rule       string   `json:"rule,omitempty"`
	Reason     string   `json:"reason,omitempty"`
	Operations []string `json:"operations,omitempty"`
	Failure    string   `json:"failure,omitempty"`
	Cause      string   `json:"cause,omitempty"`
}

// ShouldLog reports whether a call is logged: every explain call, and a
// hook call whose verdict is ask or deny.
func ShouldLog(call, verdict string) bool {
	return call == LogCallExplain || verdict == VerdictAsk || verdict == VerdictDeny
}

// AppendLog appends one JSON line for e to the log at path: under
// MaxLogLine bytes, in a single O_APPEND write, to a file created with mode
// 0600. When the log has reached LogRotateSize it is first renamed to
// <path>.1, under <path>.lock, and only by the caller that takes the lock
// and still sees it that large. Every error is ignored: the log never
// changes a verdict, and a failure to write it leaves the file as it was.
func AppendLog(path string, e LogEntry) {
	defer func() { _ = recover() }()
	line := encodeLogLine(e)
	if line == nil {
		return
	}
	rotateLog(path)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	_, _ = f.Write(line)
	_ = f.Close()
}

// encodeLogLine renders e as one newline-terminated line under MaxLogLine.
// A line too long drops its operations, then blanks its rule and reason;
// one still too long, or one that can't be encoded, gives nil and is not
// logged.
func encodeLogLine(e LogEntry) []byte {
	t := e.Time
	if t.IsZero() {
		t = time.Now()
	}
	l := logLine{
		Time:     t.UTC().Format(time.RFC3339Nano),
		Call:     logField(e.Call),
		Session:  logField(e.Session),
		Instance: logField(e.Instance),
		Tool:     logField(e.Tool),
		Verdict:  logField(e.Verdict),
		Rule:     cleanText(capReason(e.Rule)),
		Reason:   cleanText(capReason(e.Reason)),
		Failure:  logField(e.Failure),
		Cause:    CleanCause(e.Cause),
	}
	for _, k := range e.Operations {
		l.Operations = append(l.Operations, kindName(k))
	}
	for attempt := 0; attempt < 3; attempt++ {
		b, err := json.Marshal(l)
		if err != nil {
			return nil
		}
		if len(b)+1 < MaxLogLine {
			return append(b, '\n')
		}
		switch attempt {
		case 0:
			l.Operations = nil
		case 1:
			l.Rule, l.Reason, l.Cause = "", "", ""
		}
	}
	return nil
}

// logField keeps a free-form field printable and short.
func logField(s string) string {
	s = cleanText(s)
	if len(s) > maxLogField {
		s = capTo(s, maxLogField)
	}
	return s
}

// cleanText shows each rune that doesn't print or shows as nothing as '?',
// so a line can't carry a terminal escape or a line break, or hide a
// character in a logged field. What shows as nothing is the table every
// cleaner shares (scrub.Invisible), Hangul fillers and variation selectors
// among them, which unicode.IsPrint passes. It keeps at most scrub.MaxMarks
// combining marks after a base.
func cleanText(s string) string {
	return scrub.CapMarks(strings.Map(func(r rune) rune {
		if scrub.Invisible(r) || !unicode.IsPrint(r) && !unicode.Is(unicode.Prepended_Concatenation_Mark, r) {
			return '?'
		}
		return r
	}, s))
}

func capTo(s string, n int) string {
	for n > 0 && n < len(s) && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n]
}

// rotateLog renames the log to <path>.1 once it has reached LogRotateSize.
// The size is checked again under the lock, so two callers that both saw a
// full log rotate it once.
func rotateLog(path string) {
	info, err := os.Stat(path)
	if err != nil || info.Size() < LogRotateSize {
		return
	}
	release, err := filelock.TryFileLock(path+".lock", "niwa gate")
	if err != nil {
		return
	}
	defer release()
	info, err = os.Stat(path)
	if err != nil || info.Size() < LogRotateSize {
		return
	}
	_ = os.Rename(path, path+".1")
}
