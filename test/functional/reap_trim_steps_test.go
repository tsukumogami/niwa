package functional

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cucumber/godog"
)

// cacheDirTagSignature is the line a CACHEDIR.TAG must start with.
const cacheDirTagSignature = "Signature: 8a477f597d28d172789f06886806bc55"

// registerReapTrimSteps wires the steps the trim scenarios use: an idle
// build tree made in a dispatch instance's clone, and checks that the trim
// removed it and left every other file of the instance as it was.
func registerReapTrimSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^repo "([^"]*)" of the dispatch instance holds an idle (tagged|untagged) build tree "([^"]*)"$`, repoHoldsAnIdleBuildTree)
	ctx.Step(`^the build tree "([^"]*)" of repo "([^"]*)" in the dispatch instance is gone$`, theBuildTreeIsGone)
	ctx.Step(`^the build tree "([^"]*)" of repo "([^"]*)" in the dispatch instance is still there in full$`, theBuildTreeIsStillThere)
	ctx.Step(`^the dispatch instance's contents apart from its build trees are recorded$`, theInstanceApartFromBuildTreesIsRecorded)
	ctx.Step(`^the dispatch instance's contents apart from its build trees are unchanged$`, theInstanceApartFromBuildTreesIsUnchanged)
}

// buildTreeFiles are the files an idle build tree holds, relative to it.
var buildTreeFiles = []string{"debug/deps/app.o", "debug/app"}

// repoHoldsAnIdleBuildTree makes dir in the clone: git-ignored through the
// clone's info/exclude, so no commit is made, holding a few files and, when
// tagged, a CACHEDIR.TAG; every entry in it written two days ago.
func repoHoldsAnIdleBuildTree(ctx context.Context, repo, kind, dir string) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	inst, err := dispatchInstanceForStep(s)
	if err != nil {
		return ctx, err
	}
	clone := filepath.Join(inst, filepath.FromSlash(repo))
	name := strings.TrimSuffix(dir, "/")
	exclude := filepath.Join(clone, ".git", "info", "exclude")
	if err := os.MkdirAll(filepath.Dir(exclude), 0o755); err != nil {
		return ctx, err
	}
	prev, err := os.ReadFile(exclude)
	if err != nil && !os.IsNotExist(err) {
		return ctx, err
	}
	if err := os.WriteFile(exclude, append(prev, []byte("\n/"+name+"/\n")...), 0o644); err != nil {
		return ctx, err
	}
	tree := filepath.Join(clone, filepath.FromSlash(name))
	files := append([]string(nil), buildTreeFiles...)
	if kind == "tagged" {
		files = append(files, "CACHEDIR.TAG")
	}
	for _, f := range files {
		p := filepath.Join(tree, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return ctx, err
		}
		body := "build output\n"
		if f == "CACHEDIR.TAG" {
			body = cacheDirTagSignature + "\n# made by a build\n"
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			return ctx, err
		}
	}
	at := time.Now().Add(-48 * time.Hour)
	var paths []string
	if err := filepath.WalkDir(tree, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		paths = append(paths, p)
		return nil
	}); err != nil {
		return ctx, err
	}
	for i := len(paths) - 1; i >= 0; i-- {
		if err := os.Chtimes(paths[i], at, at); err != nil {
			return ctx, err
		}
	}
	return ctx, nil
}

func buildTreePath(s *testState, dir, repo string) (string, error) {
	inst, err := dispatchInstanceForStep(s)
	if err != nil {
		return "", err
	}
	return filepath.Join(inst, filepath.FromSlash(repo), filepath.FromSlash(strings.TrimSuffix(dir, "/"))), nil
}

func theBuildTreeIsGone(ctx context.Context, dir, repo string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	tree, err := buildTreePath(s, dir, repo)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(tree); !os.IsNotExist(err) {
		return fmt.Errorf("the build tree %s is still there (%v)\nstderr:\n%s", tree, err, s.stderr)
	}
	return nil
}

func theBuildTreeIsStillThere(ctx context.Context, dir, repo string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	tree, err := buildTreePath(s, dir, repo)
	if err != nil {
		return err
	}
	for _, f := range buildTreeFiles {
		if _, err := os.Lstat(filepath.Join(tree, filepath.FromSlash(f))); err != nil {
			return fmt.Errorf("%s/%s is gone: %v\nstderr:\n%s", tree, f, err, s.stderr)
		}
	}
	return nil
}

type instanceApartDigestKey struct{}

// instanceDigestApartFromBuildTrees digests the instance as
// instanceTreeDigest does, leaving out the skip paths (the scenario's build
// trees, relative to dir), directories' times (removing an entry moves its
// parent's), and the unit record the pass writes.
func instanceDigestApartFromBuildTrees(dir string, skip []string) (string, error) {
	var b strings.Builder
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		for _, sk := range skip {
			if rel == sk || strings.HasPrefix(rel, sk+string(filepath.Separator)) {
				if info.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
		}
		if rel == filepath.Join(".niwa", "unit.json") {
			return nil
		}
		if info.IsDir() {
			fmt.Fprintf(&b, "%s %s\n", rel, info.Mode())
			return nil
		}
		fmt.Fprintf(&b, "%s %s %d", rel, info.Mode(), info.ModTime().UnixNano())
		if info.Mode().IsRegular() {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			sum := sha256.Sum256(data)
			b.WriteString(" " + hex.EncodeToString(sum[:]))
		}
		b.WriteString("\n")
		return nil
	})
	return b.String(), err
}

// buildTreeRels lists the build trees the scenario made in the instance,
// relative to it: the directories whose clone's info/exclude names them.
func buildTreeRels(inst string) []string {
	var out []string
	_ = filepath.WalkDir(inst, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() || d.Name() != ".git" {
			return nil
		}
		data, rerr := os.ReadFile(filepath.Join(p, "info", "exclude"))
		if rerr == nil {
			clone := filepath.Dir(p)
			for _, line := range strings.Split(string(data), "\n") {
				line = strings.TrimSpace(line)
				if strings.HasPrefix(line, "/") && strings.HasSuffix(line, "/") {
					rel, _ := filepath.Rel(inst, filepath.Join(clone, strings.Trim(line, "/")))
					out = append(out, rel)
				}
			}
		}
		return filepath.SkipDir
	})
	return out
}

func theInstanceApartFromBuildTreesIsRecorded(ctx context.Context) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	inst, err := dispatchInstanceForStep(s)
	if err != nil {
		return ctx, err
	}
	digest, err := instanceDigestApartFromBuildTrees(inst, buildTreeRels(inst))
	if err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, instanceApartDigestKey{}, digest), nil
}

func theInstanceApartFromBuildTreesIsUnchanged(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	before, ok := ctx.Value(instanceApartDigestKey{}).(string)
	if !ok {
		return fmt.Errorf("the dispatch instance's contents were never recorded")
	}
	inst, err := dispatchInstanceForStep(s)
	if err != nil {
		return err
	}
	after, err := instanceDigestApartFromBuildTrees(inst, buildTreeRels(inst))
	if err != nil {
		return err
	}
	if after != before {
		return fmt.Errorf("the dispatch instance changed outside its build trees:\n%s", digestDiff(before, after))
	}
	return nil
}
