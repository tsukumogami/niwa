// Command check holds niwa's library to what it promises its callers. Run it
// from a clone of niwa that has the full history and the release tags:
//
//	go run ./compat/check compatibility
//	go run ./compat/check release-notes --notes <file>
//	go run ./compat/check declared-breaks
//	go run ./compat/check formats-frozen
//
// compatibility builds and vets the program in compat/consumer, which is
// outside niwa's module, against the working tree's tracked files, for every
// platform niwa releases. Then it compares the library with the last release:
// it builds that release's own copy of the program against the same files, and
// looks for every name the release exports. A name that is gone or changed
// fails the check unless compat/breaking.txt declares it. Until a release
// holds the program there is nothing to compare with, and the check says it
// did not run.
//
// release-notes reads the draft notes of the release being made. It fails
// unless they name, under "Breaking changes", every break declared since the
// last release.
//
// declared-breaks prints the names release-notes asks for, one to a line.
//
// formats-frozen compares the definitions of niwa's files under formats/ with
// the last release's. It fails when one that release holds was edited or
// deleted, or its entry in the index changed in anything but its status.
//
// When git isn't installed, or for compatibility the go command, those two say
// they did not run. The other two fail.
//
// No command writes anything in the repository.
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/tsukumogami/niwa/internal/checkrun"
	"github.com/tsukumogami/niwa/internal/modserve"
)

// platforms are the operating systems and architectures niwa releases for.
var platforms = []string{"linux/amd64", "linux/arm64", "darwin/amd64", "darwin/arm64"}

// lastRelease is the name the comparison with the last release reports
// itself under.
const lastRelease = "compat-last-release"

// releaseNotesName is the command that reads the draft notes.
const releaseNotesName = "release-notes"

// declaredBreaksName is the command that lists what the notes have to name.
const declaredBreaksName = "declared-breaks"

// consumerDir is the outside program, relative to the checkout's root.
const consumerDir = "compat/consumer"

// consumerModule is the file that says a release holds the outside program.
const consumerModule = consumerDir + "/go.mod"

const usage = `usage: go run ./compat/check compatibility
       go run ./compat/check release-notes --notes <file>
       go run ./compat/check declared-breaks
       go run ./compat/check formats-frozen
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	status := command(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(status)
}

// command runs the check that args name on the repository the working
// directory is in, and returns the exit status.
func command(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	check := parse(args)
	if check == nil {
		fmt.Fprint(stderr, usage)
		return 2
	}
	root, err := git(ctx, ".", "rev-parse", "--show-toplevel")
	if err == nil {
		err = check(ctx, stdout, root)
	}
	// A program that is there and fails gives another error. release-notes
	// and declared-breaks run just before a tag, where a line that passes would
	// be wrong.
	if errors.Is(err, exec.ErrNotFound) && args[0] != releaseNotesName && args[0] != declaredBreaksName {
		err = toolMissing(stdout, root, args[0])
	}
	if err != nil {
		fmt.Fprintf(stderr, "compat/check: %v\n", err)
		return 1
	}
	return 0
}

// toolMissing reports that check did not run, because a program it runs isn't
// installed. root is the checkout's, or empty when that program is git.
func toolMissing(out io.Writer, root, check string) error {
	if root == "" {
		var err error
		if root, err = checkrun.ModuleRoot(); err != nil {
			return err
		}
	}
	return checkrun.Report(out, root, check, checkrun.ToolMissing)
}

// parse is the check args name, or nil when they name none.
func parse(args []string) func(ctx context.Context, out io.Writer, root string) error {
	if len(args) == 1 && args[0] == "compatibility" {
		return compatibility
	}
	if len(args) == 1 && args[0] == formatsFrozen {
		return definitionsFrozen
	}
	if len(args) == 1 && args[0] == declaredBreaksName {
		return declaredBreaks
	}
	if len(args) == 0 || args[0] != releaseNotesName {
		return nil
	}
	flags := flag.NewFlagSet(releaseNotesName, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	notes := flags.String("notes", "", "")
	if err := flags.Parse(args[1:]); err != nil || *notes == "" || flags.NArg() > 0 {
		return nil
	}
	return func(ctx context.Context, out io.Writer, root string) error {
		return releaseNotes(ctx, out, root, *notes)
	}
}

// compatibility makes the check on the checkout at root.
func compatibility(ctx context.Context, out io.Writer, root string) error {
	work, err := os.MkdirTemp("", "compat-check-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	checkout := filepath.Join(work, "checkout")
	now, err := modserve.Publish(ctx, root, checkout)
	if err != nil {
		return err
	}
	// A program that doesn't build says little about which name broke, so the
	// comparison is made all the same.
	built := build(ctx, out, now, root, filepath.Join(checkout, "consumer"))
	tag, why, err := earlierRelease(ctx, root, consumerModule)
	if err != nil {
		return errors.Join(built, err)
	}
	if why != "" {
		return errors.Join(built, checkrun.Report(out, root, lastRelease, why))
	}
	built = errors.Join(built, checkrun.Outdated(root, lastRelease, checkrun.NoEarlierRelease))
	c, err := newComparison(ctx, root, tag, now, filepath.Join(work, "release"))
	if err != nil {
		return errors.Join(built, err)
	}
	return errors.Join(built, c.run(ctx, out))
}

// build builds and vets the working tree's outside program against now for
// each platform, from a copy at dir.
func build(ctx context.Context, out io.Writer, now *modserve.Module, root, dir string) error {
	c, err := now.Use(ctx, filepath.Join(root, filepath.FromSlash(consumerDir)), dir)
	if err != nil {
		return err
	}
	for _, p := range platforms {
		if err := passes(ctx, c, p); err != nil {
			return fmt.Errorf("the outside program %w", err)
		}
		fmt.Fprintf(out, "the outside program builds and vets against the checkout for %s\n", p)
	}
	return nil
}

// passes builds and vets an outside program for platform.
func passes(ctx context.Context, c *modserve.Consumer, platform string) error {
	goos, goarch, _ := strings.Cut(platform, "/")
	env := []string{"GOOS=" + goos, "GOARCH=" + goarch}
	for _, args := range [][]string{{"build", "-o", os.DevNull, "./..."}, {"vet", "./..."}} {
		if _, err := c.Go(ctx, env, args...); err != nil {
			return fmt.Errorf("doesn't pass go %s for %s: %w", args[0], platform, err)
		}
	}
	return nil
}

var releaseTag = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

// earlierRelease is the newest release among the commit's ancestors, or why
// there is none to compare with: none of them holds the file at path. When
// only an older one does, the file was lost, which is an error. A tag on the
// commit itself is the release being made, not an earlier one.
func earlierRelease(ctx context.Context, root, path string) (tag string, why checkrun.Condition, err error) {
	shallow, err := git(ctx, root, "rev-parse", "--is-shallow-repository")
	if err != nil {
		return "", "", err
	}
	all, err := git(ctx, root, "tag", "--list")
	if err != nil {
		return "", "", err
	}
	if shallow == "true" || len(releases(all)) == 0 {
		return "", checkrun.ReleaseUnfetchable, nil
	}
	merged, err := git(ctx, root, "tag", "--merged", "HEAD", "--no-contains", "HEAD", "--sort=-version:refname")
	if err != nil {
		return "", "", err
	}
	earlier := releases(merged)
	for _, tag := range earlier {
		held, err := git(ctx, root, "ls-tree", "--name-only", "refs/tags/"+tag, "--", path)
		if err != nil {
			return "", "", err
		}
		if held == "" {
			continue
		}
		if tag != earlier[0] {
			return "", "", fmt.Errorf("%s, the last release, has no %s, which %s has: there is nothing to compare with until a newer release holds it again", earlier[0], strings.TrimSuffix(path, "/go.mod"), tag)
		}
		return tag, "", nil
	}
	return "", checkrun.NoEarlierRelease, nil
}

// releases are the release tags in the lines of list.
func releases(list string) []string {
	var tags []string
	for _, t := range strings.Fields(list) {
		if releaseTag.MatchString(t) {
			tags = append(tags, t)
		}
	}
	return tags
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			err = errors.New(strings.TrimSpace(stderr.String()))
		}
		return "", fmt.Errorf("git %s: %w", args[0], err)
	}
	return strings.TrimSpace(string(out)), nil
}
