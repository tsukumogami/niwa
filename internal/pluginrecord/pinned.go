// This file answers, from files on disk alone, whether an instance already
// has a pinned marketplace's plugins installed, so that plugin pre-warming can
// leave out the `claude plugin` commands that should have nothing to do. It
// only reads.
package pluginrecord

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/childproc"
	"github.com/tsukumogami/niwa/internal/claudeconfig"
)

// installedPluginsVersion is the installed_plugins.json format
// CheckPinnedInstall knows.
const installedPluginsVersion = 2

// pinnedGitTimeout bounds each local git read CheckPinnedInstall makes.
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

// installRecord is one record of installed_plugins.json as CheckPinnedInstall
// reads it. Load isn't used there: it takes an absent file for an empty one and
// returns neither the file's version nor a record's commit.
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
//   - The plugin's directory in the clone, and the installed copy, hold every
//     file the commit has there, at its size. A session may read either one.
//
// The tag is read from the local clone, so one moved on the remote afterwards
// isn't noticed: a pin names a release, whose tag isn't expected to move. A
// plugin that declares dependencies, in its plugin.json or in its marketplace
// entry, is never proven, since those aren't checked.
func CheckPinnedInstall(ctx context.Context, instanceRoot string, m PinnedMarketplace, opts ...Option) error {
	if m.Repo == "" || m.Ref == "" {
		return errors.New("the marketplace isn't pinned")
	}
	// Any of these may send Claude Code to a plugin folder other than the one
	// read here.
	if os.Getenv("CLAUDE_CODE_PLUGIN_CACHE_DIR") != "" || os.Getenv("CLAUDE_CODE_USE_COWORK_PLUGINS") != "" ||
		claudeconfig.IgnoredRelative(os.Getenv) {
		return errors.New("the environment moves Claude Code's plugin folder")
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

	file, err := LocateMarketplaces(opts...)
	if err != nil {
		return err
	}
	var registry map[string]struct {
		Source          githubSource `json:"source"`
		InstallLocation string       `json:"installLocation"`
	}
	if err := readJSON(file, &registry); err != nil {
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

	if file, err = Locate(opts...); err != nil {
		return err
	}
	var installed struct {
		Version int                        `json:"version"`
		Plugins map[string][]installRecord `json:"plugins"`
	}
	if err := readJSON(file, &installed); err != nil {
		return err
	}
	if installed.Version != installedPluginsVersion {
		return fmt.Errorf("installed plugins file has unknown version %d", installed.Version)
	}
	for _, plugin := range m.Plugins {
		if local.EnabledPlugins[plugin] != true {
			return fmt.Errorf("settings.local.json doesn't enable plugin %q", plugin)
		}
		copies, err := checkInstallRecords(instanceRoot, installed.Plugins[plugin], commit)
		if err != nil {
			return fmt.Errorf("plugin %q: %w", plugin, err)
		}
		if err := checkPluginFiles(ctx, registered.InstallLocation, commit, strings.TrimSuffix(plugin, "@"+m.Name), copies); err != nil {
			return fmt.Errorf("plugin %q: %w", plugin, err)
		}
	}
	return nil
}

// checkPluginFiles checks that the plugin's directory in the clone, and each
// of copies, has every file the commit has in that directory, at its size.
func checkPluginFiles(ctx context.Context, clone, commit, plugin string, copies []string) error {
	var marketplace struct {
		Plugins []struct {
			Name         string          `json:"name"`
			Source       json.RawMessage `json:"source"`
			Dependencies json.RawMessage `json:"dependencies"`
		} `json:"plugins"`
	}
	// Read from disk, not from the commit: a session needs this file too.
	if err := readJSON(filepath.Join(clone, ".claude-plugin", "marketplace.json"), &marketplace); err != nil {
		return err
	}
	dir := ""
	for _, p := range marketplace.Plugins {
		if p.Name != plugin {
			continue
		}
		if p.Dependencies != nil {
			return errors.New("its marketplace entry declares dependencies")
		}
		// A source that isn't a string is another repository or a package.
		if err := json.Unmarshal(p.Source, &dir); err != nil {
			return errors.New("the plugin doesn't come from the marketplace's own files")
		}
	}
	if !strings.HasPrefix(dir, "./") || !filepath.IsLocal(filepath.FromSlash(dir)) {
		return errors.New("the marketplace names no directory for the plugin")
	}
	dir = path.Clean(dir)
	tree := commit + ":"
	if dir != "." {
		tree += dir
	}
	files, err := gitOutput(ctx, clone, "ls-tree", "-r", "-l", "-z", "--full-tree", tree)
	if err != nil {
		return fmt.Errorf("listing the plugin's files: %w", err)
	}
	if len(files) == 0 {
		return errors.New("the plugin has no files")
	}
	roots := append([]string{filepath.Join(clone, filepath.FromSlash(dir))}, copies...)
	for _, entry := range strings.Split(strings.TrimSuffix(string(files), "\x00"), "\x00") {
		// "<mode> <type> <object> <size>\t<path>"
		meta, name, ok := strings.Cut(entry, "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != 4 {
			return errors.New("git listed the plugin's files in an unknown format")
		}
		var kind os.FileMode // a regular file
		switch fields[0] {
		case "100644", "100755":
		case "120000":
			kind = os.ModeSymlink
		default:
			return fmt.Errorf("the plugin holds something other than files and links: %s", name)
		}
		for _, root := range roots {
			info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(name)))
			if err != nil {
				return err
			}
			// Sizes alone catch a missing or cut-short file without reading
			// every one. The commands may not notice a same-size edit either.
			// The executable bit isn't compared.
			// A link's size is the length of its target, as in the commit.
			if info.Mode().Type() != kind || strconv.FormatInt(info.Size(), 10) != fields[3] {
				return fmt.Errorf("%s isn't as released in %s", name, root)
			}
		}
	}
	return nil
}

// checkInstallRecords checks one plugin's records against the pinned commit
// and returns the installed copies they name. Records of other projects are
// passed over.
func checkInstallRecords(instanceRoot string, records []installRecord, commit string) ([]string, error) {
	// Claude Code records the working directory it ran in, which has its
	// links resolved.
	resolved, err := filepath.EvalSymlinks(instanceRoot)
	if err != nil {
		return nil, err
	}
	local := false
	var copies []string
	for _, r := range records {
		if r.ProjectPath != resolved {
			continue
		}
		if r.GitCommitSha != commit {
			return nil, fmt.Errorf("installed at commit %q, not the pinned %s", r.GitCommitSha, commit)
		}
		if !filepath.IsAbs(r.InstallPath) {
			return nil, errors.New("the record names no installed copy")
		}
		var manifest struct {
			Version      string          `json:"version"`
			Dependencies json.RawMessage `json:"dependencies"`
		}
		if err := readJSON(filepath.Join(r.InstallPath, ".claude-plugin", "plugin.json"), &manifest); err != nil {
			return nil, err
		}
		if r.Version == "" || manifest.Version != r.Version {
			return nil, fmt.Errorf("the installed copy is version %q, recorded as %q", manifest.Version, r.Version)
		}
		if manifest.Dependencies != nil {
			return nil, errors.New("it declares dependencies")
		}
		local = local || r.Scope == "local"
		copies = append(copies, r.InstallPath)
	}
	if !local {
		return nil, errors.New("not installed for this instance")
	}
	return copies, nil
}

// checkedOutTag returns the commit the clone at dir has checked out, when it
// is detached there and the tag named tag points to it.
func checkedOutTag(ctx context.Context, dir, tag string) (string, error) {
	if !filepath.IsAbs(dir) {
		return "", errors.New("the marketplace has no clone")
	}
	// The last line is "HEAD" when no branch is checked out.
	out, err := gitOutput(ctx, dir, "rev-parse", "refs/tags/"+tag+"^{commit}", "HEAD", "--symbolic-full-name", "HEAD")
	if err != nil {
		return "", fmt.Errorf("reading tag %s in the marketplace clone: %w", tag, err)
	}
	lines := strings.Fields(string(out))
	if len(lines) != 3 || lines[0] != lines[1] || lines[2] != "HEAD" {
		return "", fmt.Errorf("the marketplace clone isn't checked out at tag %s", tag)
	}
	return lines[0], nil
}

// gitOutput reads from the clone at dir. It never reaches the network.
func gitOutput(ctx context.Context, dir string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, pinnedGitTimeout)
	defer cancel()
	// --git-dir keeps git from looking for a repository above dir.
	cmd := childproc.Command(ctx, "git", append([]string{"--git-dir=" + filepath.Join(dir, ".git")}, args...)...)
	// The caller's own GIT_* variables may point at another repository.
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "GIT_") })
	cmd.Env = append(cmd.Env, "GIT_NO_LAZY_FETCH=1")
	return cmd.Output()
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
