package removalpass

import (
	"github.com/tsukumogami/niwa/internal/clidoc"
)

// RefusalAnswerer is an error that adds the removal_answer and checks members
// to its niwa.refusal/v1 document: a refusal that keeps an instance says
// whether it holds items or only has checks that couldn't run.
type RefusalAnswerer interface {
	error
	RefusalAnswer() string
	RefusalChecks() []clidoc.FailedCheck
}
