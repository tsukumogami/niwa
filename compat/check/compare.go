package main

import (
	"archive/tar"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tsukumogami/niwa/internal/apisurface"
	"github.com/tsukumogami/niwa/internal/modserve"
)

// The package at the module's root is the one the promise covers, so its
// import path is the module's.

// promisePage states the promise.
const promisePage = "docs/guides/library.md"

// comparison is the last release beside the code under check.
type comparison struct {
	tag      string
	work     string // everything the comparison writes is under it
	tree     string // the release's files
	was, now *modserve.Module
	program  *modserve.Consumer // the release's outside program, on the code under check

	live, shipped []declaration
}

// newComparison takes the release tag out of the repository at root and
// points its outside program at now, all under work.
func newComparison(ctx context.Context, root, tag string, now *modserve.Module, work string) (*comparison, error) {
	c := &comparison{tag: tag, work: work, tree: filepath.Join(work, "tree"), now: now}
	err := extract(ctx, root, tag, c.tree)
	if err != nil {
		return nil, fmt.Errorf("taking out %s: %w", tag, err)
	}
	if c.was, err = modserve.PublishAll(ctx, c.tree, work); err != nil {
		return nil, fmt.Errorf("%s: %w", tag, err)
	}
	if c.live, c.shipped, err = ledgers(root, now.Path, tag, c.tree, c.was.Path); err != nil {
		return nil, err
	}
	if c.program, err = now.Use(ctx, filepath.Join(c.tree, filepath.FromSlash(consumerDir)), filepath.Join(work, "program")); err != nil {
		return nil, fmt.Errorf("%s's outside program: %w", tag, err)
	}
	return c, nil
}

// ledgers reads the live declarations of the checkout at root, whose module is
// now, and what the release tag has shipped. The release's files are at tree
// and its module is was.
func ledgers(root, now, tag, tree, was string) (current, shipped []declaration, err error) {
	// Both ledgers write names under the module's path, so this comes before
	// they are read. No line can declare it: a line is about one name.
	if was != now {
		return nil, nil, fmt.Errorf("the library is %s at %s and %s now, which takes every name it had from its callers and breaks niwa's compatibility promise (%s)", was, tag, now, promisePage)
	}
	declared, err := readLedger(root, now)
	if err != nil {
		return nil, nil, err
	}
	if shipped, err = readLedger(tree, now); err != nil {
		return nil, nil, fmt.Errorf("in %s: %w", tag, err)
	}
	return live(declared, shipped), shipped, nil
}

// extract writes the files of the release tag to dir. Like a module's zip,
// it leaves out a symbolic link.
func extract(ctx context.Context, root, tag, dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	file := dir + ".tar"
	// The two settings keep each file as it was committed where git is set to
	// convert line endings.
	if _, err := git(ctx, root, "-c", "core.autocrlf=false", "-c", "core.eol=lf", "archive", "--format=tar", "--output="+file, "refs/tags/"+tag); err != nil {
		return err
	}
	in, err := os.Open(file)
	if err != nil {
		return err
	}
	defer in.Close()
	to, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer to.Close()
	for r := tar.NewReader(in); ; {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		body, err := io.ReadAll(r)
		if err != nil {
			return err
		}
		if err := to.MkdirAll(filepath.Dir(filepath.FromSlash(h.Name)), 0o755); err != nil {
			return err
		}
		if err := to.WriteFile(filepath.FromSlash(h.Name), body, 0o644); err != nil {
			return err
		}
	}
}

// broken is an exported name the last release has in a form the code under
// check doesn't.
type broken struct {
	name      string
	platforms []string
	changes   []change // one for each different change among the platforms
}

// change is what a name was and is on some platforms.
type change struct {
	was, now  string // now is "gone" when the name is
	platforms []string
}

// add records that b's name was one line and is another on platform.
func (b *broken) add(was, now, platform string) {
	b.platforms = append(b.platforms, platform)
	i := slices.IndexFunc(b.changes, func(c change) bool { return c.was == was && c.now == now })
	if i < 0 {
		i = len(b.changes)
		b.changes = append(b.changes, change{was: was, now: now})
	}
	b.changes[i].platforms = append(b.changes[i].platforms, platform)
}

// text is what the check prints about b, whose package is pkg.
func (b *broken) text(pkg string) string {
	var s strings.Builder
	fmt.Fprintf(&s, "  %s.%s on %s\n", pkg, b.name, strings.Join(b.platforms, ", "))
	for _, c := range b.changes {
		if len(b.changes) > 1 {
			fmt.Fprintf(&s, "    on %s\n", strings.Join(c.platforms, ", "))
		}
		fmt.Fprintf(&s, "    was: %s\n    now: %s\n", c.was, c.now)
	}
	return s.String()
}

// breaks compares what the two export on every platform: each line of the
// release's list the other lacks is a break.
func (c *comparison) breaks(ctx context.Context) ([]*broken, error) {
	all := map[string]*broken{}
	covered := false
	for _, p := range platforms {
		was, ok, err := apisurface.Features(ctx, c.was, c.was.Path, p)
		if err != nil {
			return nil, fmt.Errorf("listing what the library exported at %s for %s: %w", c.tag, p, err)
		}
		covered = covered || ok
		now, _, err := apisurface.Features(ctx, c.now, c.now.Path, p)
		if err != nil {
			return nil, fmt.Errorf("listing what the library exports for %s: %w", p, err)
		}
		line := map[string]string{}
		for _, f := range now {
			line[f.Name] = f.Line
		}
		for _, f := range was {
			if line[f.Name] == f.Line {
				continue
			}
			if all[f.Name] == nil {
				all[f.Name] = &broken{name: f.Name}
			}
			all[f.Name].add(f.Line, cmp.Or(line[f.Name], "gone"), p)
		}
	}
	// A release whose outside program doesn't use the library can have none.
	if !covered {
		return nil, fmt.Errorf("%s holds no package %s to compare with", c.tag, c.was.Path)
	}
	return slices.SortedFunc(maps.Values(all), func(a, b *broken) int { return cmp.Compare(a.name, b.name) }), nil
}

// failure is the outside program of the last release not building on the code
// under check, or not passing vet.
type failure struct {
	err       error // on the first platform
	platforms []string
}

// programFailure builds and vets the last release's outside program for every
// platform. excused names, for each platform it fails on and a live
// declaration covers a name it uses there, that name.
func (c *comparison) programFailure(ctx context.Context) (f failure, excused map[string]string, err error) {
	excused = map[string]string{}
	var asWas *modserve.Consumer // the program on the release's own library
	for _, p := range platforms {
		failed := passes(ctx, c.program, p)
		if failed == nil {
			continue
		}
		if asWas == nil {
			if asWas, err = c.was.Use(ctx, filepath.Join(c.tree, filepath.FromSlash(consumerDir)), filepath.Join(c.work, "program-as-was")); err != nil {
				return f, nil, fmt.Errorf("%s's outside program on its own library: %w", c.tag, err)
			}
		}
		uses, err := apisurface.Uses(ctx, asWas, c.was.Path, p)
		if err != nil {
			return f, nil, fmt.Errorf("reading what %s's outside program uses for %s: %w", c.tag, p, err)
		}
		if i := slices.IndexFunc(uses, func(name string) bool { return covering(c.live, name) != nil }); i >= 0 {
			excused[p] = uses[i]
			continue
		}
		if f.err == nil {
			f.err = failed
		}
		f.platforms = append(f.platforms, p)
	}
	return f, excused, nil
}

// covering is the declaration in all that covers name, or nil.
func covering(all []declaration, name string) *declaration {
	if i := slices.IndexFunc(all, func(d declaration) bool { return d.covers(name) }); i >= 0 {
		return &all[i]
	}
	return nil
}

// run makes the comparison. It prints the declared breaks it passes over, and
// returns an error that names every other one.
func (c *comparison) run(ctx context.Context, out io.Writer) error {
	all, err := c.breaks(ctx)
	if err != nil {
		return err
	}
	var undeclared, wrong []string
	used := map[string]bool{}
	for _, b := range all {
		// A type's line and its member's can both cover a break, and neither
		// is then spare.
		declared := false
		for _, d := range c.live {
			if d.covers(b.name) {
				declared, used[d.Name] = true, true
			}
		}
		if declared {
			continue
		}
		text := b.text(c.was.Path)
		if d := covering(c.shipped, b.name); d != nil {
			text += fmt.Sprintf("    the line %q shipped in %s and covers no later break: this one needs a line with a new sentence\n", c.was.Path+"."+d.Name+": "+d.Sentence, c.tag)
		}
		undeclared = append(undeclared, text)
	}
	if len(undeclared) > 0 {
		wrong = append(wrong, fmt.Sprintf("a change since %s breaks niwa's compatibility promise, which %s states:\n%sundo it, or declare each name in %s: the name as written here, a colon and a sentence for the release notes",
			c.tag, promisePage, strings.Join(undeclared, ""), ledgerFile))
	}
	for _, d := range c.live {
		if used[d.Name] {
			fmt.Fprintf(out, "declared break since %s: %s.%s: %s\n", c.tag, c.was.Path, d.Name, d.Sentence)
		} else {
			wrong = append(wrong, fmt.Sprintf("%s declares a break of %s.%s, and nothing it covers broke since %s: remove the line", ledgerFile, c.was.Path, d.Name, c.tag))
		}
	}

	failed, excused, err := c.programFailure(ctx)
	if err != nil {
		return errors.Join(problems(wrong), err)
	}
	for _, p := range platforms {
		if name, ok := excused[p]; ok {
			fmt.Fprintf(out, "%s's outside program doesn't build and vet for %s, which is passed over: it uses %s.%s, a declared break\n", c.tag, p, c.was.Path, name)
		}
	}
	if failed.err != nil {
		wrong = append(wrong, fmt.Sprintf("%s's outside program no longer builds and vets on %s, which breaks niwa's compatibility promise (%s): %v",
			c.tag, strings.Join(failed.platforms, ", "), promisePage, failed.err))
	}
	if len(wrong) == 0 {
		fmt.Fprintf(out, "nothing else the library exported at %s is gone or changed\n", c.tag)
	}
	return problems(wrong)
}

// problems is an error that holds each of texts, or nil when there are none.
func problems(texts []string) error {
	if len(texts) == 0 {
		return nil
	}
	return errors.New(strings.Join(texts, "\n"))
}
