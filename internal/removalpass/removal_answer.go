package removalpass

import (
	"errors"

	"github.com/tsukumogami/niwa/internal/clidoc"
)

// AnsweredRefusal is an error that keeps its text, its reason and its exit
// status and adds the removal_answer its niwa.refusal/v1 document carries.
// It is how a refusal that keeps an instance for a reason with no word of
// its own (destroy's plain errors) still says whether the instance is held
// or couldn't be checked.
type AnsweredRefusal struct {
	err    error
	Answer string
}

func (e *AnsweredRefusal) Error() string { return e.err.Error() }
func (e *AnsweredRefusal) Unwrap() error { return e.err }

// RefusalAnswer is the wrapped refusal's answer; it lists no failed checks,
// since the refusal's own text names what kept the instance.
func (e *AnsweredRefusal) RefusalAnswer() string { return e.Answer }

func (e *AnsweredRefusal) RefusalChecks() []clidoc.FailedCheck { return nil }

// WithAnswer is err with the answer its document carries, and nil for nil.
func WithAnswer(err error, answer string) error {
	if err == nil {
		return nil
	}
	return &AnsweredRefusal{err: err, Answer: answer}
}

// RefusalAnswerOf is the answer err carries, or "" when it carries none.
func RefusalAnswerOf(err error) string {
	var an RefusalAnswerer
	if errors.As(err, &an) {
		return an.RefusalAnswer()
	}
	return ""
}

// CombineAnswers is the answer for several keeps: held when any is held,
// could-not-check when any is, and empty when none says.
func CombineAnswers(answers ...string) string {
	held, failed := false, false
	for _, a := range answers {
		switch a {
		case clidoc.AnswerHeld:
			held = true
		case clidoc.AnswerCouldNotCheck:
			failed = true
		}
	}
	if !held && !failed {
		return ""
	}
	return clidoc.Combine(held, failed)
}

// GateAnswerOf is the removal answer of a before-removal gate's refusal: held
// when the command refused with a reason or a status, could-not-check when it
// never answered (its time ran out, its setting couldn't be read, or it
// couldn't start).
func GateAnswerOf(g *RemovalGate) string {
	if g.lastCouldNotCheck {
		return clidoc.AnswerCouldNotCheck
	}
	return clidoc.AnswerHeld
}
