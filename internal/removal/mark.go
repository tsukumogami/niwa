package removal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/jobstate"
)

// The retire mark: <instance>/.niwa/retired.json, saying the unit's work is
// over. niwa writes it when the workspace's over command answers over, or
// when a person retires the unit. A mark loosens nothing on its own: a
// marked unit still goes through the rule. It counts only when its ledger
// entry vouches for it, so a mark the unit's agent writes counts for
// nothing.

// MarkSchema is the retire mark's schema name. Pending a decision on whether
// to match the format an earlier remover used for the same file.
const MarkSchema = "niwa.retire/v1"

// MarkName is the mark's path under .niwa.
const MarkName = "retired.json"

// MarkPath is the mark's path relative to the instance.
const MarkPath = niwaDirName + "/" + MarkName

// ReasonNotWrittenByNiwa is the reason a mark with no matching ledger entry
// reads as no mark.
const ReasonNotWrittenByNiwa = "mark not written by niwa"

// MarkedBy names what wrote a mark: niwa's version and the writer, the over
// command or a person's retire.
type MarkedBy struct {
	Niwa   string       `json:"niwa"`
	Writer LedgerWriter `json:"writer"`
}

// BasisBranch is one local branch and its head, in the repository at Repo,
// a slash-separated path inside the instance.
type BasisBranch struct {
	Repo string `json:"repo"`
	Name string `json:"name"`
	Head string `json:"head"`
}

// MarkBasis is what niwa read when it wrote the mark: the unit's sessions
// and the branches the repository walk found.
type MarkBasis struct {
	Sessions []string      `json:"sessions"`
	Branches []BasisBranch `json:"branches"`
}

// Mark is the retire mark.
type Mark struct {
	Schema          string    `json:"schema"`
	InstanceName    string    `json:"instance_name"`
	InstanceCreated time.Time `json:"instance_created"`
	// MarkedAt is UTC, whole seconds.
	MarkedAt time.Time `json:"marked_at"`
	MarkedBy MarkedBy  `json:"marked_by"`
	Basis    MarkBasis `json:"basis"`
	// Attribution is who marked the unit over, as niwa placed the caller of
	// the retire that wrote it. It is nil on a mark the over command wrote,
	// and on one written before niwa placed callers, which reads as it did.
	Attribution *attribution.Attribution `json:"attribution,omitempty"`
}

// MarkKind is what reading a unit's mark found.
type MarkKind uint8

const (
	// MarkNone is no mark: none there, or one that doesn't count.
	MarkNone MarkKind = iota
	// MarkValid is a mark niwa wrote for this instance that nothing has
	// voided since.
	MarkValid
	// MarkVoided is a mark niwa wrote that later work voided. The file
	// stays; the unit reads as unmarked.
	MarkVoided
)

func (k MarkKind) String() string {
	switch k {
	case MarkValid:
		return "valid"
	case MarkVoided:
		return "voided"
	}
	return "none"
}

// MarkState is what ReadMark found. Reason says why a mark there doesn't
// count or was voided; it is empty when there is no file at all. Mark and
// Entry are set when the file parsed and, for Entry, when its ledger entry
// matched.
//
// Unreadable tells a mark that can't be judged from one that isn't there or
// doesn't count: the .niwa directory, the mark, the instance's creation time
// or the ledger couldn't be read or parsed. Kind is MarkNone then, so a
// removal pass treats it as no mark; a reader that would act on "not over"
// has to check Unreadable first.
type MarkState struct {
	Kind       MarkKind
	Reason     string
	Unreadable bool
	Mark       *Mark
	Entry      *LedgerEntry
}

// Disagreement is the refusal recorded against a mark that stays valid, or
// nil.
func (s MarkState) Disagreement() *Disagreement {
	if s.Entry == nil {
		return nil
	}
	return s.Entry.Disagreement
}

// VoidInput is what voids a mark: the latest session activity in the unit
// (a person's, an unattributed turn's or that of an entry niwa can't count,
// SessionFacts.LatestActivity), and
// the branches as they are now. Branches is called only when the mark
// is otherwise valid and its basis names a branch.
type VoidInput struct {
	LastActivity time.Time
	Branches     func() ([]BasisBranch, error)
}

// NewMark builds the mark niwa writes for the instance at instancePath,
// marked at at by writer, with the sessions and branches it read.
func NewMark(instancePath string, writer LedgerWriter, version string, sessions []string, branches []BasisBranch, at time.Time) (Mark, error) {
	created, err := InstanceCreated(instancePath)
	if err != nil {
		return Mark{}, err
	}
	if sessions == nil {
		sessions = []string{}
	}
	b := append([]BasisBranch{}, branches...)
	sortBranches(b)
	return Mark{
		Schema:          MarkSchema,
		InstanceName:    filepath.Base(instancePath),
		InstanceCreated: created,
		MarkedAt:        at.UTC().Truncate(time.Second),
		MarkedBy:        MarkedBy{Niwa: version, Writer: writer},
		Basis:           MarkBasis{Sessions: append([]string{}, sessions...), Branches: b},
	}, nil
}

// WriteMark writes m to the instance's .niwa/retired.json through the
// ledger, so its entry is saved before the mark is in place. An attribution
// that can't stand in a record is refused before anything is written. The
// caller holds the instance's lock.
func WriteMark(ledger LedgerStore, instancePath string, m Mark) error {
	if a := m.Attribution; a != nil {
		if err := a.Check(jobstate.ValidSessionID); err != nil {
			return fmt.Errorf("the mark: %w", err)
		}
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return ledger.WriteRecord(instancePath, MarkName, b, m.MarkedBy.Writer, m.MarkedAt)
}

// ReadMark reads the instance's mark and says whether it counts.
//
// The mark is read through the shared reader, relative to a .niwa opened
// O_DIRECTORY|O_NOFOLLOW: opened O_NOFOLLOW|O_NONBLOCK, fstat'ed as a
// regular file the user owns, at most 64 KiB, and decoded strictly. It
// counts when it carries MarkSchema, names this instance's directory and
// creation time, isn't dated after now, and matches its ledger entry. Any
// other mark is no mark, with the reason; one with no matching entry reads
// "mark not written by niwa".
//
// With void set, a mark that counts is then checked against later work: a
// session active after marked_at, or a basis branch whose head moved or
// that is gone, voids it. A voided mark stays in place.
func ReadMark(ledger LedgerStore, instancePath string, now time.Time, void *VoidInput) MarkState {
	return readMark(ledger.Load, instancePath, now, void)
}

// PeekMark is ReadMark for a reader that must change nothing on disk: it
// leaves in place a ledger that belongs to an instance that no longer exists,
// which ReadMark removes. It gives the answer ReadMark gives with void nil, so
// a mark that later work would void still counts, as it does for the wake pass.
func PeekMark(ledger LedgerStore, instancePath string, now time.Time) MarkState {
	return readMark(ledger.peek, instancePath, now, nil)
}

// readMark is ReadMark over load, the read of the instance's ledger.
func readMark(load func(instancePath string) (Ledger, error), instancePath string, now time.Time, void *VoidInput) MarkState {
	d := openNiwaDir(instancePath)
	defer d.close()
	if d.absent {
		return MarkState{}
	}
	if err := d.usable(); err != nil {
		return MarkState{Unreadable: true, Reason: "mark could not be read: " + errText(err)}
	}
	present, err := d.present(MarkName)
	if !present {
		return MarkState{}
	}
	if err != nil {
		return MarkState{Unreadable: true, Reason: "mark could not be read: " + errText(err)}
	}
	b, err := d.read(MarkName, maxRecordBytes)
	if err != nil {
		return MarkState{Unreadable: true, Reason: "mark could not be read: " + errText(err)}
	}
	var m Mark
	if err := decodeRecord(b, MarkSchema, &m); err != nil {
		return MarkState{Unreadable: true, Reason: "mark does not count: " + err.Error()}
	}
	if a := m.Attribution; a != nil {
		if err := a.Check(jobstate.ValidSessionID); err != nil {
			return MarkState{Unreadable: true, Reason: "mark does not count: " + err.Error()}
		}
	}
	st := MarkState{Mark: &m}
	if m.InstanceName != filepath.Base(instancePath) {
		st.Reason = "mark names another instance"
		return st
	}
	created, err := InstanceCreated(instancePath)
	if err != nil {
		st.Unreadable = true
		st.Reason = "mark could not be matched with the instance: " + err.Error()
		return st
	}
	if !m.InstanceCreated.Equal(created) {
		st.Reason = "mark was made for another instance: its creation time differs"
		return st
	}
	if m.MarkedAt.IsZero() {
		st.Reason = "mark records no time"
		return st
	}
	if m.MarkedAt.After(now) {
		st.Reason = "mark is dated in the future"
		return st
	}
	l, err := load(instancePath)
	if err != nil {
		st.Unreadable = true
		st.Reason = ReasonNotWrittenByNiwa + ": " + err.Error()
		return st
	}
	e, err := l.Verify(MarkName, b)
	if err != nil {
		st.Reason = ReasonNotWrittenByNiwa
		return st
	}
	st.Entry = &e
	st.Kind = MarkValid
	if void != nil {
		if why := voided(m, *void); why != "" {
			st.Kind, st.Reason = MarkVoided, "mark voided: "+why
		}
	}
	return st
}

// voided says why later work voids m, or "" when nothing does.
func voided(m Mark, in VoidInput) string {
	// marked_at holds whole seconds, so activity within the second the mark
	// was written doesn't count as after it.
	if !in.LastActivity.IsZero() && in.LastActivity.Truncate(time.Second).After(m.MarkedAt) {
		return "a session was active after the mark, at " + in.LastActivity.UTC().Format(time.RFC3339)
	}
	if len(m.Basis.Branches) == 0 || in.Branches == nil {
		return ""
	}
	now, err := in.Branches()
	if err != nil {
		return "the branches could not be read: " + err.Error()
	}
	heads := make(map[[2]string]string, len(now))
	for _, b := range now {
		heads[[2]string{b.Repo, b.Name}] = b.Head
	}
	for _, b := range m.Basis.Branches {
		head, ok := heads[[2]string{b.Repo, b.Name}]
		switch {
		case !ok:
			return fmt.Sprintf("branch %s in %s is gone", b.Name, b.Repo)
		case head != b.Head:
			return fmt.Sprintf("branch %s in %s moved", b.Name, b.Repo)
		}
	}
	return ""
}

// RemoveMarkWrittenSince removes the instance's mark when it is a regular
// file the user owns whose marked_at is no earlier than since (to the
// second) and that its ledger entry doesn't vouch for, and drops the entry.
// It is the clean-up after an over command that didn't answer over, so a
// mark the command wrote itself doesn't stand. A mark from before since,
// niwa's own mark, one that can't be read or one with no readable marked_at
// is left. The caller holds the instance's lock.
func RemoveMarkWrittenSince(ledger LedgerStore, instancePath string, since time.Time) (bool, error) {
	d := openNiwaDir(instancePath)
	defer d.close()
	if d.absent {
		return false, nil
	}
	if err := d.usable(); err != nil {
		return false, err
	}
	b, err := d.read(MarkName, maxRecordBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, nil
	}
	var head struct {
		MarkedAt time.Time `json:"marked_at"`
	}
	if err := json.NewDecoder(bytes.NewReader(b)).Decode(&head); err != nil || head.MarkedAt.IsZero() {
		return false, nil
	}
	if head.MarkedAt.Before(since.Truncate(time.Second)) {
		return false, nil
	}
	if _, err := ledger.Verify(instancePath, MarkName, b); err == nil {
		// niwa's own mark, written before the call: the call didn't
		// write it.
		return false, nil
	}
	if err := unix.Unlinkat(d.fd, MarkName, 0); err != nil && !errors.Is(err, unix.ENOENT) {
		return false, &fs.PathError{Op: "remove", Path: MarkPath, Err: err}
	}
	_ = ledger.ForgetRecord(instancePath, MarkName)
	return true, nil
}

// RecordMarkDisagreement records a removal step's refusal of a marked unit
// on the mark's ledger entry, leaving the mark valid.
func RecordMarkDisagreement(ledger LedgerStore, instancePath, step, message string, at time.Time) error {
	return ledger.SetDisagreement(instancePath, MarkName, Disagreement{Step: step, Message: message, At: at})
}

// ClearMarkDisagreement removes the refusal recorded against the mark.
func ClearMarkDisagreement(ledger LedgerStore, instancePath string) error {
	return ledger.ClearDisagreement(instancePath, MarkName)
}

// ReadBranches lists every local branch and its head in each repository the
// walk finds in the instance, for a mark's basis and for checking one. Each
// repository goes through the configuration check before the ref listing,
// as on every git call the removal makes. A linked worktree shares its
// repository's branches and isn't listed again. A path the walk couldn't
// read, a .git entry in another letter case (a *GitVariantError), or a
// repository whose configuration check or listing fails, is an error: the
// branches can't be told then.
func (e *Env) ReadBranches(ctx context.Context, instance string) ([]BasisBranch, error) {
	if e == nil {
		return nil, errors.New("git can't be run for this pass")
	}
	f := walkUnit(ctx, Unit{InstancePath: instance}, Policy{})
	if err := f.unlisted(); err != nil {
		return nil, err
	}
	var out []BasisBranch
	for _, r := range f.repos {
		if r.Linked || r.Prunable {
			continue
		}
		t := repoTarget{Rel: r.Rel, Base: r.Base, Dirs: r.dirs(), wtInfo: r.wtInfo, gitInfo: r.gitInfo, walk: &f, repo: r}
		rc, res, ok := e.openRepo(ctx, t)
		if !ok {
			why := r.Rel + ": the configuration check kept it"
			if len(res.keeps) > 0 {
				why = res.keeps[0].Evidence
			}
			return nil, errors.New(why)
		}
		refs, warn, err := listRefs(ctx, e, r.dirs(), callOpts{excludesUnset: rc.excludesUnset})
		if err != nil {
			return nil, fmt.Errorf("%s: %v", r.Rel, err)
		}
		if warn != "" {
			return nil, fmt.Errorf("%s: %s", r.Rel, warn)
		}
		repo := filepath.ToSlash(r.Rel)
		for _, ref := range refs {
			name, ok := strings.CutPrefix(ref.Name, "refs/heads/")
			if !ok {
				continue
			}
			out = append(out, BasisBranch{Repo: repo, Name: name, Head: ref.OID})
		}
	}
	sortBranches(out)
	return out, nil
}

// WorktreeHead is one worktree's HEAD, in the repository at Repo: Path is
// the worktree's path inside the instance, slash-separated, as a detached
// release names it, and Detached says HEAD is on no branch.
type WorktreeHead struct {
	Repo     string
	Path     string
	Head     string
	Detached bool
}

// ReadWorktreeHeads lists every worktree inside the instance that each
// repository the walk finds there lists, with its HEAD, for a detached
// release: release add pins one to its HEAD and release list asks whether
// one still applies. It reads the way ReadBranches does, each repository
// through the configuration check before its worktree listing, and a
// linked worktree's repository is listed once, through its clone. A
// worktree outside the instance, or on an unborn branch, isn't listed. A
// path the walk couldn't read, a .git entry in another letter case (a
// *GitVariantError), or a repository whose check or listing fails, is an
// error.
func (e *Env) ReadWorktreeHeads(ctx context.Context, instance string) ([]WorktreeHead, error) {
	if e == nil {
		return nil, errors.New("git can't be run for this pass")
	}
	f := walkUnit(ctx, Unit{InstancePath: instance}, Policy{})
	if err := f.unlisted(); err != nil {
		return nil, err
	}
	var out []WorktreeHead
	for _, r := range f.repos {
		if r.Linked || r.Prunable {
			continue
		}
		t := repoTarget{Rel: r.Rel, Base: r.Base, Dirs: r.dirs(), wtInfo: r.wtInfo, gitInfo: r.gitInfo, walk: &f, repo: r}
		rc, res, ok := e.openRepo(ctx, t)
		if !ok {
			why := r.Rel + ": the configuration check kept it"
			if len(res.keeps) > 0 {
				why = res.keeps[0].Evidence
			}
			return nil, errors.New(why)
		}
		entries, err := listWorktrees(ctx, e, r.dirs(), callOpts{excludesUnset: rc.excludesUnset})
		if err != nil {
			return nil, fmt.Errorf("%s: %v", r.Rel, err)
		}
		repo := filepath.ToSlash(r.Rel)
		for _, en := range entries {
			if en.Bare || en.OID == "" || strings.Trim(en.OID, "0") == "" {
				continue
			}
			p, ok := f.instanceRel(en.Path)
			if !ok {
				continue
			}
			out = append(out, WorktreeHead{Repo: repo, Path: p, Head: en.OID, Detached: en.Detached})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Repo != out[j].Repo {
			return out[i].Repo < out[j].Repo
		}
		return out[i].Path < out[j].Path
	})
	return out, nil
}

func sortBranches(b []BasisBranch) {
	sort.Slice(b, func(i, j int) bool {
		if b[i].Repo != b[j].Repo {
			return b[i].Repo < b[j].Repo
		}
		return b[i].Name < b[j].Name
	})
}
