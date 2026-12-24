// This file answers, from files on disk alone, whether an instance already
// has a pinned marketplace's plugins installed, so that plugin pre-warming can
// leave out the `claude plugin` commands that would change nothing. It only
// reads.
package pluginrecord

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// installedPluginsVersion is the installed_plugins.json format
// CheckPinnedInstall knows.
const installedPluginsVersion = 2

// pinnedGitTimeout bounds the one local git read CheckPinnedInstall makes.
const pinnedGitTimeout = 10 * time.Second

// PinnedMarketplace is a GitHub marketplace an instance's settings pin, with
// the plugins they enable from it.
type PinnedMarketplace struct {
	Name string
	Repo string
	Ref  string
	// Plugins are the enabled plugins, as "<plugin>@<marketplace>".
	Plugins []string
}

type githubSource struct {
	Source string `json:"source"`
	Repo   string `json:"repo"`
	Ref    string `json:"ref"`
}

type installRecord struct {
	Scope        string `json:"scope"`
	ProjectPath  string `json:"projectPath"`
	InstallPath  string `json:"installPath"`
	Version      string `json:"version"`
	GitCommitSha string `json:"gitCommitSha"`
}

// CheckPinnedInstall returns nil when files on disk prove that the instance at
// instanceRoot has every plugin of m installed at m's pin, and otherwise an
// error saying what isn't proven. All of this has to hold:
//
//   - The instance's settings.local.json holds what the plugin commands write
//     there: m's source and its plugins enabled.
//   - Claude Code's registry has m under the same repository and ref.
//   - The marketplace's clone is detached at the commit the tag named m.Ref
//     points to. The clone is shared by the whole HOME, so another instance
//     may have moved it. A ref that names a branch or a commit fails here.
//   - Each plugin has a local-scope record for this instance, every record
//     this instance has of it is at that commit, and the installed copy is
//     there at the recorded version.
//
// The tag is read from the local clone, so one moved on the remote afterwards
// isn't noticed.
func CheckPinnedInstall(ctx context.Context, instanceRoot string, m PinnedMarketplace, opts ...Option) error {
	if m.Repo == "" || m.Ref == "" {
		return errors.New("the marketplace isn't pinned")
	}
	want := githubSource{Source: "github", Repo: m.Repo, Ref: m.Ref}

	var local struct {
		EnabledPlugins         map[string]any `json:"enabledPlugins"`
		ExtraKnownMarketplaces map[string]struct {
			Source githubSource `json:"source"`
		} `json:"extraKnownMarketplaces"`
	}
	if err := readJSON(filepath.Join(instanceRoot, ".claude", "settings.local.json"), &local); err != nil {
		return err
	}
	if local.ExtraKnownMarketplaces[m.Name].Source != want {
		return fmt.Errorf("settings.local.json doesn't declare marketplace %q at %s", m.Name, m.Ref)
	}

	path, err := LocateMarketplaces(opts...)
	if err != nil {
		return err
	}
	var registry map[string]struct {
		Source          githubSource `json:"source"`
		InstallLocation string       `json:"installLocation"`
	}
	if err := readJSON(path, &registry); err != nil {
		return err
	}
	registered := registry[m.Name]
	if registered.Source != want {
		return fmt.Errorf("marketplace %q isn't registered at %s", m.Name, m.Ref)
	}
	commit, err := checkedOutTag(ctx, registered.InstallLocation, m.Ref)
	if err != nil {
		return err
	}

	if path, err = Locate(opts...); err != nil {
		return err
	}
	var installed struct {
		Version int                        `json:"version"`
		Plugins map[string][]installRecord `json:"plugins"`
	}
	if err := readJSON(path, &installed); err != nil {
		return err
	}
	if installed.Version != installedPluginsVersion {
		return fmt.Errorf("installed plugins file has unknown version %d", installed.Version)
	}
	for _, plugin := range m.Plugins {
		if local.EnabledPlugins[plugin] != true {
			return fmt.Errorf("settings.local.json doesn't enable plugin %q", plugin)
		}
		if err := checkInstallRecords(instanceRoot, installed.Plugins[plugin], commit); err != nil {
			return fmt.Errorf("plugin %q: %w", plugin, err)
		}
	}
	return nil
}

// checkInstallRecords checks one plugin's records against the pinned commit.
// Records of other projects are passed over.
func checkInstallRecords(instanceRoot string, records []installRecord, commit string) error {
	// Claude Code records the working directory it ran in, which has its
	// links resolved.
	resolved, err := filepath.EvalSymlinks(instanceRoot)
	if err != nil {
		return err
	}
	local := false
	for _, r := range records {
		if r.ProjectPath != instanceRoot && r.ProjectPath != resolved {
			continue
		}
		if r.GitCommitSha != commit {
			return fmt.Errorf("installed at commit %q, not the pinned %s", r.GitCommitSha, commit)
		}
		var manifest struct {
			Version string `json:"version"`
		}
		if !filepath.IsAbs(r.InstallPath) {
			return errors.New("the record names no installed copy")
		}
		if err := readJSON(filepath.Join(r.InstallPath, ".claude-plugin", "plugin.json"), &manifest); err != nil {
			return err
		}
		if r.Version == "" || manifest.Version != r.Version {
			return fmt.Errorf("the installed copy is version %q, recorded as %q", manifest.Version, r.Version)
		}
		local = local || r.Scope == "local"
	}
	if !local {
		return errors.New("not installed for this instance")
	}
	return nil
}

// checkedOutTag returns the commit the clone at dir has checked out, when it
// is detached there and the tag named tag points to it.
func checkedOutTag(ctx context.Context, dir, tag string) (string, error) {
	if !filepath.IsAbs(dir) {
		return "", errors.New("the marketplace has no clone")
	}
	ctx, cancel := context.WithTimeout(ctx, pinnedGitTimeout)
	defer cancel()
	// --git-dir keeps git from looking for a repository above dir. The last
	// line is "HEAD" when no branch is checked out.
	out, err := exec.CommandContext(ctx, "git", "--git-dir="+filepath.Join(dir, ".git"), "rev-parse",
		"refs/tags/"+tag+"^{commit}", "HEAD", "--symbolic-full-name", "HEAD").Output()
	if err != nil {
		return "", fmt.Errorf("reading tag %s in the marketplace clone: %w", tag, err)
	}
	lines := strings.Fields(string(out))
	if len(lines) != 3 || lines[0] != lines[1] || lines[2] != "HEAD" {
		return "", fmt.Errorf("the marketplace clone isn't checked out at tag %s", tag)
	}
	return lines[0], nil
}

func readJSON(path string, into any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, into); err != nil {
		return fmt.Errorf("parsing %s: %w", filepath.Base(path), err)
	}
	return nil
}
