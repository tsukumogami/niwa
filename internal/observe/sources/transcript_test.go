package sources

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	userLine      = `{"type":"user","message":{"role":"user","content":"do it"}}`
	cleanLine     = `{"type":"assistant","message":{"role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"done"}]}}`
	toolUseLine   = `{"type":"assistant","message":{"role":"assistant","stop_reason":"tool_use"}}`
	apiErrorLine  = `{"type":"assistant","isApiErrorMessage":true,"message":{"role":"assistant","stop_reason":"end_turn"}}`
	sidechainLine = `{"type":"assistant","isSidechain":true,"message":{"stop_reason":"tool_use"}}`
	summaryLine   = `{"type":"summary","summary":"a summary"}`
	systemLine    = `{"type":"system","subtype":"stop_hook_summary"}`
)

// errorLine is the line the runner writes in a reply's place when a request
// fails, in the shape its transcripts carry: a synthetic assistant line with
// the error flag and the error's kind.
func errorLine(kind string) string {
	return `{"type":"assistant","isApiErrorMessage":true,"error":"` + kind + `","message":{"role":"assistant","model":"<synthetic>","stop_reason":"stop_sequence","content":[{"type":"text","text":"an error"}]}}`
}

func writeTranscript(t *testing.T, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestReadTurnEnd(t *testing.T) {
	for name, tc := range map[string]struct {
		lines []string
		want  TurnEnd
	}{
		"clean end":                          {[]string{userLine, cleanLine}, TurnEndClean},
		"clean end, bookkeeping after":       {[]string{userLine, cleanLine, summaryLine, systemLine}, TurnEndClean},
		"clean end, a subagent's line after": {[]string{userLine, cleanLine, sidechainLine}, TurnEndClean},
		"ended on a tool call":               {[]string{userLine, toolUseLine}, TurnEndNotClean},
		"ended on the person's line":         {[]string{cleanLine, userLine}, TurnEndNotClean},
		"an API error of no kind":            {[]string{userLine, apiErrorLine}, TurnEndUnknownError},
		"a usage limit":                      {[]string{userLine, errorLine("rate_limit")}, TurnEndRateLimit},
		"a server error":                     {[]string{userLine, errorLine("server_error")}, TurnEndRequestError},
		"an invalid request":                 {[]string{userLine, errorLine("invalid_request")}, TurnEndRequestError},
		"a failed authentication":            {[]string{userLine, errorLine("authentication_failed")}, TurnEndRequestError},
		"an error of a new kind":             {[]string{userLine, errorLine("overloaded")}, TurnEndUnknownError},
		"an error line, then a clean turn":   {[]string{errorLine("rate_limit"), userLine, cleanLine}, TurnEndClean},
		"a clean turn, then an error line":   {[]string{userLine, cleanLine, userLine, errorLine("rate_limit")}, TurnEndRateLimit},
		"an error field with no error flag":  {[]string{userLine, `{"type":"assistant","error":"rate_limit","message":{"stop_reason":"end_turn"}}`}, TurnEndClean},
		"a subagent's error line after":      {[]string{userLine, cleanLine, `{"type":"assistant","isSidechain":true,"isApiErrorMessage":true,"error":"rate_limit","message":{}}`}, TurnEndClean},
		"no turn line":                       {[]string{summaryLine, systemLine}, TurnEndNotClean},
		"a line that doesn't decode last":    {[]string{userLine, cleanLine, `{"type":"assistant",`}, TurnEndClean},
		"empty":                              {[]string{""}, TurnEndNotClean},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := ReadTurnEnd(writeTranscript(t, tc.lines...))
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("ReadTurnEnd = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestReadTurnReadsTheErrorLine reads the error's kind and a usage limit's
// type and reset time from either place the runner writes them, and drops
// only what it can't read: a value of an unknown form is left out, never the
// line.
func TestReadTurnReadsTheErrorLine(t *testing.T) {
	limit := func(rest string) string {
		return `{"type":"assistant","isApiErrorMessage":true,"error":"rate_limit",` + rest + `"message":{"role":"assistant"}}`
	}
	resets := time.Date(2026, 9, 21, 14, 13, 20, 0, time.UTC)
	for name, tc := range map[string]struct {
		line string
		end  TurnEnd
		want TurnError
	}{
		"both places":                    {limit(`"apiErrorParams":{"rate_limit_info":{"resetsAt":1790000000,"rateLimitType":"seven_day"}},"quotaLimits":{"resetsAt":1790000000,"rateLimitType":"seven_day"},`), TurnEndRateLimit, TurnError{Kind: "rate_limit", LimitType: "seven_day", LimitResets: resets}},
		"apiErrorParams alone":           {limit(`"apiErrorParams":{"rate_limit_info":{"resetsAt":1790000000,"rateLimitType":"seven_day"}},`), TurnEndRateLimit, TurnError{Kind: "rate_limit", LimitType: "seven_day", LimitResets: resets}},
		"quotaLimits alone":              {limit(`"quotaLimits":{"resetsAt":1790000000,"rateLimitType":"five_hour"},`), TurnEndRateLimit, TurnError{Kind: "rate_limit", LimitType: "five_hour", LimitResets: resets}},
		"both, the quota later":          {limit(`"apiErrorParams":{"rate_limit_info":{"resetsAt":1789000000,"rateLimitType":"five_hour"}},"quotaLimits":{"resetsAt":1790000000,"rateLimitType":"seven_day"},`), TurnEndRateLimit, TurnError{Kind: "rate_limit", LimitType: "seven_day", LimitResets: resets}},
		"both, the error's later":        {limit(`"apiErrorParams":{"rate_limit_info":{"resetsAt":1790000000,"rateLimitType":"seven_day"}},"quotaLimits":{"resetsAt":1789000000,"rateLimitType":"five_hour"},`), TurnEndRateLimit, TurnError{Kind: "rate_limit", LimitType: "seven_day", LimitResets: resets}},
		"type in one, time in the other": {limit(`"apiErrorParams":{"rate_limit_info":{"rateLimitType":"seven_day"}},"quotaLimits":{"resetsAt":1790000000},`), TurnEndRateLimit, TurnError{Kind: "rate_limit", LimitType: "seven_day", LimitResets: resets}},
		"a timestamp":                    {limit(`"timestamp":"2026-09-20T10:00:00.250+02:00",`), TurnEndRateLimit, TurnError{Kind: "rate_limit", At: time.Date(2026, 9, 20, 8, 0, 0, 250e6, time.UTC)}},
		"a timestamp of another form":    {limit(`"timestamp":1790000000,`), TurnEndRateLimit, TurnError{Kind: "rate_limit"}},
		"neither":                        {limit(``), TurnEndRateLimit, TurnError{Kind: "rate_limit"}},
		"nulls":                          {limit(`"apiErrorParams":null,"quotaLimits":null,`), TurnEndRateLimit, TurnError{Kind: "rate_limit"}},
		"other shapes":                   {limit(`"apiErrorParams":"x","quotaLimits":[1],`), TurnEndRateLimit, TurnError{Kind: "rate_limit"}},
		"a reset time in text":           {limit(`"quotaLimits":{"resetsAt":"soon","rateLimitType":"five_hour"},`), TurnEndRateLimit, TurnError{Kind: "rate_limit", LimitType: "five_hour"}},
		"a reset time too large":         {limit(`"quotaLimits":{"resetsAt":1790000000000,"rateLimitType":"five_hour"},`), TurnEndRateLimit, TurnError{Kind: "rate_limit", LimitType: "five_hour"}},
		"a type that is prose":           {limit(`"quotaLimits":{"resetsAt":1790000000,"rateLimitType":"Do not repeat me"},`), TurnEndRateLimit, TurnError{Kind: "rate_limit", LimitResets: resets}},
		"a failed request":               {errorLine("authentication_failed"), TurnEndRequestError, TurnError{Kind: "authentication_failed"}},
		"a kind nobody knows":            {errorLine("model_not_found"), TurnEndUnknownError, TurnError{Kind: "model_not_found"}},
		"a kind that is prose":           {errorLine("Do not repeat me"), TurnEndUnknownError, TurnError{}},
		"no error":                       {cleanLine, TurnEndClean, TurnError{}},
	} {
		t.Run(name, func(t *testing.T) {
			end, got, err := ReadTurn(writeTranscript(t, userLine, tc.line))
			if err != nil {
				t.Fatal(err)
			}
			if end != tc.end || got != tc.want {
				t.Fatalf("ReadTurn = %q %+v, want %q %+v", end, got, tc.end, tc.want)
			}
		})
	}
}

// TestReadTurnEndReadsOnlyTheTail holds the reader to the transcript's end:
// a clean end far before the last TailBytes doesn't count, and the line the
// tail cuts in half is dropped rather than decoded.
func TestReadTurnEndReadsOnlyTheTail(t *testing.T) {
	filler := `{"type":"progress","data":"` + strings.Repeat("x", 1000) + `"}`
	lines := []string{userLine, cleanLine}
	for i := 0; i < (TailBytes/len(filler))+4; i++ {
		lines = append(lines, filler)
	}
	got, err := ReadTurnEnd(writeTranscript(t, lines...))
	if err != nil || got != TurnEndNotClean {
		t.Fatalf("an end before the tail: %q, %v", got, err)
	}

	lines = append([]string{strings.Repeat("y", TailBytes)}, userLine, cleanLine)
	got, err = ReadTurnEnd(writeTranscript(t, lines...))
	if err != nil || got != TurnEndClean {
		t.Fatalf("a clean end in the tail: %q, %v", got, err)
	}
}

func TestReadTurnEndRefuses(t *testing.T) {
	dir := t.TempDir()
	clean := writeTranscript(t, userLine, cleanLine)

	link := filepath.Join(dir, "link.jsonl")
	if err := os.Symlink(clean, link); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(dir, "fifo.jsonl")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, "a-dir.jsonl")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		path   string
		refuse []string
	}{
		"relative path":       {"session.jsonl", nil},
		"unclean path":        {filepath.Dir(clean) + "/./session.jsonl", nil},
		"missing":             {filepath.Join(dir, "missing.jsonl"), nil},
		"a symlink":           {link, nil},
		"a FIFO":              {fifo, nil},
		"a directory":         {sub, nil},
		"inside the instance": {clean, []string{filepath.Dir(clean)}},
		"the instance itself": {clean, []string{clean}},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := ReadTurnEnd(tc.path, tc.refuse...)
			if err == nil || got != TurnEndUnreadable {
				t.Fatalf("ReadTurnEnd = %q, %v; want unreadable with an error", got, err)
			}
		})
	}
	// A sibling directory that only shares a prefix isn't inside.
	if got, err := ReadTurnEnd(clean, filepath.Dir(clean)+"-other"); err != nil || got != TurnEndClean {
		t.Fatalf("a prefix-sharing sibling refused the read: %q, %v", got, err)
	}
}

// TestReadTurnEndErrorsQuoteNoContent keeps the transcript's text out of
// every message the reader returns.
func TestReadTurnEndErrorsQuoteNoContent(t *testing.T) {
	path := writeTranscript(t, `{"type":"assistant","message":{"stop_reason":"end_turn","content":"do not repeat me"}}`)
	if err := os.Chmod(path, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
	if _, err := ReadTurnEnd(path); err != nil && strings.Contains(err.Error(), "do not repeat me") {
		t.Fatalf("err = %v", err)
	}
}
