package mounts

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// mountOf is nil: a mount below a directory is listed under that directory's
// own path here, so comparing names is enough.
var mountOf func(dir string) (string, error)

func systemList() ([]string, error) {
	data, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	return parseMountInfo(string(data))
}

// parseMountInfo returns the mount points of a mountinfo document, the fifth
// field of each line. A document that doesn't end with a newline was cut short.
func parseMountInfo(data string) ([]string, error) {
	body, whole := strings.CutSuffix(data, "\n")
	if !whole {
		return nil, errors.New("the list of mounts is empty or cut short")
	}
	var points []string
	for i, line := range strings.Split(body, "\n") {
		fields := strings.Split(line, " ")
		if len(fields) < 5 {
			return nil, fmt.Errorf("line %d of the list of mounts has %d fields", i+1, len(fields))
		}
		p, err := unescape(fields[4])
		if err != nil || !strings.HasPrefix(p, "/") {
			return nil, fmt.Errorf("line %d of the list of mounts names no mount point", i+1)
		}
		points = append(points, p)
	}
	return points, nil
}

// unescape undoes the kernel's escapes in a mountinfo path: a space, tab,
// newline or backslash is a backslash and three octal digits.
func unescape(s string) (string, error) {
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
