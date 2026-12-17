package cli

import (
	"errors"

	"github.com/tsukumogami/niwa/internal/clidoc"
)

// answeredRefusal is an error that keeps its text, its reason and its exit
// status and adds the removal_answer its niwa.refusal/v1 document carries.
// It is how a refusal that keeps an instance for a reason with no word of
// its own (destroy's plain errors) still says whether the instance is held
// or couldn't be checked.
type answeredRefusal struct {
	err    error
	answer string
}

func (e *answeredRefusal) Error() string { return e.err.Error() }
func (e *answeredRefusal) Unwrap() error { return e.err }

// RefusalAnswer is the wrapped refusal's answer; it lists no failed checks,
// since the refusal's own text names what kept the instance.
func (e *answeredRefusal) RefusalAnswer() string { return e.answer }

func (e *answeredRefusal) RefusalChecks() []clidoc.FailedCheck { return nil }

// withAnswer is err with the answer its document carries, and nil for nil.
func withAnswer(err error, answer string) error {
	if err == nil {
		return nil
	}
	return &answeredRefusal{err: err, answer: answer}
}

// answerOr is err with answer unless err already carries an answer of its
// own (a refusal that knows whether it holds an item or only couldn't check
// keeps what it says). It is nil for nil.
func answerOr(err error, answer string) error {
	if err == nil {
		return nil
	}
	var an refusalAnswerer
	if errors.As(err, &an) && an.RefusalAnswer() != "" {
		return err
	}
	return withAnswer(err, answer)
}

// refusalAnswerOf is the answer err carries, or "" when it carries none.
func refusalAnswerOf(err error) string {
	var an refusalAnswerer
	if errors.As(err, &an) {
		return an.RefusalAnswer()
	}
	return ""
}

// removalCommand reports whether a refusal of command removes an instance,
// so a reason word it shares with another command (concurrency, say) only
// carries a removal answer here.
func removalCommand(command string) bool {
	return command == verbCleanup || command == "destroy"
}

// combineAnswers is the answer for several keeps: held when any is held,
// could-not-check when any is, and empty when none says.
func combineAnswers(answers ...string) string {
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

// gateAnswerOf is the removal answer of a before-removal gate's refusal: held
// when the command refused with a reason or a status, could-not-check when it
// never answered (its time ran out, its setting couldn't be read, or it
// couldn't start).
func gateAnswerOf(g *removalGate) string {
	if g.lastCouldNotCheck {
		return clidoc.AnswerCouldNotCheck
	}
	return clidoc.AnswerHeld
}
