// Package activity works out when a person was last active in a Claude Code
// session (typed a prompt or answered a permission prompt), from the labels
// Claude Code writes on each transcript entry.
//
// The scan decodes each line into a struct that holds only the labels and the
// timestamp, so message text (`message`, `origin.body`) is never kept and
// can't reach any output. A projector (project.go) drops most of that text
// before the decoder runs, since having the decoder step over it is most of
// what a scan would cost. Two things are read of a `message` on a user entry
// that carries no label: the kind of its content (shape) and whether its text
// starts with a command tag (commandOn). Of a system entry's `content` only the
// second is. Of a person-labelled entry's `message` the digest of its text is
// taken (turnDigest), and the text dropped.
// The scan reads at most the last MaxRead bytes of a transcript, opens it
// without following a symlink and without blocking on a FIFO, and refuses
// anything but a regular file: it runs inside lock-free reads like niwa
// sessions, which must neither hang nor follow a path some other process
// planted.
//
// What the labels say, as captured from live sessions (testdata/README.md has
// the fixtures): a person's typing, whether at a terminal or through Remote
// Control, is turnOrigin "human" with origin.kind "human"; a keep-alive
// self-wake is turnOrigin "scheduled"; messages from other sessions are
// "peer", task notifications "task_notification", and the harness's own
// prompts "system" or "sdk". Tool results carry no labels, but the one that
// follows a permission prompt carries permissionDecision.source, which is
// "user_temporary" or "user_reject" when a person answered the prompt and
// "config" or "hook" when a setting, the permission mode or a hook did. In a
// session hosted through the SDK an answer counts as a person's by a rule of
// its own (personAnswered). A compaction's summary (isCompactSummary) copies
// the turnOrigin of the turn that was running, and is nobody's turn whatever
// it says.
package activity

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"
)

const (
	// MaxRead is the most of a transcript one read looks at: its tail.
	MaxRead int64 = 8 << 20
	// MaxLine is the longest line the scan decodes. A longer one is
	// unreadable, and an unreadable line is never a person's turn.
	MaxLine = 1 << 20
	// FutureSlack is how far past the time of the read a turn may be dated
	// and still count. A turn dated later is ignored, so a forged timestamp
	// can't pin the activity ahead.
	FutureSlack = time.Minute
	// firstDated is how many of the first dated lines a scan read
	// QuietBeyondRead goes by (Result.FirstDated). With more than one, a line
	// with a wrong old time, or a short run of them, doesn't make what the
	// read didn't reach look old. It is small because only lines near the
	// start of the read say how late the part before it may run: each later
	// line counted makes that part look newer than it is. When every one of
	// the ten has a wrong old time, the read is taken as old: nothing in it
	// says otherwise.
	firstDated = 10
)

// ErrNotRegular is returned for a transcript path that is a symlink, a FIFO,
// a directory or anything else but a regular file.
var ErrNotRegular = errors.New("transcript is not a regular file")

// The labels a person's turn carries.
const labelHuman = "human"

// personDecisionPrefix begins every permissionDecision.source a person's
// answer to a permission prompt carries: user_temporary for an approval,
// user_reject for a refusal. personAnswered has the rule for an SDK entry.
const personDecisionPrefix = "user_"

// What personAnswered looks for in an entry of a session hosted through the
// SDK.
const (
	sdkEntrypointPrefix = "sdk-"
	sdkAnswerSource     = "user_temporary"
	sdkAnswerScope      = "once"
)

// Turn is one prompt-bearing main-chain user entry. Readable is false for a
// line that couldn't be decoded or was over MaxLine; such a line carries no
// time and is never a person's.
type Turn struct {
	At       time.Time
	Human    bool
	Readable bool
	// Text is the TextDigest of a person-labelled turn's text, empty when its
	// message isn't one text and for every other turn.
	Text string
}

// Possible is an entry that is a person's turn or answer, or may be one: a
// human-labelled turn, a line that can't be read, a prompt with no usable
// time whatever its labels say, a person's answer to a permission prompt
// (personAnswered), or a slash command or compaction a person may have sent
// (command.go). It holds what bounds when the entry was written. Any other
// dated turn whose labels name nobody, or something other than a person, isn't
// one.
type Possible struct {
	// At is the entry's own time, zero when it has none.
	At time.Time
	// Turn is the entry's index in Result.Turns, -1 for an answer or a
	// command.
	Turn int
	// Command is whether the entry is a command or a compaction, which nothing
	// on it says a person sent.
	Command bool
	// Opening is whether such a command is the first prompt of a transcript
	// read from its start: the one the session was launched with, or one a
	// person typed first in it. Nothing tells the two apart, and neither counts.
	Opening bool
	// After and By are the times of the last dated line before the entry and
	// the first dated line after it, of any kind, each zero when there is
	// none. A line dated more than FutureSlack after the scan ran is passed
	// over: it bounds nothing.
	After, By time.Time
}

// Result is what one scan found.
type Result struct {
	Turns []Turn
	// Answers are the times of main-chain entries that record a person
	// answering a permission prompt, in file order. They aren't prompts: no
	// ledger entry claims one, and PersonTyped never reads them.
	Answers []time.Time
	// Size is the transcript's size when it was opened.
	Size int64
	// Start is the offset the read began at: 0 for a whole read, Size minus
	// the read's limit otherwise. Every byte from Start to Size was read.
	Start int64
	// Doubts are the lines that might have been a person's turn or answer and
	// that nothing on them settles (see Doubt), in file order. Released reads
	// them, as does the observer's check that a session ran after a retask's
	// stop. Resolve, Unattributed, MaybeNewer, LatestDoubt and QuietBeyondRead
	// don't. A system entry is never one, so a command or compaction written as
	// one is only in Possible.
	Doubts []Doubt
	// Possible are the entries that are or may be a person's, in file order.
	// MaybeNewer and QuietBeyondRead read them.
	Possible []Possible
	// Modified is when the transcript was last written, from the same read of
	// the file's metadata as Size. A line's own time can still be later, when
	// the clock or the file's time was changed (see Possible.latest).
	Modified time.Time
	// FirstAt is the time of the first dated line the scan could decode,
	// whatever kind of line it is; zero when there is none.
	FirstAt time.Time
	// FirstDated are the times of the first dated lines the scan could decode,
	// FirstAt the first of them: at most firstDated, and fewer when the scan
	// read fewer.
	FirstDated []time.Time
	// Whole is true when the scan read the transcript from its first byte,
	// so the first human-labelled turn in Turns is the transcript's opening
	// turn, unless Continued or OpenedUnlabelled says otherwise, and an empty
	// result means no turn exists at all.
	Whole bool
	// Continued is true when a compaction summary comes before the first
	// human-labelled turn. In a whole read, that turn is then not the opening
	// turn. It means nothing for a read that isn't whole.
	Continued bool
	// OpenedUnlabelled is true when a prompt with no label comes before the
	// first human-labelled turn of a whole read: a slash command, or any other
	// one Claude Code didn't mark as its own. The turn is then not the opening
	// turn. Always false for a read that isn't whole.
	OpenedUnlabelled bool
}

// entry is the projection a transcript line is decoded into. It holds the
// labels, what says who answered a permission prompt and the timestamp, and no
// message text. A new field also goes in
// trackedNames (project.go), or the projector drops it before the decoder runs.
// `message` stays out of both, since it is most of a line: holdsToolResult
// reads its kind from the line, for the entries that need it.
type entry struct {
	Type             string `json:"type"`
	IsSidechain      bool   `json:"isSidechain"`
	IsCompactSummary bool   `json:"isCompactSummary"`
	TurnOrigin       string `json:"turnOrigin"`
	PromptSource     string `json:"promptSource"`
	Origin           struct {
		Kind string `json:"kind"`
	} `json:"origin"`
	Entrypoint         text `json:"entrypoint"`
	PermissionDecision struct {
		Source     string  `json:"source"`
		ReasonType present `json:"reasonType"`
		GrantScope text    `json:"grantScope"`
	} `json:"permissionDecision"`
	Timestamp string `json:"timestamp"`
}

// text is a JSON string, or "" for a value of any other type. A plain string
// field would fail the whole line on one, and make it unreadable.
type text string

// UnmarshalJSON never fails.
func (t *text) UnmarshalJSON(data []byte) error {
	var s string
	if json.Unmarshal(data, &s) != nil {
		s = ""
	}
	*t = text(s)
	return nil
}

// present is whether a member is there, whatever its value, null included.
type present bool

// UnmarshalJSON never fails.
func (p *present) UnmarshalJSON([]byte) error {
	*p = true
	return nil
}

// personAnswered reports whether an entry's permissionDecision is a person's
// answer to a permission prompt. In an entry whose entrypoint starts with
// sdk-, it is when source is user_temporary, reasonType is absent and
// grantScope is once; a reasonType of null is there, so it isn't absent. In an
// entry with any other entrypoint, or none, it is when source begins with
// user_. The rule is applied to each entry by its own members. judge and
// isDoubt both ask it, so they read an answer the same way.
func personAnswered(e entry) bool {
	d := e.PermissionDecision
	if strings.HasPrefix(string(e.Entrypoint), sdkEntrypointPrefix) {
		return d.Source == sdkAnswerSource && !bool(d.ReasonType) && d.GrantScope == sdkAnswerScope
	}
	return strings.HasPrefix(d.Source, personDecisionPrefix)
}

// Scan reads the transcript at path and returns its prompt-bearing
// main-chain user turns, in file order. It reads at most the last maxBytes;
// a tail that starts mid-line drops the partial first line.
func Scan(path string, maxBytes int64) (Result, error) {
	return scanAt(path, maxBytes, time.Now())
}

// scanAt is Scan run at now, which only decides the dated lines too far ahead
// to bound a Possible entry.
func scanAt(path string, maxBytes int64, now time.Time) (Result, error) {
	return scanWith(path, maxBytes, now, func() error { return nil })
}

// scanWith is scanAt that asks check before each part of the transcript it
// reads, and stops with the error check returns.
func scanWith(path string, maxBytes int64, now time.Time, check func() error) (Result, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return Result{}, ErrNotRegular
		}
		return Result{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return Result{}, err
	}
	if !info.Mode().IsRegular() {
		return Result{}, ErrNotRegular
	}
	size := info.Size()
	res := Result{Size: size, Whole: size <= maxBytes, Modified: info.ModTime()}

	start := int64(0)
	if !res.Whole {
		start = size - maxBytes
	}
	res.Start = start
	r := bufio.NewReaderSize(checkedReader{io.NewSectionReader(f, start, size-start), check}, 64<<10)
	if start > 0 {
		// The tail starts mid-file. Its first line is whole only when the
		// byte before it ends a line; otherwise it's the end of a line the
		// read can't see, and it's dropped.
		var prev [1]byte
		if _, err := f.ReadAt(prev[:], start-1); err != nil {
			return Result{}, fmt.Errorf("reading transcript: %w", err)
		}
		if prev[0] != '\n' {
			if err := skipLine(r); err != nil {
				if errors.Is(err, io.EOF) {
					return res, nil
				}
				return Result{}, fmt.Errorf("reading transcript: %w", err)
			}
		}
	}

	var (
		buf  []byte
		proj projector
		// last is the last dated line so far that can bound an entry, and
		// open counts the entries at the end of res.Possible that none has
		// followed yet.
		last time.Time
		open int
		// begun is whether a prompt, an answer or a compaction came before:
		// a command after one isn't what the session was launched with. An
		// entry nothing labels may be a prompt, unless Claude Code marked it
		// as its own, as it does the caveat it writes before a command.
		begun bool
		// labelled is whether a human-labelled turn came before.
		labelled bool
	)
	limit := now.Add(FutureSlack)
	possible := func(p Possible) {
		p.After = last
		res.Possible = append(res.Possible, p)
		open++
	}
	for {
		line, tooLong, err := readLine(r, &buf)
		if len(line) > 0 || tooLong {
			e, ok := decodeLine(&proj, line, tooLong)
			at := lineTime(e, ok)
			if res.FirstAt.IsZero() {
				res.FirstAt = at
			}
			if !at.IsZero() && len(res.FirstDated) < firstDated {
				res.FirstDated = append(res.FirstDated, at)
			}
			bounds := usable(at, limit)
			if bounds {
				for ; open > 0; open-- {
					res.Possible[len(res.Possible)-open].By = at
				}
			}
			t, kind := judge(e, ok)
			switch kind {
			case lineTurn:
				if t.Human {
					t.Text = turnDigest(line)
				}
				res.Turns = append(res.Turns, t)
				if t.Human || !t.Readable {
					possible(Possible{At: t.At, Turn: len(res.Turns) - 1})
				}
			case lineAnswer:
				res.Answers = append(res.Answers, t.At)
				possible(Possible{At: t.At, Turn: -1})
			case lineUndatedAnswer:
				possible(Possible{Turn: -1})
			case lineSummary:
				if !slices.ContainsFunc(res.Turns, func(t Turn) bool { return t.Human }) {
					res.Continued = true
				}
			}
			doubt := res.noteDoubt(&proj, line, e, ok)
			command := noCommand
			if kind == lineOther && (doubt || e.Type == "system") {
				command = commandOn(line, e)
			}
			if command == typedCommand || command == askedCompaction {
				possible(Possible{At: at, Turn: -1, Command: true, Opening: command == typedCommand && res.Whole && !begun})
			}
			// opens says that a prompt with no label here would be the first one
			// found before the first human-labelled turn of a transcript read from
			// its start, and unlabelled that this entry is a prompt with no label. An
			// entry that isn't a command is decoded once more to look for the
			// marks, so unlabelled is worked out only where the answer still
			// changes something, and is false everywhere else.
			opens := res.Whole && !labelled && !res.OpenedUnlabelled
			unlabelled := kind == lineOther && (!begun || opens) &&
				(command == typedCommand || doubt && !markedLine(line))
			res.OpenedUnlabelled = res.OpenedUnlabelled || opens && unlabelled
			labelled = labelled || t.Human
			begun = begun || kind != lineOther || command != noCommand || unlabelled
			if bounds {
				last = at
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return res, nil
			}
			return Result{}, fmt.Errorf("reading transcript: %w", err)
		}
	}
}

// skipLine discards everything up to and including the next newline.
func skipLine(r *bufio.Reader) error {
	for {
		_, err := r.ReadSlice('\n')
		if err == nil {
			return nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return err
		}
	}
}

// readLine returns the next line without its newline. A line over MaxLine is
// consumed but not returned: tooLong is set and line is nil. The line is in
// buf, which the next call reuses, so it's valid only until then.
func readLine(r *bufio.Reader, buf *[]byte) (line []byte, tooLong bool, err error) {
	*buf = (*buf)[:0]
	for {
		chunk, err := r.ReadSlice('\n')
		if !tooLong {
			if len(*buf)+len(chunk) > MaxLine+1 {
				tooLong = true
			} else {
				*buf = append(*buf, chunk...)
			}
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if tooLong {
			return nil, true, err
		}
		return bytes.TrimSuffix(*buf, []byte("\n")), false, err
	}
}

// lineTime is when a line of any kind was written, zero when it couldn't be
// decoded or carries no time.
func lineTime(e entry, ok bool) time.Time {
	if !ok {
		return time.Time{}
	}
	at, err := time.Parse(time.RFC3339Nano, e.Timestamp)
	if err != nil {
		return time.Time{}
	}
	return at
}

// What judge found on a line.
const (
	// lineOther is anything else: neither a prompt with a label nor a person's
	// answer. A prompt with no label is one.
	lineOther = iota
	// lineTurn is a prompt-bearing main-chain user entry, or a line that
	// couldn't be read and might have been one.
	lineTurn
	// lineAnswer is a main-chain entry recording a person's answer to a
	// permission prompt; the Turn carries only its time.
	lineAnswer
	// lineUndatedAnswer is such an answer with no usable time.
	lineUndatedAnswer
	// lineSummary is a main-chain compaction summary, which is nobody's turn.
	lineSummary
)

// decodeLine decodes one line. ok is false for a line that can't be decoded or
// was too long to try; a blank line is an entry with nothing in it.
func decodeLine(p *projector, line []byte, tooLong bool) (e entry, ok bool) {
	if tooLong {
		return entry{}, false
	}
	if line = bytes.TrimSpace(line); len(line) == 0 {
		return entry{}, true
	}
	e, err := p.decode(line)
	if err != nil {
		return entry{}, false
	}
	return e, true
}

// judge says what a decoded line is. A line that can't be decoded,
// or was too long to try, is kept as an unreadable turn: it might have been a
// prompt, and whatever it was it isn't counted as a person's.
func judge(e entry, ok bool) (Turn, int) {
	if !ok {
		return Turn{}, lineTurn
	}
	if e.Type != "user" || e.IsSidechain {
		return Turn{}, lineOther
	}
	// Claude Code writes a compaction's summary as a user entry labelled like
	// the turn it interrupted, so its turnOrigin says nothing about who wrote
	// it. The interrupted turn has an entry of its own.
	if e.IsCompactSummary {
		return Turn{}, lineSummary
	}
	// A prompt judged here carries at least one origin label. One with none
	// is lineOther, and scanAt looks at it again. A tool result carries none,
	// though one that follows a permission prompt says who answered it.
	if e.TurnOrigin == "" && e.PromptSource == "" && e.Origin.Kind == "" {
		if !personAnswered(e) {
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

// isHuman reports whether an entry's labels say a person typed it: its
// turnOrigin, or origin.kind on builds that write no turnOrigin.
func isHuman(e entry) bool {
	if e.TurnOrigin != "" {
		return e.TurnOrigin == labelHuman
	}
	return e.Origin.Kind == labelHuman
}

// The states Resolve returns, matching the facts document's words.
const (
	StateAt      = "at"
	StateNone    = "none"
	StateUnknown = "unknown"

	ReasonBeyondRead     = "beyond-read"
	ReasonAmbiguousClaim = "ambiguous-claim"
)

// ClaimWindow is how long after a ledger entry the human-labelled turn it
// recorded may be dated. The turn a launch writes lands 0.6 to 6 seconds
// after it (testdata/README.md); the window leaves room for a slow start
// without reaching far into a person's own typing.
const ClaimWindow = 120 * time.Second

// OwnPromptWindow is how soon after any program's ledger entry a claimed turn
// has to be dated for MaybeNewer to take it as the program's own prompt. It is
// much shorter than ClaimWindow, since a prompt lands within 6 seconds and a
// claim is wrong when the prompt never reached the transcript and a person
// typed next. A person who types within it after such a prompt is missed.
// ownCommands uses it too: how soon after a program's entry a command has to be
// dated to be the program's own, and a turn to be what the entry sent instead.
const OwnPromptWindow = 30 * time.Second

// Activity is when a person was last active: At with StateAt, Reason with
// StateUnknown. Unattributed returns the same shape for the latest
// unattributed turn.
//
// MaybeAt is what MaybeNewer found beside a person's activity, whatever its
// state: a person may have been active as late as then. Zero when nothing says
// so. Resolve and Unattributed leave it zero; their caller sets it.
//
// DoubtAt is when the turn in doubt was, beside an activity that is an
// ambiguous claim: what LatestDoubt found for a person's, and what
// LatestUnattributedDoubt found for an unattributed one. Zero for every other
// activity. The caller sets it too, and only the wake pass's quiet period and
// the observer read it. It has nothing to do with Result.Doubts, the lines no
// label settles.
//
// LedgerUnread is set on an ambiguous claim that the caller answered because
// the session's state file couldn't be read. Any typed turn could be niwa's
// then, and none is shown to be in doubt. Only the observer reads it.
type Activity struct {
	State        string
	At           time.Time
	Reason       string
	MaybeAt      time.Time
	DoubtAt      time.Time
	LedgerUnread bool
}

// Entry is one session-state ledger entry as the claim reads it: when a
// program was about to put a prompt into the transcript, and whether the
// entry is an outside-resume one, which niwa's resume hook writes on every
// resume whoever started it.
//
// A program's entry (a retask, a watch continuation, a resume, an observer's
// wake) claims a turn as the program's. An outside-resume entry that pairs
// with an earlier niwa entry (claim) is the hook firing for that entry's
// relaunch: it claims no turn of its own, and the turn the earlier entry
// claimed reads unattributed instead of the program's, so one relaunch
// claims one turn. An outside-resume entry on its own claims the next turn
// as unattributed. An unattributed turn isn't a person's: niwa can't tell
// who resumed the session.
//
// An EvictedThrough entry stands for outside-resume entries the ledger
// dropped without proof that no turn rested on them, the newest dated At:
// it claims no turn of its own, and every turn no other entry claims, dated
// at or before At plus ClaimWindow, reads unattributed.
//
// Deliberate marks an entry somebody's own command wrote (niwa retask, niwa
// resume) rather than a program acting by itself. It changes no claim; only
// Released reads it.
type Entry struct {
	At             time.Time
	OutsideResume  bool
	EvictedThrough bool
	Deliberate     bool
}

// ProgramEntries is the entries of programs that put a prompt in at each of
// times: none of them an outside-resume entry.
func ProgramEntries(times ...time.Time) []Entry {
	entries := make([]Entry, len(times))
	for i, at := range times {
		entries[i] = Entry{At: at}
	}
	return entries
}

// Resolve works out the activity a scan shows at time now. A person's turn is
// a readable human-labelled turn that isn't the transcript's opening turn and
// isn't dated more than FutureSlack after now. The opening turn is the first
// human-labelled turn of a transcript read from its start: in a session niwa
// dispatched it is the dispatch prompt, which Claude Code labels exactly like
// typing. It isn't the opening turn, and counts, when a compaction summary
// comes before it (Result.Continued) or a prompt with no label does
// (Result.OpenedUnlabelled). The opening turn's line is never
// unreadable for length: a command-line argument is capped well under MaxLine.
//
// ledger is when programs put prompts of their own into the transcript (the
// session-state ledger's entries: niwa's retasks, watch continuations and
// resumes, and an outside observer's) and when a session was resumed (the
// outside-resume entries; see Entry for how they pair). Claude Code labels
// those prompts like typing too, so each claiming entry, oldest first, claims
// the first unclaimed candidate turn dated at or after it and no later than
// ClaimWindow after it, one turn per entry, and a claimed turn isn't a
// person's, whether it reads as the program's or unattributed. An entry whose
// window passed with nothing in it claims nothing later. When one entry's
// window holds two or more candidate turns the read can't tell which is the
// program's, so if the latest unclaimed turn is one of them the activity is
// unknown (ambiguous-claim) rather than a guess.
//
// A person answering a permission prompt is active too. Those answers aren't
// prompts, so no ledger entry claims one: the latest answer not dated more
// than FutureSlack after now counts as it stands, and the activity is the
// later of it and the latest person's turn. An answer newer than an
// ambiguous turn settles the read, since a person was active after it.
//
// With no person's turn or answer in reach, the activity is none when the
// whole transcript was read, and unknown (beyond-read) when the turn could
// sit in the part the read didn't reach. An answer in the tail is newer than
// anything outside it, so it gives the activity even then.
func Resolve(res Result, now time.Time, ledger ...Entry) Activity {
	answer, answered := latestAnswer(res, now)
	turns := candidates(res, now)
	claimed, ambiguous, _ := claim(turns, ledger)
	for i := len(turns) - 1; i >= 0; i-- {
		if claimed[i] {
			continue
		}
		at := turns[i].at
		if answered && answer.After(at) {
			return Activity{State: StateAt, At: answer}
		}
		if ambiguous[i] {
			return Activity{State: StateUnknown, Reason: ReasonAmbiguousClaim}
		}
		return Activity{State: StateAt, At: at}
	}
	if answered {
		return Activity{State: StateAt, At: answer}
	}
	if res.Whole {
		return Activity{State: StateNone}
	}
	return Activity{State: StateUnknown, Reason: ReasonBeyondRead}
}

// Unattributed works out when the latest unattributed turn was, at time now:
// the latest candidate turn an outside-resume entry claimed, by itself or
// through the entry it paired with (see Entry). It is at with that turn's
// time; unknown with ambiguous-claim when that turn sits in a window holding
// two or more candidate turns, since which of them the resume carried can't
// be told; none when the whole transcript was read and no turn is
// unattributed; and unknown with beyond-read when one could sit in the part
// the read didn't reach. Answers to permission prompts are never turns, so
// they play no part.
func Unattributed(res Result, now time.Time, ledger ...Entry) Activity {
	turns := candidates(res, now)
	claimed, ambiguous, unattributed := claim(turns, ledger)
	latest := -1
	for i := range turns {
		if claimed[i] && unattributed[i] && (latest < 0 || !turns[i].at.Before(turns[latest].at)) {
			latest = i
		}
	}
	switch {
	case latest >= 0 && ambiguous[latest]:
		return Activity{State: StateUnknown, Reason: ReasonAmbiguousClaim}
	case latest >= 0:
		return Activity{State: StateAt, At: turns[latest].at}
	case res.Whole:
		return Activity{State: StateNone}
	}
	return Activity{State: StateUnknown, Reason: ReasonBeyondRead}
}

// Checkpoint is an activity a writing command resolved earlier: the latest
// person's activity it found (nil for none), the latest unattributed turn it
// found (nil for none) and the transcript's size when it scanned it.
type Checkpoint struct {
	LastPersonAt       *time.Time
	LastUnattributedAt *time.Time
	ScannedSize        int64
}

// ApplyCheckpoint settles a beyond-read activity from a checkpoint. It
// applies only when a is unknown with beyond-read (no person's turn or answer
// in the tail) and the tail reaches back to the checkpoint's size: everything
// the checkpoint didn't see was read now, and it held no turn or answer that
// counts as a person's, so the latest that counts is the checkpoint's. An entry
// there that may be a person's is MaybeNewer's to report. A checkpoint past the
// transcript's size (the transcript was replaced or cut) or before the tail
// (the transcript grew past it by more than the read) leaves a as it is, as
// does any other activity: a person found in the tail is newer than the
// checkpoint, and an ambiguous claim stays ambiguous.
func ApplyCheckpoint(a Activity, res Result, cp *Checkpoint) Activity {
	if cp == nil || a.State != StateUnknown || a.Reason != ReasonBeyondRead {
		return a
	}
	if cp.ScannedSize < res.Start || cp.ScannedSize > res.Size {
		return a
	}
	return checkpointFact(cp.LastPersonAt)
}

// QuietBeyondRead reports whether a, the person's activity resolved from the
// scan res, is unknown only because the person's turn could sit before the part
// the scan read, and any such turn is at least within old at now. A line dated
// exactly within ago is old enough. a may also be the unattributed activity of
// the same scan (Unattributed): what makes this false covers both.
//
// It relies on a transcript's lines being in time order, so that everything
// the scan didn't reach was written no later than the first dated lines it did.
// It goes by the latest of those (Result.FirstDated), since one may carry a
// wrong old time, and passes over a later one dated ahead of now, which says
// nothing. It is false when no line it read is dated, when the very first one
// is dated after now, and for every other activity: a known one, an
// ambiguous claim, or a transcript that couldn't be read. It says nothing of
// when the turn was, so an activity it settles is still unknown.
//
// It is also false when the part that was read holds an entry that is or may be
// a person's (Result.Possible) and may have been written within that time
// (latest), whether or not a ledger entry claimed it. A claim can be wrong
// here: when the read starts between a program's turn and a person's, the
// entry for the first claims the second. So a program's own recent turn makes
// it false too.
func QuietBeyondRead(res Result, a Activity, now time.Time, within time.Duration) bool {
	if a.State != StateUnknown || a.Reason != ReasonBeyondRead {
		return false
	}
	old := func(at time.Time) bool { return !at.IsZero() && !now.Before(at.Add(within)) }
	for _, p := range res.Possible {
		if !old(p.latest(res.Modified, now)) {
			return false
		}
	}
	for _, at := range res.FirstDated {
		if usable(at, now.Add(FutureSlack)) && !old(at) {
			return false
		}
	}
	return old(res.FirstAt)
}

// MaybeNewer is the latest time a person may have been active that a, the
// person's activity at now, doesn't count: the latest time (Possible.latest)
// any entry it passed over may have been written. Those are the lines that
// can't be read, the turns and answers with no time or dated more than
// FutureSlack after now, and the turns a ledger entry claimed, unless the turn
// is dated within OwnPromptWindow after a program's entry. Any program's entry
// will do, not only the one that claimed the turn: an entry whose prompt never
// arrived claims the next prompt sent within ClaimWindow of it. A command or
// compaction (Possible.Command) is one too, unless it opened the transcript or
// a program sent it (ownCommands). It is zero when there is no such entry, and
// when a is a known time and no such entry may be newer. a is taken after any
// checkpoint, which doesn't settle these entries.
//
// The time stays put as now moves on, unless a line is written or now reaches
// a time that was ahead of it, so a caller that waits a fixed period from it
// waits no longer than that.
func MaybeNewer(res Result, a Activity, now time.Time, ledger ...Entry) time.Time {
	settled := make([]bool, len(res.Turns))
	if i := openingTurn(res); i >= 0 {
		settled[i] = true
	}
	turns := candidates(res, now)
	claimed, _, _, by := claimBy(turns, ledger)
	for i, t := range turns {
		own := slices.ContainsFunc(ledger, func(e Entry) bool {
			return !e.OutsideResume && !e.EvictedThrough && !t.at.Before(e.At) && t.at.Sub(e.At) <= OwnPromptWindow
		})
		settled[t.index] = !claimed[i] || own
	}
	limit := now.Add(FutureSlack)
	ownCommand := ownCommands(res, limit, ledger, by)
	var latest time.Time
	for i, p := range res.Possible {
		var ruledOut bool
		switch {
		case p.Command:
			ruledOut = p.Opening || ownCommand[i]
		case p.Turn >= 0:
			ruledOut = settled[p.Turn]
		default:
			ruledOut = usable(p.At, limit)
		}
		if ruledOut {
			continue
		}
		if at := p.latest(res.Modified, now); at.After(latest) {
			latest = at
		}
	}
	if a.State == StateAt && !latest.After(a.At) {
		return time.Time{}
	}
	return latest
}

// LatestDoubt is the latest time a person may have typed the turn that makes
// a, the person's activity at now, an ambiguous claim. It is zero for every
// other activity.
//
// It is the time of the latest unclaimed turn, or of a later turn a ledger
// entry claimed when the two are in doubt together: every turn from the
// unclaimed one on is ambiguous and dated within ClaimWindow of the one
// before. Which of those a person typed is what the read can't tell. With no
// ledger, as when the state file can't be read and the caller answers
// ambiguous-claim itself, no turn is claimed and it is the latest turn's time.
//
// The time stays put as now moves on, unless a turn is written or now reaches
// one that was dated ahead of it, so a caller that waits a fixed period from
// it waits no longer than that.
func LatestDoubt(res Result, a Activity, now time.Time, ledger ...Entry) time.Time {
	if a.State != StateUnknown || a.Reason != ReasonAmbiguousClaim {
		return time.Time{}
	}
	turns := candidates(res, now)
	claimed, ambiguous, _ := claim(turns, ledger)
	i := len(turns) - 1
	for i >= 0 && claimed[i] {
		i--
	}
	if i < 0 {
		return time.Time{}
	}
	for i+1 < len(turns) && ambiguous[i+1] && turns[i+1].at.Sub(turns[i].at) <= ClaimWindow {
		i++
	}
	return turns[i].at
}

// LatestUnattributedDoubt is LatestDoubt for u, the latest unattributed turn
// at now (Unattributed), when that is an ambiguous claim: the time of the last
// turn from it on that is ambiguous too or that an entry claims. A person may
// have typed any of them, since an entry whose own prompt never arrived claims
// what a person types next.
//
// ledger has to be the session's own. A caller whose state file can't be read
// has none, and answers ambiguous-claim for a doubt that no time ends.
func LatestUnattributedDoubt(res Result, u Activity, now time.Time, ledger ...Entry) time.Time {
	if u.State != StateUnknown || u.Reason != ReasonAmbiguousClaim {
		return time.Time{}
	}
	turns := candidates(res, now)
	claimed, ambiguous, _ := claim(turns, ledger)
	for i := len(turns) - 1; i >= 0; i-- {
		if claimed[i] || ambiguous[i] {
			return turns[i].at
		}
	}
	return time.Time{}
}

// latest is the latest time the entry may have been written, read at now, in a
// transcript last written at modified: its own time when that is usable; else
// the first dated line after it, or modified when none follows, and never
// earlier than the last dated line before it.
//
// A modified time ahead of now isn't used, and the last dated line before the
// entry stands: counted, it would hold the caller for longer than a line
// written now would. It is zero when nothing bounds the entry.
func (p Possible) latest(modified, now time.Time) time.Time {
	limit := now.Add(FutureSlack)
	if usable(p.At, limit) {
		return p.At
	}
	var at time.Time
	switch {
	case usable(p.By, limit):
		at = p.By
	case usable(modified, limit):
		at = modified
	}
	if usable(p.After, limit) && p.After.After(at) {
		at = p.After
	}
	return at
}

// usable reports whether at is a time that says when something was written: it
// is set, and no later than limit.
func usable(at, limit time.Time) bool {
	return !at.IsZero() && !at.After(limit)
}

// ApplyUnattributedCheckpoint is ApplyCheckpoint for the unattributed fact
// Unattributed resolved: a beyond-read result whose tail reaches back to the
// checkpoint's size takes the checkpoint's last unattributed turn, and any
// other result stays as it is.
func ApplyUnattributedCheckpoint(a Activity, res Result, cp *Checkpoint) Activity {
	if cp == nil || a.State != StateUnknown || a.Reason != ReasonBeyondRead {
		return a
	}
	if cp.ScannedSize < res.Start || cp.ScannedSize > res.Size {
		return a
	}
	return checkpointFact(cp.LastUnattributedAt)
}

// checkpointFact is the activity a checkpoint's time gives: none for nil.
func checkpointFact(at *time.Time) Activity {
	if at == nil {
		return Activity{State: StateNone}
	}
	return Activity{State: StateAt, At: *at}
}

// latestAnswer is the latest time a person answered a permission prompt that
// isn't dated more than FutureSlack after now.
func latestAnswer(res Result, now time.Time) (time.Time, bool) {
	limit := now.Add(FutureSlack)
	var latest time.Time
	found := false
	for _, at := range res.Answers {
		if at.After(limit) {
			continue
		}
		if !found || at.After(latest) {
			latest, found = at, true
		}
	}
	return latest, found
}

// PersonTyped reports whether the latest prompt-bearing main-chain user turn
// a scan found, the turn a command run now is running in, is a person's by
// the same rule Resolve applies: human-labelled and readable, not the opening
// turn, not dated past FutureSlack after now, and neither claimed by a ledger
// entry (as a program's or as unattributed) nor in an ambiguous window. It is
// stricter in one thing: it takes the first human-labelled turn for the
// opening one even after a prompt with no label (Result.OpenedUnlabelled).
// The label is the same on a dispatch prompt and on a person's message, so each
// takes the side it needs. Resolve's mistake there keeps a session longer, holds
// its wake up to 15 minutes and has the watcher leave it alone for up to 30. This
// one's would let a program's prompt pass for a person's word.
// The cost is that a person's first message after such a prompt isn't taken for
// theirs, so a hold or an interactive mode an agent set in that turn doesn't
// read as one a person asked for.
//
// Anything less certain is false: a scan that didn't read the transcript from
// its start (the claims could reach turns it didn't see), a scan with no turn,
// and a latest turn that is something else (a self-wake, a message from
// another session, a task notification, an unreadable line). Tool results and
// answers to permission prompts carry no origin labels, so they are never the
// latest turn, and Result.Answers isn't read: answering a prompt isn't typing
// one.
func PersonTyped(res Result, now time.Time, ledger ...Entry) bool {
	res.OpenedUnlabelled = false
	if !res.Whole || len(res.Turns) == 0 {
		return false
	}
	last := len(res.Turns) - 1
	latest := res.Turns[last]
	if !latest.Readable || !latest.Human {
		return false
	}
	// A turn written later but dated after the latest one leaves which turn
	// is the latest in doubt.
	for _, t := range res.Turns[:last] {
		if t.Readable && t.At.After(latest.At) {
			return false
		}
	}
	turns := candidates(res, now)
	claimed, ambiguous, _ := claim(turns, ledger)
	for i, t := range turns {
		if t.index == last {
			return !claimed[i] && !ambiguous[i]
		}
	}
	// The latest turn isn't a candidate: it is the opening turn or dated too
	// far ahead.
	return false
}

// candidate is a turn that would be a person's unless a ledger entry claims
// it: its time and its index in Result.Turns.
type candidate struct {
	at    time.Time
	index int
}

// openingTurn is the index in Result.Turns of the transcript's opening turn,
// the first human-labelled one of a whole read that holds it, or -1. A
// transcript a compaction summary or a prompt with no label opened has none.
func openingTurn(res Result) int {
	if !res.Whole || res.Continued || res.OpenedUnlabelled {
		return -1
	}
	return slices.IndexFunc(res.Turns, func(t Turn) bool { return t.Readable && t.Human })
}

// candidates are the scan's readable human-labelled turns, less the opening
// turn of a whole read that holds it and any dated more than FutureSlack after
// now, in time order.
func candidates(res Result, now time.Time) []candidate {
	limit := now.Add(FutureSlack)
	var turns []candidate
	opening := openingTurn(res)
	for i, t := range res.Turns {
		if !t.Readable || !t.Human || i == opening {
			continue
		}
		if t.At.After(limit) {
			continue
		}
		turns = append(turns, candidate{at: t.At, index: i})
	}
	sort.SliceStable(turns, func(i, j int) bool { return turns[i].at.Before(turns[j].at) })
	return turns
}

// claim applies the claiming rule to turns, in time order: each claiming
// ledger entry, oldest first, claims the first unclaimed turn dated at or
// after it and no later than ClaimWindow after it, and every turn in a window
// holding two or more turns is ambiguous. An outside-resume entry pairs with
// the oldest earlier niwa entry (one that isn't an outside-resume) no more
// than ClaimWindow before it that no other outside-resume entry has paired
// with: it claims nothing and opens no window of its own, and the turn its
// partner claimed, if any, is unattributed. An outside-resume entry that
// pairs with nothing claims as any entry does, and its turn is unattributed.
//
// Pairs never chain: an outside-resume entry is never a partner, and a niwa
// entry takes at most one. So a run of hook entries, however close together,
// can't leave a turn unclaimed: each one past the first pairing claims a turn
// of its own and marks it unattributed.
func claim(turns []candidate, ledger []Entry) (claimed, ambiguous, unattributed []bool) {
	claimed, ambiguous, unattributed, _ = claimBy(turns, ledger)
	return claimed, ambiguous, unattributed
}

// claimBy is claim with the entry that claimed each turn: the zero Entry for
// an unclaimed one, and the outside-resume or evicted entry for a turn one of
// those claimed on its own.
func claimBy(turns []candidate, ledger []Entry) (claimed, ambiguous, unattributed []bool, by []Entry) {
	sends := sortedEntries(ledger)
	partners := pairs(sends)

	claimed = make([]bool, len(turns))
	ambiguous = make([]bool, len(turns))
	unattributed = make([]bool, len(turns))
	by = make([]Entry, len(turns))
	// claimOf is the turn each entry's claim landed on, through its partner
	// for a paired entry, or -1.
	claimOf := make([]int, len(sends))
	for k, s := range sends {
		claimOf[k] = -1
		if s.EvictedThrough {
			continue
		}
		if p := partners[k]; p >= 0 {
			claimOf[k] = claimOf[p]
			if i := claimOf[k]; i >= 0 {
				unattributed[i] = true
			}
			continue
		}
		var in []int
		for i, t := range turns {
			if inWindow(t, s) {
				in = append(in, i)
			}
		}
		for _, i := range in {
			if !claimed[i] {
				claimed[i] = true
				by[i] = s
				claimOf[k] = i
				if s.OutsideResume {
					unattributed[i] = true
				}
				break
			}
		}
		if len(in) >= 2 {
			for _, i := range in {
				ambiguous[i] = true
			}
		}
	}
	// What dropped entries could have claimed: every turn still unclaimed up
	// to the newest one's window's end reads unattributed.
	for _, s := range sends {
		if !s.EvictedThrough {
			continue
		}
		end := s.At.Add(ClaimWindow)
		for i, t := range turns {
			if !claimed[i] && !t.at.After(end) {
				claimed[i] = true
				by[i] = s
				unattributed[i] = true
			}
		}
	}
	return claimed, ambiguous, unattributed, by
}

// inWindow reports whether t is in the window e claims a turn from.
func inWindow(t candidate, e Entry) bool {
	return !t.at.Before(e.At) && !t.at.After(e.At.Add(ClaimWindow))
}

// Spent reports, for each entry of ledger, whether it is an outside-resume
// entry the ledger can drop without changing how any turn the scan res holds
// reads: dated more than ClaimWindow before now, so no turn still to come can
// fall in its window, and, taken oldest first with every entry already found
// spent left out, removable without changing which turns are claimed,
// ambiguous or unattributed. Every other entry, a niwa entry among them, is
// never spent. A turn the scan doesn't reach isn't weighed: it reads beyond
// read, never as a person's, whatever the ledger holds.
func Spent(res Result, now time.Time, ledger []Entry) []bool {
	spent := make([]bool, len(ledger))
	turns := candidates(res, now)
	keep := func() []Entry {
		var out []Entry
		for i, e := range ledger {
			if !spent[i] {
				out = append(out, e)
			}
		}
		return out
	}
	c0, a0, u0 := claim(turns, keep())
	order := make([]int, len(ledger))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return ledger[order[a]].At.Before(ledger[order[b]].At) })
	cutoff := now.Add(-ClaimWindow)
	for _, i := range order {
		if !ledger[i].OutsideResume || !ledger[i].At.Before(cutoff) {
			continue
		}
		spent[i] = true
		c, a, u := claim(turns, keep())
		if !slices.Equal(c, c0) || !slices.Equal(a, a0) || !slices.Equal(u, u0) {
			spent[i] = false
		}
	}
	return spent
}

// sortedEntries is ledger in time order, as claimBy goes through it.
func sortedEntries(ledger []Entry) []Entry {
	sends := slices.Clone(ledger)
	slices.SortStableFunc(sends, func(a, b Entry) int { return a.At.Compare(b.At) })
	return sends
}

// pairs is, for each entry of sends, the index of the entry it pairs with
// (partner), and -1 for one that pairs with nothing.
func pairs(sends []Entry) []int {
	partners := make([]int, len(sends))
	paired := make([]bool, len(sends))
	for k, s := range sends {
		partners[k] = -1
		if !s.OutsideResume || s.EvictedThrough {
			continue
		}
		if p := partner(sends, paired, k); p >= 0 {
			paired[p] = true
			partners[k] = p
		}
	}
	return partners
}

// partner is the index of the entry the outside-resume entry at k pairs
// with, or -1: the oldest earlier entry in sends, sorted by time, that isn't
// an outside-resume, isn't already paired and is no more than ClaimWindow
// before it.
func partner(sends []Entry, paired []bool, k int) int {
	from := sends[k].At.Add(-ClaimWindow)
	for j := 0; j < k; j++ {
		if sends[j].OutsideResume || sends[j].EvictedThrough || paired[j] || sends[j].At.Before(from) {
			continue
		}
		return j
	}
	return -1
}
