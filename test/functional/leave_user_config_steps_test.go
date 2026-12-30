package functional

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/cucumber/godog"
)

// The leave_user_config scenarios seed the sandboxed HOME with the Claude
// Code files niwa would otherwise write to, snapshot them, run a command and
// compare. The files are fixtures in the scenario's fake HOME, never the
// developer's own: buildEnv points HOME at the sandbox and strips
// CLAUDE_CONFIG_DIR.

// claudeSnapshotKey is the context key the snapshot is stored under.
type claudeSnapshotKey struct{}

// claudeSnapshot maps each snapshotted path, relative to HOME, to its bytes;
// a directory maps to "<dir>" and an absent file to "<absent>".
type claudeSnapshot map[string]string

const (
	snapDir    = "<dir>"
	snapAbsent = "<absent>"
)

// registerLeaveUserConfigSteps installs the steps. It is called from
// suite_test.go's scenario initializer.
func registerLeaveUserConfigSteps(ctx *godog.ScenarioContext) {
	ctx.Step(`^the Claude Code configuration in HOME holds a hand-made trust entry, settings and a stale marketplace entry$`, theClaudeCodeConfigurationIsSeeded)
	ctx.Step(`^the Claude Code configuration in HOME trusts the workspace root$`, theClaudeCodeConfigurationTrustsTheRoot)
	ctx.Step(`^I snapshot the Claude Code configuration in HOME$`, iSnapshotTheClaudeCodeConfiguration)
	ctx.Step(`^the Claude Code configuration in HOME matches its snapshot$`, theClaudeCodeConfigurationMatchesItsSnapshot)
	ctx.Step(`^instance "([^"]*)" records leave_user_config$`, instanceRecordsLeaveUserConfig)
	ctx.Step(`^the dispatch instance records leave_user_config$`, theDispatchInstanceRecordsLeaveUserConfig)
	ctx.Step(`^no settings document in instance "([^"]*)" names a plugin or a marketplace$`, noSettingsDocumentNamesAPlugin)
	ctx.Step(`^the fake claude was never asked to change plugins$`, theFakeClaudeWasNeverAskedToChangePlugins)
}

// theClaudeCodeConfigurationIsSeeded writes the user config file with a
// hand-made trusted entry, the user settings, and a known_marketplaces.json
// entry for demo-market at a stale path, which the marketplace reconcile
// would rewrite.
func theClaudeCodeConfigurationIsSeeded(ctx context.Context) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	files := map[string]string{
		".claude.json":                                `{"projects":{"/elsewhere/hand-made":{"hasTrustDialogAccepted":true}}}` + "\n",
		".claude/settings.json":                       `{"theme":"dark"}` + "\n",
		".claude/plugins/known_marketplaces.json":     `{"demo-market":{"source":{"source":"directory","path":"/stale/market"},"installLocation":"/stale/market","autoUpdate":true}}` + "\n",
		".claude/plugins/data/demo-demo-market/.keep": "",
	}
	for rel, body := range files {
		path := filepath.Join(s.homeDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return ctx, err
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			return ctx, err
		}
	}
	return ctx, nil
}

// theClaudeCodeConfigurationTrustsTheRoot rewrites the user config file to
// trust the workspace root, as accepting Claude Code's prompt there does, and
// keeps the hand-made entry.
func theClaudeCodeConfigurationTrustsTheRoot(ctx context.Context) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	root, err := filepath.EvalSymlinks(s.workspaceRoot)
	if err != nil {
		return ctx, err
	}
	trusted := map[string]bool{"hasTrustDialogAccepted": true}
	data, err := json.Marshal(map[string]any{"projects": map[string]any{"/elsewhere/hand-made": trusted, root: trusted}})
	if err != nil {
		return ctx, err
	}
	return ctx, os.WriteFile(claudeConfigPath(s), append(data, '\n'), 0o644)
}

// takeClaudeSnapshot reads HOME's user config file, user settings and every
// entry under .claude/plugins/ except plugins/data/, the per-plugin data
// directories Claude Code itself creates.
func takeClaudeSnapshot(home string) (claudeSnapshot, error) {
	snap := claudeSnapshot{}
	for _, rel := range []string{".claude.json", ".claude/settings.json"} {
		data, err := os.ReadFile(filepath.Join(home, filepath.FromSlash(rel)))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			snap[rel] = snapAbsent
		case err != nil:
			return nil, err
		default:
			snap[rel] = string(data)
		}
	}
	plugins := filepath.Join(home, ".claude", "plugins")
	err := filepath.WalkDir(plugins, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && path == plugins {
				snap[".claude/plugins"] = snapAbsent
				return nil
			}
			return err
		}
		rel, err := filepath.Rel(home, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel == ".claude/plugins/data" {
				return filepath.SkipDir
			}
			snap[rel] = snapDir
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		snap[rel] = string(data)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return snap, nil
}

func iSnapshotTheClaudeCodeConfiguration(ctx context.Context) (context.Context, error) {
	s := getState(ctx)
	if s == nil {
		return ctx, fmt.Errorf("no test state")
	}
	snap, err := takeClaudeSnapshot(s.homeDir)
	if err != nil {
		return ctx, fmt.Errorf("snapshotting the Claude Code configuration: %w", err)
	}
	return context.WithValue(ctx, claudeSnapshotKey{}, snap), nil
}

// theClaudeCodeConfigurationMatchesItsSnapshot fails naming every path whose
// bytes changed, appeared or went away since the snapshot.
func theClaudeCodeConfigurationMatchesItsSnapshot(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	before, ok := ctx.Value(claudeSnapshotKey{}).(claudeSnapshot)
	if !ok {
		return fmt.Errorf("no snapshot taken in this scenario")
	}
	after, err := takeClaudeSnapshot(s.homeDir)
	if err != nil {
		return err
	}
	paths := map[string]bool{}
	for p := range before {
		paths[p] = true
	}
	for p := range after {
		paths[p] = true
	}
	var diffs []string
	for p := range paths {
		b, inBefore := before[p]
		a, inAfter := after[p]
		switch {
		case !inBefore:
			diffs = append(diffs, fmt.Sprintf("%s appeared: %q", p, a))
		case !inAfter:
			diffs = append(diffs, fmt.Sprintf("%s went away (was %q)", p, b))
		case a != b:
			diffs = append(diffs, fmt.Sprintf("%s changed:\n  before: %q\n  after:  %q", p, b, a))
		}
	}
	if len(diffs) > 0 {
		sort.Strings(diffs)
		return fmt.Errorf("the Claude Code configuration in HOME changed:\n%s", strings.Join(diffs, "\n"))
	}
	return nil
}

// leaveUserConfigRecorded reads the leave_user_config field of the state at
// <dir>/.niwa/instance.json.
func leaveUserConfigRecorded(dir string) error {
	data, err := os.ReadFile(filepath.Join(dir, ".niwa", "instance.json"))
	if err != nil {
		return err
	}
	var state struct {
		LeaveUserConfig bool `json:"leave_user_config"`
	}
	if err := json.Unmarshal(data, &state); err != nil {
		return err
	}
	if !state.LeaveUserConfig {
		return fmt.Errorf("the state of %s does not record leave_user_config", dir)
	}
	return nil
}

func instanceRecordsLeaveUserConfig(ctx context.Context, instance string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	return leaveUserConfigRecorded(filepath.Join(s.workspaceRoot, instance))
}

// theDispatchInstanceRecordsLeaveUserConfig checks the one instance in the
// workspace root that isn't the root's own state directory.
func theDispatchInstanceRecordsLeaveUserConfig(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	entries, err := os.ReadDir(s.workspaceRoot)
	if err != nil {
		return err
	}
	var found []string
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if _, err := os.Stat(filepath.Join(s.workspaceRoot, e.Name(), ".niwa", "instance.json")); err == nil {
			found = append(found, e.Name())
		}
	}
	if len(found) != 1 {
		return fmt.Errorf("want exactly one instance in the workspace root, found %v", found)
	}
	return leaveUserConfigRecorded(filepath.Join(s.workspaceRoot, found[0]))
}

// noSettingsDocumentNamesAPlugin walks the instance for the Claude Code
// settings documents niwa writes (.claude/settings.json and
// .claude/settings.local.json at any depth), requires at least one, and
// fails if any carries enabledPlugins or extraKnownMarketplaces.
func noSettingsDocumentNamesAPlugin(ctx context.Context, instance string) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	root := filepath.Join(s.workspaceRoot, instance)
	var seen int
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		if d.IsDir() || filepath.Base(filepath.Dir(path)) != ".claude" {
			return nil
		}
		if name := d.Name(); name != "settings.json" && name != "settings.local.json" {
			return nil
		}
		seen++
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var doc map[string]any
		if err := json.Unmarshal(data, &doc); err != nil {
			return fmt.Errorf("decoding %s: %w", path, err)
		}
		for _, key := range []string{"enabledPlugins", "extraKnownMarketplaces"} {
			if _, ok := doc[key]; ok {
				return fmt.Errorf("%s carries %s: %s", path, key, data)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if seen == 0 {
		return fmt.Errorf("no Claude Code settings document found in instance %q", instance)
	}
	return nil
}

// theFakeClaudeWasNeverAskedToChangePlugins checks the pre-warm fake claude
// recorded no `claude plugin` call.
func theFakeClaudeWasNeverAskedToChangePlugins(ctx context.Context) error {
	s := getState(ctx)
	if s == nil {
		return fmt.Errorf("no test state")
	}
	data, err := os.ReadFile(filepath.Join(s.homeDir, "prewarm-calls"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return fmt.Errorf("the fake claude was asked to change plugins:\n%s", data)
}
