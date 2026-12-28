package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/tsukumogami/niwa/internal/checkrun"
	"github.com/tsukumogami/niwa/internal/formatdef"
)

// formatsFrozen is the check's command, and the name it reports itself under.
const formatsFrozen = "formats-frozen"

// formatsDir holds the definitions of niwa's files and their index, relative
// to the checkout's root.
const formatsDir = "formats"

// definitionsFrozen checks that the checkout at root has every definition the
// last release holds as it was released, and its index entry too, apart from
// the status. A program written against a definition goes on reading niwa's
// files only while that definition says what it said.
func definitionsFrozen(ctx context.Context, out io.Writer, root string) error {
	tag, why, err := earlierRelease(ctx, root, formatsDir+"/"+formatdef.IndexFile)
	if err != nil {
		return err
	}
	if why != "" {
		return checkrun.Report(out, root, formatsFrozen, why)
	}
	return errors.Join(checkrun.Outdated(root, formatsFrozen, checkrun.NoEarlierRelease), sameAs(ctx, out, root, tag))
}

// sameAs checks the definitions of the checkout at root against the release tag.
func sameAs(ctx context.Context, out io.Writer, root, tag string) error {
	work, err := os.MkdirTemp("", "compat-check-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	tree := filepath.Join(work, "tree")
	if err := extract(ctx, root, tag, tree); err != nil {
		return fmt.Errorf("taking out %s: %w", tag, err)
	}
	released, now := os.DirFS(filepath.Join(tree, formatsDir)), os.DirFS(filepath.Join(root, formatsDir))
	was, err := entries(released)
	if err != nil {
		return fmt.Errorf("%s: %w", tag, err)
	}
	is, err := entries(now)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	definitions, err := definitionsOf(released, was)
	if err != nil {
		return fmt.Errorf("%s: %w", tag, err)
	}

	var broken []string
	add := func(version, what string) {
		broken = append(broken, fmt.Sprintf("%s: %s since %s. Put it back, and publish a new version for a change.", version, what, tag))
	}
	for _, version := range slices.Sorted(maps.Keys(was)) {
		e, listed := is[version]
		if !listed {
			add(version, "its entry is gone from "+formatsDir+"/"+formatdef.IndexFile)
			continue
		}
		delete(was[version], "status")
		delete(e, "status")
		if !reflect.DeepEqual(was[version], e) {
			add(version, "its entry in "+formatsDir+"/"+formatdef.IndexFile+" was changed")
		}
	}
	for _, file := range slices.Sorted(maps.Keys(definitions)) {
		before, err := fs.ReadFile(released, file)
		if err != nil {
			return fmt.Errorf("%s: %w", tag, err)
		}
		after, err := fs.ReadFile(now, file)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			add(definitions[file], formatsDir+"/"+file+" was deleted")
		case err != nil:
			return err
		case !bytes.Equal(before, after):
			add(definitions[file], formatsDir+"/"+file+" was edited")
		}
	}
	if err := problems(broken); err != nil {
		return err
	}
	fmt.Fprintf(out, "every definition %s holds is as it was released (%d)\n", tag, len(definitions))
	return nil
}

// entries are the index's entries in fsys, each with all its members, by the
// format and version they are for.
func entries(fsys fs.FS) (map[string]map[string]any, error) {
	data, err := fs.ReadFile(fsys, formatdef.IndexFile)
	if err != nil {
		return nil, err
	}
	var index struct {
		Formats []map[string]any `json:"formats"`
	}
	if err := json.Unmarshal(data, &index); err != nil {
		return nil, fmt.Errorf("reading %s/%s: %w", formatsDir, formatdef.IndexFile, err)
	}
	all := map[string]map[string]any{}
	for _, e := range index.Formats {
		all[fmt.Sprintf("%v version %v", e["format"], e["version"])] = e
	}
	return all, nil
}

// definitionsOf are the definitions in fsys, each with the format and version
// it is for: the ones index lists, and any other, whose path says them.
func definitionsOf(fsys fs.FS, index map[string]map[string]any) (map[string]string, error) {
	const suffix = ".schema.json"
	all := map[string]string{}
	err := fs.WalkDir(fsys, ".", func(file string, _ fs.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(file, suffix) {
			all[file] = path.Dir(file) + " version " + strings.TrimPrefix(strings.TrimSuffix(path.Base(file), suffix), "v")
		}
		return err
	})
	for version, e := range index {
		if file, ok := e["file"].(string); ok {
			all[file] = version
		}
	}
	return all, err
}
