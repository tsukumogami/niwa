package scheduler

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"

	"github.com/tsukumogami/niwa/internal/watch"
)

// Cron is the Linux fallback driver: a marked block in the user crontab
// holding one line. Cron has no unit to carry an environment, so the line
// carries only the root and the niwa path, and the pass applies the captured
// values from the install record itself. The pass's output is appended to
// watch.log in the key directory.
type Cron struct {
	Runner Runner
}

// Name implements Driver.
func (Cron) Name() watch.ScheduleDriver { return watch.DriverCron }

// CronBeginMarker and CronEndMarker bound a schedule's block. Only the lines
// between them are ever touched.
func CronBeginMarker(id string) string { return "# niwa watch schedule " + id + " begin" }

func CronEndMarker(id string) string { return "# niwa watch schedule " + id + " end" }

// cronCommand is the shell command the crontab line runs, which the proof
// runs too: the watch pass in its workspace root, or the login item's check,
// which needs no directory. The subshell creates the log at 0600 when it is
// missing, as watch.log is once the rotation has moved the old one away, so
// the redirect after it opens a file that exists instead of creating one at
// cron's umask; the umask stays inside the subshell and never reaches the
// job.
func cronCommand(spec Spec) string {
	log := spec.logPath()
	if spec.atLogin() {
		return fmt.Sprintf("(umask 077; : >> '%s') && '%s' observe ensure --%s >> '%s' 2>&1",
			log, spec.NiwaPath, LoginRecordedEnvFlag, log)
	}
	return fmt.Sprintf("cd '%s' && (umask 077; : >> '%s') && '%s' watch --once --scheduled >> '%s' 2>&1",
		spec.Root, log, spec.NiwaPath, log)
}

// cronCheck refuses what a crontab line can't carry: cron turns '%' into a
// newline, and the line single-quotes each path, so neither a percent sign nor
// a single quote may appear in the root, the niwa path or the log path.
func cronCheck(spec Spec) error {
	for _, p := range []struct{ what, value string }{
		{"the workspace root", spec.Root},
		{"the niwa path", spec.NiwaPath},
		{"the log path", spec.logPath()},
	} {
		if strings.ContainsAny(p.value, "'%") {
			return fmt.Errorf("%s %q holds a ' or a %%, which a crontab line can't carry; the systemd driver can, or move it", p.what, p.value)
		}
	}
	return nil
}

// Render implements Driver.
func (d Cron) Render(spec Spec) (Rendered, error) {
	if err := checkSpec(spec); err != nil {
		return Rendered{}, err
	}
	if err := cronCheck(spec); err != nil {
		return Rendered{}, err
	}
	if spec.atLogin() {
		return d.renderLogin(spec), nil
	}
	times, err := cronTimes(spec.Interval)
	if err != nil {
		return Rendered{}, err
	}
	block := CronBeginMarker(spec.ID) + "\n" +
		fmt.Sprintf("# root %s key %s\n", spec.Root, spec.Key) +
		times + " " + cronCommand(spec) + "\n" +
		CronEndMarker(spec.ID) + "\n"
	return Rendered{
		CrontabBlock: block,
		Commands: []Command{
			d.proofCommand(spec),
			{Name: "crontab", Args: []string{"-l"}},
			{Name: "crontab", Args: []string{"-"}},
		},
		LogPath: LogPath(spec.Home, spec.Key),
		LogHint: d.LogHint(spec),
	}, nil
}

// LogHint implements Driver: the job's output is appended to its log.
func (Cron) LogHint(spec Spec) string { return spec.logPath() }

// proofCommand runs the crontab line's own command the way cron starts it:
// an empty environment with HOME, USER, LOGNAME and SHELL set, under
// /bin/sh.
func (d Cron) proofCommand(spec Spec) Command {
	return Command{Name: "env", Args: []string{
		"-i",
		"HOME=" + spec.Home,
		"USER=" + spec.User,
		"LOGNAME=" + spec.User,
		"SHELL=/bin/sh",
		"/bin/sh", "-c", cronCommand(spec),
	}}
}

// Load implements Driver. Cron has nothing to load: the block is written only
// by Arm, after the proof.
func (Cron) Load(context.Context, Spec) error { return nil }

// Prove implements Driver: the crontab line's command, in the background for
// a watch pass, and to its end for the login item, whose exit status is the
// proof.
func (d Cron) Prove(ctx context.Context, spec Spec) error {
	if err := cronCheck(spec); err != nil {
		return err
	}
	c := d.proofCommand(spec)
	if spec.atLogin() {
		res, err := d.Runner.Run(ctx, c)
		if err != nil {
			return errors.New(watch.SanitizeErrorLine(err.Error()))
		}
		if res.ExitCode != 0 {
			return errors.New(loginFailure(spec.Home, commandError(res)))
		}
		return nil
	}
	if err := d.Runner.Start(ctx, c); err != nil {
		return fmt.Errorf("starting the proof pass: %s", watch.SanitizeErrorLine(err.Error()))
	}
	return nil
}

// Arm implements Driver: write the block, replacing this schedule's own
// block when one is there.
func (d Cron) Arm(ctx context.Context, spec Spec) error {
	r, err := d.Render(spec)
	if err != nil {
		return err
	}
	return d.rewrite(ctx, spec, r.CrontabBlock)
}

// State implements Driver.
func (d Cron) State(ctx context.Context, spec Spec) (State, error) {
	content, err := ReadCrontab(ctx, d.Runner)
	if err != nil {
		return State{Unasked: true, Detail: watch.SanitizeErrorLine(err.Error())}, nil
	}
	begin, end := spec.cronMarkers()
	b, err := findBlockBetween(content, begin, end)
	if err != nil {
		return State{Detail: err.Error()}, nil
	}
	if !b.found {
		return State{Detail: "no block in the crontab"}, nil
	}
	return State{Installed: true, Armed: true, Detail: "block in the crontab"}, nil
}

// Disarm implements Driver: delete the block. A running pass isn't touched.
func (d Cron) Disarm(ctx context.Context, spec Spec) error {
	return d.rewrite(ctx, spec, "")
}

// Unload implements Driver. The block is the whole unit, so unloading is
// disarming.
func (d Cron) Unload(ctx context.Context, spec Spec) error {
	return d.Disarm(ctx, spec)
}

// rewrite replaces the schedule's block with block ("" deletes it). It reads
// the crontab first and refuses unless the read succeeded or said there is
// no crontab, saves what it read to crontab.bak, and writes only when the
// content changes.
func (d Cron) rewrite(ctx context.Context, spec Spec, block string) error {
	content, err := ReadCrontab(ctx, d.Runner)
	if err != nil {
		return err
	}
	begin, end := spec.cronMarkers()
	next, err := replaceBlockBetween(content, begin, end, block)
	if err != nil {
		return err
	}
	if next == content {
		return nil
	}
	if !spec.atLogin() && !ValidKey(spec.Key) {
		return fmt.Errorf("no workspace key to save the crontab under before rewriting it; edit the crontab with `crontab -e` and delete the lines between %q and %q", begin, end)
	}
	if err := spec.saveCrontab([]byte(content)); err != nil {
		return fmt.Errorf("saving the crontab before rewriting it: %w", err)
	}
	return runChecked(ctx, d.Runner, Command{Name: "crontab", Args: []string{"-"}, Stdin: []byte(next)})
}

// ErrCrontabUnreadable wraps a `crontab -l` that failed for any reason but
// the user having no crontab. Nothing is written after it.
var ErrCrontabUnreadable = errors.New("crontab -l failed")

// ReadCrontab returns the user crontab: its content when `crontab -l`
// succeeds, "" when it reports the user has no crontab, and an error
// wrapping ErrCrontabUnreadable otherwise, so a failed read is never taken
// for an empty crontab.
func ReadCrontab(ctx context.Context, r Runner) (string, error) {
	res, err := r.Run(ctx, Command{Name: "crontab", Args: []string{"-l"}})
	if errors.Is(err, exec.ErrNotFound) {
		return "", fmt.Errorf("%w: %w; nothing was changed", ErrCrontabUnreadable, err)
	}
	if err != nil {
		return "", fmt.Errorf("%w: %s; nothing was changed", ErrCrontabUnreadable, watch.SanitizeErrorLine(err.Error()))
	}
	if res.ExitCode == 0 {
		return string(res.Stdout), nil
	}
	if strings.Contains(strings.ToLower(string(res.Stderr)), "no crontab for") {
		return "", nil
	}
	return "", fmt.Errorf("%w: %s; nothing was changed", ErrCrontabUnreadable, commandError(res))
}

// block is where a schedule's block sits in a crontab's lines.
type block struct {
	found      bool
	begin, end int // line indexes of the markers
}

// findBlockBetween finds the block between two markers. A begin marker with
// no end after it, an end marker with no begin before it, and a second begin
// marker are refused: the crontab was edited by hand, and a guess could
// delete someone's lines.
func findBlockBetween(content, begin, end string) (block, error) {
	lines := strings.SplitAfter(content, "\n")
	b := block{begin: -1, end: -1}
	for i, l := range lines {
		switch strings.TrimRight(l, "\r\n") {
		case begin:
			if b.begin >= 0 {
				return block{}, fmt.Errorf("the crontab has two %q lines; fix it with `crontab -e` and try again", begin)
			}
			b.begin = i
		case end:
			if b.begin < 0 {
				return block{}, fmt.Errorf("the crontab has %q with no %q before it; fix it with `crontab -e` and try again", end, begin)
			}
			if b.end < 0 {
				b.end = i
			}
		}
	}
	if b.begin >= 0 && b.end < 0 {
		return block{}, fmt.Errorf("the crontab has %q with no %q after it; fix it with `crontab -e` and try again", begin, end)
	}
	b.found = b.begin >= 0
	return b, nil
}

// replaceBlockBetween returns content with the block replaced by newBlock, or
// deleted when newBlock is "", or newBlock appended when there is no block.
// Every line outside the block is kept byte for byte; appending to content
// that doesn't end in a newline adds one first.
func replaceBlockBetween(content, begin, end, newBlock string) (string, error) {
	b, err := findBlockBetween(content, begin, end)
	if err != nil {
		return "", err
	}
	if !b.found {
		if newBlock == "" {
			return content, nil
		}
		if content != "" && !strings.HasSuffix(content, "\n") {
			content += "\n"
		}
		return content + newBlock, nil
	}
	lines := strings.SplitAfter(content, "\n")
	var out strings.Builder
	for _, l := range lines[:b.begin] {
		out.WriteString(l)
	}
	out.WriteString(newBlock)
	for _, l := range lines[b.end+1:] {
		out.WriteString(l)
	}
	return out.String(), nil
}

// cronBeginPattern reads a niwa block's id from its begin marker, and
// cronCommentPattern its key from the comment line install writes after it.
var (
	cronBeginPattern   = regexp.MustCompile(`^# niwa watch schedule ([a-z0-9-]{1,49}) begin$`)
	cronCommentPattern = regexp.MustCompile(`^# root .* key (w-[0-9a-f]{32})$`)
)

// CronBlock is one niwa block found in a crontab.
type CronBlock struct {
	ID string
	// Key is the key the block's comment names, "" when it names none.
	Key string
}

// ListCronBlocks lists the niwa blocks in a crontab, for status to report
// orphans and remove to find one with no record.
func ListCronBlocks(content string) []CronBlock {
	var out []CronBlock
	lines := strings.Split(content, "\n")
	for i, l := range lines {
		m := cronBeginPattern.FindStringSubmatch(strings.TrimRight(l, "\r"))
		if m == nil {
			continue
		}
		cb := CronBlock{ID: m[1]}
		if i+1 < len(lines) {
			if k := cronCommentPattern.FindStringSubmatch(strings.TrimRight(lines[i+1], "\r")); k != nil {
				cb.Key = k[1]
			}
		}
		out = append(out, cb)
	}
	return out
}
