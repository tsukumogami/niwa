package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/wake"
	"github.com/tsukumogami/niwa/internal/watch"
)

// The turn a wake gives a niwa watch review. A wake to any other session
// sends wake.TurnText unchanged. A review's turn keeps TurnText's first two
// lines and says, for each need the met items name, what niwa may pass on:
// the question as niwa raised it and the option the person chose, both from
// niwa's own copy once koto's matched it exactly (watch.ClassifyReviewAnswer),
// or that the need closed with no answer. An answer niwa doesn't pass on (a
// person's own words, or a question or option not in niwa's form) gets a line
// that says so and never its words. koto is read in the pass, before
// retaskCore, so a read that fails holds the wake before anything is claimed.

// reviewWakeRaisedFunc reads the needs koto lists on rec's anchor: the seam a
// test answers.
var reviewWakeRaisedFunc = readReviewWakeRaised

func readReviewWakeRaised(ctx context.Context, root string, rec watch.StagedRecord) ([]watch.KotoNeed, error) {
	run, scratch, cleanup, err := reviewNeedKotoFunc(ctx, root)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	c := watch.NeedClient{Run: run, Anchor: watch.ReviewAnchor(rec.SessionID), ScratchDir: scratch}
	return c.Raised(ctx)
}

// reviewWakeAnswers is what the pass read for one review's wake: the need
// identities the met items name, in the order the turn shows them, and what
// may be said about each. readErr is set when koto couldn't be read, and
// open when koto lists a need of a met item still open: either way nothing
// is sent this pass.
type reviewWakeAnswers struct {
	waitID  string
	met     []wake.Item
	needs   []string
	answers map[string]watch.ReviewAnswer
	readErr error
	open    bool
}

// readReviewWakeAnswers reads koto for the needs a's met items name, nil
// when they name none, so a wake with no need item reads nothing and sends
// TurnText as it is.
func readReviewWakeAnswers(ctx context.Context, root string, rec watch.StagedRecord, a wake.Answer) *reviewWakeAnswers {
	_, needs := wake.TurnHeader(a.WaitID, a.MetItems())
	if len(needs) == 0 {
		return nil
	}
	ra := &reviewWakeAnswers{waitID: a.WaitID, met: a.MetItems(), needs: needs, answers: map[string]watch.ReviewAnswer{}}
	raised, err := reviewWakeRaisedFunc(ctx, root, rec)
	if err != nil {
		ra.readErr = err
		return ra
	}
	for _, id := range needs {
		ans := watch.ClassifyReviewAnswer(rec, id, raised)
		if ans.Kind == watch.ReviewAnswerOpen {
			ra.open = true
		}
		ra.answers[id] = ans
	}
	return ra
}

// passed reports whether the turn has an answer to pass on, or a met item
// that isn't a need: what a wake sends beside an answer niwa doesn't pass.
func (ra *reviewWakeAnswers) passed(met []wake.Item) bool {
	for _, it := range met {
		if it.Kind != "need" {
			return true
		}
	}
	for _, id := range ra.needs {
		if ra.answers[id].Kind == watch.ReviewAnswerOwn {
			return true
		}
	}
	return false
}

// unpassed is the first answer niwa doesn't pass on, own words before a
// mismatch, and whether there is one.
func (ra *reviewWakeAnswers) unpassed() (watch.ReviewAnswer, bool) {
	var mismatch *watch.ReviewAnswer
	for _, id := range ra.needs {
		ans := ra.answers[id]
		switch ans.Kind {
		case watch.ReviewAnswerOwnWords:
			return ans, true
		case watch.ReviewAnswerMismatch:
			if mismatch == nil {
				mismatch = &ans
			}
		}
	}
	if mismatch != nil {
		return *mismatch, true
	}
	return watch.ReviewAnswer{}, false
}

// reviewWakeText is the turn for a review's wake of waitID with met, as ra
// reads its needs. A nil ra (no need item) gives TurnText.
func reviewWakeText(waitID string, met []wake.Item, ra *reviewWakeAnswers) string {
	if ra == nil {
		return wake.TurnText(waitID, met)
	}
	header, needs := wake.TurnHeader(waitID, met)
	var b strings.Builder
	b.WriteString(header)
	for _, id := range needs {
		b.WriteString("\n")
		b.WriteString(reviewAnswerLine(id, ra.answers[id]))
	}
	return b.String()
}

// reviewAnswerLine is what the turn says of need id. Every value it copies
// is niwa's own or passed an exact check: the identity ValidNeedIdentity, the
// question ReviewNeed.Question's, the label and meaning reviewNeedOptions'
// and the state one of koto's five words.
func reviewAnswerLine(id string, ans watch.ReviewAnswer) string {
	name := "A need of this wait"
	if ans.Identity != "" && ans.Identity == id && watch.ValidNeedIdentity(id) {
		name = "Need " + id
	}
	switch ans.Kind {
	case watch.ReviewAnswerOwn:
		if name != "A need of this wait" && reviewTextSafe(ans.Question) && reviewTextSafe(ans.Label) && reviewTextSafe(ans.Meaning) {
			return fmt.Sprintf("%s is settled.\nQuestion: %s\nAnswer: %s (%s)", name, ans.Question, ans.Label, ans.Meaning)
		}
	case watch.ReviewAnswerClosed:
		if ans.State == watch.KotoNeedWithdrawn || ans.State == watch.KotoNeedMoot {
			return fmt.Sprintf("%s was closed without an answer (%s).", name, ans.State)
		}
	case watch.ReviewAnswerOwnWords:
		return name + " was answered in a person's own words, which niwa doesn't pass on; the person may send them in a follow-up."
	}
	return name + " was answered in a form niwa didn't raise it in, so niwa doesn't pass that answer on; the person may send it in a follow-up."
}

// reviewTextSafe reports whether s is printable ASCII with no line break: a
// last check on what the turn copies, which niwa built itself.
func reviewTextSafe(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

// metNeedsCovered reports whether every need met names is one ra read, so a
// need settled after the pass's read isn't cleared from the wait unsaid.
func metNeedsCovered(waitID string, met []wake.Item, ra *reviewWakeAnswers) bool {
	_, needs := wake.TurnHeader(waitID, met)
	for _, id := range needs {
		if ra == nil || !slices.Contains(ra.needs, id) {
			return false
		}
	}
	return true
}

// errKotoNeedOpen is the read's disagreement: a met item names a need koto
// still lists open.
var errKotoNeedOpen = errors.New("koto lists a need of a met item open")

// reviewAnswerNoteText is what niwa sessions says about rec's answer note,
// or "" when it has none.
func reviewAnswerNoteText(rec watch.StagedRecord) string {
	n := rec.AnswerNote
	if n == nil {
		return ""
	}
	handle, ok := clidoc.Clean(rec.Handle)
	if !ok || !watch.IsSafeHandle(handle) {
		handle = "<handle>"
	}
	need := "A need"
	if watch.ValidNeedIdentity(n.Need) {
		need = "Need " + n.Need
	}
	cmd := "niwa retask -- " + handle + " <text>"
	switch n.Cause {
	case watch.AnswerCauseOwnWords:
		return need + " was answered in a person's own words, which niwa doesn't pass on, so the review didn't get them. Send them as a follow-up: " + cmd + "."
	case watch.AnswerCauseMismatch:
		return need + " was answered, but its question or option isn't in the form niwa raised it, so the review didn't get the answer. Tell it in a follow-up: " + cmd + "."
	}
	return ""
}

// joinNoteTexts joins the non-empty notes with a space.
func joinNoteTexts(notes ...string) string {
	var out []string
	for _, n := range notes {
		if n != "" {
			out = append(out, n)
		}
	}
	return strings.Join(out, " ")
}
