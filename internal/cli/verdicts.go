package cli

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
	verdictNameMax     = 80
	verdictPathMax     = 400
	verdictEvidenceMax = 400
)

// gateReasonMax bounds the reason the removal gate or another acting step
// gave for keeping a path, in what the removal commands and niwa list print
// and record of it. The launch floor's refusal is the exception: its list of
// what a reap would keep (formatWayOut) cuts the reason like evidence. What
// the before_remove command said is cut far shorter where the gate quotes it;
// the room is for the names of missing secrets, why each has no value and what
// to do, which are lost at the end of the line when it is cut like evidence.
const gateReasonMax = 2400

// checkEvidenceMax bounds the evidence of the check named name: the gate's is
// its reason.
func checkEvidenceMax(name removal.CheckName) int {
	if name == removal.CheckGate {
		return gateReasonMax
	}
	return verdictEvidenceMax
}

// unitVerdict is one unit a verdict-only pass judged: its name, whether the
// pass reached it, and the rule's whole verdict.
type unitVerdict struct {
	Name string
	// Reached is false for a unit the pass's deadline left unjudged or cut
	// short mid-evaluation. A unit whose lock another command holds is
	// reached: it carries a lock check that couldn't run.
	Reached bool
	Verdict removal.Verdict
	// Over is what the mode found of the unit's over question, nil for a
	// unit it doesn't apply to.
	Over *verdictOver
	// OutOfTime names what ran out of time in a unit the pass started on and
	// cut short: a check's name, or outOfTimeSessionFacts or
	// outOfTimeAfterChecks, or outOfTimePass for a unit the pass's deadline
	// left unstarted. Empty for a reached unit and for a gone one.
	OutOfTime string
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
	// outOfTimePass is a unit the pass's shared deadline ended before its
	// turn: the pass never started on it.
	outOfTimePass = "pass"
)

// notReachedUnrecorded is the label of an unreached unit that carries no
// reason. No path through the pass builds one; a test fails if one prints.
const notReachedUnrecorded = "not reached: no reason was recorded"

// verdictLabel is what a unit's verdict prints as.
func (u unitVerdict) verdictLabel() string {
	if !u.Reached {
		if u.Gone {
			return "not reached: the instance was removed after the pass listed it"
		}
		switch u.OutOfTime {
		case "":
			return notReachedUnrecorded
		case outOfTimePass:
			return "not reached: the pass's time ran out before its turn"
		case outOfTimeSessionFacts:
			return "not reached: reading its sessions' facts ran out of time"
		case outOfTimeAfterChecks:
			return "not reached: its time ran out after its checks"
		}
		return "not reached: the " + u.OutOfTime + " check ran out of time"
	}
	return u.Verdict.Kind.String()
}

// printVerdictsText prints each unit's verdict: its name and verdict, every
// keeping check in rule order with its paths and evidence, and the class of
// every path, directories whose entries share a class collapsed into one
// line. Every unit-sourced string passes removal.ScrubEvidence first; no file
// contents are read or printed.
func printVerdictsText(w io.Writer, vs []unitVerdict) {
	for _, u := range vs {
		fmt.Fprintf(w, "%s: %s\n", removal.ScrubEvidence(u.Name, verdictNameMax), u.verdictLabel())
		if !u.Reached {
			continue
		}
		for _, line := range verdictOverLines(u.Over) {
			fmt.Fprintln(w, line)
		}
		for _, c := range u.Verdict.Checks {
			fmt.Fprintf(w, "  %s check: %s\n", c.Name, removal.ScrubEvidence(c.Evidence, checkEvidenceMax(c.Name)))
			for _, p := range c.Paths {
				fmt.Fprintf(w, "    %s\n", removal.ScrubEvidence(p, verdictPathMax))
			}
		}
		for _, tree := range u.Verdict.Trim {
			fmt.Fprintf(w, "  trim: %s (idle build tree)\n", removal.ScrubEvidence(tree, verdictPathMax))
		}
		for _, k := range u.Verdict.TrimKept {
			fmt.Fprintf(w, "  build tree kept: %s: %s\n",
				removal.ScrubEvidence(k.Tree, verdictPathMax), removal.ScrubEvidence(k.Reason, verdictEvidenceMax))
		}
		paths := collapsePaths(u.Verdict.Paths)
		if len(paths) == 0 {
			continue
		}
		fmt.Fprintf(w, "  paths:\n")
		for _, pc := range paths {
			notice := ""
			if pc.Notice != "" {
				notice = " (" + string(pc.Notice) + ")"
			}
			fmt.Fprintf(w, "    %s %s%s\n", removal.ScrubEvidence(pc.Path, verdictPathMax), pc.Class, notice)
		}
	}
}

// printLookupStop says, once and after every verdict, why a run stopped asking
// GitHub and which units it left without that check. A branch's own line only
// says it wasn't checked. A name here is no verdict, which stays on the
// instance's own line: normally a keep, but the missing lookup keeps nothing
// when a release or another live remote branch covers the commits, an instance
// whose time ran out prints as not reached, and in two cases a `scan` check
// reports the commits instead of a `forge` one: commits checked out without a
// branch (`held`) and commits niwa refused to count (`could-not-check`).
func printLookupStop(w io.Writer, s *lookupStop) {
	if s == nil {
		return
	}
	fmt.Fprintf(w, "%s, so niwa stopped asking about pull requests. Instances with a branch it didn't look up:\n",
		removal.ScrubEvidence(lookupStopText(s.Reason, s.Limit), verdictEvidenceMax))
	for _, name := range s.NotChecked {
		fmt.Fprintf(w, "  %s\n", removal.ScrubEvidence(name, verdictNameMax))
	}
}

// verdictsDoc is the niwa.verdicts/v1 document.
type verdictsDoc struct {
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

// printVerdictsJSON prints the units as a niwa.verdicts/v1 document, with
// the fields, collapsed paths and scrubbing the text form has. A unit the
// pass didn't reach carries verdict "keep", since nothing removes it, and
// reached false. stopped, when given and not nil, is the run's lookup stop.
func printVerdictsJSON(w io.Writer, vs []unitVerdict, stopped ...*lookupStop) error {
	doc := verdictsDoc{Schema: clidoc.KindVerdicts, Judgment: append([]string(nil), verdictJudgment...), Units: []verdictUnitJSON{}}
	for _, u := range vs {
		out := verdictUnitJSON{
			Instance: removal.ScrubEvidence(u.Name, verdictNameMax),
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
			out.RemovalAnswer = verdictAnswer(u.Verdict)
			for _, c := range u.Verdict.Checks {
				jc := verdictCheckJSON{
					Check:    string(c.Name),
					Paths:    []string{},
					Evidence: removal.ScrubEvidence(c.Evidence, checkEvidenceMax(c.Name)),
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
					jc.Paths = append(jc.Paths, removal.ScrubEvidence(p, verdictPathMax))
				}
				for _, it := range c.Items {
					jc.Items = append(jc.Items, verdictItemJSON{
						Repo:   removal.ScrubEvidence(it.Repo, verdictPathMax),
						Kind:   it.Kind,
						Branch: removal.ScrubEvidence(it.Branch, verdictPathMax),
					})
				}
				for _, id := range c.Sessions {
					if workspace.ValidSessionID(id) {
						jc.Sessions = append(jc.Sessions, id)
					}
				}
				out.Checks = append(out.Checks, jc)
			}
			for _, pc := range collapsePaths(u.Verdict.Paths) {
				out.Paths = append(out.Paths, verdictPathJSON{
					Path:   removal.ScrubEvidence(pc.Path, verdictPathMax),
					Class:  string(pc.Class),
					Notice: string(pc.Notice),
				})
			}
			out.Released = releasedDocs(u.Verdict.Released)
			for _, tree := range u.Verdict.Trim {
				out.Trim = append(out.Trim, removal.ScrubEvidence(tree, verdictPathMax))
			}
			for _, k := range u.Verdict.TrimKept {
				out.TrimKept = append(out.TrimKept, verdictTrimJSON{
					Tree:   removal.ScrubEvidence(k.Tree, verdictPathMax),
					Reason: removal.ScrubEvidence(k.Reason, verdictEvidenceMax),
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
			doc.LookupsStopped.NotChecked = append(doc.LookupsStopped.NotChecked, removal.ScrubEvidence(name, verdictNameMax))
		}
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(doc)
}

// pathNode is one directory or file in the tree collapsePaths builds from a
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

// collapsePaths turns a verdict's flat, one-entry-per-path list into the
// lines a person reads. A directory whose entries all share one class and
// notice prints as one "<dir>/" line. A repository's work tree whose files
// are all tracked and whose git directory is pushed prints as one tracked
// line. Nothing collapses above a repository's work tree, and the instance
// root and the job directory ("job:") never collapse. The rule's own
// directory entries print as they are.
func collapsePaths(paths []removal.PathClass) []removal.PathClass {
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

// verdictAnswer is the removal answer for a rule verdict: removed when the
// rule lets the unit go, otherwise what its keeping checks say. A keep with
// no check to class it is held, since something kept it.
func verdictAnswer(v removal.Verdict) string {
	if v.Kind == removal.Reap {
		return clidoc.AnswerRemoved
	}
	held, failed := removal.ChecksHeldFailed(v.Checks)
	return clidoc.Combine(held || !failed, failed)
}

// recordAnswer is the removal answer of a unit record, from its verdict and
// the class of each check that kept it. A unit the rule never judged has
// none. A unit the rule let go but an acting step kept (KeptReason) answers
// by the class stored beside the reason, held when the record has none.
func recordAnswer(u *removal.UnitRecord) string {
	switch {
	case u.Verdict == "":
		return ""
	case u.Verdict == removal.Reap.String() && u.KeptReason == "":
		return clidoc.AnswerRemoved
	}
	held, failed := false, false
	for _, k := range u.KeptBy {
		if k.Held() {
			held = true
		} else {
			failed = true
		}
	}
	if u.KeptReason != "" {
		// A record written before the class existed has none: held.
		if u.KeptReasonClass == removal.UnitClassCouldNotCheck {
			failed = true
		} else {
			held = true
		}
	}
	return clidoc.Combine(held || !failed, failed)
}
