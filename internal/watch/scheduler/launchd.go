package scheduler

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/tsukumogami/niwa/internal/watch"
)

// Launchd is the macOS driver: a user agent in ~/Library/LaunchAgents,
// loaded into the gui/<uid> domain. launchd runs the first pass itself when
// the agent is bootstrapped (RunAtLoad), counts the interval from it, never
// starts the job while the last run is still going, and folds firings missed
// during sleep into one on wake. The pass's output is appended to watch.log
// in the key directory.
type Launchd struct {
	Runner Runner
	// UID is the user whose gui/<uid> domain the agent is loaded into.
	UID int
}

// Name implements Driver.
func (Launchd) Name() watch.ScheduleDriver { return watch.DriverLaunchd }

// LaunchdAgentDir is the directory the agent's plist is written to.
func LaunchdAgentDir(home string) string {
	return filepath.Join(home, "Library", "LaunchAgents")
}

// LaunchdLabel is the agent's label, dev.niwa.watch.<id>.
func LaunchdLabel(id string) string { return "dev.niwa.watch." + id }

// LaunchdPlistPath is the agent's plist for id.
func LaunchdPlistPath(home, id string) string {
	return filepath.Join(LaunchdAgentDir(home), LaunchdLabel(id)+".plist")
}

func (d Launchd) domain() string { return "gui/" + strconv.Itoa(d.UID) }

func (d Launchd) target(id string) string { return d.domain() + "/" + LaunchdLabel(id) }

func (d Launchd) bootstrap(spec Spec) Command {
	return Command{Name: "launchctl", Args: []string{"bootstrap", d.domain(), LaunchdPlistPath(spec.Home, spec.ID)}}
}

func (d Launchd) bootout(id string) Command {
	return Command{Name: "launchctl", Args: []string{"bootout", d.target(id)}}
}

func (d Launchd) print(id string) Command {
	return Command{Name: "launchctl", Args: []string{"print", d.target(id)}}
}

// Render implements Driver.
func (d Launchd) Render(spec Spec) (Rendered, error) {
	if err := checkSpec(spec); err != nil {
		return Rendered{}, err
	}
	log := LogPath(spec.Home, spec.Key)
	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n")
	b.WriteString("<!-- " + xmlComment(strings.TrimPrefix(unitComment(spec), "# ")) + " -->\n")
	b.WriteString("<!-- Written by niwa watch schedule install; niwa watch schedule remove deletes it. -->\n")
	b.WriteString(`<plist version="1.0">` + "\n<dict>\n")
	plistKey(&b, "Label")
	plistString(&b, "\t", LaunchdLabel(spec.ID))
	plistKey(&b, "ProgramArguments")
	b.WriteString("\t<array>\n")
	for _, a := range []string{spec.NiwaPath, "watch", "--once", "--scheduled"} {
		plistString(&b, "\t\t", a)
	}
	b.WriteString("\t</array>\n")
	plistKey(&b, "WorkingDirectory")
	plistString(&b, "\t", spec.Root)
	plistKey(&b, "StartInterval")
	fmt.Fprintf(&b, "\t<integer>%d</integer>\n", int64(spec.Interval.Seconds()))
	plistKey(&b, "RunAtLoad")
	b.WriteString("\t<true/>\n")
	if len(spec.Env) > 0 {
		plistKey(&b, "EnvironmentVariables")
		b.WriteString("\t<dict>\n")
		for _, e := range spec.Env {
			b.WriteString("\t\t<key>" + xmlText(e.Name) + "</key>\n")
			plistString(&b, "\t\t", e.Value)
		}
		b.WriteString("\t</dict>\n")
	}
	plistKey(&b, "StandardOutPath")
	plistString(&b, "\t", log)
	plistKey(&b, "StandardErrorPath")
	plistString(&b, "\t", log)
	b.WriteString("</dict>\n</plist>\n")

	return Rendered{
		Files: []File{
			{Path: LaunchdPlistPath(spec.Home, spec.ID), Mode: 0o644, Content: b.Bytes()},
		},
		Commands: []Command{d.bootstrap(spec)},
		LogPath:  log,
		LogHint:  d.LogHint(spec),
	}, nil
}

func plistKey(b *bytes.Buffer, k string) { b.WriteString("\t<key>" + k + "</key>\n") }

func plistString(b *bytes.Buffer, indent, s string) {
	b.WriteString(indent + "<string>" + xmlText(s) + "</string>\n")
}

// xmlText escapes s for XML character data with the standard encoder.
func xmlText(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// xmlComment makes s safe inside an XML comment, which can't hold "--": a
// hyphen that would follow another is written as the character reference
// &#45;. The comment is for a person reading the plist; nothing parses the
// root back out of it.
func xmlComment(s string) string {
	var b strings.Builder
	prev := rune(0)
	for _, r := range s {
		if r == '-' && prev == '-' {
			b.WriteString("&#45;")
			prev = ';'
			continue
		}
		b.WriteRune(r)
		prev = r
	}
	return b.String()
}

// LogHint implements Driver: the pass's output is in watch.log.
func (Launchd) LogHint(spec Spec) string { return LogPath(spec.Home, spec.Key) }

// Load implements Driver: create watch.log at 0600, so launchd's
// StandardOutPath opens a private file that already exists, write the plist
// at 0644, then bootstrap the agent. RunAtLoad makes launchd start the proof
// pass right away, and the agent's interval counts from it: on launchd Load
// arms.
func (d Launchd) Load(ctx context.Context, spec Spec) error {
	r, err := d.Render(spec)
	if err != nil {
		return err
	}
	if err := EnsureLog(spec.Home, spec.Key); err != nil {
		return err
	}
	if err := os.MkdirAll(LaunchdAgentDir(spec.Home), 0o755); err != nil {
		return fmt.Errorf("creating %s: %w", LaunchdAgentDir(spec.Home), err)
	}
	for _, f := range r.Files {
		if err := writeFileAtomic(f.Path, f.Content, f.Mode); err != nil {
			return err
		}
	}
	return runChecked(ctx, d.Runner, d.bootstrap(spec))
}

// Prove implements Driver. The bootstrap in Load already started the proof
// pass, so there is nothing to start: install only waits for its outcome
// record.
func (Launchd) Prove(context.Context, Spec) error { return nil }

// Arm implements Driver. The agent has been armed since Load.
func (Launchd) Arm(context.Context, Spec) error { return nil }

// State implements Driver: installed when the plist is in place, armed when
// launchd has the agent loaded.
func (d Launchd) State(ctx context.Context, spec Spec) (State, error) {
	var st State
	if !ValidID(spec.ID) {
		st.Detail = "schedule id is not one install writes"
		return st, nil
	}
	if info, err := os.Lstat(LaunchdPlistPath(spec.Home, spec.ID)); err == nil && info.Mode().IsRegular() {
		st.Installed = true
	}
	loaded, detail := d.loaded(ctx, spec.ID)
	st.Armed = loaded
	st.Detail = detail
	return st, nil
}

// loaded asks launchd whether the agent is loaded. A launchctl that couldn't
// run counts as not loaded, with the reason in detail.
func (d Launchd) loaded(ctx context.Context, id string) (bool, string) {
	res, err := d.Runner.Run(ctx, d.print(id))
	switch {
	case err != nil:
		return false, "launchctl couldn't be asked: " + watch.SanitizeErrorLine(err.Error())
	case res.ExitCode == 0:
		return true, "agent " + LaunchdLabel(id) + " loaded"
	default:
		return false, "agent " + LaunchdLabel(id) + " not loaded"
	}
}

// Disarm implements Driver. It does nothing: launchd has no way to stop an
// agent starting passes short of bootout, which also stops a running pass,
// so Unload boots the agent out with the pass lock held.
func (Launchd) Disarm(context.Context, Spec) error { return nil }

// Unload implements Driver: with the pass lock held, boot the agent out when
// launchd has it loaded, then delete the plist at the path the id names,
// only when it is a regular file.
func (d Launchd) Unload(ctx context.Context, spec Spec) error {
	if !ValidID(spec.ID) {
		return fmt.Errorf("schedule id %q is not 1 to %d characters of a-z, 0-9 and -", spec.ID, MaxIDLen)
	}
	var errs []error
	if loaded, _ := d.loaded(ctx, spec.ID); loaded {
		if err := runChecked(ctx, d.Runner, d.bootout(spec.ID)); err != nil {
			errs = append(errs, err)
		}
	}
	if _, err := RemoveRegular(LaunchdPlistPath(spec.Home, spec.ID)); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// maxPlistRead bounds how much of a found plist is read for its key.
const maxPlistRead = 64 << 10

var launchdCommentKey = regexp.MustCompile(`<!-- niwa watch schedule [a-z0-9-]{1,49}: root .* key (w-[0-9a-f]{32}) -->`)

// launchdPlistKey reads the workspace key from the comment install writes in
// a plist, "" when the file isn't a regular file or names no key.
func launchdPlistKey(path string) string {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxPlistRead))
	if err != nil {
		return ""
	}
	if m := launchdCommentKey.FindSubmatch(data); m != nil {
		return string(m[1])
	}
	return ""
}
