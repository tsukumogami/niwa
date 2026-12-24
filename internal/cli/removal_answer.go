package cli

import (
	"errors"

	"github.com/tsukumogami/niwa/internal/removalpass"
)

// answerOr is err with answer unless err already carries an answer of its
// own (a refusal that knows whether it holds an item or only couldn't check
// keeps what it says). It is nil for nil.
func answerOr(err error, answer string) error {
	if err == nil {
		return nil
	}
	var an removalpass.RefusalAnswerer
	if errors.As(err, &an) && an.RefusalAnswer() != "" {
		return err
	}
	return removalpass.WithAnswer(err, answer)
}

// removalCommand reports whether a refusal of command removes an instance,
// so a reason word it shares with another command (concurrency, say) only
// carries a removal answer here.
func removalCommand(command string) bool {
	return command == verbCleanup || command == "destroy"
}
