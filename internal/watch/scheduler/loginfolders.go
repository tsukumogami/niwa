package scheduler

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/tsukumogami/niwa/internal/watch"
)

// loginUnitMax bounds a read of the login item's unit file.
const loginUnitMax = 1 << 20

// LoginEnv is what the login item gives its run for each of names it
// captured, out of its own file: the service on systemd, the agent's plist on
// launchd, the install record on cron. ok is false when no login item is
// here. An item whose record or file can't be read is an error, and so is one
// whose record says it captured one of names while its file is gone.
//
// It asks no scheduler, so it is cheap enough for the start of a watcher.
func LoginEnv(home string, names []string) (env map[string]string, ok bool, err error) {
	rec, err := LoadLoginRecord(home)
	noRecord := errors.Is(err, ErrNoLoginRecord)
	if err != nil && !noRecord {
		return nil, false, err
	}
	var driver watch.ScheduleDriver
	switch {
	case !noRecord:
		driver = rec.Driver
	case lexists(LoginSystemdPath(home)):
		driver = watch.DriverSystemd
	case lexists(LoginPlistPath(home)):
		driver = watch.DriverLaunchd
	default:
		return nil, false, nil
	}
	if driver == watch.DriverCron {
		return only(rec.EnvValues, names), true, nil
	}
	if !noRecord && !slices.ContainsFunc(rec.EnvNames, func(n string) bool { return slices.Contains(names, n) }) {
		return map[string]string{}, true, nil
	}
	path, parse := LoginSystemdPath(home), systemdEnv
	if driver == watch.DriverLaunchd {
		path, parse = LoginPlistPath(home), plistEnv
	}
	data, err := readUnit(path)
	if err != nil {
		return nil, false, fileError("reading", path, err)
	}
	all, err := parse(data)
	if err != nil {
		return nil, false, fileError("reading", path, err)
	}
	return only(all, names), true, nil
}

// only is env's entries whose name is in names.
func only(env map[string]string, names []string) map[string]string {
	out := map[string]string{}
	for _, n := range names {
		if v, ok := env[n]; ok {
			out[n] = v
		}
	}
	return out
}

// readUnit reads a unit file, through a symlink too, since people keep these
// in a dotfiles directory. Anything but a regular file is refused before it is
// opened.
func readUnit(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("it is not a regular file")
	}
	if info.Size() > loginUnitMax {
		return nil, fmt.Errorf("it is larger than %d bytes", loginUnitMax)
	}
	return os.ReadFile(path)
}

// systemdEnv reads the Environment= lines of a service niwa wrote. It reads
// only the one form systemdQuote writes, one quoted NAME=value to a line.
// systemd takes others, and a line edited into one is an error rather than a
// value left out.
func systemdEnv(data []byte) (map[string]string, error) {
	env := map[string]string{}
	for i, line := range strings.Split(string(data), "\n") {
		rest, ok := strings.CutPrefix(line, "Environment=")
		if !ok {
			continue
		}
		q, quoted := systemdUnquote(rest)
		name, value, ok := strings.Cut(q, "=")
		if !quoted || !ok || name == "" {
			return nil, fmt.Errorf("line %d isn't an Environment= line niwa writes", i+1)
		}
		env[name] = value
	}
	return env, nil
}

// systemdUnquote undoes systemdQuote(s, false).
func systemdUnquote(q string) (string, bool) {
	if len(q) < 2 || q[0] != '"' || q[len(q)-1] != '"' {
		return "", false
	}
	q = q[1 : len(q)-1]
	var b strings.Builder
	for i := 0; i < len(q); i++ {
		c := q[i]
		if c == '"' {
			return "", false
		}
		if c == '\\' || c == '%' {
			i++
			if i == len(q) || (q[i] != c && !(c == '\\' && q[i] == '"')) {
				return "", false
			}
			c = q[i]
		}
		b.WriteByte(c)
	}
	return b.String(), true
}

// plistNode is one element of a property list.
type plistNode struct {
	XMLName xml.Name
	Text    string      `xml:",chardata"`
	Nodes   []plistNode `xml:",any"`
}

// plistEnv reads the EnvironmentVariables dictionary of an XML property list.
// A list with none has no variables. One that isn't XML, as macOS's own tools
// may leave it, is an error.
func plistEnv(data []byte) (map[string]string, error) {
	var root plistNode
	err := xml.Unmarshal(data, &root)
	if errors.Is(err, io.EOF) || (err == nil && (root.XMLName.Local != "plist" || len(root.Nodes) != 1 || root.Nodes[0].XMLName.Local != "dict")) {
		err = errors.New("it isn't an XML property list")
	}
	if err != nil {
		return nil, err
	}
	env := map[string]string{}
	top := root.Nodes[0].Nodes
	for i := 0; i < len(top); i += 2 {
		if top[i].XMLName.Local != "key" || i+1 == len(top) {
			return nil, errors.New("its dictionary isn't pairs of a key and a value")
		}
		if top[i].Text != "EnvironmentVariables" {
			continue
		}
		vars := top[i+1].Nodes
		for j := 0; j < len(vars); j += 2 {
			if vars[j].XMLName.Local != "key" || j+1 == len(vars) || vars[j+1].XMLName.Local != "string" {
				return nil, errors.New("its EnvironmentVariables holds something other than strings")
			}
			env[vars[j].Text] = vars[j+1].Text
		}
	}
	return env, nil
}
