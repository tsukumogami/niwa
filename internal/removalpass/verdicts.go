package removalpass

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Limits for the unit-sourced strings the verdict printers carry. A name
// gets the 80 characters the kept line gives it; a path and evidence get
// 400.
const (
	VerdictNameMax     = 80
	VerdictPathMax     = 400
	VerdictEvidenceMax = 400
)

// GateReasonMax bounds the reason the removal gate or another acting step
// gave for keeping a path, in what the removal commands and niwa list print
// and record of it. The launch floor's refusal is the exception: its list of
// what a reap would keep (formatWayOut) cuts the reason like evidence. What
// the before_remove command said is cut far shorter where the gate quotes it;
// the room is for the names of missing secrets, why each has no value and what
// to do, which are lost at the end of the line when it is cut like evidence.
const GateReasonMax = 2400

// CheckEvidenceMax bounds the evidence of the check named name: the gate's is
// its reason.
func CheckEvidenceMax(name removal.CheckName) int {
	if name == removal.CheckGate {
		return GateReasonMax
	}
	return VerdictEvidenceMax
}

// UnitVerdict is one unit a verdict-only pass judged: its name, whether the
// pass reached it, and the rule's whole verdict.
type UnitVerdict struct {
	Name string
	// Reached is false for a unit the pass's deadline left unjudged or cut
	// short mid-evaluation. A unit whose lock another command holds is
	// reached: it carries a lock check that couldn't run.
	Reached bool
	Verdict removal.Verdict
	// Over is what the mode found of the unit's over question, nil for a
	// unit it doesn't apply to.
	Over *VerdictOver
	// OutOfTime names what ran out of time in a unit the pass started on and
	// cut short: a check's name, or outOfTimeSessionFacts or
	// outOfTimeAfterChecks, or OutOfTimePass for a unit the pass's deadline
	// left unstarted. Empty for a reached unit and for a gone one.
	OutOfTime string
	// Limit is the limit that ran out, for the label; nil when the unit was
	// reached or its time ended without one. No document carries it.
	Limit *removal.TimeLimit
	// Gone is true for a unit whose instance was removed between the pass
	// listing it and its turn: there is nothing left to judge or keep.
	Gone bool
}

// What a cut-short unit's OutOfTime names when no check of the rule ran out
// of time: the read of its sessions' facts before the rule, or the steps
// after the rule's checks.
const (
	outOfTimeSessionFacts = "session facts"
	outOfTimeAfterChecks  = "after checks"
	// OutOfTimePass is a unit the pass's shared deadline ended before its
	// turn: the pass never started on it.
	OutOfTimePass = "pass"
)

// notReachedUnrecorded is the label of an unreached unit that carries no
// reason. No path through the pass builds one; a test fails if one prints.
const notReachedUnrecorded = "not reached: no reason was recorded"

// verdictLabel is what a unit's verdict prints as.
func (u UnitVerdict) VerdictLabel() string {
	if !u.Reached {
		if u.Gone {
			return "not reached: the instance was removed after the pass listed it"
		}
		ran := "ran out of time"
		if u.Limit != nil {
			ran = u.Limit.Error()
		}
		switch u.OutOfTime {
		case "":
			return notReachedUnrecorded
		case OutOfTimePass:
			if u.Limit != nil {
				return fmt.Sprintf("not reached: the pass's %s ran out before its turn", u.Limit.D)
			}
			return "not reached: the pass's time ran out before its turn"
		case outOfTimeSessionFacts:
			if u.Limit == nil {
				return "not reached: its sessions' facts could not be read"
			}
			return "not finished: reading its sessions' facts " + ran
		case outOfTimeAfterChecks:
			switch {
			case u.Limit == nil:
				return "not finished: its time ran out after its checks"
			case u.Limit.Scope == removal.LimitPass:
				return fmt.Sprintf("not finished: the pass's %s ran out after its checks", u.Limit.D)
			}
			return fmt.Sprintf("not finished: its time ran out after its checks; they have %s together", u.Limit.D)
		}
		return "not finished: the " + u.OutOfTime + " check " + ran
	}
	return u.Verdict.Kind.String()
}

// VerdictsDoc is the niwa.verdicts/v1 document.
type VerdictsDoc struct {
	Schema string `json:"schema"`
	// Judgment names the families of checks the document's units were judged
	// with. A reader that needs every one of them checks the list; one that
	// doesn't read it ignores it.
	Judgment []string          `json:"judgment"`
	Units    []verdictUnitJSON `json:"units"`
	// LookupsStopped is left out when nothing made the run stop asking GitHub.
	LookupsStopped *lookupsStoppedJSON `json:"lookups_stopped,omitempty"`
}

// lookupsStoppedJSON is why a run stopped asking GitHub about pull requests,
// one of clidoc.LookupStopReasons, and the units left without that check.
type lookupsStoppedJSON struct {
	Reason     string   `json:"reason"`
	NotChecked []string `json:"not_checked"`
}

// verdictJudgment is the families of checks a verdict-only pass judges every
// unit with, in the order the document names them: the instance scan, the
// hand rule's checks, the before_remove gate, the running-session listing
// and, only for the question, liveness.
var verdictJudgment = []string{"scan", "hand", "gate", "session", "liveness"}

// verdictUnitJSON is one unit of a niwa.verdicts/v1 document. Over is null
// for a unit the over question doesn't apply to.
type verdictUnitJSON struct {
	Instance string              `json:"instance"`
	Verdict  string              `json:"verdict"`
	Reached  bool                `json:"reached"`
	Checks   []verdictCheckJSON  `json:"checks"`
	Paths    []verdictPathJSON   `json:"paths"`
	Trim     []string            `json:"trim"`
	TrimKept []verdictTrimJSON   `json:"trim_kept"`
	Over     *clidoc.VerdictOver `json:"over"`
	// OutOfTime names what ran out of time in a unit the pass cut short.
	OutOfTime string `json:"out_of_time,omitempty"`
	// Gone is true for a unit whose instance was removed after the pass
	// listed it; left out otherwise.
	Gone bool `json:"gone,omitempty"`
	// RemovalAnswer is removed when the rule would let the unit go, held
	// when a check found an item, could-not-check when only checks that
	// couldn't run kept it, and for a unit the pass didn't reach.
	RemovalAnswer string `json:"removal_answer,omitempty"`
	// Released is every item a release let go in the rule's judgement,
	// which a reap of the unit would record; left out when there is none.
	Released []clidoc.Released `json:"released,omitempty"`
}

// verdictTrimJSON is one build tree of a unit that stays that the trim
// leaves in place, and why.
type verdictTrimJSON struct {
	Tree   string `json:"tree"`
	Reason string `json:"reason"`
}

// verdictCheckJSON is one keeping check. Review is when a person should look
// at the keep again (RFC 3339), left out when the keep has no date; Due is
// true once that time has passed or the keep has no date it can trust.
type verdictCheckJSON struct {
	Check    string   `json:"check"`
	Paths    []string `json:"paths"`
	Evidence string   `json:"evidence"`
	// Items are the findings of a scan or forge check, one each, built from
	// the scan's own results, never from the evidence text. Items is the
	// per-finding record (authoritative for what to act on) and Paths only
	// the check's repository list. Sessions are the ids of the sessions a
	// session check holds; one that isn't a valid session id is left out,
	// though the evidence still names it. Both are left out when the check
	// has none.
	Items    []verdictItemJSON `json:"items,omitempty"`
	Sessions []string          `json:"sessions,omitempty"`
	// Answer is held for a check that found an item and could-not-check for
	// one that couldn't run.
	Answer string `json:"answer"`
	Review string `json:"review,omitempty"`
	Due    bool   `json:"due"`
}

// verdictItemJSON is one finding of a scan or forge check. Kind is one of
// clidoc.VerdictItemKinds; Branch is left out when the finding has none.
type verdictItemJSON struct {
	Repo   string `json:"repo"`
	Kind   string `json:"kind"`
	Branch string `json:"branch,omitempty"`
}

type verdictPathJSON struct {
	Path   string `json:"path"`
	Class  string `json:"class"`
	Notice string `json:"notice"`
}

// PrintVerdictsJSON prints the units as a niwa.verdicts/v1 document.
// stopped is as in VerdictsDocument.
func PrintVerdictsJSON(w io.Writer, vs []UnitVerdict, stopped ...*LookupStop) error {
	return EncodeVerdicts(w, VerdictsDocument(vs, stopped...))
}

// EncodeVerdicts writes doc as niwa reap --verdict-only --json prints it.
func EncodeVerdicts(w io.Writer, doc VerdictsDoc) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(doc)
}

// VerdictsDocument is the units as a niwa.verdicts/v1 document, with
// the fields, collapsed paths and scrubbing the text form has. A unit the
// pass didn't reach carries verdict "keep", since nothing removes it, and
// reached false. stopped, when given and not nil, is the run's lookup stop.
func VerdictsDocument(vs []UnitVerdict, stopped ...*LookupStop) VerdictsDoc {
	doc := VerdictsDoc{Schema: clidoc.KindVerdicts, Judgment: append([]string(nil), verdictJudgment...), Units: []verdictUnitJSON{}}
	for _, u := range vs {
		out := verdictUnitJSON{
			Instance: removal.ScrubEvidence(u.Name, VerdictNameMax),
			Verdict:  removal.Keep.String(),
			Reached:  u.Reached,
			Checks:   []verdictCheckJSON{},
			Paths:    []verdictPathJSON{},
			Trim:     []string{},
			TrimKept: []verdictTrimJSON{},
		}
		if !u.Reached {
			// A unit the pass didn't finish judging is never removable.
			out.RemovalAnswer = clidoc.AnswerCouldNotCheck
			out.OutOfTime = u.OutOfTime
			out.Gone = u.Gone
		}
		if u.Reached {
			out.Verdict = u.Verdict.Kind.String()
			out.Over = verdictOverJSON(u.Over)
			out.RemovalAnswer = VerdictAnswer(u.Verdict)
			for _, c := range u.Verdict.Checks {
				jc := verdictCheckJSON{
					Check:    string(c.Name),
					Paths:    []string{},
					Evidence: removal.ScrubEvidence(c.Evidence, CheckEvidenceMax(c.Name)),
					Due:      c.Due,
					Answer:   clidoc.AnswerHeld,
				}
				if !c.Held() {
					jc.Answer = clidoc.AnswerCouldNotCheck
				}
				if !c.Review.IsZero() {
					jc.Review = c.Review.UTC().Format(time.RFC3339)
				}
				for _, p := range c.Paths {
					jc.Paths = append(jc.Paths, removal.ScrubEvidence(p, VerdictPathMax))
				}
				for _, it := range c.Items {
					jc.Items = append(jc.Items, verdictItemJSON{
						Repo:   removal.ScrubEvidence(it.Repo, VerdictPathMax),
						Kind:   it.Kind,
						Branch: removal.ScrubEvidence(it.Branch, VerdictPathMax),
					})
				}
				for _, id := range c.Sessions {
					if workspace.ValidSessionID(id) {
						jc.Sessions = append(jc.Sessions, id)
					}
				}
				out.Checks = append(out.Checks, jc)
			}
			for _, pc := range CollapsePaths(u.Verdict.Paths) {
				out.Paths = append(out.Paths, verdictPathJSON{
					Path:   removal.ScrubEvidence(pc.Path, VerdictPathMax),
					Class:  string(pc.Class),
					Notice: string(pc.Notice),
				})
			}
			out.Released = ReleasedDocs(u.Verdict.Released)
			for _, tree := range u.Verdict.Trim {
				out.Trim = append(out.Trim, removal.ScrubEvidence(tree, VerdictPathMax))
			}
			for _, k := range u.Verdict.TrimKept {
				out.TrimKept = append(out.TrimKept, verdictTrimJSON{
					Tree:   removal.ScrubEvidence(k.Tree, VerdictPathMax),
					Reason: removal.ScrubEvidence(k.Reason, VerdictEvidenceMax),
				})
			}
		}
		doc.Units = append(doc.Units, out)
	}
	for _, s := range stopped {
		if s == nil {
			continue
		}
		doc.LookupsStopped = &lookupsStoppedJSON{Reason: s.Reason, NotChecked: []string{}}
		for _, name := range s.NotChecked {
			doc.LookupsStopped.NotChecked = append(doc.LookupsStopped.NotChecked, removal.ScrubEvidence(name, VerdictNameMax))
		}
	}
	return doc
}

// pathNode is one directory or file in the tree CollapsePaths builds from a
// verdict's flat path list.
type pathNode struct {
	// entry is the rule's own entry at this path, nil for a directory the
	// rule named only things under.
	entry    *removal.PathClass
	children map[string]*pathNode
	// judged caches uniform's answer.
	judged *nodeUniformity
}

// nodeUniformity is whether everything under a node shares one class and
// notice, and whether a repository's work tree is at or under it.
type nodeUniformity struct {
	ok     bool
	class  removal.Class
	notice removal.Notice
	repo   bool
}

// CollapsePaths turns a verdict's flat, one-entry-per-path list into the
// lines a person reads. A directory whose entries all share one class and
// notice prints as one "<dir>/" line. A repository's work tree whose files
// are all tracked and whose git directory is pushed prints as one tracked
// line. Nothing collapses above a repository's work tree, and the instance
// root and the job directory ("job:") never collapse. The rule's own
// directory entries print as they are.
func CollapsePaths(paths []removal.PathClass) []removal.PathClass {
	roots := map[string]*pathNode{}
	var rootOrder []string
	var out []removal.PathClass
	for i := range paths {
		pc := paths[i]
		root, rel := "", pc.Path
		if strings.HasPrefix(rel, "job:") {
			root, rel = "job:", strings.TrimPrefix(rel, "job:")
		}
		rel = strings.TrimSuffix(rel, "/")
		if rel == "" || rel == "." {
			// An entry on a root itself prints as it is.
			out = append(out, pc)
			continue
		}
		n, ok := roots[root]
		if !ok {
			n = &pathNode{}
			roots[root] = n
			rootOrder = append(rootOrder, root)
		}
		for _, seg := range strings.Split(rel, "/") {
			if n.children == nil {
				n.children = map[string]*pathNode{}
			}
			child, ok := n.children[seg]
			if !ok {
				child = &pathNode{}
				n.children[seg] = child
			}
			n = child
		}
		n.entry = &pc
	}
	for _, root := range rootOrder {
		out = append(out, emitPaths(roots[root], root)...)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// emitPaths returns the lines for n's children, prefix being n's own path
// with its trailing slash.
func emitPaths(n *pathNode, prefix string) []removal.PathClass {
	var out []removal.PathClass
	for _, name := range sortedChildren(n) {
		child := n.children[name]
		if len(child.children) == 0 && child.entry != nil {
			out = append(out, *child.entry)
			continue
		}
		if u := uniform(child); u.ok {
			out = append(out, removal.PathClass{Path: prefix + name + "/", Class: u.class, Notice: u.notice})
			continue
		}
		if child.entry != nil {
			out = append(out, *child.entry)
		}
		out = append(out, emitPaths(child, prefix+name+"/")...)
	}
	return out
}

// uniform says whether everything under n shares one class and notice. A
// repository's work tree (a node holding a ".git/" entry) counts as tracked
// when everything else in it is tracked and its git directory is pushed, and
// marks every directory above it as one that doesn't collapse.
func uniform(n *pathNode) nodeUniformity {
	if n.judged != nil {
		return *n.judged
	}
	var u nodeUniformity
	switch {
	case len(n.children) == 0 && n.entry != nil:
		u = nodeUniformity{ok: true, class: n.entry.Class, notice: n.entry.Notice}
	default:
		git := n.children[".git"]
		repoRoot := git != nil && git.entry != nil && len(git.children) == 0 && strings.HasSuffix(git.entry.Path, "/")
		first, same, containsRepo := true, true, false
		for name, child := range n.children {
			if repoRoot && name == ".git" {
				continue
			}
			cu := uniform(child)
			if cu.repo {
				containsRepo = true
			}
			if !cu.ok {
				same = false
				continue
			}
			if first {
				u.class, u.notice, first = cu.class, cu.notice, false
			} else if cu.class != u.class || cu.notice != u.notice {
				same = false
			}
		}
		// A node with an entry of its own and paths under it prints both.
		if n.entry != nil {
			same = false
		}
		if repoRoot {
			u.ok = same && !first && !containsRepo && u.class == removal.ClassTracked && u.notice == "" && git.entry.Class == removal.ClassPushed
			u.repo = true
		} else {
			u.ok = same && !first && !containsRepo
			u.repo = containsRepo
		}
	}
	n.judged = &u
	return u
}

func sortedChildren(n *pathNode) []string {
	names := make([]string, 0, len(n.children))
	for name := range n.children {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// VerdictAnswer is the removal answer for a rule verdict: removed when the
// rule lets the unit go, otherwise what its keeping checks say. A keep with
// no check to class it is held, since something kept it.
func VerdictAnswer(v removal.Verdict) string {
	if v.Kind == removal.Reap {
		return clidoc.AnswerRemoved
	}
	held, failed := removal.ChecksHeldFailed(v.Checks)
	return clidoc.Combine(held || !failed, failed)
}
