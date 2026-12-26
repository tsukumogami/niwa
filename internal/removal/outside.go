package removal

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// stateTempPrefix starts the name of the temp file the instance marker is
// written through before it is renamed over instance.json
// (workspace.StateTempPrefix; this package keeps its own copy of the literal
// and each package's tests pin it). A temp file a kill left behind is niwa's own, so it never holds an
// instance on "files outside every repository".
const stateTempPrefix = "instance.json.tmp-"

// storeTemp matches the temp files three of niwa's files under .niwa are
// written through: the settings file of a composed launch and the hold
// (workspace.WriteStoreFile), and the authority record
// (workspace.WriteAuthorityRecord and the record's later changes).
var storeTemp = regexp.MustCompile(`^(launch-settings\.json|dispatch-retain)\.[0-9]+\.tmp$|^\.authority\.json\.[0-9a-f]{16}$`)

// storeTempAge is how long a temp file storeTemp matches must have gone
// without a write to count as one a kill left. The ten minutes are there for
// niwa authority change: it writes the authority record under the record's own
// lock and not the instance's, so nothing else stops a pass from judging a
// stopped session's folder during that write. A dispatch and a watch write that
// record without the instance's lock too, but in an instance they made moments
// before, which no pass takes that soon. Resume and reset put it back under the
// lock. ComposeLaunch writes the settings file without the lock, but there the
// registration's hold keeps the folder. The hold itself is written under it.
const storeTempAge = 10 * time.Minute

// storeTempLeft reports whether d, an entry named name directly under an
// instance's .niwa directory, is a temp file a killed write left. Such a file
// holds no work, and would otherwise keep the folder for good. That goes for
// what a killed dispatch, watch or authority change left as well as for a
// killed registration. Any doubt keeps the folder: a link, a directory, a time
// that can't be read or is in the future, or no clock to compare it with.
func storeTempLeft(name string, d fs.DirEntry, now time.Time) bool {
	if now.IsZero() || !storeTemp.MatchString(name) || !d.Type().IsRegular() {
		return false
	}
	info, err := d.Info()
	return err == nil && info.Mode().IsRegular() && !info.ModTime().After(now.Add(-storeTempAge))
}

// niwaGeneratedName reports whether name, an entry directly under an
// instance's .niwa directory, is one niwa itself writes.
func niwaGeneratedName(name string) bool {
	return niwaGenerated[name] || strings.HasPrefix(name, stateTempPrefix)
}

// niwaGenerated are the entries niwa itself writes directly under an
// instance's .niwa directory: its state and records, the plugin and
// marketplace trees it links there, its locks and spill files, the retire
// mark, the unit record and the discard record. Anything else found there is
// unique, like any other loose file, unless checkOutside knows it by its name:
// a state file's temp file, a temp file storeTempLeft accepts, what a detached
// dispatch captured (dispatchCapture), or a pid record. A discard record is niwa's whoever wrote
// it: what it releases is its reader's question. The mark is niwa's record of
// an answer, not work: whether it counts is the mark reader's question, and a
// unit holding one is no less disposable for it. The unit record is the
// pass's own note of what it found.
// The pid records in pids are judged one by one in checkOutside: a regular
// file named <pid>.json is generated and anything else there is unique.
var niwaGenerated = map[string]bool{
	MarkName:               true,
	UnitName:               true,
	DiscardName:            true,
	"instance.json":        true,
	"launch-plugins.json":  true,
	"launch-settings.json": true,
	"authority.json":       true,
	"capture-pending.json": true,
	"dispatch-pending":     true,
	"dispatch-retain":      true,
	"dispatch-prompts":     true,
	"attach.lock":          true,
	"sessions":             true,
	"plugin":               true,
	"marketplaces":         true,
}

// dispatchCapture reports whether name is one of the files a detached
// dispatch captures its agent's standard output or error in,
// dispatch-<program>.out and dispatch-<program>.err.
func dispatchCapture(name string) bool {
	stem, ok := strings.CutPrefix(name, "dispatch-")
	if !ok {
		return false
	}
	program, stream, ok := strings.Cut(stem, ".")
	return ok && program != "" && !strings.ContainsAny(program, "./") && (stream == "out" || stream == "err")
}

// niwaSkillsDelivery is where apply delivers plugin trees into the Codex
// skills directory of the instance, and the owner line its copies carry: the
// directory relative to the instance, and the sentinel owner. It reads both
// from the plan apply itself writes from, not from a list of its own. Apply
// delivers niwa's own plugin there and every plugin the workspace
// configures, each as a direct child of the directory.
func niwaSkillsDelivery(instance string) (dir, owner string, ok bool) {
	tree := workspace.NiwaPluginTreeRoot(instance)
	plan, err := agentplan.For(agent.AgentCodex).NiwaPluginPlan(agentplan.NiwaPluginInputs{Dir: instance, Source: tree})
	if err != nil || len(plan.Entries) != 1 {
		return "", "", false
	}
	r, err := filepath.Rel(instance, plan.Entries[0].Path)
	if err != nil {
		return "", "", false
	}
	return path.Dir(filepath.ToSlash(r)), plan.Entries[0].Owner, true
}

// applyDelivered reports whether the entry at p, a direct child of the
// skills directory, is one of apply's deliveries (niwa's own plugin or a
// configured one) by shape, as apply itself recognizes its
// own (deliverPlanTree): a link, which only apply plants there and which
// removing leaves its target alone, or a real directory carrying the owner
// sentinel. Only that is generated. A real directory without the sentinel is
// a person's own and is walked, so what is inside it is named.
// A link a person made there also reads as generated: removing it drops the
// link only, and a target inside the instance is judged in its own place.
func applyDelivered(p, owner string, d fs.DirEntry) bool {
	if d.IsDir() {
		return workspace.DeliveredTreeCopyIsNiwas(p, owner)
	}
	return d.Type()&fs.ModeSymlink != 0
}

// provisionedClaudeFiles are the files niwa writes inside the provisioned
// .claude directory, read where the instance has no managed-files record.
// The directory is walked, not skipped: a person's own skills, commands,
// agents or hooks there are not niwa's.
// Without a record there is no hash to check, so these three are generated
// on name and type alone.
var provisionedClaudeFiles = map[string]bool{
	".claude/settings.json":              true,
	".claude/settings.local.json":        true,
	".claude/rules/workspace-imports.md": true,
}

// maxIgnoreBytes bounds the instance-root .gitignore niwa writes.
const maxIgnoreBytes = 4096

// patternsOnly reports whether the file at p, the .gitignore niwa keeps at
// the instance root, holds nothing but ignore patterns: small, and every
// line empty or a single word. A file with prose in it is something someone
// wrote, and keeps.
func patternsOnly(p string) bool {
	b, err := readCapped(p, maxIgnoreBytes)
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.ContainsAny(strings.TrimSpace(line), " \t") {
			return false
		}
	}
	return true
}

// jobGenerated are the files Claude Code writes at the top of a job
// directory and writes again for a new job.
var jobGenerated = map[string]bool{
	"state.json":     true,
	"timeline.jsonl": true,
}

// maxStateBytes bounds the read of instance.json.
const maxStateBytes = 8 << 20

// maxManagedBytes bounds the read of a managed file when it is hashed.
const maxManagedBytes = 16 << 20

// maxEmptyDepth bounds how deep the empty-directory test looks.
const maxEmptyDepth = 64

// generated returns the test for a file niwa wrote and still holds what
// niwa wrote: a path, relative to the instance, that instance.json lists in
// managed_files and whose content still has the hash recorded there. A file
// edited since, or one the state can't be read for, is not generated. A
// managed file the read refuses is a failure the outside check keeps the
// unit on, named.
func (s *evalState) generated(instance string) func(rel string) bool {
	m := s.managedFiles(instance)
	return func(rel string) bool {
		key := filepath.ToSlash(rel)
		mf, ok := m.files[key]
		if !ok {
			return false
		}
		if mf.stat != nil && !statMatches(filepath.Join(mf.base, filepath.FromSlash(mf.rel)), *mf.stat) {
			// The size or the time differs from the record's, so the bytes
			// can't be the ones recorded: not generated, without reading
			// the file.
			return false
		}
		b, err := s.readManagedFile(mf)
		if err != nil {
			m.refuse(key, err)
			return false
		}
		sum := sha256.Sum256(b)
		return mf.hash == "sha256:"+hex.EncodeToString(sum[:])
	}
}

// instanceOpenFlags opens the instance directory a managed file is read
// under. The instance itself is the caller's, so a link at or above it is
// followed, as ResolveRecorded follows it.
const instanceOpenFlags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC

// readManagedFile reads the managed file mf for its hash. ResolveRecorded
// checked its path, but a directory on the way can be swapped for a link or
// a mount after that check, so the read doesn't go by name: it starts from a
// descriptor for the instance, or for the .niwa the evaluation opened when
// the file is under .niwa, and opens each directory on the way relative to
// the one before it without following a link. Everything it opens, the .niwa
// included, must be on the instance's device, the one device ResolveRecorded
// allows. The file itself goes through the shared reader.
func (s *evalState) readManagedFile(mf managedFile) ([]byte, error) {
	fd, err := retryEINTR(func() (int, error) { return unix.Open(mf.base, instanceOpenFlags, 0) })
	if err != nil {
		return nil, fmt.Errorf("the instance can't be opened: %v", err)
	}
	defer unix.Close(fd)
	dev, err := fdDevice(fd)
	if err != nil {
		return nil, fmt.Errorf("the instance's device can't be read: %v", err)
	}
	parts := strings.Split(mf.rel, "/")
	if len(parts) > 1 && parts[0] == niwaDirName {
		if err := s.niwa.usable(); err != nil {
			return nil, err
		}
		if err := onDevice(s.niwa.fd, niwaDirName, dev); err != nil {
			return nil, err
		}
		return readUnder(s.niwa.fd, niwaDirName, parts[1:], maxManagedBytes, dev)
	}
	return readUnder(fd, "", parts, maxManagedBytes, dev)
}

// readUnder reads the file parts names under the directory open at dirfd,
// which is named prefix in errors. Each directory on the way is opened
// relative to the one before it with O_DIRECTORY|O_NOFOLLOW, so a link at
// any of them is refused, and each must be on device dev, as must the file.
// The last component goes through the shared reader: not a link, not a
// FIFO, a regular file of the current user's, no larger than max. dirfd
// stays open.
func readUnder(dirfd int, prefix string, parts []string, max int64, dev uint64) ([]byte, error) {
	if len(parts) == 0 {
		return nil, errors.New("the path names no file")
	}
	cur := dirfd
	closeCur := func() {
		if cur != dirfd {
			unix.Close(cur)
		}
	}
	defer closeCur()
	shown := prefix
	for _, part := range parts[:len(parts)-1] {
		shown = path.Join(shown, part)
		next, err := retryEINTR(func() (int, error) { return unix.Openat(cur, part, dirOpenFlags, 0) })
		if err != nil {
			return nil, openError(shown, err)
		}
		closeCur()
		cur = next
		if err := onDevice(cur, shown, dev); err != nil {
			return nil, err
		}
	}
	name := parts[len(parts)-1]
	fd, err := retryEINTR(func() (int, error) { return unix.Openat(cur, name, readOpenFlags, 0) })
	if err != nil {
		return nil, openError(name, err)
	}
	if err := onDevice(fd, path.Join(shown, name), dev); err != nil {
		unix.Close(fd)
		return nil, err
	}
	return readFD(fd, name, max)
}

// statDevice is the device a stat names. A variable so a test can put a
// directory or file on another device without mounting one.
var statDevice = func(st *unix.Stat_t) uint64 { return uint64(st.Dev) }

// fdDevice is the device of the file open at fd.
func fdDevice(fd int) (uint64, error) {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return 0, err
	}
	return statDevice(&st), nil
}

// onDevice refuses the file open at fd, named shown, unless it is on device
// dev, in the words ResolveRecorded uses.
func onDevice(fd int, shown string, dev uint64) error {
	d, err := fdDevice(fd)
	if err != nil {
		return fmt.Errorf("%s: its device can't be read: %v", shown, err)
	}
	if d != dev {
		return fmt.Errorf("%s is on another device", shown)
	}
	return nil
}

// refuse records that the managed file rel couldn't be read for its hash,
// once, as a failure the outside check names.
func (m *managedRead) refuse(rel string, err error) {
	for _, c := range m.failures {
		if len(c.Paths) == 1 && c.Paths[0] == rel {
			return
		}
	}
	m.failures = append(m.failures, Check{Paths: []string{rel}, Class: KeepCouldNotCheck, Evidence: fmt.Sprintf("unreadable: managed file %q: %s", rel, err.Error())})
}

// instanceStateRecord is the instance's state file under .niwa.
const instanceStateRecord = "instance.json"

// managedFile is one managed_files entry that ResolveRecorded accepted: the
// hash niwa recorded, the instance path it was resolved under, its path
// relative to that, slash separated, and the size and time recorded with the
// hash, when there are any.
type managedFile struct {
	hash, base, rel string
	stat            *managedStat
}

// managedStat is the size and modification time, in nanoseconds since the
// Unix epoch, recorded with a managed file's hash.
// It mirrors workspace.FileStat, which writes the record; the two
// are tied by their JSON keys, since removal doesn't import workspace.
type managedStat struct {
	Size    int64 `json:"size"`
	MtimeNS int64 `json:"mtime_ns"`
}

// statMatches reports whether the file at p, not following a link there,
// has the size and modification time st records. A match only lets the
// hash be read; it never makes a file generated on its own, since a time can
// be set by hand.
func statMatches(p string, st managedStat) bool {
	info, err := os.Lstat(p)
	return err == nil && info.Mode().IsRegular() && info.Size() == st.Size && info.ModTime().UnixNano() == st.MtimeNS
}

// managedRead is what one evaluation read of managed_files: each entry
// ResolveRecorded accepted, by its path relative to the instance, and the
// keeping checks for what couldn't be read or resolved.
type managedRead struct {
	files    map[string]managedFile
	failures []Check
	// recorded is set when the instance has a state file at all, whether or
	// not it parsed or listed anything. An instance without one has no record
	// of what niwa wrote in it (an unlisted directory), and the outside check
	// reads Policy.ProvisionedNames instead.
	recorded bool
}

// managedFiles reads managed_files once per evaluation, so the repository
// check and the outside check share one read and a failure is named once.
func (s *evalState) managedFiles(instance string) *managedRead {
	if s.managed == nil {
		s.managed = s.readManaged(instance)
	}
	return s.managed
}

// readManaged reads managed_files from the instance's state, relative to
// the .niwa the evaluation opened. An absent state, or one that doesn't
// parse, gives no managed files. A state that is present but refused (a
// link, a FIFO, another user's file, one over its cap) is a failure the
// outside check keeps the unit on. instance.json is niwa's own file, so its
// decode stays lenient.
//
// Every entry under the instance goes through ResolveRecorded before the
// rule hashes it. An entry it refuses (a "..", a link on the way, another
// device) is a failure named under the outside check; an entry whose file
// is gone is dropped; an entry outside the instance isn't the rule's.
func (s *evalState) readManaged(instance string) *managedRead {
	m := &managedRead{files: map[string]managedFile{}}
	if s.niwa.absent || s.niwa.usable() != nil {
		// A .niwa the rule can't use keeps through the hold and records
		// checks.
		return m
	}
	present, err := s.niwa.present(instanceStateRecord)
	if !present {
		return m
	}
	m.recorded = true
	var b []byte
	if err == nil {
		b, err = s.niwa.read(instanceStateRecord, maxStateBytes)
	}
	if err != nil {
		rel := niwaDirName + "/" + instanceStateRecord
		m.failures = append(m.failures, Check{Paths: []string{rel}, Class: KeepCouldNotCheck, Evidence: "unreadable: " + rel + ": " + errText(err)})
		return m
	}
	out := m.files
	var st struct {
		ManagedFiles []struct {
			Path string       `json:"path"`
			Hash string       `json:"hash"`
			Stat *managedStat `json:"stat"`
		} `json:"managed_files"`
	}
	if json.Unmarshal(b, &st) != nil {
		return m
	}
	bases := []string{instance}
	if r, err := filepath.EvalSymlinks(instance); err == nil && r != instance {
		bases = append(bases, r)
	}
	for _, mf := range st.ManagedFiles {
		if !filepath.IsAbs(mf.Path) || mf.Hash == "" {
			continue
		}
		// The instance prefix is stripped as text, without cleaning first,
		// so a "..", "." or empty component reaches ResolveRecorded to be
		// refused rather than being cleaned into another path.
		base, rel, ok := underBase(mf.Path, bases)
		if !ok {
			continue
		}
		_, err := ResolveRecorded(Base{Instance: base}, rel)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			// A generated file the agent deleted loses nothing.
			continue
		case err != nil:
			m.failures = append(m.failures, Check{Paths: []string{rel}, Class: KeepCouldNotCheck, Evidence: "unreadable: managed file " + err.Error()})
			continue
		}
		// The hash is read later, from a descriptor for base, not through
		// the path ResolveRecorded checked: see readManagedFile.
		out[rel] = managedFile{hash: mf.Hash, base: base, rel: strings.TrimSuffix(rel, "/"), stat: mf.Stat}
	}
	return m
}

// underBase strips the first of bases that prefixes p, as text, and
// returns that base and the rest of p.
func underBase(p string, bases []string) (string, string, bool) {
	for _, base := range bases {
		if rel, ok := strings.CutPrefix(p, strings.TrimSuffix(base, "/")+"/"); ok {
			return base, rel, true
		}
	}
	return "", "", false
}

// checkOutside is the outside check: every path outside the repositories
// the walk found, in the instance and in the unit's job directory, gets one
// class, and a unique one keeps the unit. Every work tree and git
// directory the walk found is the repository check's, and a directory on
// another filesystem is kept by the walk; this check leaves all of them
// alone. It makes no walk of its own for repositories: without the
// repository check's walk it skips nothing, so everything counts here.
func checkOutside(ctx context.Context, u Unit, p Policy, s *evalState) []Check {
	skip := map[string]bool{}
	if s.walk != nil {
		skip = s.walk.skip
	}
	pats := append(append([]string(nil), ShippedDisposable...), p.Disposable...)
	gen := s.generated(u.InstancePath)
	named := s.namedFiles(u)
	discarded := namedFiles{}
	for _, d := range u.Discarded {
		discarded[path.Clean(d)] = true
	}
	provFiles, provDirs := provisionedSets(p.ProvisionedNames, !s.managedFiles(u.InstancePath).recorded)

	// skillsDir is empty when there is no delivery plan, and nothing under
	// .codex/skills is then treated as niwa's.
	skillsDir, delOwner, _ := niwaSkillsDelivery(u.InstancePath)

	// A non-nil list, even an empty one, marks a hand caller that judged the
	// worktrees itself; nil is reap, which counts .niwa/worktrees whole.
	handJudged := p.JudgedWorktrees != nil
	judged := map[string]bool{}
	judgedAncestor := map[string]bool{}
	for _, w := range p.JudgedWorktrees {
		w = path.Clean(filepath.ToSlash(w))
		if !strings.HasPrefix(w, ".niwa/worktrees/") {
			continue
		}
		judged[w] = true
		for dir := path.Dir(w); dir != ".niwa/worktrees" && dir != "."; dir = path.Dir(dir) {
			judgedAncestor[dir] = true
		}
	}

	var unique []string
	discards := s.discards(u, p).inInstance()
	// uniqueAt counts the unique path at slash, a directory whole, unless
	// the unit's discard record releases it.
	uniqueAt := func(slash string, isDir bool) error {
		class := ClassDiscarded
		if !discards.loose(slash, isDir) {
			class = ClassUnique
			unique = append(unique, slash)
		}
		if isDir {
			s.classes.add(dirPath(slash), class, "")
			return filepath.SkipDir
		}
		s.classes.add(slash, class, "")
		return nil
	}
	var unreadable []Check
	err := filepath.WalkDir(u.InstancePath, func(path string, d fs.DirEntry, err error) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if path == u.InstancePath {
			return err
		}
		rel, relErr := filepath.Rel(u.InstancePath, path)
		if relErr != nil {
			return relErr
		}
		slash := filepath.ToSlash(rel)
		if err != nil {
			// An entry this walk can't read keeps the unit here, whatever
			// the repository check's walk saw: it may have turned
			// unreadable between the two.
			s.classes.add(slash, ClassUnique, "")
			unreadable = append(unreadable, Check{Paths: []string{slash}, Class: KeepCouldNotCheck, Evidence: fmt.Sprintf("unreadable: %s: %s", slash, errText(err))})
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		isDir := d.IsDir()
		if isDir && skip[path] {
			return filepath.SkipDir
		}
		if isGitEntry(d.Name()) {
			// Judged by the repository check, or kept by one of the
			// walk's rules; a .git in another letter case always is.
			if isDir {
				return filepath.SkipDir
			}
			return nil
		}
		if matchAny(p.Unique, slash, isDir) {
			// A workspace unique pattern wins over every other reading of
			// the path, niwa's own and generated names included.
			return uniqueAt(slash, isDir)
		}
		top, inNiwa := strings.CutPrefix(slash, ".niwa/")
		if inNiwa && isDir && handJudged {
			// A hand caller that judges the linked worktrees itself: the
			// worktrees directory and the directories leading to a judged
			// one are walked, and a judged one is skipped. Anything else
			// under it falls through and is unique. d.IsDir is false for a
			// link, so a link named like a judged worktree is unique.
			switch {
			case top == "worktrees" || judgedAncestor[slash]:
				return nil
			case judged[slash]:
				return filepath.SkipDir
			}
		}
		switch {
		case slash == ".niwa" && isDir:
			return nil
		case inNiwa && top == pidsDirName && isDir:
			// The pid records niwa helper writes: each is judged on its
			// own below.
			return nil
		case inNiwa && strings.HasPrefix(top, pidsDirName+"/"):
			// A regular file named <pid>.json is a pid record, niwa's own
			// whether or not the ledger vouches for it: it holds no work,
			// and the liveness check decides what it releases. Anything
			// else in pids is unique, like any other loose file.
			if !isDir && d.Type().IsRegular() && pidRecordFile(strings.TrimPrefix(top, pidsDirName+"/")) {
				s.classes.add(slash, ClassGenerated, "")
				return nil
			}
			unique = append(unique, slash)
			if isDir {
				s.classes.add(dirPath(slash), ClassUnique, "")
				return filepath.SkipDir
			}
			s.classes.add(slash, ClassUnique, "")
			return nil
		case inNiwa && top == keepName && !isDir && d.Type().IsRegular() && s.keepNamesFiles(u):
			// A keep record that names files goes into the kept set with
			// them, rewritten, when the reap moves them.
			s.classes.add(slash, ClassKept, "")
			return nil
		case inNiwa:
			name, _, _ := strings.Cut(top, "/")
			// A whole entry directly under .niwa is classed by its name and
			// not read inside: .niwa is niwa's own directory, holding its
			// state, extracted trees and records, and nothing in the
			// instance's layout invites a person to put work there.
			// Everything else under .niwa is unique.
			if !niwaGeneratedName(name) && !dispatchCapture(name) && !storeTempLeft(name, d, p.Now) {
				return uniqueAt(slash, isDir)
			}
			if name == DiscardName && !d.Type().IsRegular() {
				// Only a regular file can be a discard record, so
				// niwa didn't make this one and it may be work.
				return uniqueAt(slash, isDir)
			}
			if isDir {
				s.classes.add(dirPath(slash), ClassGenerated, "")
				return filepath.SkipDir
			}
			s.classes.add(slash, ClassGenerated, "")
			return nil
		}
		if skillsDir != "" && pathDir(slash) == skillsDir && applyDelivered(path, delOwner, d) {
			// A delivery of apply's, vouched for by its shape, and nothing
			// else under .codex/skills.
			if isDir {
				s.classes.add(dirPath(slash), ClassGenerated, "")
				return filepath.SkipDir
			}
			s.classes.add(slash, ClassGenerated, "")
			return nil
		}
		// A directory with no managed-files record: the names the workspace
		// configuration has provisioning write. A regular file counts, and
		// so does a real directory where provisioning writes one. A link
		// (d.IsDir is false for it, and it isn't regular), or a directory
		// where provisioning writes a file, is not provisioning output and
		// is unique, named, whatever it holds.
		if provDirs[slash] && isDir {
			// No record says what niwa wrote under it, so the directory is
			// walked and only the files niwa is known to write count.
			return nil
		}
		if !isDir && d.Type().IsRegular() && provisionedClaudeFiles[slash] && provDirs[".claude"] {
			s.classes.add(slash, ClassGenerated, "")
			return nil
		}
		if provFiles[slash] && !isDir && d.Type().IsRegular() {
			s.classes.add(slash, ClassGenerated, "")
			return nil
		}
		if provFiles[slash] || (provDirs[slash] && !isDir) {
			// A file or link where provisioning writes a directory is not its output.
			return uniqueAt(slash, isDir)
		}
		if slash == ".gitignore" && !isDir && patternsOnly(path) {
			s.classes.add(slash, ClassGenerated, "")
			return nil
		}
		if isDir {
			if emptyTree(path, 0) {
				s.classes.add(dirPath(slash), ClassGenerated, "")
				return filepath.SkipDir
			}
			if matchAny(pats, slash, true) {
				s.classes.add(dirPath(slash), ClassDisposable, "")
				return filepath.SkipDir
			}
			return nil
		}
		switch {
		case named.inInstance(slash) && d.Type().IsRegular():
			// A file the keep record names: the named-files check judges
			// it, and the reap moves it into the kept set.
			s.classes.add(slash, ClassKept, "")
		case discarded.inInstance(slash) && d.Type().IsRegular():
			// A file the person asked to discard by name. A link at the
			// path is not d.Type().IsRegular() and falls through.
			s.classes.add(slash, ClassDisposable, "")
		case matchAny(pats, slash, false):
			s.classes.add(slash, ClassDisposable, "")
		case gen(slash):
			s.classes.add(slash, ClassGenerated, "")
		default:
			return uniqueAt(slash, false)
		}
		return nil
	})
	var keeps []Check
	if err != nil {
		keeps = append(keeps, Check{Class: KeepCouldNotCheck, Evidence: fmt.Sprintf("the walk outside the repositories stopped: %v", err)})
	}
	keeps = append(keeps, unreadable...)
	// A managed-files record the rule couldn't read keeps the unit here,
	// named, and the path it names counts as unique.
	for _, c := range s.managedFiles(u.InstancePath).failures {
		for _, p := range c.Paths {
			s.classes.add(p, ClassUnique, "")
		}
		keeps = append(keeps, c)
	}
	if len(unique) > 0 {
		keeps = append(keeps, Check{Paths: unique, Class: KeepHeld, Evidence: "files outside every repository: " + nameSome(unique)})
	}
	s.briefCandidates = append(s.briefCandidates, unique...)
	keeps = append(keeps, checkJobDir(ctx, u, p, pats, s, skip)...)
	return append(keeps, briefFreshness(u, s, s.briefCandidates)...)
}

// provisionedSets splits Policy.ProvisionedNames into the files and the
// directories (names ending in "/") provisioning writes. Both are empty when
// the instance has a managed-files record: the record says what niwa wrote,
// and the names are read only where there is none.
func provisionedSets(names []string, noRecord bool) (files, dirs map[string]bool) {
	files, dirs = map[string]bool{}, map[string]bool{}
	if !noRecord {
		return files, dirs
	}
	for _, n := range names {
		if d, ok := strings.CutSuffix(n, "/"); ok {
			dirs[path.Clean(d)] = true
		} else if n != "" {
			files[path.Clean(n)] = true
		}
	}
	return files, dirs
}

// checkJobDir classes everything in the unit's job directory: Claude Code's
// own state files and empty directories are generated, a pattern makes a
// path disposable, and any other file is job scratch, disposable with the
// job scratch notice unless the workspace counts job scratch as unique. A
// job directory that is a link, or isn't a directory, keeps the unit. A
// repository in the job directory is the repository check's, and a
// directory on another filesystem the walk's: skip holds both.
func checkJobDir(ctx context.Context, u Unit, p Policy, pats []string, s *evalState, skip map[string]bool) []Check {
	if u.JobDir == "" {
		return nil
	}
	info, err := os.Lstat(u.JobDir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return []Check{{Paths: []string{jobPrefix}, Class: KeepCouldNotCheck, Evidence: "the job directory could not be read: " + errText(err)}}
	case !info.IsDir():
		s.classes.add(jobPrefix, ClassUnique, "")
		return []Check{{Paths: []string{jobPrefix}, Class: KeepHeld, Evidence: "the job directory is not a directory"}}
	}
	// Job scratch is disposable only in a unit with no handoff brief, and
	// only while the workspace configuration says so. Until the records
	// check reads the brief, a brief that is present, or one the rule can't
	// rule out, makes job scratch unique.
	scratchUnique, why := p.JobScratchUnique, ""
	switch {
	case p.ConfigError != nil:
		scratchUnique, why = true, " (configuration unreadable)"
	case briefPossible(s):
		scratchUnique, why = true, " (a handoff brief may be present: "+keepRecord+")"
	case stoppedHere(u.JobDir):
		// What stopped it may be work, and its repository is taken apart.
		scratchUnique, why = true, " (an earlier removal stopped because something new turned up; "+stoppedName+" says where)"
	}
	named := s.namedFiles(u)
	discards := s.discards(u, p).inJobDir()
	var unique, matched, unreadable []string
	walkErr := filepath.WalkDir(u.JobDir, func(path string, d fs.DirEntry, err error) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if path == u.JobDir {
			return err
		}
		rel, relErr := filepath.Rel(u.JobDir, path)
		if relErr != nil {
			return relErr
		}
		slash := filepath.ToSlash(rel)
		name := jobPrefix + slash
		if err != nil {
			s.classes.add(name, ClassUnique, "")
			unreadable = append(unreadable, fmt.Sprintf("%s: %s", name, errText(err)))
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		isDir := d.IsDir()
		if isDir && skip[path] {
			return filepath.SkipDir
		}
		if isGitEntry(d.Name()) {
			// Judged by the repository check, or kept by one of the
			// walk's rules; a .git in another letter case always is.
			if isDir {
				return filepath.SkipDir
			}
			return nil
		}
		if matchAny(p.Unique, slash, isDir) {
			class := ClassDiscarded
			if !discards.loose(name, isDir) {
				class = ClassUnique
				matched = append(matched, name)
			}
			if isDir {
				s.classes.add(dirPath(name), class, "")
				return filepath.SkipDir
			}
			s.classes.add(name, class, "")
			return nil
		}
		if isDir {
			switch {
			case emptyTree(path, 0):
				s.classes.add(dirPath(name), ClassGenerated, "")
				return filepath.SkipDir
			case matchAny(pats, slash, true):
				s.classes.add(dirPath(name), ClassDisposable, "")
				return filepath.SkipDir
			}
			return nil
		}
		switch {
		case named.inJobDir(slash) && d.Type().IsRegular():
			s.classes.add(name, ClassKept, "")
		case !strings.Contains(slash, "/") && (jobGenerated[slash] || slash == stoppedName):
			s.classes.add(name, ClassGenerated, "")
		case matchAny(pats, slash, false):
			s.classes.add(name, ClassDisposable, "")
		case scratchUnique && discards.file(name):
			s.classes.add(name, ClassDiscarded, "")
		case scratchUnique:
			s.classes.add(name, ClassUnique, "")
			unique = append(unique, name)
		default:
			s.classes.add(name, ClassDisposable, NoticeJobScratch)
		}
		return nil
	})
	var keeps []Check
	if walkErr != nil {
		keeps = append(keeps, Check{Paths: []string{jobPrefix}, Class: KeepCouldNotCheck, Evidence: fmt.Sprintf("the job directory walk stopped: %v", walkErr)})
	}
	for _, msg := range unreadable {
		name, _, _ := strings.Cut(msg, ": ")
		keeps = append(keeps, Check{Paths: []string{name}, Class: KeepCouldNotCheck, Evidence: "unreadable: " + msg})
	}
	if len(matched) > 0 {
		keeps = append(keeps, Check{Paths: matched, Class: KeepHeld, Evidence: "files the workspace counts as unique in the job directory: " + nameSome(matched)})
	}
	if len(unique) > 0 {
		keeps = append(keeps, Check{Paths: unique, Class: KeepHeld, Evidence: "job scratch counted as unique" + why + ": " + nameSome(unique)})
	}
	s.briefCandidates = append(s.briefCandidates, unique...)
	return keeps
}

// keepRecord is the keep record, which carries a unit's handoff brief.
const keepRecord = ".niwa/keep.json"

// briefPossible reports whether the unit may have a handoff brief: its keep
// record is present, or the rule can't tell, because .niwa or the record
// can't be read or .niwa isn't a real directory of the user's. The keep
// record is looked for relative to the .niwa the evaluation opened, without
// following a link.
func briefPossible(s *evalState) bool {
	if s.niwa.absent {
		return false
	}
	present, _ := s.niwa.present(path.Base(keepRecord))
	return present
}

// emptyTree reports whether dir is a real directory with no entries, or
// holding only directories that are themselves empty trees.
func emptyTree(dir string, depth int) bool {
	if depth > maxEmptyDepth {
		return false
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !e.IsDir() || e.Type()&fs.ModeSymlink != 0 {
			return false
		}
		if !emptyTree(filepath.Join(dir, e.Name()), depth+1) {
			return false
		}
	}
	return true
}

// pathDir is the slash-separated parent of rel.
func pathDir(rel string) string { return path.Dir(rel) }
