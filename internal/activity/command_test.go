package activity

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// userCommand is a command written as a user entry with no label, with extra
// appended to its members.
func userCommand(at time.Time, extra string) string {
	return raw(at, `{"role":"user","content":"<command-name>/model</command-name>\n<command-args></command-args>"}`, extra)
}

// systemLine is a system entry with the given subtype and further members.
func systemLine(at time.Time, subtype, members string) string {
	return fmt.Sprintf(`{"type":"system","subtype":%q,"isSidechain":false,"timestamp":%q%s}`+"\n", subtype, stamp(at), members)
}

func localCommand(at time.Time, extra string) string {
	return systemLine(at, "local_command", `,"content":"<command-name>/model</command-name>"`+extra)
}

func compaction(at time.Time, metadata string) string {
	return systemLine(at, "compact_boundary", `,"content":"Conversation compacted"`+metadata)
}

// commandCases are lines written at at, and whether a person may have sent the
// command or compaction each records.
func commandCases(at time.Time) map[string]struct {
	line string
	want bool
} {
	type c = struct {
		line string
		want bool
	}
	blocks := func(b string) string { return raw(at, `{"role":"user","content":[`+b+`]}`, "") }
	long := strings.Repeat("a long argument ", 500)
	return map[string]c{
		"a user entry":                    {userCommand(at, ""), true},
		"a user entry marked local":       {userCommand(at, `,"rowSource":"local"`), true},
		"a message tag first":             {raw(at, `{"content":"<command-message>work-on</command-message>\n<command-name>/work-on</command-name>"}`, ""), true},
		"a long argument":                 {raw(at, `{"content":"<command-name>/goal</command-name>`+long+`"}`, ""), true},
		"the tag escaped":                 {raw(at, `{"content":"\u003ccommand-name\u003e/model"}`, ""), true},
		"a local command's tag escaped":   {systemLine(at, "local_command", `,"content":"\u003Ccommand-name>/model"`), true},
		"a tag escaped in the middle":     {raw(at, `{"content":"<command\u002dname>/model"}`, ""), true},
		"a boundary escaped":              {strings.Replace(compaction(at, ""), "compact_boundary", `compact\u005fboundary`, 1), true},
		"an automatic one escaped":        {strings.Replace(compaction(at, `,"compactMetadata":{"trigger":"auto"}`), "compact_boundary", `\u0063ompact_boundary`, 1), false},
		"a text block":                    {blocks(`{"type":"text","text":"<command-name>/model</command-name>"}`), true},
		"an image, then the command":      {blocks(`{"type":"image"},{"type":"text","text":"<command-name>/model</command-name>"}`), true},
		"a local command entry":           {localCommand(at, ""), true},
		"a local command not marked":      {localCommand(at, `,"isMeta":false`), true},
		"a compaction by hand":            {compaction(at, `,"compactMetadata":{"trigger":"manual"}`), true},
		"a compaction with no trigger":    {compaction(at, `,"compactMetadata":{}`), true},
		"a compaction with no metadata":   {compaction(at, ""), true},
		"a trigger of another type":       {compaction(at, `,"compactMetadata":{"trigger":["auto"]}`), true},
		"metadata of another type":        {compaction(at, `,"compactMetadata":"auto"`), true},
		"a marked compaction, not auto":   {compaction(at, `,"isMeta":true,"compactMetadata":{"trigger":"manual"}`), true},
		"marks of other types or empty":   {userCommand(at, `,"isMeta":"true","rowSource":["harness"],"sourceToolUseID":""`), true},
		"a mark's name in the text":       {raw(at, `{"content":"<command-name>/goal</command-name> \"isMeta\":true,\"rowSource\":\"harness\",\"sourceToolUseID\":\"t1\""}`, ""), true},
		"a mark's name in a local one":    {systemLine(at, "local_command", `,"content":"<command-name>/goal</command-name> \"isMeta\":true"`), true},
		"a mark inside the message":       {raw(at, `{"content":"<command-name>/goal</command-name>","isMeta":true,"rowSource":"harness","sourceToolUseID":"t1"}`, ""), true},
		"an automatic compaction":         {compaction(at, `,"compactMetadata":{"trigger":"auto"}`), false},
		"a user entry marked isMeta":      {userCommand(at, `,"isMeta":true`), false},
		"a user entry by the harness":     {userCommand(at, `,"rowSource":"harness"`), false},
		"a user entry by a tool call":     {userCommand(at, `,"sourceToolUseID":"t1"`), false},
		"a local command marked isMeta":   {localCommand(at, `,"isMeta":true`), false},
		"a local command by the harness":  {localCommand(at, `,"rowSource":"harness"`), false},
		"a local command by a tool call":  {localCommand(at, `,"sourceToolUseID":"t1"`), false},
		"a command another session sent":  {line(stamp(at), "peer", "peer", "<command-name>/model</command-name>"), false},
		"a tool result with a command":    {blocks(`{"type":"text","text":"<command-name>/model"},{"type":"tool_result","content":"x"}`), false},
		"a tool result quoting one":       {blocks(`{"type":"tool_result","content":"<command-name>/model</command-name>"}`), false},
		"the tag further in":              {raw(at, `{"content":"see <command-name>/model</command-name>"}`, ""), false},
		"the tag in a later text block":   {blocks(`{"type":"text","text":"see"},{"type":"text","text":"<command-name>/model"}`), false},
		"a command's output":              {raw(at, `{"content":"<local-command-stdout>ok</local-command-stdout>"}`, ""), false},
		"a local command's output":        {systemLine(at, "local_command", `,"content":"<local-command-stdout>ok</local-command-stdout>"`), false},
		"a caveat":                        {raw(at, `{"content":"<local-command-caveat>x</local-command-caveat>"}`, `,"isMeta":true`), false},
		"content of another type":         {systemLine(at, "local_command", `,"content":["<command-name>/model"]`), false},
		"another system entry":            {systemLine(at, "turn_duration", `,"content":"<command-name>/model"`), false},
		"a user entry on a sidechain":     {strings.Replace(userCommand(at, ""), `"isSidechain":false`, `"isSidechain":true`, 1), false},
		"a local command on a sidechain":  {strings.Replace(localCommand(at, ""), `"isSidechain":false`, `"isSidechain":true`, 1), false},
		"a compaction on a sidechain":     {strings.Replace(compaction(at, ""), `"isSidechain":false`, `"isSidechain":true`, 1), false},
		"an assistant quoting a command":  {fmt.Sprintf(`{"type":"assistant","timestamp":%q,"message":{"content":"<command-name>/model"}}`+"\n", stamp(at)), false},
		"a summary starting with the tag": {strings.Replace(summary(stamp(at), ""), "a summary", "<command-name>/model", 1), false},
	}
}

// A command or compaction a person may have sent is the latest time they may
// have been active, and it leaves the counted activity as it was.
func TestCommandMayBeAPersons(t *testing.T) {
	at := ago(5 * time.Minute)
	for name, tc := range commandCases(at) {
		res := scanWritten(t, typedAt(ago(5*time.Hour))+typedAt(ago(4*time.Hour))+tc.line, readNow)
		a := Resolve(res, readNow)
		if a.State != StateAt || !a.At.Equal(ago(4*time.Hour)) {
			t.Errorf("%s: activity = %+v, want the typed turn", name, a)
		}
		want := time.Time{}
		if tc.want {
			want = at
		}
		if got := MaybeNewer(res, a, readNow); !got.Equal(want) {
			t.Errorf("%s: maybe active at %v, want %v", name, got, want)
		}
	}
}

// A command with a person's label, as a skill's has, is a turn of theirs, not
// one more entry that may be.
func TestLabelledCommandIsATurn(t *testing.T) {
	at := ago(5 * time.Minute)
	command := line(stamp(at), "human", "human", "<command-message>work-on</command-message>")
	res := scanWritten(t, typedAt(ago(5*time.Hour))+command, readNow)
	a := Resolve(res, readNow)
	if a.State != StateAt || !a.At.Equal(at) {
		t.Errorf("activity = %+v, want the command", a)
	}
	if got := MaybeNewer(res, a, readNow); !got.IsZero() {
		t.Errorf("maybe active at %v, want none", got)
	}
}

// The scan decodes only the lines that hold a sign of a command (commandSigns),
// and finds the commands that decoding every line whole does.
func TestCommandsMatchDecoder(t *testing.T) {
	reference := func(content string) (found []time.Time) {
		for _, l := range bytes.Split([]byte(content), []byte("\n")) {
			var e struct {
				entry
				Message shape `json:"message"`
			}
			var c commandLine
			l = bytes.TrimSpace(l)
			if len(l) > MaxLine || json.Unmarshal(l, &e) != nil || json.Unmarshal(l, &c) != nil || e.IsSidechain {
				continue
			}
			marked := bool(c.IsMeta) || c.RowSource == "harness" || c.SourceToolUseID != ""
			labelled := e.TurnOrigin != "" || e.PromptSource != "" || e.Origin.Kind != ""
			switch {
			case e.Type == "system" && c.Subtype == "compact_boundary" && c.CompactMetadata.trigger != "auto",
				e.Type == "system" && c.Subtype == "local_command" && !marked && startsWithTag(string(c.Content)),
				e.Type == "user" && !labelled && !marked && !e.IsCompactSummary && !refPersonAnswered(e.entry) && !e.Message.toolResult && bool(c.Message):
				at, _ := time.Parse(time.RFC3339Nano, e.Timestamp)
				found = append(found, at)
			}
		}
		return found
	}
	scanned := func(content string) (found []time.Time) {
		res, err := Scan(writeTranscript(t, content), 1<<30)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range res.Possible {
			if p.Command {
				found = append(found, p.At)
			}
		}
		return found
	}
	var all strings.Builder
	for name, tc := range commandCases(ago(5 * time.Minute)) {
		if got, want := scanned(tc.line), reference(tc.line); !slices.EqualFunc(got, want, time.Time.Equal) {
			t.Errorf("%s: commands at %v, want %v", name, got, want)
		}
		all.WriteString(tc.line)
	}
	all.WriteString(strings.Join(slices.Concat(messageLines(), projectLines()), "\n") + "\n")
	for _, l := range fixtureLines(t) {
		all.Write(append(l, '\n'))
	}
	if got, want := scanned(all.String()), reference(all.String()); len(want) == 0 || !slices.EqualFunc(got, want, time.Time.Equal) {
		t.Errorf("%d commands, want %d", len(got), len(want))
	}
}

// A command that is the first prompt of a whole transcript is what the session
// was launched with. After any prompt, answer or compaction, or in a read that
// doesn't start at the beginning, it isn't.
func TestOpeningCommand(t *testing.T) {
	at, before := ago(5*time.Minute), ago(6*time.Minute)
	for name, tc := range map[string]struct {
		content string
		tail    bool
		want    time.Time
	}{
		"a command alone":                 {content: replyAt(before) + userCommand(at, "")},
		"a local command alone":           {content: localCommand(at, "")},
		"a compaction alone":              {content: compaction(at, ""), want: at},
		"a second command":                {content: userCommand(before, "") + userCommand(at, ""), want: at},
		"after a turn":                    {content: typedAt(before) + userCommand(at, ""), want: at},
		"after another session's message": {content: line(stamp(before), "peer", "peer", "x") + userCommand(at, ""), want: at},
		"after a prompt with no label":    {content: raw(before, `{"content":"hello"}`, "") + userCommand(at, ""), want: at},
		"a local one after such a prompt": {content: raw(before, `{"content":"hello"}`, "") + localCommand(at, ""), want: at},
		"after a caveat":                  {content: raw(before, `{"content":"<local-command-caveat>x</local-command-caveat>"}`, `,"isMeta":true`) + userCommand(at, "")},
		"after a note by the harness":     {content: raw(before, `{"content":"x"}`, `,"rowSource":"harness"`) + userCommand(at, "")},
		"after an answer":                 {content: answeredAt(before) + userCommand(at, ""), want: at},
		"after a summary":                 {content: summary(stamp(before), "") + userCommand(at, ""), want: at},
		"after an automatic compaction":   {content: compaction(before, `,"compactMetadata":{"trigger":"auto"}`) + userCommand(at, ""), want: at},
		"not read from the start":         {content: userCommand(at, ""), tail: true, want: at},
	} {
		content, limit := tc.content, MaxRead
		if tc.tail {
			limit = int64(len(content))
			content = replyAt(before) + content
		}
		res, err := scanAt(writeTranscript(t, content), limit, readNow)
		if err != nil {
			t.Fatal(err)
		}
		if got := MaybeNewer(res, Activity{State: StateNone}, readNow); !got.Equal(tc.want) {
			t.Errorf("%s: maybe active at %v, want %v", name, got, tc.want)
		}
	}
}

// A command is taken as a program's own only within 30 seconds after an entry
// whose prompt isn't in the transcript as anything else, one command an entry.
// A retry is an entry a minute after one whose prompt never arrived.
func TestProgramsOwnCommand(t *testing.T) {
	sent := ago(10 * time.Minute)
	in := func(d time.Duration) time.Time { return sent.Add(d) }
	own := func(d time.Duration) string { return userCommand(in(d), "") }
	head := typedAt(ago(5 * time.Hour))
	program := ProgramEntries(sent)
	retry := ProgramEntries(in(-time.Minute), sent)
	for name, tc := range map[string]struct {
		content string
		ledger  []Entry
		want    time.Time
	}{
		"no entry":                             {head + own(3*time.Second), nil, in(3 * time.Second)},
		"the prompt itself":                    {head + own(3*time.Second), program, time.Time{}},
		"the prompt at the claim window's end": {head + own(3*time.Second) + typedAt(in(ClaimWindow)), program, in(ClaimWindow)},
		"the prompt past the claim window":     {head + own(3*time.Second) + typedAt(in(ClaimWindow+time.Millisecond)), program, time.Time{}},
		"at the window's end":                  {head + own(OwnPromptWindow), program, time.Time{}},
		"just past the window":                 {head + own(OwnPromptWindow+time.Millisecond), program, in(OwnPromptWindow + time.Millisecond)},
		"before the entry":                     {head + own(-time.Second), program, in(-time.Second)},
		"two commands, one entry":              {head + own(3*time.Second) + own(10*time.Second), program, in(10 * time.Second)},
		// Both commands may be niwa's. But when the first entry's prompt never
		// arrived, the second entry sent the first command and a person typed
		// the second, and nothing in the transcript tells the two apart.
		"two commands, two entries":             {head + own(3*time.Second) + own(10*time.Second), ProgramEntries(sent, in(2*time.Second)), in(10 * time.Second)},
		"a retry by command, then a command":    {head + own(3*time.Second) + own(25*time.Second), ProgramEntries(in(-10*time.Second), sent), in(25 * time.Second)},
		"each command before the next entry":    {head + own(3*time.Second) + own(8*time.Second), ProgramEntries(sent, in(5*time.Second)), time.Time{}},
		"a command 10 seconds after the prompt": {head + typedAt(in(3*time.Second)) + own(13*time.Second), program, in(13 * time.Second)},
		"a command before the prompt":           {head + own(time.Second) + typedAt(in(3*time.Second)), program, in(time.Second)},
		"a retry's prompt, then a command":      {head + typedAt(in(3*time.Second)) + own(15*time.Second), retry, in(15 * time.Second)},
		"a command, then a retry's prompt":      {head + own(time.Second) + typedAt(in(3*time.Second)), retry, in(time.Second)},
		"a retry that sent the command":         {head + own(3*time.Second), retry, time.Time{}},
		"a turn before the entry, claimed":      {head + typedAt(in(-50*time.Second)) + own(3*time.Second), retry, time.Time{}},
		"another session's message beside it":   {head + line(stamp(in(time.Second)), "peer", "peer", "x") + own(3*time.Second), program, time.Time{}},
		"the entry claimed a later turn":        {head + own(3*time.Second) + typedAt(in(time.Minute)), ProgramEntries(sent, in(50*time.Second)), in(3 * time.Second)},
		"an outside resume":                     {head + own(3*time.Second), []Entry{{At: sent, OutsideResume: true}}, in(3 * time.Second)},
		"an entry the ledger dropped":           {head + own(3*time.Second), []Entry{{At: sent, EvictedThrough: true}}, in(3 * time.Second)},
		"the prompt opened the transcript":      {typedAt(in(time.Second)) + own(3*time.Second), program, in(3 * time.Second)},
		"a command opened it":                   {own(time.Second) + own(3*time.Second), program, in(3 * time.Second)},
	} {
		res := scanWritten(t, tc.content, readNow)
		if got := MaybeNewer(res, Activity{State: StateNone}, readNow, tc.ledger...); !got.Equal(tc.want) {
			t.Errorf("%s: maybe active at %v, want %v", name, got, tc.want)
		}
	}

	// The prompt past the claim window is a person's turn to niwa, so the
	// command it leaves out is older than an activity it counts.
	late := in(ClaimWindow + time.Millisecond)
	res := scanWritten(t, head+own(3*time.Second)+typedAt(late), readNow)
	if got := Resolve(res, readNow, program...); got.State != StateAt || !got.At.Equal(late) {
		t.Errorf("the prompt past the claim window: activity %+v, want a person's at %v", got, late)
	}
}

// A line that may be the entry's prompt and can't be read or dated leaves the
// command in doubt, when it may have been written in the window. So does a
// read that starts after the entry.
func TestProgramsPromptOutOfSight(t *testing.T) {
	sent := ago(10 * time.Minute)
	command := sent.Add(5 * time.Second)
	head := typedAt(ago(5 * time.Hour))
	program := ProgramEntries(sent)
	for kind, entry := range uncountable() {
		if strings.Contains(kind, "answer") {
			continue // An answer is nobody's prompt.
		}
		// Both transcripts end long before readNow, so that the unreadable
		// line's own bound is older than the command.
		early := head + entry + replyAt(ago(time.Hour)) + userCommand(command, "")
		res := scanWritten(t, early, readNow)
		if got := MaybeNewer(res, Activity{State: StateNone}, readNow, program...); !got.Equal(ago(time.Hour)) {
			t.Errorf("%s before the entry: maybe active at %v, want the line's own bound", kind, got)
		}
		within := head + replyAt(sent) + entry + replyAt(sent.Add(time.Second)) + userCommand(command, "")
		res = scanWritten(t, within, readNow)
		if got := MaybeNewer(res, Activity{State: StateNone}, readNow, program...); !got.Equal(command) {
			t.Errorf("%s in the window: maybe active at %v, want the command", kind, got)
		}
	}

	res := scanWritten(t, userCommand(command, ""), readNow)
	res.Whole = false
	res.Possible[0].Opening = false
	if got := MaybeNewer(res, Activity{State: StateNone}, readNow, program...); !got.Equal(command) {
		t.Errorf("a read from after the entry: maybe active at %v, want the command", got)
	}
	res.FirstAt = sent
	if got := MaybeNewer(res, Activity{State: StateNone}, readNow, program...); !got.IsZero() {
		t.Errorf("a read that reaches the entry: maybe active at %v, want none", got)
	}
}

// A command with no time of its own takes a bound, as any entry niwa can't
// date does.
func TestUndatedCommand(t *testing.T) {
	after, written := ago(20*time.Minute), ago(10*time.Minute)
	undated := `{"type":"user","message":{"content":"<command-name>/model"}}` + "\n"
	for name, tc := range map[string]struct {
		tail string
		want time.Time
	}{
		"last in the file":         {undated, written},
		"followed by a dated line": {undated + replyAt(after), after},
	} {
		res := scanWritten(t, typedAt(ago(5*time.Hour))+tc.tail, written)
		if got := MaybeNewer(res, Activity{State: StateNone}, readNow); !got.Equal(tc.want) {
			t.Errorf("%s: maybe active at %v, want %v", name, got, tc.want)
		}
	}
}

// On a long transcript a command holds the watcher as other entries that may
// be a person's do, and no longer.
func TestQuietBeyondReadWaitsForACommand(t *testing.T) {
	const within = 30 * time.Minute
	at := ago(5 * time.Minute)
	res := scanWritten(t, replyAt(ago(5*time.Hour))+userCommand(at, ""), readNow)
	res.Whole = false
	a := Resolve(res, readNow)
	if QuietBeyondRead(res, a, at.Add(within-time.Second), within) {
		t.Error("quiet a second early")
	}
	if !QuietBeyondRead(res, a, at.Add(within), within) {
		t.Error("still not quiet at the end")
	}
}

// Commands change nothing else a scan answers: no turn, no claim, no typed
// prompt.
func TestCommandIsNoTurn(t *testing.T) {
	at := ago(5 * time.Minute)
	head := typedAt(ago(5*time.Hour)) + typedAt(ago(4*time.Hour))
	without, with := scanWritten(t, head, readNow), scanWritten(t, head+localCommand(at, ""), readNow)
	if len(with.Turns) != len(without.Turns) || len(with.Answers) != 0 || !PersonTyped(with, readNow) {
		t.Errorf("%d turns, %d answers, typed %v", len(with.Turns), len(with.Answers), PersonTyped(with, readNow))
	}
	ledger := ProgramEntries(at.Add(-3 * time.Second))
	if a, b := Resolve(with, readNow, ledger...), Resolve(without, readNow, ledger...); a != b {
		t.Errorf("activity = %+v, want %+v", a, b)
	}
}
