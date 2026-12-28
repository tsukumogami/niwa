package activity

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"slices"
	"time"
)

// A program that keeps the digest of a prompt it sent can tell the turn that
// prompt became from a person's, which their labels don't. The digest is all
// either side keeps: never the text.

// Sent is a prompt a program recorded sending: the time of the ledger entry it
// wrote just before, and the TextDigest of the text it handed over.
type Sent struct {
	At   time.Time
	Text string
}

// TextDigest is the SHA-256 of a turn's text, in hex.
func TextDigest(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// turnDigest is the TextDigest of the text a user entry's line holds, or empty
// when its message isn't exactly one text: a string, or one text block.
func turnDigest(line []byte) string {
	var l struct {
		Message struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(bytes.TrimSpace(line), &l) != nil {
		return ""
	}
	var words string
	if json.Unmarshal(l.Message.Content, &words) != nil {
		var blocks []struct {
			Type text `json:"type"`
			Text text `json:"text"`
		}
		if json.Unmarshal(l.Message.Content, &blocks) != nil || len(blocks) != 1 || blocks[0].Type != "text" {
			return ""
		}
		words = string(blocks[0].Text)
	}
	if words == "" {
		return ""
	}
	return TextDigest(words)
}

// SettleSent takes out of res the turns that sent accounts for, with the ledger
// entries behind them, and returns what is left of both and the times of those
// turns. Reading the rest (Resolve, Unattributed, MaybeNewer) then says what a
// person may have done apart from them, an older doubt they hid included.
//
// A turn is accounted for when a program's entry claimed it, it is the only
// candidate turn in every window it falls in, and each program's entry whose
// window that is has a record in sent with the entry's time and the turn's
// digest: any other may be the one the turn came from. Time alone never
// accounts for a turn: when a program's prompt never lands, its entry claims
// whatever a person types next. An outside-resume entry that paired with a
// removed entry goes with it. They pair by time alone, so it can be the next
// relaunch's, whose turn is then left with no such entry: ClaimedAlone.
//
// res and ledger aren't changed.
func SettleSent(res Result, now time.Time, ledger []Entry, sent []Sent) (Result, []Entry, []time.Time) {
	turns := candidates(res, now)
	claimed, ambiguous, _, by := claimBy(turns, ledger)
	sends := sortedEntries(ledger)
	hookOf := make(map[int]int)
	for hook, p := range pairs(sends) {
		if p >= 0 {
			hookOf[p] = hook
		}
	}

	gone := make([]bool, len(sends))
	turnGone := make(map[int]bool)
	var settled []time.Time
	for i, t := range turns {
		digest := res.Turns[t.index].Text
		if digest == "" || !claimed[i] || ambiguous[i] || by[i].OutsideResume || by[i].EvictedThrough {
			continue
		}
		if slices.ContainsFunc(sends, func(e Entry) bool {
			return !e.OutsideResume && !e.EvictedThrough && inWindow(t, e) &&
				!slices.ContainsFunc(sent, func(s Sent) bool { return s.Text == digest && s.At.Equal(e.At) })
		}) {
			continue
		}
		k := slices.Index(sends, by[i])
		if k < 0 {
			continue
		}
		gone[k] = true
		if hook, ok := hookOf[k]; ok {
			gone[hook] = true
		}
		turnGone[t.index] = true
		settled = append(settled, t.at)
	}
	if len(settled) == 0 {
		return res, ledger, nil
	}

	var left []Entry
	for k, e := range sends {
		if !gone[k] {
			left = append(left, e)
		}
	}
	res.Turns = slices.Clone(res.Turns)
	for i := range turnGone {
		// As a prompt another session sent reads. The turn stays in place,
		// since Possible names turns by their index.
		res.Turns[i].Human = false
	}
	res.Possible = slices.DeleteFunc(slices.Clone(res.Possible), func(p Possible) bool { return turnGone[p.Turn] })
	return res, left, settled
}

// ClaimedAlone reports whether ledger claims a turn dated after since with
// nothing beside the claim: no outside-resume entry, which would make the turn
// unattributed. Such a turn reads as a program's own prompt, but for a read
// that goes further back than Scan's callers do that isn't known: Spent drops
// an outside-resume entry once its turn is out of their reach, and the prompt
// may be one a person had a program send.
func ClaimedAlone(res Result, now, since time.Time, ledger ...Entry) bool {
	turns := candidates(res, now)
	claimed, _, unattributed := claim(turns, ledger)
	for i, t := range turns {
		if claimed[i] && !unattributed[i] && t.at.After(since) {
			return true
		}
	}
	return false
}

// ReachesBack reports whether res covers everything written since since: the
// whole transcript was read, or the first dated lines that were (FirstDated)
// are all at least that old. Like QuietBeyondRead it relies on a transcript's
// lines being in time order, and one line with a wrong old time isn't enough.
func ReachesBack(res Result, since, now time.Time) bool {
	if res.Whole {
		return true
	}
	limit := now.Add(FutureSlack)
	return len(res.FirstDated) > 0 && !slices.ContainsFunc(res.FirstDated, func(at time.Time) bool {
		return at.After(since) || !usable(at, limit)
	})
}

// ReadBackTo scans the transcript at path from its end until the scan reaches
// back to since (ReachesBack), starting with the last from bytes and reading
// four times as much each time that falls short. It stops with ctx's error
// when ctx ends, during a read too.
func ReadBackTo(ctx context.Context, path string, from int64, since, now time.Time) (Result, error) {
	for {
		res, err := scanWith(path, from, now, ctx.Err)
		if err != nil || ReachesBack(res, since, now) {
			return res, err
		}
		from = max(from, 1) * 4
	}
}

// Unchanged reports whether a and b are the same transcript, unchanged as far as
// its size and modification time tell. The mode counts too: taking away the
// permission to read a file changes neither of them.
func Unchanged(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.Mode() == b.Mode() && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

// checkedReader is a reader that asks check before every read and fails with
// its error.
type checkedReader struct {
	r     io.Reader
	check func() error
}

func (c checkedReader) Read(p []byte) (int, error) {
	if err := c.check(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
