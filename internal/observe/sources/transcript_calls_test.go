package sources

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func cl(v map[string]any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func cPrompt(text string) string {
	return cl(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": text}})
}

func cEnd(model string) string {
	return cl(map[string]any{"type": "assistant", "message": map[string]any{"model": model, "stop_reason": "end_turn",
		"content": []any{map[string]any{"type": "text", "text": "done"}}}})
}

func cCalls(model string, sidechain bool, calls ...[2]string) string {
	var blocks []any
	blocks = append(blocks, map[string]any{"type": "thinking", "thinking": "..."})
	for _, c := range calls {
		blocks = append(blocks, map[string]any{"type": "tool_use", "id": c[0], "name": c[1], "input": map[string]any{}})
	}
	return cl(map[string]any{"type": "assistant", "isSidechain": sidechain,
		"message": map[string]any{"model": model, "stop_reason": "tool_use", "content": blocks}})
}

// cReply is one line of a reply written a block per line: one call, with the
// reply's message id; input nil is an empty input.
func cReply(msgID, id, name string, input any) string {
	if input == nil {
		input = map[string]any{}
	}
	return cl(map[string]any{"type": "assistant", "message": map[string]any{"id": msgID, "model": "claude-opus-5-5", "stop_reason": "tool_use",
		"content": []any{map[string]any{"type": "tool_use", "id": id, "name": name, "input": input}}}})
}

func cResult(id string, isErr bool, content any) string {
	return cl(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": []any{
		map[string]any{"type": "tool_result", "tool_use_id": id, "is_error": isErr, "content": content},
	}}})
}

const interruptedText = "[Tool call interrupted: the session ended before this call's result was recorded, so its outcome is unknown.]"

func writeLines(t *testing.T, lines ...string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "t.jsonl")
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestReadPendingCalls(t *testing.T) {
	const m = "claude-opus-5-5"
	synthetic := cl(map[string]any{"type": "assistant", "message": map[string]any{"model": "<synthetic>", "stop_reason": "stop_sequence",
		"content": []any{map[string]any{"type": "text", "text": "No response requested."}}}})
	bookkeeping := cl(map[string]any{"type": "system", "subtype": "turn_duration"})
	cases := []struct {
		name  string
		lines []string
		want  string // "id:name[:i]" joined by ","
	}{
		{"a clean end of turn", []string{cPrompt("go"), cEnd(m)}, ""},
		{"a prompt last", []string{cEnd(m), cPrompt("next")}, ""},
		{"an unanswered call", []string{cPrompt("go"), cCalls(m, false, [2]string{"t1", "Bash"})}, "t1:Bash"},
		{"an answered call mid-turn", []string{cPrompt("go"), cCalls(m, false, [2]string{"t1", "Bash"}), cResult("t1", false, "ok")}, ""},
		{"one of two calls answered", []string{cCalls(m, false, [2]string{"t1", "Read"}, [2]string{"t2", "Bash"}), cResult("t1", false, "ok")}, "t2:Bash"},
		{"an error result is an answer", []string{cCalls(m, false, [2]string{"t1", "Bash"}), cResult("t1", true, "exit 1")}, ""},
		{"the interrupted marker is no answer", []string{cCalls(m, false, [2]string{"q", "AskUserQuestion"}), cResult("q", true, interruptedText), synthetic}, "q:AskUserQuestion:i"},
		{"the marker as text blocks", []string{cCalls(m, false, [2]string{"q", "ExitPlanMode"}), cResult("q", true, []any{map[string]any{"type": "text", "text": "[Request interrupted by user for tool use]"}})}, "q:ExitPlanMode:i"},
		{"the marker text without is_error is an answer", []string{cCalls(m, false, [2]string{"q", "Bash"}), cResult("q", false, interruptedText)}, ""},
		{"a denied question is answered", []string{cCalls(m, false, [2]string{"q", "AskUserQuestion"}), cResult("q", true, "A question prompt was denied"), cEnd(m)}, ""},
		{"sidechain and bookkeeping lines are passed over", []string{cCalls(m, false, [2]string{"t1", "Task"}), cCalls(m, true, [2]string{"s1", "Bash"}), bookkeeping, "not json"}, "t1:Task"},
		{"the resumed turn after the marker", []string{cCalls(m, false, [2]string{"t1", "Bash"}), cResult("t1", true, interruptedText), synthetic, cPrompt("next"), cEnd(m)}, ""},
		{"no turn line", []string{bookkeeping, "{}"}, ""},
		{"parallel calls a line each, the earlier unanswered", []string{cPrompt("go"),
			cReply("msg_1", "t1", "Bash", nil), cReply("msg_1", "t2", "Read", nil), cResult("t2", false, "ok")}, "t1:Bash"},
		{"parallel calls a line each, both unanswered", []string{cPrompt("go"),
			cReply("msg_1", "t1", "Bash", nil), cReply("msg_1", "t2", "Read", nil)}, "t1:Bash,t2:Read"},
		{"a reply's thinking line shares its id", []string{cPrompt("go"),
			cl(map[string]any{"type": "assistant", "message": map[string]any{"id": "msg_1", "model": m, "content": []any{map[string]any{"type": "thinking", "thinking": "..."}}}}),
			cReply("msg_1", "t1", "Bash", nil), cReply("msg_1", "t2", "Read", nil), cResult("t2", false, "ok")}, "t1:Bash"},
		// Claude Code writes a result inside the reply when a call runs while
		// the reply streams: the call before it is still the reply's.
		{"a sibling's result written inside the reply", []string{cPrompt("go"),
			cReply("msg_1", "t1", "Bash", nil), cReply("msg_1", "t2", "Read", nil), cResult("t2", false, "ok"),
			cReply("msg_1", "t3", "Read", nil), cResult("t3", false, "ok")}, "t1:Bash"},
		{"results inside the reply answer its calls", []string{cPrompt("go"),
			cReply("msg_1", "t1", "Read", nil), cResult("t1", false, "ok"), cReply("msg_1", "t2", "Read", nil)}, "t2:Read"},
		{"a person's prompt inside the walk ends the reply", []string{
			cReply("msg_1", "t0", "Bash", nil), cPrompt("go"), cReply("msg_1", "t1", "Read", nil)}, "t1:Read"},
		{"an earlier reply's calls are not this reply's", []string{cPrompt("go"),
			cReply("msg_0", "t0", "Bash", nil), cResult("t0", false, "ok"), cReply("msg_1", "t1", "Read", nil)}, "t1:Read"},
		{"a meta line is passed over", []string{cCalls(m, false, [2]string{"t1", "Bash"}),
			cl(map[string]any{"type": "user", "isMeta": true, "message": map[string]any{"role": "user", "content": "Caveat: ..."}})}, "t1:Bash"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ReadPendingCalls(writeLines(t, tc.lines...))
			if err != nil {
				t.Fatal(err)
			}
			var parts []string
			for _, c := range got {
				s := c.ID + ":" + c.Name
				if c.Interrupted {
					s += ":i"
				}
				parts = append(parts, s)
			}
			if g := strings.Join(parts, ","); g != tc.want {
				t.Errorf("pending = %q, want %q", g, tc.want)
			}
		})
	}
}

// TestReadPendingCalls_KeepsInput: each pending call carries its input as the
// transcript holds it, and an answered call is left out with its input.
func TestReadPendingCalls_KeepsInput(t *testing.T) {
	lines := []string{cPrompt("go"),
		cReply("msg_1", "t1", "Bash", map[string]any{"command": "rm -rf build/", "description": "Clean"}),
		cReply("msg_1", "t2", "Read", map[string]any{"file_path": "/tmp/x"}),
		cReply("msg_1", "t3", "Write", nil),
		cResult("t2", false, "ok")}
	got, err := ReadPendingCalls(writeLines(t, lines...))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "t1" || got[1].ID != "t3" {
		t.Fatalf("pending = %+v, want t1 and t3", got)
	}
	var in map[string]string
	if err := json.Unmarshal(got[0].Input, &in); err != nil {
		t.Fatalf("input %q doesn't decode: %v", got[0].Input, err)
	}
	if in["command"] != "rm -rf build/" || in["description"] != "Clean" {
		t.Errorf("input = %v, want the call's command and description", in)
	}
	if string(got[1].Input) != "{}" {
		t.Errorf("an empty input reads %q, want {}", got[1].Input)
	}
}

// recordingFile is an open transcript that notes the lowest offset and the
// bytes read from it, and calls onRead before each read.
type recordingFile struct {
	data   []byte
	lowest int64
	bytes  int
	onRead func(f *recordingFile)
}

func (f *recordingFile) ReadAt(p []byte, off int64) (int, error) {
	if f.onRead != nil {
		f.onRead(f)
	}
	f.lowest = min(f.lowest, off)
	n, err := bytes.NewReader(f.data).ReadAt(p, off)
	f.bytes += n
	return n, err
}

func recording(lines ...string) (*recordingFile, int64) {
	data := []byte(strings.Join(lines, "\n") + "\n")
	return &recordingFile{data: data, lowest: int64(len(data))}, int64(len(data))
}

// startup is what Claude Code writes ahead of a session's first reply: one
// line of n bytes that isn't a turn line of its own.
func startup(n int) string {
	return cl(map[string]any{"type": "attachment", "content": strings.Repeat("s", n)})
}

func pendingIDsOf(calls []PendingCall) string {
	var ids []string
	for _, c := range calls {
		ids = append(ids, c.ID)
	}
	return strings.Join(ids, ",")
}

// TestReadPendingCallsReadsFurtherBack: an answer the last TailBytes don't
// settle is found further back, up to PendingMaxBytes.
func TestReadPendingCallsReadsFurtherBack(t *testing.T) {
	half := strings.Repeat("y", TailBytes*2/3)
	question := cReply("msg_1", "q1", "AskUserQuestion", map[string]any{"questions": []any{map[string]any{"question": "Which one?"}}})
	cases := []struct {
		name  string
		lines []string
		want  string
	}{
		{"a question in the first reply behind a large startup", []string{cPrompt("go"), startup(5 * TailBytes), question}, "q1"},
		{"a reply's calls on both sides of the first read", []string{cPrompt("go"),
			cReply("msg_1", "t1", "Bash", map[string]any{"command": half}), cReply("msg_1", "t2", "Read", map[string]any{"path": half})}, "t1,t2"},
		{"a large result between two calls of one reply", []string{cPrompt("go"),
			cReply("msg_1", "t1", "Read", nil), cResult("t1", false, strings.Repeat("r", 2*TailBytes)), cReply("msg_1", "t2", "Bash", nil)}, "t2"},
		{"a last line longer than the first read", []string{cPrompt("go"),
			cReply("msg_1", "t1", "Write", map[string]any{"content": strings.Repeat("x", TailBytes+1024)})}, "t1"},
		{"a call just inside the limit", []string{cPrompt("go"),
			cReply("msg_1", "t1", "Bash", nil), startup(PendingMaxBytes - 2*TailBytes)}, "t1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ReadPendingCalls(writeLines(t, tc.lines...))
			if err != nil {
				t.Fatal(err)
			}
			if ids := pendingIDsOf(got); ids != tc.want {
				t.Errorf("pending = %q, want %q", ids, tc.want)
			}
		})
	}
}

// TestReadPendingCallsReadsOnce: a transcript whose last TailBytes settle the
// answer is read once and no further back.
func TestReadPendingCallsReadsOnce(t *testing.T) {
	f, size := recording(startup(4*TailBytes), cPrompt("go"), cReply("msg_1", "t1", "Bash", nil))
	got, err := pendingFrom(f, size)
	if err != nil || pendingIDsOf(got) != "t1" {
		t.Fatalf("pending = %v, %v; want t1", got, err)
	}
	if f.lowest != size-TailBytes || f.bytes != TailBytes {
		t.Errorf("read %d bytes from offset %d of %d, want one read of the last %d", f.bytes, f.lowest, size, TailBytes)
	}
}

// TestReadPendingCallsFileGrows: a line written after the first read, here the
// answer to the open call, doesn't change the answer.
func TestReadPendingCallsFileGrows(t *testing.T) {
	f, size := recording(cPrompt("go"), startup(3*TailBytes), cReply("msg_1", "t1", "Bash", nil))
	grown := 0
	f.onRead = func(f *recordingFile) {
		// Before the first read past the first TailBytes.
		if f.bytes == TailBytes && grown == 0 {
			f.data = append(f.data, cResult("t1", false, strings.Repeat("a", TailBytes))+"\n"...)
			grown++
		}
	}
	got, err := pendingFrom(f, size)
	if err != nil || pendingIDsOf(got) != "t1" {
		t.Errorf("pending = %v, %v; want t1 as the file stood when it was opened", got, err)
	}
	if grown != 1 {
		t.Fatalf("the file grew %d times, want once", grown)
	}
}

// TestPendingReaderRemembers: an unchanged transcript is answered from the
// last read, whatever the answer was, and a changed one is read again.
func TestPendingReaderRemembers(t *testing.T) {
	var r PendingReader
	p := writeLines(t, cPrompt("go"), cReply("msg_1", "t1", "Bash", nil), startup(PendingMaxBytes))
	key := pendingKey{p, mainChain}
	if _, err := r.Read(p); !errors.Is(err, ErrPendingUnknown) {
		t.Fatalf("err = %v, want ErrPendingUnknown", err)
	}
	first := r.seen[key]
	if _, err := r.Read(p); !errors.Is(err, ErrPendingUnknown) {
		t.Errorf("remembered err = %v, want ErrPendingUnknown", err)
	}
	if r.seen[key] != first {
		t.Error("an unchanged transcript was read again")
	}

	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(cPrompt("next") + "\n" + cReply("msg_2", "t2", "Bash", nil) + "\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if got, err := r.Read(p); err != nil || pendingIDsOf(got) != "t2" {
		t.Errorf("after it grew, pending = %v, %v; want t2", got, err)
	}

	// The same size with another time is read again too.
	second := r.seen[key]
	if err := os.Chtimes(p, time.Now(), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Read(p); err != nil || r.seen[key] == second {
		t.Errorf("a transcript with a new modification time wasn't read again (err %v)", err)
	}

	r.Sweep()
	if r.seen[key] == nil {
		t.Error("a transcript read since the last sweep was forgotten")
	}
	r.Sweep()
	if r.seen[key] != nil {
		t.Error("a transcript no longer read is still remembered")
	}

	// A read that failed is never remembered.
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Read(p); err == nil || errors.Is(err, ErrPendingUnknown) || len(r.seen) != 0 {
		t.Errorf("a missing transcript gave err %v and is remembered as %v", err, r.seen)
	}
}

// BenchmarkReadPendingCalls is what one read costs: settled in the first
// TailBytes, not settled within PendingMaxBytes, and the second one answered
// from memory.
func BenchmarkReadPendingCalls(b *testing.B) {
	write := func(lines ...string) string {
		p := filepath.Join(b.TempDir(), "t.jsonl")
		if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			b.Fatal(err)
		}
		return p
	}
	var small []string
	for i := 0; i < PendingMaxBytes/4096+64; i++ {
		small = append(small, cResult("other", false, strings.Repeat("r", 4096)))
	}
	near := write(append(small, cPrompt("go"), cReply("msg_1", "t1", "Bash", nil))...)
	far := write(append([]string{cReply("msg_1", "t1", "Bash", nil)}, small...)...)
	b.Run("settled in the first read", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			if _, err := ReadPendingCalls(near); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("unknown at the limit", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			if _, err := ReadPendingCalls(far); !errors.Is(err, ErrPendingUnknown) {
				b.Fatal(err)
			}
		}
	})
	b.Run("unknown at the limit, unchanged", func(b *testing.B) {
		var r PendingReader
		for i := 0; i < b.N; i++ {
			if _, err := r.Read(far); !errors.Is(err, ErrPendingUnknown) {
				b.Fatal(err)
			}
		}
	})
}

// TestReadPendingCallsCutTail: when the last PendingMaxBytes don't reach back
// to the last turn's calls, the answer is unknown, never "nothing pending"; a
// cut tail that does reach them is read as usual.
func TestReadPendingCallsCutTail(t *testing.T) {
	big := strings.Repeat("x", PendingMaxBytes+1024)
	half := strings.Repeat("y", PendingMaxBytes*2/3)
	filler := cPrompt(strings.Repeat("z", PendingMaxBytes))
	unknown := []struct {
		name  string
		lines []string
	}{
		{"a last line longer than the part read", []string{cPrompt("go"), cReply("msg_1", "t1", "Write", map[string]any{"content": big})}},
		{"results that push the calls' line out of the part read", []string{cPrompt("go"),
			cl(map[string]any{"type": "assistant", "message": map[string]any{"id": "msg_1", "model": "claude-opus-5-5", "stop_reason": "tool_use", "content": []any{
				map[string]any{"type": "tool_use", "id": "t1", "name": "Read", "input": map[string]any{}},
				map[string]any{"type": "tool_use", "id": "t2", "name": "Read", "input": map[string]any{}},
				map[string]any{"type": "tool_use", "id": "t3", "name": "Bash", "input": map[string]any{}},
			}}}),
			cResult("t1", false, half), cResult("t2", false, half)}},
		{"a reply's lines that start before the part read", []string{cPrompt("go"),
			cReply("msg_1", "t1", "Bash", map[string]any{"command": half}), cReply("msg_1", "t2", "Read", map[string]any{"path": half})}},
	}
	for _, tc := range unknown {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ReadPendingCalls(writeLines(t, tc.lines...))
			if !errors.Is(err, ErrPendingUnknown) {
				t.Errorf("ReadPendingCalls = %v, %v; want ErrPendingUnknown", got, err)
			}
		})
	}
	known := []struct {
		name  string
		lines []string
		want  string
	}{
		{"a clean end after a long history", []string{filler, cPrompt("go"), cEnd("claude-opus-5-5")}, ""},
		{"an unanswered call after a long history", []string{filler, cPrompt("go"), cReply("msg_1", "t1", "Bash", nil)}, "t1"},
	}
	for _, tc := range known {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ReadPendingCalls(writeLines(t, tc.lines...))
			if err != nil {
				t.Fatal(err)
			}
			var ids []string
			for _, c := range got {
				ids = append(ids, c.ID)
			}
			if g := strings.Join(ids, ","); g != tc.want {
				t.Errorf("pending = %q, want %q", g, tc.want)
			}
		})
	}
}

func TestReadPendingCallsRefusesSymlinksAndRelativePaths(t *testing.T) {
	p := writeLines(t, cPrompt("go"))
	link := filepath.Join(t.TempDir(), "link.jsonl")
	if err := os.Symlink(p, link); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPendingCalls(link); err == nil {
		t.Error("read through a symlink")
	}
	if _, err := ReadPendingCalls("t.jsonl"); err == nil {
		t.Error("read a relative path")
	}
	if _, err := ReadPendingCalls(filepath.Join(t.TempDir(), "missing.jsonl")); err == nil {
		t.Error("read a missing transcript")
	}
}

func TestReadFirstModel(t *testing.T) {
	synthetic := cl(map[string]any{"type": "assistant", "message": map[string]any{"model": "<synthetic>"}})
	p := writeLines(t, cPrompt("go"), synthetic, cCalls("claude-haiku-5-5", true, [2]string{"s", "Read"}), cEnd("claude-opus-5-5"), cEnd("claude-sonnet-5-5"))
	if m, err := ReadFirstModel(p); err != nil || m != "claude-opus-5-5" {
		t.Errorf("first model = %q, %v; want claude-opus-5-5", m, err)
	}
	if _, err := ReadFirstModel(writeLines(t, cPrompt("go"))); !errors.Is(err, ErrNoModel) {
		t.Errorf("a transcript with no reply: %v, want ErrNoModel", err)
	}
	// A last line with no newline is still read.
	unterminated := filepath.Join(t.TempDir(), "t.jsonl")
	if err := os.WriteFile(unterminated, []byte(cPrompt("go")+"\n"+cEnd("claude-opus-5-5")), 0o600); err != nil {
		t.Fatal(err)
	}
	if m, err := ReadFirstModel(unterminated); err != nil || m != "claude-opus-5-5" {
		t.Errorf("an unterminated last line: %q, %v; want claude-opus-5-5", m, err)
	}
}

// opening returns lines of hook output, attachments and the opening prompt
// that fill at least n bytes before the first reply, as current Claude Code
// writes them; one names "assistant" in its text without being a reply.
func opening(n int) []string {
	pad := strings.Repeat("x", 8<<10)
	lines := []string{cl(map[string]any{"type": "attachment", "content": "an \"assistant\" mention, not a reply"})}
	for size := 0; size < n; {
		l := cl(map[string]any{"type": "attachment", "attachment": map[string]any{"type": "hook_additional_context", "content": pad}})
		lines = append(lines, l)
		size += len(l) + 1
	}
	return append(lines, cPrompt("go"))
}

func TestReadFirstModelPastTheOldHead(t *testing.T) {
	// Current Claude Code writes the first reply about 300 KiB in; a read
	// of the first 256 KiB found no model there.
	lines := append(opening(320<<10), cEnd("claude-opus-5-5"), cEnd("claude-sonnet-5-5"))
	p := writeLines(t, lines...)
	if info, err := os.Stat(p); err != nil || info.Size() <= 256<<10 {
		t.Fatalf("the opening is too short to test past 256 KiB: %v", err)
	}
	if m, err := ReadFirstModel(p); err != nil || m != "claude-opus-5-5" {
		t.Errorf("first model past 256 KiB = %q, %v; want claude-opus-5-5", m, err)
	}
	// One line larger than the old head is read whole.
	big := cl(map[string]any{"type": "attachment", "content": strings.Repeat("y", 1<<20)})
	if m, err := ReadFirstModel(writeLines(t, big, cEnd("claude-opus-5-5"))); err != nil || m != "claude-opus-5-5" {
		t.Errorf("first model after a 1 MiB line = %q, %v; want claude-opus-5-5", m, err)
	}
}

func TestReadFirstModelStopsAtTheBound(t *testing.T) {
	if testing.Short() {
		t.Skip("writes a transcript larger than FirstModelScanBytes")
	}
	// A reply that only starts past the bound isn't found, and a reply the
	// bound cuts is an incomplete line, not a model.
	reply := cEnd("claude-opus-5-5")
	// filler is one line of exactly n bytes, newline included.
	filler := func(n int) string {
		frame := cl(map[string]any{"type": "attachment", "content": ""})
		return cl(map[string]any{"type": "attachment", "content": strings.Repeat("z", n-len(frame)-1)})
	}
	cases := []struct {
		name   string
		before int // bytes before the reply's line
	}{
		{"a reply the bound cuts", FirstModelScanBytes - len(reply)/2},
		{"a reply past the bound", FirstModelScanBytes},
	}
	for _, c := range cases {
		p := writeLines(t, filler(c.before), reply)
		if _, err := ReadFirstModel(p); !errors.Is(err, ErrNoModel) {
			t.Errorf("%s: %v, want ErrNoModel", c.name, err)
		}
	}
	// The same reply ending just inside the bound is found.
	p := writeLines(t, filler(FirstModelScanBytes-len(reply)-1), reply)
	if m, err := ReadFirstModel(p); err != nil || m != "claude-opus-5-5" {
		t.Errorf("a reply ending at the bound = %q, %v; want claude-opus-5-5", m, err)
	}
}
