package removal

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// Listed is one thing a keep is for that isn't a file: a ref, a stash, a
// commit. Two with the same Key are the same thing, found twice.
type Listed struct {
	Key, Text string
}

// ListWork makes the repository checks that follow list every ref, stash and
// commit they keep for (Check.Listed), for a caller that shows a person all a
// removal deletes. What they can't list, such as a repository niwa won't run
// git in, counts as a check that couldn't run instead of an item found.
func (e *Env) ListWork() { e.listWork = true }

func (e *Env) listsWork() bool { return e != nil && e.listWork }

// unlistable makes each of keeps a check that couldn't run.
func unlistable(keeps []Check) []Check {
	out := append([]Check(nil), keeps...)
	for i := range out {
		out[i].Class = KeepCouldNotCheck
	}
	return out
}

// CommitKey is the Key of a commit, wherever it was found.
func CommitKey(id string) string { return "commit:" + id }

// RefKey is the Key of a ref of the clone at rel in the instance.
func RefKey(rel, name string) string { return "ref:" + rel + ":" + name }

// StashKey is the Key of a stash of the clone at rel in the instance.
func StashKey(rel, name string) string { return "stash:" + rel + ":" + name }

// CommitText names a commit by its id and its whole subject.
func CommitText(id, subject string) string {
	return "commit " + shortID(id) + " " + strconv.Quote(subject)
}

// heldList is what one of heldOutcome's keeps is for: what says it without a
// name, and refs are the refs with the label each is named by.
type heldList struct {
	what string
	refs []labelledRef
}

type labelledRef struct {
	ref
	label string
}

// provedIDs is what a proof remote holds of refs, as far as held says: the
// tips the remotes list and each ref it didn't leave unheld.
func (held heldOutcome) provedIDs(refs []ref) []string {
	ids := append([]string(nil), held.tips...)
	for _, rf := range refs {
		if !held.unheld[rf.Name] {
			ids = append(ids, rf.OID)
		}
	}
	return ids
}

// listRefWork is l's refs, then every commit they reach that proved doesn't. A
// HEAD at the commit of another ref of l isn't named beside it.
func (e *Env) listRefWork(ctx context.Context, t repoTarget, o callOpts, l heldList, proved []string) ([]Listed, error) {
	var out []Listed
	var tips []string
	named := map[string]bool{}
	for _, rf := range l.refs {
		tips = append(tips, rf.OID)
		if !isHeadLabel(rf.Name) {
			named[rf.OID] = true
			out = append(out, Listed{RefKey(t.clone, rf.Name), rf.label})
		}
	}
	for _, rf := range l.refs {
		if isHeadLabel(rf.Name) && !named[rf.OID] {
			out = append(out, Listed{"head:" + rf.OID, rf.label})
		}
	}
	commits, err := e.listCommits(ctx, t, o, tips, proved)
	return append(out, commits...), err
}

// listStashWork is each stash of names with its message, then every commit a
// stash was made on that proved doesn't reach.
func (e *Env) listStashWork(ctx context.Context, t repoTarget, o callOpts, names, proved []string) ([]Listed, error) {
	cmd, err := e.gitCommand(ctx, t.Dirs, o, "log", "-g", "-z", "--format=%H%x00%gs", "refs/stash")
	if err != nil {
		return nil, err
	}
	out, err := run(cmd)
	if err != nil {
		return nil, fmt.Errorf("reading the stashes: %w", err)
	}
	fields := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	if len(fields) != 2*len(names) {
		return nil, fmt.Errorf("reading the stashes: %d listed and %d read", len(names), len(fields)/2)
	}
	var listed []Listed
	var bases []string
	for i, name := range names {
		listed = append(listed, Listed{StashKey(t.clone, name), name + " " + strconv.Quote(fields[2*i+1])})
		bases = append(bases, fields[2*i]+"^1")
	}
	commits, err := e.listCommits(ctx, t, o, bases, proved)
	return append(listed, commits...), err
}

// listCommits is every commit that tips reach and not doesn't, newest first.
// An id of not that the clone lacks is passed over, which can only make the
// list longer: a remote may be ahead of the clone.
func (e *Env) listCommits(ctx context.Context, t repoTarget, o callOpts, tips, not []string) ([]Listed, error) {
	var in strings.Builder
	for _, id := range uniq(tips) {
		in.WriteString(id + "\n")
	}
	for _, id := range uniq(not) {
		in.WriteString("^" + id + "\n")
	}
	cmd, err := e.gitCommand(ctx, t.Dirs, o, "rev-list", "--topo-order", "--ignore-missing", "--stdin", "--format=:%s")
	if err != nil {
		return nil, err
	}
	cmd.Stdin = strings.NewReader(in.String())
	out, err := run(cmd)
	if err != nil {
		return nil, fmt.Errorf("listing the commits: %w", err)
	}
	return parseCommits(string(out))
}

// parseCommits reads what rev-list --format=:%s wrote: for each commit a line
// with its id and a line with its subject. The colon is there because git
// writes no second line at all when the subject is empty.
func parseCommits(out string) ([]Listed, error) {
	var commits []Listed
	for out != "" {
		head, rest, ok := strings.Cut(out, "\n")
		id, isCommit := strings.CutPrefix(head, "commit ")
		subject, rest, whole := strings.Cut(rest, "\n")
		subject, isSubject := strings.CutPrefix(subject, ":")
		if !ok || !isCommit || !whole || !isSubject {
			return nil, fmt.Errorf("listing the commits: git wrote a line that does not parse: %q", head)
		}
		commits = append(commits, Listed{CommitKey(id), CommitText(id, subject)})
		out = rest
	}
	return commits, nil
}

// listLost is every leftover commit of lost, the ones that go with it
// included.
func listLost(lost []LostCommit) []Listed {
	var out []Listed
	for _, c := range lost {
		for _, one := range append([]LostCommit{c}, c.With...) {
			out = append(out, Listed{CommitKey(one.Commit), CommitText(one.Commit, one.Subject)})
		}
	}
	return out
}
