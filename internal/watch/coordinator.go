package watch

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// EligibleCoordinator is the one session besides the developer that may
// decide a staged document: the dispatcher of the session whose branch
// became the merged pull request behind the acceptance. SessionID is the
// dispatcher's session id, which decide matches the caller against;
// SessionName is its dispatch session name when its own launch record has
// one. DispatchID is the authoring session's dispatch, the authority the
// coordinator decides under ("dispatcher:<dispatch id>").
type EligibleCoordinator struct {
	SessionID   string `json:"session_id"`
	SessionName string `json:"session_name,omitempty"`
	DispatchID  string `json:"dispatch_id"`
}

// CoordinatorLookup is what FindEligibleCoordinator needs: the workspace
// root, the merged pull request's head, and a way to find an instance's
// clone of the document's repository.
type CoordinatorLookup struct {
	Root    string
	HeadRef string
	HeadOID string
	// CloneDir returns the absolute directory of the document repository's
	// clone in an instance, or an error when the instance has none.
	CloneDir func(instance string) (string, error)
}

// maxHeadRefBytes bounds a head ref niwa will look up.
const maxHeadRefBytes = 255

// maxPackedRefsBytes bounds the packed-refs file read. A larger one is
// skipped, so its clone can't match.
const maxPackedRefsBytes = 32 << 20

// ValidHeadRef refuses a forge head ref niwa won't turn into a path: empty,
// longer than 255 bytes, holding "..", a control character or a backslash,
// starting with "/" or "-", ending with "/" or ".lock", or with an empty or
// "." component. The ref is only ever compared and joined under refs/heads/
// after this check; it never reaches a shell or git.
func ValidHeadRef(ref string) error {
	switch {
	case ref == "":
		return errors.New("the head ref is empty")
	case len(ref) > maxHeadRefBytes:
		return fmt.Errorf("the head ref is longer than %d bytes", maxHeadRefBytes)
	case strings.Contains(ref, ".."):
		return errors.New("the head ref holds \"..\"")
	case strings.HasPrefix(ref, "/"), strings.HasPrefix(ref, "-"):
		return errors.New("the head ref starts with \"/\" or \"-\"")
	case strings.HasSuffix(ref, "/"), strings.HasSuffix(ref, ".lock"):
		return errors.New("the head ref ends with \"/\" or \".lock\"")
	}
	for _, r := range ref {
		if r < 0x20 || r == 0x7f || r == '\\' {
			return errors.New("the head ref holds a control character or a backslash")
		}
	}
	for _, part := range strings.Split(ref, "/") {
		if part == "" || part == "." {
			return errors.New("the head ref has an empty or \".\" component")
		}
	}
	return nil
}

// FindEligibleCoordinator looks for the one dispatched session whose clone
// has a branch named HeadRef at HeadOID, and returns its dispatcher. It
// walks the workspace's launch records, skipping a record that can't be
// read, an instance that is gone, and every instance niwa watch staged (a
// review or a document), so a staged session can't plant a branch that makes
// its own dispatcher eligible. It never runs git: the branch's ref file and
// packed-refs are read without following links. Anything but exactly one
// match, or a match whose session names no dispatcher, gives no coordinator
// and the reason.
func FindEligibleCoordinator(l CoordinatorLookup) (*EligibleCoordinator, string) {
	if err := ValidHeadRef(l.HeadRef); err != nil {
		return nil, err.Error()
	}
	if !commitPattern.MatchString(l.HeadOID) {
		return nil, "the head oid isn't a commit id"
	}
	records, err := workspace.ListLaunchRecords(l.Root)
	if err != nil {
		return nil, fmt.Sprintf("the launch records can't be listed (%v)", err)
	}
	staged, err := stagedInstances(l.Root)
	if err != nil {
		return nil, err.Error()
	}
	var matches []workspace.LaunchRecord
	for _, e := range records {
		if e.Err != nil {
			continue
		}
		name := e.Record.InstanceName
		if name == "" || name == "." || name == ".." || filepath.Base(name) != name {
			continue
		}
		inst := filepath.Join(l.Root, name)
		fi, err := os.Lstat(inst)
		if err != nil || !fi.IsDir() {
			continue
		}
		real, err := filepath.EvalSymlinks(inst)
		if err != nil || staged[inst] || staged[real] || isReviewInstance(inst) {
			continue
		}
		clone, err := l.CloneDir(inst)
		if err != nil {
			continue
		}
		if branchAt(clone, l.HeadRef, l.HeadOID) {
			matches = append(matches, e.Record)
		}
	}
	switch len(matches) {
	case 0:
		return nil, "no dispatched session's clone has the branch at the pull request's head"
	case 1:
	default:
		return nil, fmt.Sprintf("%d dispatched sessions' clones have the branch at the pull request's head", len(matches))
	}
	m := matches[0]
	rec, found, err := workspace.ReadAuthorityCopy(l.Root, m.DispatchID)
	switch {
	case err != nil:
		return nil, fmt.Sprintf("the authority record of dispatch %s can't be read (%v)", m.DispatchID, err)
	case !found:
		return nil, fmt.Sprintf("dispatch %s has no authority record", m.DispatchID)
	}
	if !authority.ValidSessionID(rec.ParentSessionID) {
		return nil, fmt.Sprintf("the session of dispatch %s names no dispatcher", m.DispatchID)
	}
	c := &EligibleCoordinator{SessionID: rec.ParentSessionID, DispatchID: m.DispatchID}
	if rec.ParentDispatchID != "" {
		for _, e := range records {
			if e.Err == nil && e.Record.DispatchID == rec.ParentDispatchID && e.Record.SessionID == rec.ParentSessionID {
				c.SessionName = e.Record.SessionName
			}
		}
	}
	return c, ""
}

// stagedInstances is the set of instance paths niwa watch's staged records
// name. A record that can't be read fails the lookup, since its instance
// can't be ruled out.
func stagedInstances(root string) (map[string]bool, error) {
	handles, err := ListStagedHandlesOrNone(root)
	if err != nil {
		return nil, fmt.Errorf("the staged records can't be listed (%v)", err)
	}
	out := map[string]bool{}
	for _, h := range handles {
		rec, err := LoadStagedRecord(root, h)
		if err != nil {
			return nil, fmt.Errorf("the staged record %s can't be read (%v)", h, err)
		}
		if rec.InstancePath != "" {
			out[filepath.Clean(rec.InstancePath)] = true
			if real, err := filepath.EvalSymlinks(rec.InstancePath); err == nil {
				out[real] = true
			}
		}
	}
	return out, nil
}

// isReviewInstance reports whether the instance's state carries the marker
// niwa watch sets on an instance it stages in. A state that can't be read
// counts as staged, so it is skipped.
func isReviewInstance(inst string) bool {
	st, err := workspace.LoadState(inst)
	if err != nil {
		return true
	}
	return st.ReviewInstance
}

// branchAt reports whether the clone's branch ref names oid. The loose ref
// file wins when it exists, as in git; otherwise packed-refs is read. Every
// path component, the files included, is opened without following links, so
// a link anywhere gives no match.
func branchAt(clone, ref, oid string) bool {
	gitfd, err := openUnder(clone, ".git")
	if err != nil {
		return false
	}
	defer unix.Close(gitfd)
	dir, file := "refs/heads", ref
	if i := strings.LastIndexByte(ref, '/'); i >= 0 {
		dir, file = "refs/heads/"+ref[:i], ref[i+1:]
	}
	loose, err := readUnderNoFollow(gitfd, dir, file, 4096)
	switch {
	case err == nil:
		return strings.TrimSpace(string(loose)) == oid
	case !errors.Is(err, os.ErrNotExist):
		return false
	}
	packed, err := readUnderNoFollow(gitfd, ".", "packed-refs", maxPackedRefsBytes)
	if err != nil {
		return false
	}
	want := "refs/heads/" + ref
	sc := bufio.NewScanner(bytes.NewReader(packed))
	sc.Buffer(make([]byte, 0, 4096), 64<<10)
	for sc.Scan() {
		line := sc.Text()
		if line == "" || line[0] == '#' || line[0] == '^' {
			continue
		}
		got, name, ok := strings.Cut(line, " ")
		if ok && name == want {
			return got == oid
		}
	}
	return false
}

// readUnderNoFollow reads the regular file name in dir under the directory
// descriptor base, opening every component without following links, up to
// limit bytes. A missing file is os.ErrNotExist; a link, a non-regular file
// or a larger file is an error.
func readUnderNoFollow(base int, dir, name string, limit int64) ([]byte, error) {
	dfd, err := unix.Dup(base)
	if err != nil {
		return nil, err
	}
	if dir != "." {
		for _, part := range strings.Split(dir, "/") {
			next, err := openDirNoFollow(dfd, part)
			unix.Close(dfd)
			if err != nil {
				if errors.Is(err, unix.ENOENT) {
					return nil, os.ErrNotExist
				}
				return nil, err
			}
			dfd = next
		}
	}
	fd, err := unix.Openat(dfd, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	unix.Close(dfd)
	if err != nil {
		if errors.Is(err, unix.ENOENT) {
			return nil, os.ErrNotExist
		}
		return nil, err
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s isn't a regular file", name)
	}
	if fi.Size() > limit {
		return nil, fmt.Errorf("%s is larger than %d bytes", name, limit)
	}
	return io.ReadAll(io.LimitReader(f, limit))
}
