// Command check holds niwa's library to what it promises its callers. Run it
// from a clone of niwa that has the full history and the release tags:
//
//	go run ./compat/check compatibility
//
// compatibility builds and vets the program in compat/consumer, which is
// outside niwa's module, against the working tree's tracked files, for every
// platform niwa releases. Then it compares the library with the last release:
// it builds that release's own copy of the program against the same files, and
// looks for every name the release exports. A name that is gone or changed
// fails the check unless compat/breaking.txt declares it. Until a release
// holds the program there is nothing to compare with, and the check says it
// did not run. It writes nothing in the repository.
package main

import (
	"bytes"
	"context"
	"errors"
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

// consumerDir is the outside program, relative to the checkout's root.
const consumerDir = "compat/consumer"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if len(os.Args) != 2 || os.Args[1] != "compatibility" {
		fmt.Fprintln(os.Stderr, "usage: go run ./compat/check compatibility")
		os.Exit(2)
	}
	root, err := git(ctx, ".", "rev-parse", "--show-toplevel")
	if err == nil {
		err = compatibility(ctx, os.Stdout, root)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "compat/check: %v\n", err)
		stop()
		os.Exit(1)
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
	tag, why, err := earlierRelease(ctx, root)
	if err != nil {
		return errors.Join(built, err)
	}
	if why != "" {
		return errors.Join(built, checkrun.Report(out, root, lastRelease, why))
	}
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
// there is none to compare with: none of them holds an outside program. When
// only an older one does, the program was lost, which is an error. A tag on
// the commit itself is the release being made, not an earlier one.
func earlierRelease(ctx context.Context, root string) (tag string, why checkrun.Condition, err error) {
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
		held, err := git(ctx, root, "ls-tree", "--name-only", "refs/tags/"+tag, "--", consumerDir+"/go.mod")
		if err != nil {
			return "", "", err
		}
		if held == "" {
			continue
		}
		if tag != earlier[0] {
			return "", "", fmt.Errorf("%s, the last release, has no %s, which %s has: there is nothing to compare with until a newer release holds it again", earlier[0], consumerDir, tag)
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
