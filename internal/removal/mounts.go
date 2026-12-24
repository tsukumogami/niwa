package removal

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// mountInfoPath lists this process's mounts, on Linux alone. Empty means the
// system has no such list and noMountUnder asks nothing. A variable so tests can
// name a mount without making one, which takes root.
var mountInfoPath = func() string {
	if runtime.GOOS == "linux" {
		return "/proc/self/mountinfo"
	}
	return ""
}()

// noMountUnder is nil when no mount point is dir or lies below it. A folder
// mounted there from the same filesystem looks like any other to a walk that
// compares devices, but its files belong to the place it was mounted from.
//
// Without a mountInfoPath it is always nil, and the walk's own check against
// another filesystem is what is left. A list that can't be read or parsed is
// a VetError of the class KeepCouldNotCheck.
func noMountUnder(dir string) error {
	if mountInfoPath == "" {
		return nil
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return changed(".")
	}
	data, err := os.ReadFile(mountInfoPath)
	if err != nil {
		return mountsUnread(dir, err)
	}
	points, err := parseMountPoints(string(data))
	if err != nil {
		return mountsUnread(dir, err)
	}
	for _, p := range points {
		if p == real || strings.HasPrefix(p, real+"/") {
			return &WalkStop{Path: p, Reason: "unmount " + p + " first: it is a mount point, and the files under it may belong to another place"}
		}
	}
	return nil
}

// mountsUnread is the refusal for a list of mounts that couldn't be read, so
// whether one lies in dir is unknown.
func mountsUnread(dir string, err error) error {
	return &VetError{Path: dir, Reason: "whether something is mounted in it is unknown: " + err.Error(), unreadable: true}
}

// parseMountPoints returns the mount points of a mountinfo document, the fifth
// field of each line. Every process has at least its root mounted, so a
// document without a line is an error too.
func parseMountPoints(data string) ([]string, error) {
	var points []string
	for i, line := range strings.Split(strings.TrimSuffix(data, "\n"), "\n") {
		fields := strings.Split(line, " ")
		if len(fields) < 5 {
			return nil, fmt.Errorf("line %d of the list of mounts has %d fields", i+1, len(fields))
		}
		p, err := unescapeMount(fields[4])
		if err != nil || !strings.HasPrefix(p, "/") {
			return nil, fmt.Errorf("line %d of the list of mounts names no mount point", i+1)
		}
		points = append(points, p)
	}
	return points, nil
}

// unescapeMount undoes the kernel's escapes in a mountinfo path: a space, tab,
// newline or backslash is a backslash and three octal digits.
func unescapeMount(s string) (string, error) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' {
			b.WriteByte(s[i])
			continue
		}
		if i+4 > len(s) {
			return "", errors.New("a cut escape")
		}
		n, err := strconv.ParseUint(s[i+1:i+4], 8, 8)
		if err != nil {
			return "", err
		}
		b.WriteByte(byte(n))
		i += 3
	}
	return b.String(), nil
}
