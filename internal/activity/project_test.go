package activity

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// refTurnOf is turnOf as it was before the projector: the whole line decoded
// by encoding/json. It is the answer the projector has to reproduce, so keep
// the json.Unmarshal of the whole line. The rules after it are turnOf's: when
// those change on purpose, change them here too.
func refTurnOf(line []byte, tooLong bool) (Turn, int) {
	if tooLong {
		return Turn{}, lineTurn
	}
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		return Turn{}, lineOther
	}
	var e entry
	if err := json.Unmarshal(line, &e); err != nil {
		return Turn{}, lineTurn
	}
	if e.Type != "user" || e.IsSidechain {
		return Turn{}, lineOther
	}
	if e.IsCompactSummary {
		return Turn{}, lineSummary
	}
	if e.TurnOrigin == "" && e.PromptSource == "" && e.Origin.Kind == "" {
		if !refPersonAnswered(e) {
			return Turn{}, lineOther
		}
		at, err := time.Parse(time.RFC3339Nano, e.Timestamp)
		if err != nil {
			return Turn{}, lineUndatedAnswer
		}
		return Turn{At: at, Readable: true}, lineAnswer
	}
	at, err := time.Parse(time.RFC3339Nano, e.Timestamp)
	if err != nil {
		return Turn{}, lineTurn
	}
	return Turn{At: at, Human: isHuman(e), Readable: true}, lineTurn
}

// refPersonAnswered repeats personAnswered's rule, for refTurnOf and
// refDoubts: when the rule changes on purpose, change it here too.
func refPersonAnswered(e entry) bool {
	d := e.PermissionDecision
	if strings.HasPrefix(string(e.Entrypoint), "sdk-") {
		return d.Source == "user_temporary" && !bool(d.ReasonType) && d.GrantScope == "once"
	}
	return strings.HasPrefix(d.Source, "user_")
}

// wantSame fails when p reads line another way than the decoder does: another
// entry, an error on one side only, or another turn than refTurnOf's. The turn
// alone would hide a lost label, since many entries give the same one.
func wantSame(t *testing.T, p *projector, line []byte) {
	t.Helper()
	var wantEntry entry
	trimmed := bytes.TrimSpace(line)
	wantErr := json.Unmarshal(trimmed, &wantEntry)
	gotEntry, err := p.decode(trimmed)
	if gotEntry != wantEntry || (err != nil) != (wantErr != nil) {
		t.Errorf("line %.300q\n got entry %+v, error %v\nwant entry %+v, error %v", line, gotEntry, err, wantEntry, wantErr)
	}
	want, wantKind := refTurnOf(line, false)
	got, kind := turnOf(p, line, false)
	if kind != wantKind || !sameTurn(got, want) {
		t.Errorf("line %.300q\n got %+v kind %d\nwant %+v kind %d", line, got, kind, want, wantKind)
	}
}

func sameTurn(a, b Turn) bool {
	return a.At.Equal(b.At) && a.Human == b.Human && a.Readable == b.Readable
}

// labels is a person's prompt without its closing brace, to append members to.
const labels = `{"type":"user","turnOrigin":"human","origin":{"kind":"human"},"timestamp":"2026-12-07T11:00:00Z"`

// projectLines are the lines where a cheaper reader could part from the
// decoder. The fuzz target starts from them too.
func projectLines() []string {
	nest := func(n int, open, end string) string {
		return `{"type":"assistant","message":` + strings.Repeat(open, n) + `1` + strings.Repeat(end, n) + `}`
	}
	lines := []string{
		// Not an object, or nothing at all.
		``, ` `, "\u00a0", `null`, `true`, `1`, `"user"`, `[]`, `[{"type":"user"}]`, `{}`, ` { } `, `{`, `}`, `{]`,
		// Plain entries of each kind.
		labels + `}`,
		`{"type":"assistant","isSidechain":false,"timestamp":"2026-12-07T11:00:00Z","message":{"content":[{"type":"text","text":"a \"user\" \\ said"}]}}`,
		`{"type":"user","isSidechain":false,"timestamp":"2026-12-07T11:00:00Z","message":{"content":[]}}`,
		`{"type":"user","isSidechain":true,"turnOrigin":"human","timestamp":"2026-12-07T11:00:00Z"}`,
		`{"type":"user","permissionDecision":{"source":"user_reject"},"timestamp":"2026-12-07T11:00:00Z"}`,
		`{"type":"user","permissionDecision":{"source":"user_reject"},"timestamp":"soon"}`,
		`{"type":"user","permissionDecision":{"source":"config"},"timestamp":"2026-12-07T11:00:00Z"}`,
		`{"type":"user","entrypoint":"sdk-ts","permissionDecision":{"source":"user_temporary","grantScope":"once"},"timestamp":"2026-12-07T11:00:00Z"}`,
		`{"type":"user","entrypoint":"sdk-ts","permissionDecision":{"source":"user_reject"},"timestamp":"2026-12-07T11:00:00Z"}`,
		`{"type":"user","Entrypoint":"\u0073dk-ts","permissionDecision":{"source":"user_reject"},"timestamp":"2026-12-07T11:00:00Z"}`,
		`{"type":"user","entry\u0070oint":"sdk-ts","permissionDecision":{"source":"user_reject"},"timestamp":"2026-12-07T11:00:00Z"}`,
		`{"type":"user","entrypoint":"cli","entrypoint":"sdk-ts","permissionDecision":{"source":"user_reject"},"timestamp":"2026-12-07T11:00:00Z"}`,
		`{"type":"user","entrypoint":"sdk-ts","permissionDecision":{"source":"user_temporary","grantScope":"once","reasonType":null},"timestamp":"2026-12-07T11:00:00Z"}`,
		`{"type":"user","turnOrigin":"","promptSource":"","timestamp":"2026-12-07T11:00:00Z"}`,
		`{"turnOrigin":"human","timestamp":"2026-12-07T11:00:00Z"}`,
		// Two prompts with no usable time: the same turn, one with an error.
		`{"type":"user","turnOrigin":"human"}`, `{"type":"user","turnOrigin":"human","timestamp":5}`,
		// Labels below the top level count for nothing.
		`{"type":"assistant","message":` + labels + `}}`,
		`{"type":"assistant","message":"{\"type\":\"user\",\"turnOrigin\":\"human\"}"}`,
		// Names in another letter case, and names close to a field's.
		`{"TYPE":"user","TurnOrigin":"human","TIMESTAMP":"2026-12-07T11:00:00Z"}`,
		`{"type":"assistant","Type":"user","turnorigin":"human","timestamp":"2026-12-07T11:00:00Z"}`,
		`{"type":"user","ISSIDECHAIN":true,"turnOrigin":"human","timestamp":"2026-12-07T11:00:00Z"}`,
		`{"type":"user","turn_origin":"human","turn-origin":"human","is_sidechain":3,"timestamp":"2026-12-07T11:00:00Z"}`,
		"{\"type\":\"user\",\"i\u017fSidechain\":true,\"turnOrigin\":\"human\",\"timestamp\":\"2026-12-07T11:00:00Z\"}",
		"{\"type\":\"user\",\"prompt\u017fource\":\"typed\",\"timestamp\":\"2026-12-07T11:00:00Z\"}",
		"{\"type\":\"assistant\",\"time\u017ftamp\":5}",
		// Escapes inside names and values.
		`{"\u0074ype":"user","turnOrigin":"human","timestamp":"2026-12-07T11:00:00Z"}`,
		`{"type":"\u0075ser","turnOrigin":"human","timestamp":"2026-12-07T11:00:00Z"}`,
		`{"type":"us\u0065r","turnOrigin":"\u0068uman","timestamp":"2026-12-07T11:00:00\u005a"}`,
		`{"type":"assistant","turn\u004frigin":7}`,
		`{"type":"user","permission\u0044ecision":{"\u0073ource":"user\u005freject"},"timestamp":"2026-12-07T11:00:00Z"}`,
		`{"type":"assistant","m":"\ud800 \udc00\ud800 \ud83d\ude00 \/\b\f\n\r\t"}`,
		// A \u escape with one bad digit, in each of the four places.
		`{"type":"assistant","m":"\ug234"}`, `{"type":"assistant","m":"\u1g34"}`, `{"type":"assistant","m":"\u12g4"}`, `{"type":"assistant","m":"\u123g"}`,
		`{"type":"assistant","m":"\u12"}`, `{"type":"assistant","m":"\x"}`, `{"type":"assistant","m":"\`,
		// Repeated names: the last value stands, and objects merge.
		`{"type":"user","turnOrigin":"human","timestamp":"2026-12-07T11:00:00Z","type":"assistant"}`,
		`{"type":"assistant","turnOrigin":"human","timestamp":"2026-12-07T11:00:00Z","type":"user"}`,
		`{"type":"user","origin":{"kind":"human"},"origin":{"body":"x"},"timestamp":"2026-12-07T11:00:00Z"}`,
		`{"type":"user","type":null,"turnOrigin":"human","turnOrigin":"peer","timestamp":"2026-12-07T11:00:00Z"}`,
		`{"type":"assistant","message":{"a":1,"a":2}}`,
		// null leaves a field as it was.
		`{"type":null,"isSidechain":null,"origin":null,"permissionDecision":null,"timestamp":null}`,
		// Invalid UTF-8, in a name, a label and message text.
		"{\"type\":\"assistant\",\"message\":\"\xff\xc3(\xed\xa0\x80\"}",
		"{\"type\":\"user\xff\",\"turnOrigin\":\"human\",\"timestamp\":\"2026-12-07T11:00:00Z\"}",
		"{\"type\":\"user\",\"turnOrigin\":\"\xff\",\"timestamp\":\"2026-12-07T11:00:00Z\"}",
		"{\"type\":\"assistant\",\"type\xff\":\"user\",\"\xc5\":1}",
		"{\"type\":\"assistant\"}\xff", "\xff{\"type\":\"assistant\"}", "\xef\xbb\xbf{\"type\":\"assistant\"}",
		// Control characters and space the decoder doesn't take as space.
		"{\"type\":\"assistant\",\"message\":\"a\tb\"}", "{\"type\":\"assistant\",\"message\":\"\x00\"}", "{\"type\":\"assistant\",\"message\":\"\x7f\"}",
		"{\"type\":\"assistant\",\v\"message\":1}", "\v{\"type\":\"assistant\"}\u2003", "\t{\r\"type\" :\t\"assistant\" , \"n\" : [ 1 , { } ] } ",
		// Text after the object, and broken punctuation.
		`{"type":"assistant"}{"type":"user"}`, `{"type":"assistant"} x`, `{"type":"assistant"},`, `{"type":"assistant"}]`,
		`{"type":"assistant",}`, `{,"type":"assistant"}`, `{"type" "assistant"}`, `{"type":"assistant" "a":1}`, `{"type":}`, `{type:"assistant"}`,
		`{"type":"assistant","a":[1,]}`, `{"type":"assistant","a":[,1]}`, `{"type":"assistant","a":[1 2]}`, `{"type":"assistant","a":[1}}`, `{"type":"assistant","a":{"b":1]}`, `{"type":"assistant","a":{"b"}}`, `{"type":"assistant","a":{1:2}}`,
		// Nesting around the projector's own limit and the decoder's.
		nest(maxProjectDepth-2, `[`, `]`), nest(maxProjectDepth-1, `[`, `]`), nest(maxProjectDepth, `[`, `]`), nest(maxProjectDepth+1, `{"a":`, `}`),
		nest(9998, `[`, `]`), nest(9999, `[`, `]`), nest(10000, `[`, `]`), nest(10001, `{"a":`, `}`), nest(20000, `[`, `}`),
	}
	// Every field with a value of every type.
	for _, name := range trackedNames {
		for _, v := range []string{`"x"`, `""`, `5`, `true`, `false`, `null`, `[]`, `{}`, `[{"kind":"human"}]`, `{"kind":5}`, `{"kind":"human"}`, `{"source":[]}`, `{"KIND":"human","source":"user_x"}`} {
			lines = append(lines,
				fmt.Sprintf(`{"type":"assistant",%q:%s}`, name, v),
				fmt.Sprintf(`%s,%q:%s}`, labels, name, v),
				fmt.Sprintf(`{%q:%s,"type":"user","timestamp":"2026-12-07T11:00:00Z"}`, name, v))
		}
	}
	// Literals and numbers, whole and broken.
	for _, v := range []string{`true`, `tru`, `truex`, `True`, `nul`, `falsee`, `0`, `-0`, `-`, `01`, `1.`, `.5`, `1.5`, `+1`, `1e5`, `1E+5`, `1e-5`, `1e`, `1e+`, `1e999`, `0x1`, `NaN`, `-1.0e+10`, `1_000`} {
		lines = append(lines, `{"type":"assistant","n":`+v+`}`, `{"type":"assistant","n":[`+v+`]}`)
	}
	// Every byte at every offset of a word, since strings are read by the word.
	for c := range 256 {
		for at := range 9 {
			text := []byte("abcdefghi")
			text[at] = byte(c)
			lines = append(lines, `{"type":"assistant","m":"`+string(text)+`"}`)
		}
	}
	// Every place a line could be cut off.
	whole := `{"type":"user","isSidechain":false,"turnOrigin":"human","n":[1.5e3,{"a":null}],"m":"\u00e9 \"","timestamp":"2026-12-07T11:00:00Z"}`
	for i := range whole {
		lines = append(lines, whole[:i])
	}
	return lines
}

func fixtureLines(tb testing.TB) [][]byte {
	tb.Helper()
	files, err := filepath.Glob(filepath.Join("testdata", "*.jsonl"))
	if err != nil || len(files) == 0 {
		tb.Fatalf("fixtures: %v, %v", files, err)
	}
	var lines [][]byte
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			tb.Fatal(err)
		}
		lines = append(lines, bytes.Split(bytes.TrimSuffix(data, []byte("\n")), []byte("\n"))...)
	}
	return lines
}

func TestProjectorMatchesDecoder(t *testing.T) {
	var p projector
	for _, l := range projectLines() {
		wantSame(t, &p, []byte(l))
	}
	for _, l := range fixtureLines(t) {
		wantSame(t, &p, l)
	}
}

// A field added to entry but not to trackedNames would be dropped before the
// decoder saw it, and read as missing on every line.
func TestTrackedNamesAreEntrysFields(t *testing.T) {
	var want, got []string
	for f := range reflect.TypeFor[entry]().Fields() {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "" {
			name = f.Name
		}
		want = append(want, name)
	}
	for _, n := range trackedNames {
		got = append(got, string(n))
	}
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("trackedNames = %q, entry's fields are %q", got, want)
	}
}

// randomLine builds a line out of the pieces the decoder treats specially,
// and breaks about one in three.
func randomLine(r *rand.Rand) []byte {
	pick := func(from ...string) string { return from[r.Intn(len(from))] }
	str := func() string {
		return `"` + pick("", "user", "human", "assistant", "peer", "user_reject", "config", "typed", "2026-12-07T11:00:00Z", `\u0075ser`, "h\u00e9", "\xff", `a\"b`, `\\`, strings.Repeat("text ", r.Intn(20))) + `"`
	}
	var value func(depth int) string
	value = func(depth int) string {
		switch n := r.Intn(10); {
		case n < 5 || depth > 3:
			return str()
		case n < 7:
			return pick("true", "false", "null", "0", "-1.5e3", "12")
		case n < 8:
			return "[" + value(depth+1) + pick("", ","+value(depth+1)) + "]"
		default:
			return `{"` + pick("kind", "source", "reasonType", "grantScope", "body", "Kind", `\u006bind`) + `":` + value(depth+1) + "}"
		}
	}
	names := []string{"type", "isSidechain", "turnOrigin", "promptSource", "origin", "entrypoint", "permissionDecision", "timestamp",
		"Type", "TIMESTAMP", "i\u017fSidechain", `\u0074ype`, `turn\u004frigin`, "message", "uuid", "turn_origin", "typ", "\xff"}
	var b strings.Builder
	b.WriteString("{")
	for i, n := 0, r.Intn(8); i < n; i++ {
		if i > 0 {
			b.WriteString(pick(",", ",", ",", " , "))
		}
		// A right value for the field about half the time, so that lines
		// that decode are common enough to matter.
		switch name := pick(names...); {
		case r.Intn(2) == 0:
			b.WriteString(pick(`"type":"user"`, `"type":"assistant"`, `"isSidechain":false`, `"turnOrigin":"human"`, `"origin":{"kind":"human"}`,
				`"permissionDecision":{"source":"user_reject"}`, `"permissionDecision":{"source":"user_temporary","grantScope":"once"}`, `"entrypoint":"sdk-ts"`, `"timestamp":"2026-12-07T11:00:00Z"`))
		default:
			b.WriteString(`"` + name + `":` + pick("", " ") + value(0))
		}
	}
	b.WriteString("}")
	line := []byte(b.String())
	switch r.Intn(9) {
	case 0:
		line = line[:r.Intn(len(line))]
	case 1:
		line[r.Intn(len(line))] = byte(r.Intn(256))
	case 2:
		line = append(line, pick("x", "{}", " ", "}")...)
	}
	return line
}

// minFastLines is how many of the 100,000 generated lines the projector has to
// vouch for. It vouched for 74,767 when this was set, and for 74,472 to 75,195
// over seeds 1 to 200, so chance alone doesn't get near the floor. A change to
// randomLine can move the share.
const minFastLines = 70_000

func TestProjectorMatchesDecoderOnGeneratedLines(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	var p projector
	kinds := map[int]int{}
	fast := 0
	for range 100_000 {
		line := randomLine(r)
		_, kind := refTurnOf(line, false)
		kinds[kind]++
		if p.project(bytes.TrimSpace(line)) {
			fast++
		}
		wantSame(t, &p, line)
		if t.Failed() {
			return
		}
	}
	// A line the projector refuses is decoded in full and can't differ, so
	// the comparison means something only while most lines aren't refused.
	if fast < minFastLines {
		t.Errorf("the projector vouched for %d of 100000 generated lines, want at least %d", fast, minFastLines)
	}
	for _, k := range []int{lineOther, lineTurn, lineAnswer} {
		if kinds[k] < 100 {
			t.Errorf("only %d generated lines of kind %d", kinds[k], k)
		}
	}
}

func FuzzProjectorMatchesDecoder(f *testing.F) {
	for _, l := range projectLines() {
		f.Add([]byte(l))
	}
	for _, l := range fixtureLines(f) {
		f.Add(l)
	}
	f.Fuzz(func(t *testing.T, line []byte) {
		var p projector
		wantSame(t, &p, line)
	})
}

// The projector vouches for every captured line and drops its message text.
// Falling back to the full decode would still be right, only slow, so no other
// test would notice.
func TestProjectorCoversFixtures(t *testing.T) {
	var p projector
	for _, l := range fixtureLines(t) {
		if !p.project(l) {
			t.Errorf("decoded in full: %s", l)
		}
		if bytes.Contains(p.kept, []byte(`"message"`)) {
			t.Errorf("kept the message of: %s", l)
		}
	}
}

// refScan is what Scan returned before lines shared a buffer: every line on
// its own, whatever came before it.
func refScan(content []byte) (turns []Turn, answers []time.Time) {
	for len(content) > 0 {
		line, rest, ended := bytes.Cut(content, []byte("\n"))
		content = rest
		n := len(line)
		if ended {
			n++
		}
		if len(line) == 0 {
			continue
		}
		switch turn, kind := refTurnOf(line, n > MaxLine+1); kind {
		case lineTurn:
			turns = append(turns, turn)
		case lineAnswer:
			answers = append(answers, turn.At)
		}
	}
	return turns, answers
}

// Lines of every length share one buffer, and each still reads as it would
// alone, including one cut off by the end of the file.
func TestScanMatchesLineByLine(t *testing.T) {
	pad := func(n int) string { return labels + `,"message":"` + strings.Repeat("m", n) + `"}` }
	exact := func(n int) string { return pad(n - len(pad(0))) }
	var all []string
	for _, l := range projectLines() {
		all = append(all, l, pad(len(all)%300))
	}
	all = append(all, pad(200<<10), labels+"}", pad(64<<10), "", exact(MaxLine), labels+"}", exact(MaxLine+1), labels+"}", exact(3*MaxLine), labels+"}")
	body := strings.Join(all, "\n") + "\n"
	for _, last := range []string{"", labels + "}", labels, exact(MaxLine), exact(MaxLine + 1), exact(MaxLine + 2)} {
		content := body + last
		res, err := Scan(writeTranscript(t, content), int64(len(content)))
		if err != nil {
			t.Fatal(err)
		}
		turns, answers := refScan([]byte(content))
		if len(res.Turns) != len(turns) || len(res.Answers) != len(answers) {
			t.Fatalf("%d turns and %d answers, want %d and %d", len(res.Turns), len(res.Answers), len(turns), len(answers))
		}
		for i := range turns {
			if !sameTurn(res.Turns[i], turns[i]) {
				t.Fatalf("turn %d = %+v, want %+v", i, res.Turns[i], turns[i])
			}
		}
		for i := range answers {
			if !res.Answers[i].Equal(answers[i]) {
				t.Fatalf("answer %d = %v, want %v", i, res.Answers[i], answers[i])
			}
		}
	}
}

// benchTranscript is a transcript of about n bytes shaped like a working
// session's: mostly long tool results and replies full of escaped text, with
// short entries and now and then a prompt between them.
func benchTranscript(n int) []byte {
	const common = `"uuid":"00000000-0000-0000-0000-000000000000","timestamp":"2026-12-07T10:00:09.000Z","userType":"external","cwd":"/work/inst","version":"2.1.332"`
	code := strings.Repeat(`\tif err != nil {\n\t\treturn fmt.Errorf(\"reading the file: %w\", err)\n\t}\n`, 40)
	prose := strings.Repeat("The scan reads the tail of the file and keeps only the labels. ", 40)
	unit := []string{
		`{"parentUuid":"u1","isSidechain":false,"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"` + prose + `"}],"usage":{"input_tokens":12,"output_tokens":345}},` + common + `}`,
		`{"parentUuid":"u1","isSidechain":false,"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"Read","input":{"file_path":"/work/inst/a.go"}}]},` + common + `}`,
		`{"parentUuid":"u1","isSidechain":false,"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"` + code + `"}]},"permissionDecision":{"source":"config"},` + common + `}`,
		`{"type":"progress","data":{"type":"hook_progress","hookEvent":"PostToolUse"},` + common + `}`,
	}
	prompt := `{"isSidechain":false,"type":"user","message":{"role":"user","content":"go on"},` + common + `,"turnOrigin":"human","promptSource":"typed","origin":{"kind":"human"}}`
	var b bytes.Buffer
	for i := 0; b.Len() < n; i++ {
		b.WriteString(unit[i%len(unit)] + "\n")
		if i%200 == 0 {
			b.WriteString(prompt + "\n")
		}
	}
	return b.Bytes()
}

// BenchmarkScan reads a full tail. Its MB/s falls sharply when lines go back to
// being decoded in full.
func BenchmarkScan(b *testing.B) {
	data := benchTranscript(int(MaxRead))
	p := filepath.Join(b.TempDir(), "s.jsonl")
	if err := os.WriteFile(p, data, 0o600); err != nil {
		b.Fatal(err)
	}
	b.SetBytes(MaxRead)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := Scan(p, MaxRead); err != nil {
			b.Fatal(err)
		}
	}
}
