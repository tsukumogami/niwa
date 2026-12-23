package gate

import (
	"bufio"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/tsukumogami/niwa/internal/shellops"
)

// Bounds on what ResolveRefs reads, counted in work so a verdict doesn't
// depend on the host's speed.
const (
	maxGitWalk     = 64        // directories walked up looking for .git
	maxGitFile     = 4 << 10   // bytes read from a .git or commondir file
	maxPackedRefs  = 16 << 20  // bytes read from packed-refs
	maxPackedLines = 1_000_000 // lines read from packed-refs
)

// refCouldBe is what an unresolved bare-name push could be.
var refCouldBe = []shellops.Kind{shellops.ProtectedPush, shellops.TagPush}

// ResolveRefs settles each bare-name push the classifier couldn't: a name
// under refs/tags/ is tag-push; a name only under refs/heads/ is a branch
// push and gives nothing; HEAD is a branch push; a name found in neither, a
// name that isn't a valid ref name, or a repository that can't be found or
// read is unresolved, could be tag-push or protected-push, or nothing for a
// target that counts only when resolved (RefTarget.ResolvedOnly). The
// repository is the one holding the target's working directory (through a
// .git directory, or a gitdir: file and its commondir); loose refs and
// packed-refs are read, git is never run.
func ResolveRefs(refs []shellops.RefTarget) []shellops.Operation {
	var out []shellops.Operation
	for _, r := range refs {
		if r.Name == "HEAD" {
			continue
		}
		op := shellops.Operation{Dir: r.Dir, Via: r.Via, Argv: []string{"git", "push"}}
		switch isTag, isBranch, ok := lookupRef(r.Dir, r.Name); {
		case !ok || !isTag && !isBranch:
			if r.ResolvedOnly {
				continue
			}
			op.Kind, op.CouldBe, op.Reason = shellops.Unresolved, append([]shellops.Kind(nil), refCouldBe...), ReasonRef
		case isTag:
			// A name that is both a tag and a branch is read as the tag:
			// the stricter of the two.
			op.Kind = shellops.TagPush
		default:
			continue
		}
		out = append(out, op)
	}
	return out
}

// lookupRef reports whether name is a tag and whether it is a branch in the
// repository holding dir. ok is false when the repository can't be read or
// the name isn't one git would look up.
func lookupRef(dir, name string) (isTag, isBranch, ok bool) {
	if dir == "" || !filepath.IsAbs(dir) || !validRefName(name) {
		return false, false, false
	}
	common, found := gitCommonDir(dir)
	if !found {
		return false, false, false
	}
	// git resolves a short name through refs/<name> first, so tags/<x>
	// and heads/<x> name a tag and a branch too.
	tagNames := []string{"refs/tags/" + name}
	branchNames := []string{"refs/heads/" + name}
	if rest, ok := strings.CutPrefix(name, "tags/"); ok {
		tagNames = append(tagNames, "refs/tags/"+rest)
	}
	if rest, ok := strings.CutPrefix(name, "heads/"); ok {
		branchNames = append(branchNames, "refs/heads/"+rest)
	}
	for _, n := range tagNames {
		if looseRef(common, n) {
			isTag = true
		}
	}
	for _, n := range branchNames {
		if looseRef(common, n) {
			isBranch = true
		}
	}
	packed, readable := packedRefs(common)
	if !readable {
		// Settled only when a loose tag already says so: an unreadable
		// packed-refs file may hold a tag of the same name, so a name
		// found only as a branch stays unresolved rather than allowed.
		return isTag, isBranch, isTag
	}
	for _, n := range tagNames {
		if packed[n] {
			isTag = true
		}
	}
	for _, n := range branchNames {
		if packed[n] {
			isBranch = true
		}
	}
	return isTag, isBranch, true
}

// validRefName rejects names git wouldn't accept as a ref and any that could
// step outside refs/: no "." or ".." component, no empty component, no
// control or special characters.
func validRefName(name string) bool {
	if name == "" || name == shellops.NonLiteral || strings.HasPrefix(name, "-") ||
		strings.HasSuffix(name, ".lock") || strings.HasSuffix(name, "/") || strings.Contains(name, "@{") {
		return false
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f || strings.ContainsRune(" ~^:?*[\\", r) {
			return false
		}
	}
	for _, c := range strings.Split(name, "/") {
		if c == "" || c == "." || c == ".." || strings.HasPrefix(c, ".") {
			return false
		}
	}
	return true
}

// gitCommonDir walks up from dir to the repository holding it and returns
// its common git directory, the one holding refs/ and packed-refs.
func gitCommonDir(dir string) (string, bool) {
	d := filepath.Clean(dir)
	for i := 0; i < maxGitWalk; i++ {
		dotGit := filepath.Join(d, ".git")
		if info, err := os.Stat(dotGit); err == nil {
			gitDir := dotGit
			if !info.IsDir() {
				target, ok := readSmallFile(dotGit)
				if !ok {
					return "", false
				}
				target, ok = strings.CutPrefix(strings.TrimSpace(target), "gitdir:")
				if !ok {
					return "", false
				}
				gitDir = absUnder(d, strings.TrimSpace(target))
			}
			if c, ok := readSmallFile(filepath.Join(gitDir, "commondir")); ok {
				return absUnder(gitDir, strings.TrimSpace(c)), true
			}
			return gitDir, true
		}
		parent := filepath.Dir(d)
		if parent == d {
			break
		}
		d = parent
	}
	return "", false
}

func absUnder(base, p string) string {
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(base, p)
}

func readSmallFile(p string) (string, bool) {
	f, err := os.Open(p)
	if err != nil {
		return "", false
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxGitFile+1))
	if err != nil || len(b) > maxGitFile {
		return "", false
	}
	return string(b), true
}

// looseRef reports whether the loose ref file exists as a regular file.
func looseRef(common, ref string) bool {
	info, err := os.Stat(filepath.Join(common, filepath.FromSlash(ref)))
	return err == nil && info.Mode().IsRegular()
}

// packedRefs reads the ref names in packed-refs. A missing file is an empty
// set; one past the read bounds, or unreadable, is reported unreadable.
func packedRefs(common string) (map[string]bool, bool) {
	f, err := os.Open(filepath.Join(common, "packed-refs"))
	if os.IsNotExist(err) {
		return map[string]bool{}, true
	}
	if err != nil {
		return nil, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxPackedRefs {
		return nil, false
	}
	out := map[string]bool{}
	sc := bufio.NewScanner(io.LimitReader(f, maxPackedRefs))
	sc.Buffer(make([]byte, 0, 4096), 64<<10)
	lines := 0
	for sc.Scan() {
		lines++
		if lines > maxPackedLines {
			return nil, false
		}
		line := sc.Text()
		if line == "" || line[0] == '#' || line[0] == '^' {
			continue
		}
		if _, ref, ok := strings.Cut(line, " "); ok {
			out[ref] = true
		}
	}
	if sc.Err() != nil {
		return nil, false
	}
	return out, true
}
