package cli

import (
	"fmt"
	"io"
	"sync"

	"github.com/tsukumogami/niwa/internal/clidoc"
)

// progressSink is what niwa workspace make reports its steps to: the
// pipeline's workspace.ProgressSink, plus the open step, so the command can
// close the step a failure stopped before it refuses.
type progressSink interface {
	StepStarted(step string)
	StepFinished(step string, ok bool)
	Repos(names []string)
	RepoStarted(name string)
	RepoFinished(name, outcome, reason, detail string)
	// OpenStep is the step started and not yet finished, or "".
	OpenStep() string
}

// jsonLinesSink prints each progress event as one niwa.create.progress/v1
// line. It is also an io.Writer, so the result and a refusal that end the
// stream go through the same lock and are never written inside a line.
type jsonLinesSink struct {
	mu sync.Mutex
	w  io.Writer
	// order is the repository names as given; the repos line lists them in
	// this order whatever order the pipeline classified them in.
	order []string
	open  string
}

func newJSONLinesSink(w io.Writer, order []string) *jsonLinesSink {
	return &jsonLinesSink{w: w, order: order}
}

// Write writes p whole under the sink's lock. clidoc.Encode makes one Write
// per document, so each document lands as one piece.
func (s *jsonLinesSink) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

// emit writes one progress line. A failed write is dropped: the stream is
// best effort and the command's own result decides the exit.
func (s *jsonLinesSink) emit(doc clidoc.Progress) {
	doc.Schema = clidoc.KindCreateProgress
	_ = clidoc.Encode(s, doc)
}

func (s *jsonLinesSink) StepStarted(step string) {
	s.open = step
	s.emit(clidoc.Progress{Event: clidoc.EventStepStarted, Step: step})
}

func (s *jsonLinesSink) StepFinished(step string, ok bool) {
	if s.open == step {
		s.open = ""
	}
	s.emit(clidoc.Progress{Event: clidoc.EventStepFinished, Step: step, Result: stepResult(ok)})
}

func (s *jsonLinesSink) Repos(names []string) {
	s.emit(clidoc.Progress{Event: clidoc.EventRepos, Step: clidoc.StepClone, Repos: inGivenOrder(names, s.order)})
}

func (s *jsonLinesSink) RepoStarted(name string) {
	s.emit(clidoc.Progress{Event: clidoc.EventRepoStarted, Step: clidoc.StepClone, Repo: name})
}

func (s *jsonLinesSink) RepoFinished(name, outcome, reason, detail string) {
	doc := clidoc.Progress{Event: clidoc.EventRepoFinished, Step: clidoc.StepClone, Repo: name, Outcome: outcome, Reason: reason}
	if cleaned, ok := clidoc.Clean(detail); ok {
		doc.Detail = cleaned
	}
	s.emit(doc)
}

func (s *jsonLinesSink) OpenStep() string { return s.open }

// textSink prints short progress lines for a person, on standard error.
type textSink struct {
	w    io.Writer
	open string
}

func newTextSink(w io.Writer) *textSink {
	return &textSink{w: w}
}

// stepPhrases says what each step does, for textSink's lines.
var stepPhrases = map[string]string{
	clidoc.StepConfig:   "writing the workspace configuration",
	clidoc.StepRegister: "registering the workspace",
	clidoc.StepClone:    "cloning the repositories",
	clidoc.StepContent:  "installing content",
	clidoc.StepState:    "recording the instance's state",
}

func stepPhrase(step string) string {
	if p, ok := stepPhrases[step]; ok {
		return p
	}
	return step
}

func (s *textSink) StepStarted(step string) {
	s.open = step
	fmt.Fprintf(s.w, "%s...\n", stepPhrase(step))
}

func (s *textSink) StepFinished(step string, ok bool) {
	if s.open == step {
		s.open = ""
	}
	if !ok {
		fmt.Fprintf(s.w, "%s failed\n", stepPhrase(step))
	}
}

func (s *textSink) Repos(names []string) {
	if len(names) == 1 {
		fmt.Fprintln(s.w, "1 repository to clone")
		return
	}
	fmt.Fprintf(s.w, "%d repositories to clone\n", len(names))
}

func (s *textSink) RepoStarted(name string) {
	fmt.Fprintf(s.w, "cloning %s\n", name)
}

func (s *textSink) RepoFinished(name, outcome, reason, detail string) {
	if outcome == clidoc.OutcomeCloned {
		fmt.Fprintf(s.w, "cloned %s\n", name)
		return
	}
	line := fmt.Sprintf("could not clone %s (%s)", name, reason)
	if cleaned, ok := clidoc.Clean(detail); ok && cleaned != "" {
		line += ": " + cleaned
	}
	fmt.Fprintln(s.w, line)
}

func (s *textSink) OpenStep() string { return s.open }

func stepResult(ok bool) string {
	if ok {
		return clidoc.ResultOK
	}
	return clidoc.ResultFailed
}

// inGivenOrder returns names sorted into order: the names order holds come
// first, in order's sequence, then any other name in the order it came.
func inGivenOrder(names, order []string) []string {
	have := make(map[string]bool, len(names))
	for _, n := range names {
		have[n] = true
	}
	out := make([]string, 0, len(names))
	placed := make(map[string]bool, len(names))
	for _, n := range order {
		if have[n] && !placed[n] {
			out = append(out, n)
			placed[n] = true
		}
	}
	for _, n := range names {
		if !placed[n] {
			out = append(out, n)
			placed[n] = true
		}
	}
	return out
}
