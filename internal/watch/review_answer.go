package watch

// This file decides what the wake may tell a niwa watch review about a need
// koto shows closed: the answer as data from niwa's own list, a need closed
// with none, or an answer niwa doesn't pass on. Nothing koto printed reaches
// the review as koto printed it. The question the review is shown is the one
// ReviewNeed.Question builds from the staged record, once koto's copy matched
// it exactly; the option's label and meaning come from reviewNeedOptions,
// once koto's label matched one exactly; a state word is one of koto's five,
// and an identity has to be one the staged record raised.

// The kinds of answer ClassifyReviewAnswer gives.
const (
	// ReviewAnswerOwn is an answer with one of niwa's options to a need
	// whose question is the one niwa raised.
	ReviewAnswerOwn = "own"
	// ReviewAnswerClosed is a need closed with no answer: withdrawn or moot.
	ReviewAnswerClosed = "closed"
	// ReviewAnswerOwnWords is an answer in the person's own words: a need
	// niwa raised, settled with no option.
	ReviewAnswerOwnWords = AnswerCauseOwnWords
	// ReviewAnswerMismatch is a need whose identity, question or option
	// isn't in the form niwa raised it.
	ReviewAnswerMismatch = AnswerCauseMismatch
	// ReviewAnswerOpen is a need koto still lists open.
	ReviewAnswerOpen = "open"
)

// ReviewAnswer is what the wake may say about one need. Every text field is
// niwa's own: Question is ReviewNeed.Question of the staged record's need,
// Label and Meaning an entry of reviewNeedOptions, State one of koto's need
// states, and Identity a need identity the staged record holds, or "" when
// the identity failed its check.
type ReviewAnswer struct {
	Identity string
	Kind     string
	Question string
	Label    string
	Meaning  string
	State    string
}

// ClassifyReviewAnswer decides what the wake may say about the need
// identity, from rec (the review's staged record) and raised (koto's list of
// the anchor's needs, read through NeedClient.Raised).
//
// A need counts as niwa's own only when its identity is one rec holds in the
// review lane, koto lists it with the review need kind and exactly the
// question ReviewNeed.Question builds from rec and that need's digest and
// commit, and, once answered, its option is exactly one of niwa's labels.
// A need answered with no option is own words. Anything else not in niwa's
// form is a mismatch, and carries no text from koto.
func ClassifyReviewAnswer(rec StagedRecord, identity string, raised []KotoNeed) ReviewAnswer {
	mismatch := ReviewAnswer{Kind: ReviewAnswerMismatch}
	if !ValidNeedIdentity(identity) {
		return mismatch
	}
	mismatch.Identity = identity
	var k *KotoNeed
	for i := range raised {
		if raised[i].Identity == identity {
			k = &raised[i]
			break
		}
	}
	if k == nil {
		return mismatch
	}
	switch k.State {
	case KotoNeedOpen:
		return ReviewAnswer{Identity: identity, Kind: ReviewAnswerOpen, State: KotoNeedOpen}
	case KotoNeedWithdrawn, KotoNeedMoot:
		return ReviewAnswer{Identity: identity, Kind: ReviewAnswerClosed, State: k.State}
	case KotoNeedSettled, KotoNeedSettledOnIntent:
	default:
		return mismatch
	}
	var own *ReviewNeedRecord
	for i := range rec.Needs {
		if rec.Needs[i].Identity == identity {
			own = &rec.Needs[i]
			break
		}
	}
	if own == nil || own.Lane != LaneReview || k.Kind != reviewNeedKind {
		return mismatch
	}
	need := ReviewNeed{Handle: rec.Handle, Owner: rec.Owner, Repo: rec.Repo, Number: rec.Number,
		DraftedCommit: own.DraftedCommit, Digest: own.Digest}
	if need.valid() != nil || k.Question != need.Question() {
		return mismatch
	}
	if k.Option == "" {
		return ReviewAnswer{Identity: identity, Kind: ReviewAnswerOwnWords, State: k.State}
	}
	for _, o := range reviewNeedOptions() {
		if o.Label == k.Option {
			return ReviewAnswer{Identity: identity, Kind: ReviewAnswerOwn, Question: need.Question(),
				Label: o.Label, Meaning: o.Meaning, State: k.State}
		}
	}
	return mismatch
}
