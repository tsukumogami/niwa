package cli

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/sessiontranscript"
)

// niwa sessions <target> --last-message: what a dispatched Claude Code
// session said last, read from its transcript at the path stop and retask
// use. A manager reads its worker's last message this way instead of with
// claude logs, which the workspace gate asks about.
//
// The read takes no lock and writes nothing. It opens the transcript the way
// the activity scan does (no symlink, no FIFO, a regular file only) and reads
// at most its last activity.MaxRead bytes, so a session whose last message
// sits further back reads no-message.

// lastMessageMaxText bounds the text the read returns. A longer message keeps
// its end, where a worker's report usually closes, and says it was cut.
const lastMessageMaxText = 64 << 10

// Seams the read goes through. The suite replaces them in TestMain.
var (
	// sessionsPlace places the caller of niwa sessions --last-message
	// against the workspace at root.
	sessionsPlace = func(root string) attribution.Attribution { return callerplace.PlaceWithSessionRecord(root) }
	// lastMessageAccountHome is the home directory the transcript is read
	// under.
	lastMessageAccountHome = callerplace.AccountHome
	// lastMessageOwner is the uid the transcript must be owned by.
	lastMessageOwner = os.Getuid
)

// errNoMessage is a transcript the read found no main-chain assistant text
// in.
var errNoMessage = errors.New("no assistant message in the transcript's last part")

// errNotOwned is a transcript some other account owns, which the read
// doesn't trust to be what the session wrote.
var errNotOwned = errors.New("it isn't owned by the account running niwa")

// lastMessage is a session's last assistant message: the text blocks of one
// message, in order, and the time of its last entry that held text.
type lastMessage struct {
	At   time.Time
	Text string
	Cut  bool
}

// transcriptEntry is the projection of one transcript line the read needs.
// Content is decoded further only for a main-chain assistant entry.
type transcriptEntry struct {
	Type        string `json:"type"`
	IsSidechain bool   `json:"isSidechain"`
	Timestamp   string `json:"timestamp"`
	Message     struct {
		ID      string          `json:"id"`
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

// readLastMessage reads the last main-chain assistant message in the
// transcript at path. Claude Code writes one message over several entries
// that share its id, one content block each, so the text blocks of the
// entries under the last id that held text are joined; thinking and tool
// calls are left out. A subagent's entries (isSidechain) never count.
func readLastMessage(path string) (lastMessage, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return lastMessage{}, activity.ErrNotRegular
		}
		return lastMessage{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return lastMessage{}, err
	}
	if !info.Mode().IsRegular() {
		return lastMessage{}, activity.ErrNotRegular
	}
	// The descriptor's owner, not the path's: the file read is the one
	// checked.
	if st, ok := info.Sys().(*syscall.Stat_t); !ok || int64(st.Uid) != int64(lastMessageOwner()) {
		return lastMessage{}, errNotOwned
	}
	size := info.Size()
	start := max(size-activity.MaxRead, 0)
	r := bufio.NewReaderSize(io.NewSectionReader(f, start, size-start), 64<<10)
	if start > 0 {
		// A tail that starts mid-line drops the partial first line.
		if _, _, err := readTranscriptLine(r); err != nil {
			return lastMessage{}, errNoMessage
		}
	}

	var id string
	var parts []string
	var at time.Time
	found := false
	for {
		line, tooLong, err := readTranscriptLine(r)
		if !tooLong && len(line) > 0 {
			if e, texts, ok := assistantText(line); ok && len(texts) > 0 {
				ts, _ := time.Parse(time.RFC3339Nano, e.Timestamp)
				if found && e.Message.ID != "" && e.Message.ID == id {
					parts = append(parts, texts...)
				} else {
					id, parts = e.Message.ID, texts
				}
				at, found = ts, true
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return lastMessage{}, fmt.Errorf("reading transcript: %w", err)
		}
	}
	if !found {
		return lastMessage{}, errNoMessage
	}
	msg := lastMessage{At: at, Text: cleanMessageText(strings.Join(parts, "\n\n"))}
	if len(msg.Text) > lastMessageMaxText {
		cut := len(msg.Text) - lastMessageMaxText
		for cut < len(msg.Text) && !utf8.RuneStart(msg.Text[cut]) {
			cut++
		}
		msg.Text, msg.Cut = msg.Text[cut:], true
	}
	return msg, nil
}

// readTranscriptLine returns the next line without its newline; a line over
// activity.MaxLine is consumed and reported as tooLong.
func readTranscriptLine(r *bufio.Reader) (line []byte, tooLong bool, err error) {
	var buf []byte
	for {
		chunk, err := r.ReadSlice('\n')
		if !tooLong {
			if len(buf)+len(chunk) > activity.MaxLine+1 {
				tooLong, buf = true, nil
			} else {
				buf = append(buf, chunk...)
			}
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if tooLong {
			return nil, true, err
		}
		return bytes.TrimSuffix(buf, []byte("\n")), false, err
	}
}

// assistantText decodes line and returns its text blocks when it is a
// main-chain assistant entry. ok is false for anything else, a line that
// doesn't decode included.
func assistantText(line []byte) (transcriptEntry, []string, bool) {
	var e transcriptEntry
	if err := json.Unmarshal(line, &e); err != nil || e.Type != "assistant" || e.IsSidechain {
		return transcriptEntry{}, nil, false
	}
	var s string
	if err := json.Unmarshal(e.Message.Content, &s); err == nil {
		if strings.TrimSpace(s) == "" {
			return e, nil, true
		}
		return e, []string{s}, true
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(e.Message.Content, &blocks); err != nil {
		return transcriptEntry{}, nil, false
	}
	var texts []string
	for _, b := range blocks {
		if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
			texts = append(texts, b.Text)
		}
	}
	return e, texts, true
}

// cleanMessageText drops what a terminal would act on rather than show: every
// control character but a newline and a tab, and every format character
// (bidi controls, zero-width characters, the byte order mark, tag
// characters). The line and paragraph separators become newlines. Invalid
// UTF-8 becomes U+FFFD. The text is the session's own and is never
// interpreted; this only keeps it from moving the reader's cursor, reordering
// what they see, or carrying text they can't see.
func cleanMessageText(s string) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		case r == '\u2028' || r == '\u2029':
			return '\n'
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			// Cf holds the bidi controls, the zero-width characters, the
			// byte order mark and the tag characters: none shows, and each
			// can hide text from the reader.
			return -1
		}
		return r
	}, s)
}

// lastMessageCommand prints the last message of the dispatched session c.
// The caller is placed first, so one that may not read the session learns
// nothing more about it. One niwa can't place is refused, also where niwa stop
// and niwa cleanup take it as the person.
func lastMessageCommand(out io.Writer, jsonOut bool, c sessionlist.Candidate, target string) error {
	run := verbSessions + " " + target + " --" + sessionsLastMsgFlag
	if err := lineageRefusal(verbSessions, run, "reads", "nothing was read", c, target, sessionsPlace(c.WorkspaceRoot)); err != nil {
		return err
	}
	if a, err := agent.ParseAgent(c.Agent); err != nil || a != agent.AgentClaude {
		return workerRefuse(verbSessions, target, "agent-unsupported", "only a Claude Code session has a transcript niwa reads")
	}
	if c.InstancePath == "" {
		return workerRefuse(verbSessions, target, clidoc.ReasonNoTranscript, "its session record names no instance, so niwa can't find its transcript")
	}
	claudeDir, err := callerplace.AccountClaudeDir(lastMessageAccountHome, os.Getenv)
	if err != nil {
		return workerRefuse(verbSessions, target, clidoc.ReasonNoTranscript, "niwa reads a transcript only under the account's own home, and %s", err)
	}
	msg, err := readLastMessage(sessionlist.TranscriptPathFor(sessiontranscript.Query{ClaudeDir: claudeDir, Instance: c.InstancePath, SessionID: c.SessionID, Deep: true}))
	switch {
	case errors.Is(err, errNoMessage):
		return workerRefuse(verbSessions, target, clidoc.ReasonNoMessage, "its transcript holds no message from the session in the last %d MiB", activity.MaxRead>>20)
	case err != nil:
		return workerRefuse(verbSessions, target, clidoc.ReasonNoTranscript, "its transcript can't be read: %s", clidocError(err))
	}
	if jsonOut {
		doc := clidoc.SessionMessage{
			Schema:  clidoc.KindSessionMessage,
			Session: sessionlist.Identity(c),
			Text:    msg.Text,
			Cut:     msg.Cut,
		}
		if !msg.At.IsZero() {
			doc.At = msg.At.UTC().Format(time.RFC3339)
		}
		return clidoc.Encode(out, doc)
	}
	if msg.Cut {
		fmt.Fprintf(out, "[the message's first part is cut; the last %d KiB follow]\n", lastMessageMaxText>>10)
	}
	text := msg.Text
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	_, err = io.WriteString(out, text)
	return err
}

// clidocError is err's text for a refusal detail: the path the open names is
// the person's own transcript, and the scrub keeps anything else out.
func clidocError(err error) string {
	if errors.Is(err, errNotOwned) {
		return errNotOwned.Error()
	}
	if errors.Is(err, activity.ErrNotRegular) {
		return "it is not a regular file"
	}
	if errors.Is(err, os.ErrNotExist) {
		return "it doesn't exist"
	}
	if errors.Is(err, os.ErrPermission) {
		return "permission denied"
	}
	return "the read failed"
}
