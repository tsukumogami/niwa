package sources

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// afterStop is when the made-up session was stopped.
var afterStop = time.Date(2026, 3, 4, 12, 0, 0, 0, time.UTC)

// stamp is the timestamp member of a line written minutes after the stop.
func stamp(minutes int) string {
	return fmt.Sprintf(`"timestamp":%q`, afterStop.Add(time.Duration(minutes)*time.Minute).Format(time.RFC3339Nano))
}

func laterPrompt(minutes int, labels, text string) string {
	return fmt.Sprintf(`{"type":"user",%s,%s,"message":{"role":"user","content":%q}}`, stamp(minutes), labels, text)
}

// laterAnswer is an answer that ends its turn.
func laterAnswer(minutes int) string { return answerWith(minutes, `"stop_reason":"end_turn",`) }

func answerWith(minutes int, stopReason string) string {
	return fmt.Sprintf(`{"type":"assistant",%s,"message":{"role":"assistant","model":"a-model",%s"content":[{"type":"text","text":"done"}]}}`, stamp(minutes), stopReason)
}

const (
	byHuman = `"turnOrigin":"human","promptSource":"typed","origin":{"kind":"human"}`
	// resultText is the message of the result Claude Code writes for a call a stop cut.
	resultText = `"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","is_error":true,"content":"[Tool call interrupted"}]}`
)

// Only a prompt somebody or a program sent, and the model's answer to that
// prompt, show that a stopped session went on. Anything else after the stop
// leaves it open, and nothing after it says it didn't.
func TestReadTurnAfter(t *testing.T) {
	const stopped = `{"type":"assistant","uuid":"stop-1","timestamp":"2026-03-04T11:59:00Z","message":{"role":"assistant","model":"a-model","stop_reason":"tool_use","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{}}]}}`
	result := fmt.Sprintf(`{"type":"user",%s,%s}`, stamp(1), resultText)
	harness := laterPrompt(2, `"isMeta":true`, "a note")
	for name, c := range map[string]struct {
		after []string
		want  TurnAfter
	}{
		"nothing":                                  {nil, NoLineAfter},
		"bookkeeping":                              {[]string{`{"type":"file-history-snapshot"}`, `{"type":"system","subtype":"local_command"}`, ""}, NoLineAfter},
		"a subagent's turn":                        {[]string{laterPrompt(1, byHuman+`,"isSidechain":true`, "go"), strings.Replace(laterAnswer(2), `"type":"assistant",`, `"type":"assistant","isSidechain":true,`, 1)}, NoLineAfter},
		"a prompt, answered":                       {[]string{laterPrompt(1, byHuman, "go on"), laterAnswer(2)}, TurnRanAfter},
		"a prompt, answered after its tools":       {[]string{laterPrompt(1, byHuman, "go on"), result, `{"type":"attachment"}`, laterAnswer(2)}, TurnRanAfter},
		"a program's prompt":                       {[]string{laterPrompt(1, `"turnOrigin":"sdk"`, "go on"), laterAnswer(2)}, TurnRanAfter},
		"a prompt from a build with no turnOrigin": {[]string{laterPrompt(1, `"origin":{"kind":"human"}`, "go on"), laterAnswer(2)}, TurnRanAfter},
		"a skill's command, labelled human":        {[]string{laterPrompt(1, `"origin":{"kind":"human"}`, "<command-message>work-on</command-message>"), laterAnswer(2)}, TurnRanAfter},
		// No captured line shows whether Claude Code writes one here.
		"a skill's command, a harness line, an answer":         {[]string{laterPrompt(1, `"origin":{"kind":"human"}`, "<command-message>work-on</command-message>"), harness, laterAnswer(3)}, TurnAfterUnknown},
		"a turn, and notes after it":                           {[]string{laterPrompt(1, byHuman, "go on"), laterAnswer(2), harness}, TurnRanAfter},
		"a turn after an unfinished one":                       {[]string{laterPrompt(1, byHuman, "go"), laterPrompt(2, byHuman, "go on"), laterAnswer(3)}, TurnRanAfter},
		"the cut call's result":                                {[]string{result}, TurnAfterUnknown},
		"a prompt with no answer yet":                          {[]string{laterPrompt(1, byHuman, "go on")}, TurnAfterUnknown},
		"an answer with no prompt":                             {[]string{laterAnswer(1)}, TurnAfterUnknown},
		"a harness line, answered":                             {[]string{harness, laterAnswer(3)}, TurnAfterUnknown},
		"a line marked as the harness's, labelled human":       {[]string{laterPrompt(1, byHuman+`,"rowSource":"harness"`, "a note"), laterAnswer(2)}, TurnAfterUnknown},
		"a skill the model ran":                                {[]string{laterPrompt(1, byHuman+`,"sourceToolUseID":"t1"`, "a skill"), laterAnswer(2)}, TurnAfterUnknown},
		"a compaction's summary":                               {[]string{laterPrompt(1, byHuman+`,"isCompactSummary":true`, "a summary"), laterAnswer(2)}, TurnAfterUnknown},
		"a keep-alive's prompt":                                {[]string{laterPrompt(1, `"turnOrigin":"scheduled"`, "keep going"), laterAnswer(2)}, TurnAfterUnknown},
		"another session's message":                            {[]string{laterPrompt(1, `"turnOrigin":"peer"`, "hello"), laterAnswer(2)}, TurnAfterUnknown},
		"a task's notification":                                {[]string{laterPrompt(1, `"origin":{"kind":"task-notification"}`, "it ended"), laterAnswer(2)}, TurnAfterUnknown},
		"a label nobody knows":                                 {[]string{laterPrompt(1, `"turnOrigin":"brand-new","origin":{"kind":"human"}`, "go on"), laterAnswer(2)}, TurnAfterUnknown},
		"an unlabelled command":                                {[]string{laterPrompt(1, `"rowSource":"local"`, "<command-name>/model</command-name>"), laterAnswer(2)}, TurnAfterUnknown},
		"Claude Code's own command, a harness line, an answer": {[]string{laterPrompt(1, byHuman, "<command-name>/model</command-name>"), harness, laterAnswer(3)}, TurnAfterUnknown},
		"a prompt, a summary, an answer":                       {[]string{laterPrompt(1, byHuman, "go on"), laterPrompt(2, byHuman+`,"isCompactSummary":true`, "a summary"), laterAnswer(3)}, TurnAfterUnknown},
		"a prompt, an API error":                               {[]string{laterPrompt(1, byHuman, "go on"), fmt.Sprintf(`{"type":"assistant","isApiErrorMessage":true,%s,"message":{"model":"a-model"}}`, stamp(2))}, TurnAfterUnknown},
		"a prompt, a line Claude Code wrote":                   {[]string{laterPrompt(1, byHuman, "go on"), fmt.Sprintf(`{"type":"assistant",%s,"message":{"model":"<synthetic>"}}`, stamp(2))}, TurnAfterUnknown},
		"a line that can't be decoded":                         {[]string{`{"type":"us`}, TurnAfterUnknown},
		"a prompt, an undecodable line, an answer":             {[]string{laterPrompt(1, byHuman, "go on"), `{"type":"us`, laterAnswer(2)}, TurnAfterUnknown},
	} {
		t.Run(name, func(t *testing.T) {
			path := writeTranscript(t, append([]string{userLine, stopped}, c.after...)...)
			// By the line the session was stopped on, whatever the time says.
			if got, err := ReadTurnAfter(path, "stop-1", afterStop.Add(time.Hour)); err != nil || got != c.want {
				t.Errorf("after the line: %v, %v; want %v", got, err, c.want)
			}
			// By the time of the stop, when the line isn't known.
			if got, err := ReadTurnAfter(path, "", afterStop); err != nil || got != c.want {
				t.Errorf("after the time: %v, %v; want %v", got, err, c.want)
			}
		})
	}
}

// Without a turn id, a turn cut off after the stop's time may be the one the
// stop cut, and a later turn that ended well mustn't hide it. By the line the
// session was stopped on, a turn after it counts even when it was cut off.
func TestReadTurnAfterACutTurn(t *testing.T) {
	const (
		stopped     = `{"type":"assistant","uuid":"stop-1","timestamp":"2026-03-04T11:59:00Z","message":{"role":"assistant","model":"a-model","stop_reason":"tool_use","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{}}]}}`
		byTimer     = `"turnOrigin":"scheduled"`
		interrupted = "[Request interrupted by user for tool use]"
	)
	human := func(m int) string { return laterPrompt(m, byHuman, "go on") }
	timer := func(m int) string { return laterPrompt(m, byTimer, "keep going") }
	cut := func(m int) string { return answerWith(m, `"stop_reason":"tool_use",`) }
	command := func(m int) string { return laterPrompt(m, byHuman, "<command-name>/model</command-name>") }
	marker := func(m int) string { return laterPrompt(m, `"promptSource":"typed"`, interrupted) }
	blocks := fmt.Sprintf(`{"type":"user",%s,"message":{"role":"user","content":[{"type":"text","text":%q}]}}`, stamp(3), interrupted)
	inResult := fmt.Sprintf(`{"type":"user",%s,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t2","is_error":true,"content":%q}]}}`, stamp(3), interrupted)
	result := fmt.Sprintf(`{"type":"user",%s,%s}`, stamp(3), resultText)
	apiError := fmt.Sprintf(`{"type":"assistant","isApiErrorMessage":true,%s,"message":{"model":"a-model","stop_reason":"end_turn"}}`, stamp(3))
	undated := func(line string, m int) string { return strings.Replace(line, stamp(m)+",", "", 1) }
	// The lines Claude Code 2.1.353 was seen to leave, with made-up values: after
	// a stop by niwa at a permission prompt or during a running tool, after a
	// person's Escape there, and after a wake that follows such a stop. The same
	// in the middle of an answer: a stop leaves nothing of the answer, and an
	// Escape the part that was there.
	call := func(m int) string {
		return fmt.Sprintf(`{"type":"assistant",%s,"message":{"role":"assistant","model":"a-model","stop_reason":"tool_use","content":[{"type":"tool_use","id":"t2","name":"Bash","input":{}}]}}`, stamp(m))
	}
	bookkeeping := []string{`{"type":"last-prompt","lastPrompt":"go on"}`, fmt.Sprintf(`{"type":"system","subtype":"a-note",%s}`, stamp(3))}
	callResult := func(m int, id, kind, text string) string {
		return fmt.Sprintf(`{"type":"user",%s,"toolDenialKind":%q,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":%q,"is_error":true,"content":%q}]}}`, stamp(m), kind, id, text)
	}
	stopLeaves := append([]string{human(1), call(2)}, bookkeeping...)
	escapeLeaves := []string{human(1), call(2), callResult(3, "t2", "user-rejected", "The tool use was rejected"),
		fmt.Sprintf(`{"type":"user","rowSource":"harness",%s,"message":{"role":"user","content":[{"type":"text","text":%q}]}}`, stamp(4), interrupted)}
	wakeWrites := func(id string) []string {
		return []string{callResult(5, id, "interrupted", "[Tool call interrupted: the session ended before it finished]"),
			fmt.Sprintf(`{"type":"assistant",%s,"message":{"role":"assistant","model":"<synthetic>","stop_reason":"stop_sequence","content":[{"type":"text","text":"No response requested."}]}}`, stamp(6))}
	}
	wakeTurn := []string{laterPrompt(7, `"turnOrigin":"human","origin":{"kind":"human"},"promptSource":"typed","promptId":"p-7","parentUuid":"a-6"`, "go on"), laterAnswer(8)}
	midAnswerStop := []string{human(3), fmt.Sprintf(`{"type":"api-request",%s}`, stamp(4)), bookkeeping[0]}
	midAnswerEscape := []string{human(3),
		fmt.Sprintf(`{"type":"assistant","isAbortedMidStream":true,%s,"message":{"role":"assistant","model":"a-model","stop_reason":null,"content":[{"type":"text","text":"half an"}]}}`, stamp(4)),
		fmt.Sprintf(`{"type":"user","rowSource":"harness","interruptedMessageId":"m-2",%s,"message":{"role":"user","content":[{"type":"text","text":"[Request interrupted by user]"}]}}`, stamp(5))}
	synthetic := wakeWrites("")[1:]
	cleanTurn := []string{human(1), laterAnswer(2)}
	for name, c := range map[string]struct {
		after        []string
		byID, byTime TurnAfter
	}{
		"a turn cut off":                             {[]string{human(1), cut(2)}, TurnRanAfter, TurnCutAfter},
		"cut off, with its call's result":            {[]string{human(1), cut(2), result}, TurnRanAfter, TurnCutAfter},
		"cut off by an API error":                    {[]string{human(1), cut(2), apiError}, TurnRanAfter, TurnCutAfter},
		"cut off, then a clean scheduled one":        {[]string{human(1), cut(2), timer(4), laterAnswer(5)}, TurnRanAfter, TurnCutAfter},
		"a program's, cut off, then a scheduled one": {[]string{laterPrompt(1, `"turnOrigin":"sdk"`, "go on"), cut(2), timer(4), laterAnswer(5)}, TurnRanAfter, TurnCutAfter},
		"cut off, then two scheduled ones":           {[]string{human(1), cut(2), timer(4), laterAnswer(5), timer(6), laterAnswer(7)}, TurnRanAfter, TurnCutAfter},
		"a scheduled one cut off":                    {[]string{timer(1), cut(2)}, TurnAfterUnknown, TurnCutAfter},
		"clean, then a clean scheduled one":          {[]string{human(1), laterAnswer(2), timer(4), laterAnswer(5)}, TurnRanAfter, TurnRanAfter},
		"clean, then one cut off":                    {[]string{human(1), laterAnswer(2), human(4), cut(5)}, TurnRanAfter, TurnCutAfter},
		"clean, then a scheduled one cut off":        {[]string{human(1), laterAnswer(2), timer(4), cut(5)}, TurnRanAfter, TurnCutAfter},
		"clean, then a notification's cut off":       {[]string{human(1), laterAnswer(2), laterPrompt(4, `"origin":{"kind":"task-notification"}`, "it ended"), cut(5), timer(6), laterAnswer(7)}, TurnRanAfter, TurnCutAfter},
		"cut off, then a clean one":                  {[]string{human(1), cut(2), human(4), laterAnswer(5)}, TurnRanAfter, TurnRanAfter},
		"tools, then the end":                        {[]string{human(1), cut(2), result, laterAnswer(4)}, TurnRanAfter, TurnRanAfter},
		"an end, then more that was cut off":         {[]string{human(1), laterAnswer(2), cut(3)}, TurnRanAfter, TurnCutAfter},
		"no stop reason":                             {[]string{human(1), answerWith(2, "")}, TurnRanAfter, TurnCutAfter},
		"the length limit":                           {[]string{human(1), answerWith(2, `"stop_reason":"max_tokens",`)}, TurnRanAfter, TurnCutAfter},
		"a reason nobody knows":                      {[]string{human(1), answerWith(2, `"stop_reason":"brand-new",`)}, TurnRanAfter, TurnCutAfter},
		"a cut turn whose prompt has no date":        {[]string{undated(human(1), 1), cut(2), timer(4), laterAnswer(5)}, TurnRanAfter, TurnAfterUnknown},
		"clean, then one cut off, no date":           {[]string{human(1), laterAnswer(2), undated(timer(4), 4), cut(5)}, TurnRanAfter, TurnAfterUnknown},
		"clean, then a line that can't be decoded":   {[]string{human(1), laterAnswer(2), `{"type":"us`}, TurnRanAfter, TurnAfterUnknown},

		"seen: a stop":                               {stopLeaves, TurnRanAfter, TurnCutAfter},
		"seen: a person's Escape":                    {escapeLeaves, TurnRanAfter, TurnInterruptedAfter},
		"seen: a stop, and what a wake writes first": {slices.Concat(stopLeaves, wakeWrites("t2")), TurnRanAfter, TurnCutAfter},
		"seen: a stop, and the wake's turn":          {slices.Concat(stopLeaves, wakeWrites("t2"), wakeTurn), TurnRanAfter, TurnRanAfter},
		"seen: the wake after the turn stopped":      {slices.Concat(wakeWrites("t1"), wakeTurn), TurnRanAfter, TurnRanAfter},
		"seen: only what a wake writes first":        {wakeWrites("t1"), TurnAfterUnknown, TurnAfterUnknown},

		"seen: a stop mid-answer":                               {midAnswerStop, TurnAfterUnknown, TurnAfterUnknown},
		"seen: a clean turn, then a stop mid-answer":            {slices.Concat(cleanTurn, midAnswerStop), TurnRanAfter, TurnAfterUnknown},
		"seen: a stop mid-answer, and what a wake writes":       {slices.Concat(midAnswerStop, synthetic), TurnAfterUnknown, TurnAfterUnknown},
		"seen: a stop mid-answer, and the wake's turn":          {slices.Concat(midAnswerStop, synthetic, wakeTurn), TurnRanAfter, TurnRanAfter},
		"seen: a person's Escape mid-answer":                    {midAnswerEscape, TurnRanAfter, TurnInterruptedAfter},
		"seen: a clean turn, then a person's Escape mid-answer": {slices.Concat(cleanTurn, midAnswerEscape), TurnRanAfter, TurnInterruptedAfter},

		// Claude Code's own unlabelled note doesn't begin a turn; a session's
		// message, marked the same way, does. So a cut before a note does not show,
		// a limit the guide names.
		"cut off, then an answer to a note":            {[]string{human(1), cut(2), laterPrompt(3, `"isMeta":true`, "a note"), laterAnswer(4)}, TurnRanAfter, TurnRanAfter},
		"cut off, then an answer to another session's": {[]string{human(1), cut(2), laterPrompt(3, `"isMeta":true,"origin":{"kind":"peer"}`, "hello"), laterAnswer(4)}, TurnRanAfter, TurnCutAfter},

		// A prompt the model never answered isn't cut off.
		"clean, then an unanswered prompt":             {[]string{human(1), laterAnswer(2), human(4)}, TurnRanAfter, TurnAfterUnknown},
		"unanswered, then a clean scheduled one":       {[]string{human(1), timer(4), laterAnswer(5)}, TurnAfterUnknown, TurnAfterUnknown},
		"cut off, an unanswered one, then a scheduled": {[]string{human(1), cut(2), human(3), timer(4), laterAnswer(5)}, TurnRanAfter, TurnAfterUnknown},
		"clean, then only an API error":                {[]string{human(1), laterAnswer(2), human(3), apiError}, TurnRanAfter, TurnAfterUnknown},
		"clean, then a command of Claude Code's own":   {[]string{human(1), laterAnswer(2), command(3)}, TurnRanAfter, TurnRanAfter},
		"clean, a command, a clean scheduled one":      {[]string{human(1), laterAnswer(2), command(3), timer(4), laterAnswer(5)}, TurnRanAfter, TurnRanAfter},
		"cut off, then a command of Claude Code's own": {[]string{human(1), cut(2), command(3)}, TurnRanAfter, TurnCutAfter},
		"clean, then an unanswered scheduled one":      {[]string{human(1), laterAnswer(2), timer(4)}, TurnRanAfter, TurnAfterUnknown},

		// A turn that holds the marker of a person's interruption.
		"cut off, then a clean one that holds the marker":       {[]string{human(1), cut(2), timer(3), marker(4), laterAnswer(5)}, TurnRanAfter, TurnCutAfter},
		"interrupted, then a clean scheduled one":               {[]string{human(1), cut(2), marker(3), timer(4), laterAnswer(5)}, TurnRanAfter, TurnInterruptedAfter},
		"interrupted, the marker in blocks":                     {[]string{human(1), cut(2), blocks, timer(4), laterAnswer(5)}, TurnRanAfter, TurnInterruptedAfter},
		"interrupted, the marker as a result":                   {[]string{human(1), cut(2), inResult, timer(4), laterAnswer(5)}, TurnRanAfter, TurnInterruptedAfter},
		"interrupted before an answer, then a scheduled one":    {[]string{human(1), marker(3), timer(4), laterAnswer(5)}, TurnAfterUnknown, TurnInterruptedAfter},
		"interrupted at the end":                                {[]string{human(1), cut(2), marker(3)}, TurnRanAfter, TurnInterruptedAfter},
		"interrupted before an answer, at the end":              {[]string{human(1), marker(3)}, TurnAfterUnknown, TurnInterruptedAfter},
		"interrupted, then a clean one":                         {[]string{human(1), cut(2), marker(3), human(4), laterAnswer(5)}, TurnRanAfter, TurnRanAfter},
		"interrupted, then one cut off":                         {[]string{human(1), cut(2), marker(3), timer(4), cut(5)}, TurnRanAfter, TurnInterruptedAfter},
		"interrupted, then a scheduled one, no date":            {[]string{undated(human(1), 1), cut(2), marker(3), timer(4), laterAnswer(5)}, TurnRanAfter, TurnInterruptedAfter},
		"interrupted, then a person's cut off":                  {[]string{human(1), cut(2), marker(3), human(4), cut(5)}, TurnRanAfter, TurnCutAfter},
		"interrupted, a scheduled one, a person's cut off":      {[]string{human(1), cut(2), marker(3), timer(4), laterAnswer(5), human(6), cut(7)}, TurnRanAfter, TurnCutAfter},
		"interrupted, then a command of Claude Code's own":      {[]string{human(1), cut(2), marker(3), command(4)}, TurnRanAfter, TurnInterruptedAfter},
		"cut off, a command, then the marker":                   {[]string{human(1), cut(2), command(3), marker(4)}, TurnRanAfter, TurnInterruptedAfter},
		"a clean one, then the marker":                          {[]string{human(1), laterAnswer(2), marker(3)}, TurnRanAfter, TurnRanAfter},
		"clean, interrupted, then a scheduled one cut off":      {[]string{human(1), laterAnswer(2), human(3), marker(4), timer(5), cut(6)}, TurnRanAfter, TurnInterruptedAfter},
		"the turn stopped, interrupted":                         {[]string{marker(3)}, TurnAfterUnknown, TurnInterruptedAfter},
		"the turn stopped, interrupted, the marker as a result": {[]string{inResult}, TurnAfterUnknown, TurnInterruptedAfter},
		"the turn stopped, answered on, then interrupted":       {[]string{cut(1), marker(3)}, TurnAfterUnknown, TurnInterruptedAfter},
		"the turn stopped, ended, then the marker":              {[]string{laterAnswer(1), marker(3)}, TurnAfterUnknown, TurnAfterUnknown},
		"the turn stopped, interrupted, a clean scheduled one":  {[]string{marker(3), timer(4), laterAnswer(5)}, TurnAfterUnknown, TurnInterruptedAfter},
		"the turn stopped, interrupted, a scheduled one cut":    {[]string{marker(3), timer(4), cut(5)}, TurnAfterUnknown, TurnInterruptedAfter},
		"the turn stopped, interrupted, then a clean one":       {[]string{marker(3), human(4), laterAnswer(5)}, TurnRanAfter, TurnRanAfter},
		"cut off, then a scheduled one unanswered":              {[]string{human(1), cut(2), timer(4)}, TurnRanAfter, TurnCutAfter},
		"unanswered, then a scheduled one cut off":              {[]string{human(1), timer(4), cut(5)}, TurnAfterUnknown, TurnCutAfter},
		"cut off, then one interrupted, then a clean one":       {[]string{human(1), cut(2), timer(3), cut(4), marker(5), human(6), laterAnswer(7)}, TurnRanAfter, TurnRanAfter},
		"cut off, no marker, and a marker in the turn before":   {[]string{human(1), cut(2), marker(3), human(4), cut(5), timer(6), laterAnswer(7)}, TurnRanAfter, TurnCutAfter},
	} {
		t.Run(name, func(t *testing.T) {
			path := writeTranscript(t, append([]string{userLine, stopped}, c.after...)...)
			if got, err := ReadTurnAfter(path, "stop-1", afterStop.Add(time.Hour)); err != nil || got != c.byID {
				t.Errorf("after the line: %v, %v; want %v", got, err, c.byID)
			}
			if got, err := ReadTurnAfter(path, "", afterStop); err != nil || got != c.byTime {
				t.Errorf("after the time: %v, %v; want %v", got, err, c.byTime)
			}
		})
	}
}

// With no turn id only dates tell the lines after the stop from those before.
func TestReadTurnAfterWithoutATurnID(t *testing.T) {
	undated := `{"type":"user",` + byHuman + `,"message":{"role":"user","content":"go on"}}`
	for name, c := range map[string]struct {
		lines []string
		at    time.Time
		want  TurnAfter
	}{
		"an empty transcript":                   {nil, afterStop, NoLineAfter},
		"a turn before the stop":                {[]string{laterPrompt(-3, byHuman, "go"), laterAnswer(-2)}, afterStop, NoLineAfter},
		"a turn at the stop":                    {[]string{laterPrompt(-1, byHuman, "go"), laterAnswer(0)}, afterStop, NoLineAfter},
		"a prompt before and an answer after":   {[]string{laterPrompt(-1, byHuman, "go"), laterAnswer(1)}, afterStop, TurnAfterUnknown},
		"an undated prompt":                     {[]string{laterPrompt(-3, byHuman, "go"), undated, laterAnswer(2)}, afterStop, TurnAfterUnknown},
		"only undated lines":                    {[]string{undated}, afterStop, TurnAfterUnknown},
		"a turn after an undated line":          {[]string{undated, laterPrompt(1, byHuman, "go on"), laterAnswer(2)}, afterStop, TurnRanAfter},
		"a stop at a time that isn't known":     {[]string{laterPrompt(1, byHuman, "go on"), laterAnswer(2)}, time.Time{}, TurnAfterUnknown},
		"an empty transcript and no known time": {nil, time.Time{}, TurnAfterUnknown},
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := ReadTurnAfter(writeTranscript(t, c.lines...), "", c.at); err != nil || got != c.want {
				t.Errorf("got %v, %v; want %v", got, err, c.want)
			}
		})
	}
}

// A line the transcript doesn't hold, or holds further back than is read,
// leaves it open whatever the lines read say.
func TestReadTurnAfterDoesntFindTheLine(t *testing.T) {
	turn := []string{laterPrompt(1, byHuman, "go on"), laterAnswer(2)}
	if got, err := ReadTurnAfter(writeTranscript(t, turn...), "stop-1", afterStop); err != nil || got != TurnAfterUnknown {
		t.Errorf("a line that isn't there: %v, %v; want unknown", got, err)
	}
	if got, err := ReadTurnAfter(writeTranscript(t), "stop-1", afterStop); err != nil || got != TurnAfterUnknown {
		t.Errorf("an empty transcript: %v, %v; want unknown", got, err)
	}

	keep := turnIDMaxRead
	turnIDMaxRead = 2 * turnIDChunk
	t.Cleanup(func() { turnIDMaxRead = keep })
	stop := `{"type":"user","uuid":"stop-1",` + stamp(-1) + `}`
	attachment := `{"type":"attachment","text":"` + strings.Repeat("a", 1000) + `"}`
	lines := func(n int) string { return strings.TrimSuffix(strings.Repeat(attachment+"\n", n), "\n") }
	// More than the bound, and more than one read but within it.
	fill, some := lines(2500), lines(1500)
	for name, c := range map[string]struct {
		lines []string
		id    string
		want  TurnAfter
	}{
		"beyond the bound, by its id":              {append([]string{stop, fill}, turn...), "stop-1", TurnAfterUnknown},
		"beyond the bound, by its time":            {[]string{stop, fill}, "", TurnAfterUnknown},
		"beyond the bound, with a turn after":      {append([]string{stop, fill}, turn...), "", TurnRanAfter},
		"within the bound, across several reads":   {[]string{fill, stop, some}, "stop-1", NoLineAfter},
		"within the bound, with a turn after that": {append([]string{fill, stop, some}, turn...), "stop-1", TurnRanAfter},
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := ReadTurnAfter(writeTranscript(t, c.lines...), c.id, afterStop); err != nil || got != c.want {
				t.Errorf("got %v, %v; want %v", got, err, c.want)
			}
		})
	}
}

func TestReadTurnAfterRefuses(t *testing.T) {
	if got, err := ReadTurnAfter(filepath.Join(t.TempDir(), "gone.jsonl"), "stop-1", afterStop); got != TurnAfterUnknown || !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a missing transcript: %v, %v; want unknown and not-exist", got, err)
	}
	if got, err := ReadTurnAfter("relative.jsonl", "stop-1", afterStop); got != TurnAfterUnknown || err == nil {
		t.Errorf("a relative path: %v, %v; want a refusal", got, err)
	}
}
