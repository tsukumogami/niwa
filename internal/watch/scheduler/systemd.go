package scheduler

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tsukumogami/niwa/internal/watch"
)

// Systemd is the Linux driver for a host whose user manager answers: a
// oneshot service and a timer in the user's unit directory. The pass's output
// goes to the journal.
type Systemd struct {
	Runner Runner
}

// SystemdUnitDir is the user unit directory the units are written to.
func SystemdUnitDir(home string) string {
	return filepath.Join(home, ".config", "systemd", "user")
}

// SystemdUnitName is the unit's base name, niwa-watch-<id>.
func SystemdUnitName(id string) string { return "niwa-watch-" + id }

// SystemdServicePath and SystemdTimerPath are the unit files for id.
func SystemdServicePath(home, id string) string {
	return filepath.Join(SystemdUnitDir(home), SystemdUnitName(id)+".service")
}

func SystemdTimerPath(home, id string) string {
	return filepath.Join(SystemdUnitDir(home), SystemdUnitName(id)+".timer")
}

// Name implements Driver.
func (Systemd) Name() watch.ScheduleDriver { return watch.DriverSystemd }

func (d Systemd) systemctl(args ...string) Command {
	return Command{Name: "systemctl", Args: append([]string{"--user"}, args...)}
}

// Render implements Driver.
func (d Systemd) Render(spec Spec) (Rendered, error) {
	if err := checkSpec(spec); err != nil {
		return Rendered{}, err
	}
	// WorkingDirectory= takes the rest of the line as the path, unquoted, and
	// the unit file parser strips trailing white space and joins a line
	// ending in a backslash to the next one, so a root ending in either
	// can't be written.
	if strings.TrimRight(spec.Root, " \t\\") != spec.Root {
		return Rendered{}, fmt.Errorf("the workspace root %q ends in white space or a backslash, which a systemd unit can't carry", spec.Root)
	}
	if strings.HasPrefix(spec.Root, "-") || strings.HasPrefix(spec.Root, "~") {
		return Rendered{}, fmt.Errorf("the workspace root %q starts with a character systemd reads specially", spec.Root)
	}
	interval := int64(spec.Interval.Seconds())
	unit := SystemdUnitName(spec.ID)

	var svc strings.Builder
	svc.WriteString(unitComment(spec) + "\n")
	svc.WriteString("# Written by niwa watch schedule install; niwa watch schedule remove deletes it.\n")
	svc.WriteString("[Unit]\n")
	svc.WriteString("Description=niwa watch pass for " + unit + "\n")
	svc.WriteString("\n[Service]\n")
	svc.WriteString("Type=oneshot\n")
	svc.WriteString("WorkingDirectory=" + systemdPath(spec.Root) + "\n")
	svc.WriteString("ExecStart=" + systemdQuote(spec.NiwaPath, true) + " watch --once --scheduled\n")
	for _, e := range spec.Env {
		svc.WriteString("Environment=" + systemdQuote(e.Name+"="+e.Value, false) + "\n")
	}
	// 75 is the pass waiting for Claude Code, the normal state of a host
	// where it is closed, not a failure.
	svc.WriteString("SuccessExitStatus=75\n")

	var tmr strings.Builder
	tmr.WriteString(unitComment(spec) + "\n")
	tmr.WriteString("# Written by niwa watch schedule install; niwa watch schedule remove deletes it.\n")
	tmr.WriteString("[Unit]\n")
	tmr.WriteString("Description=niwa watch timer for " + unit + "\n")
	tmr.WriteString("\n[Timer]\n")
	fmt.Fprintf(&tmr, "OnBootSec=%ds\n", interval)
	fmt.Fprintf(&tmr, "OnUnitActiveSec=%ds\n", interval)
	tmr.WriteString("Unit=" + unit + ".service\n")
	tmr.WriteString("\n[Install]\nWantedBy=timers.target\n")

	return Rendered{
		Files: []File{
			{Path: SystemdServicePath(spec.Home, spec.ID), Mode: 0o644, Content: []byte(svc.String())},
			{Path: SystemdTimerPath(spec.Home, spec.ID), Mode: 0o644, Content: []byte(tmr.String())},
		},
		Commands: []Command{
			d.systemctl("daemon-reload"),
			d.systemctl("start", "--no-block", unit+".service"),
			d.systemctl("enable", "--now", unit+".timer"),
		},
		LogHint: d.LogHint(spec),
	}, nil
}

// LogHint implements Driver: the pass's output is in the journal.
func (Systemd) LogHint(spec Spec) string {
	return "journalctl --user -u " + SystemdUnitName(spec.ID) + ".service"
}

// Load implements Driver: the unit files at 0644, then daemon-reload. The
// timer is left disabled.
func (d Systemd) Load(ctx context.Context, spec Spec) error {
	r, err := d.Render(spec)
	if err != nil {
		return err
	}
	if err := makeUnitDir(SystemdUnitDir(spec.Home)); err != nil {
		return err
	}
	for _, f := range r.Files {
		if err := writeFileAtomic(f.Path, f.Content, f.Mode); err != nil {
			return err
		}
	}
	return d.run(ctx, d.systemctl("daemon-reload"))
}

// Prove implements Driver: start the service once, without waiting for the
// oneshot, while its timer is still disabled.
func (d Systemd) Prove(ctx context.Context, spec Spec) error {
	return d.run(ctx, d.systemctl("start", "--no-block", SystemdUnitName(spec.ID)+".service"))
}

// Arm implements Driver: enable and start the timer.
func (d Systemd) Arm(ctx context.Context, spec Spec) error {
	return d.run(ctx, d.systemctl("enable", "--now", SystemdUnitName(spec.ID)+".timer"))
}

// State implements Driver.
func (d Systemd) State(ctx context.Context, spec Spec) (State, error) {
	var st State
	for _, p := range []string{SystemdServicePath(spec.Home, spec.ID), SystemdTimerPath(spec.Home, spec.ID)} {
		if info, err := os.Lstat(p); err == nil && info.Mode().IsRegular() {
			st.Installed = true
		}
	}
	res, err := d.Runner.Run(ctx, d.systemctl("show", "--property=LoadState,ActiveState,UnitFileState", SystemdUnitName(spec.ID)+".timer"))
	if err != nil {
		st.Detail = "systemctl couldn't be asked: " + watch.SanitizeErrorLine(err.Error())
		return st, nil
	}
	if res.ExitCode != 0 {
		st.Detail = "systemctl couldn't be asked: " + commandError(res)
		return st, nil
	}
	props := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(res.Stdout))
	for sc.Scan() {
		if k, v, ok := strings.Cut(sc.Text(), "="); ok {
			props[k] = v
		}
	}
	st.Armed = props["ActiveState"] == "active"
	st.Detail = fmt.Sprintf("timer %s, %s, %s", orUnknown(props["LoadState"]), orUnknown(props["ActiveState"]), orUnknown(props["UnitFileState"]))
	return st, nil
}

func orUnknown(s string) string {
	if s == "" {
		return "unknown"
	}
	return watch.SanitizeErrorLine(s)
}

// Disarm implements Driver: `disable --now` on the timer only, which stops
// new passes and leaves a running service alone. With no timer file there is
// nothing to disarm.
func (d Systemd) Disarm(ctx context.Context, spec Spec) error {
	if info, err := os.Lstat(SystemdTimerPath(spec.Home, spec.ID)); err != nil || !info.Mode().IsRegular() {
		return nil
	}
	return d.run(ctx, d.systemctl("disable", "--now", SystemdUnitName(spec.ID)+".timer"))
}

// Unload implements Driver: disarm, delete the unit files (regular files
// only), then daemon-reload. A symlink planted at a unit path is reported
// and left alone.
func (d Systemd) Unload(ctx context.Context, spec Spec) error {
	if err := d.Disarm(ctx, spec); err != nil {
		return err
	}
	var errs []error
	removed := false
	for _, p := range []string{SystemdTimerPath(spec.Home, spec.ID), SystemdServicePath(spec.Home, spec.ID)} {
		ok, err := RemoveRegular(p)
		if err != nil {
			errs = append(errs, err)
		}
		removed = removed || ok
	}
	if removed {
		if err := d.run(ctx, d.systemctl("daemon-reload")); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (d Systemd) run(ctx context.Context, c Command) error {
	return runChecked(ctx, d.Runner, c)
}

// runChecked runs c and turns a failure into an error naming it, by
// watch.ShowChars since launchctl's argument is a path.
func runChecked(ctx context.Context, r Runner, c Command) error {
	res, err := r.Run(ctx, c)
	if err != nil {
		return fmt.Errorf("%s: %s", watch.ShowChars(c.String()), watch.SanitizeErrorLine(err.Error()))
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("%s failed: %s", watch.ShowChars(c.String()), commandError(res))
	}
	return nil
}

// commandError is the first line of a failed command's stderr, sanitized, or
// its exit code.
func commandError(res Result) string {
	if line := watch.SanitizeErrorLine(string(res.Stderr)); line != "" {
		return line
	}
	return fmt.Sprintf("exit status %d", res.ExitCode)
}

// systemdQuote writes s as one double-quoted word under systemd.syntax's
// quoting: a backslash and a double quote are escaped with a backslash, and
// '%', which starts a specifier, is written "%%". When dollar is true '$' is
// written "$$" too: ExecStart= expands $VAR, while Environment= gives '$' no
// meaning, so doubling it there would put "$$" in the value. Control
// characters never reach here (checkSpec refuses them).
func systemdQuote(s string, dollar bool) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '%':
			b.WriteString("%%")
		case '$':
			if dollar {
				b.WriteString("$$")
			} else {
				b.WriteRune(r)
			}
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// systemdPath writes a path for WorkingDirectory=, which takes the rest of
// the line as the path with specifiers expanded and no unquoting: '%' is
// doubled and nothing else changes. Render refuses the leading and trailing
// characters the parser would read specially.
func systemdPath(s string) string {
	return strings.ReplaceAll(s, "%", "%%")
}
