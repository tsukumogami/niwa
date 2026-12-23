package cli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/BurntSushi/toml"
	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	// verbWorkspaceList and verbWorkspaceCheck name the two commands in their
	// refusals.
	verbWorkspaceList  = "workspace list"
	verbWorkspaceCheck = "workspace check"

	workspaceJSONFlag = "json"
)

func init() {
	rootCmd.AddCommand(newWorkspaceCmd())
}

// newWorkspaceCmd builds the niwa workspace command group. A function rather
// than a package variable so each test gets its own flags.
func newWorkspaceCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "workspace",
		Short: "List, check, make and repair workspaces",
		Long: `The workspaces niwa knows about, and a way to make one.

niwa workspace list prints every workspace in the registry with what its root
holds. niwa workspace check <folder> says whether a folder is a workspace root
with a configuration niwa can use. Neither writes, takes a lock or repairs
anything, and neither makes a network call.

niwa workspace make makes a workspace in a folder from a list of
repositories, registers it and creates its first instance. niwa workspace
retry clones one repository an instance has recorded as not cloned.`,
	}
	cmd.AddCommand(newWorkspaceListCmd(), newWorkspaceCheckCmd(), newWorkspaceMakeCmd(), newWorkspaceRetryCmd())
	return cmd
}

func newWorkspaceListCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list [--json]",
		Short: "List the registered workspaces",
		Long: `List every workspace in niwa's registry, ordered by name, with the state of
its root. A stale entry, whose root is gone or no longer holds a workspace, is
listed with that state. For a root that holds a workspace the row also counts
its instances and the distinct repositories their last apply recorded.

The listing reads the registry and the disk only. A root registered under two
names, or reached through a symlink, is read once and listed under each name.

--json prints one niwa.workspace.list/v1 document, or a niwa.refusal/v1
document on a refusal.`,
		Args: cobra.ArbitraryArgs,
		RunE: runWorkspaceList,
	}
	cmd.Flags().Bool(workspaceJSONFlag, false, "print a niwa.workspace.list/v1 document, or a niwa.refusal/v1 document on a refusal")
	cmd.SetFlagErrorFunc(usageFlagError(verbWorkspaceList, workspaceJSONFlag))
	return cmd
}

func newWorkspaceCheckCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "check [--json] <folder>",
		Short: "Check that a folder is a workspace root with a usable configuration",
		Long: `Check that a folder is a workspace root whose configuration niwa can use.

The check refuses at the first of these that applies: the folder doesn't
exist or isn't a directory; it was left partway through a configuration
refresh; it isn't a workspace root (the refusal names the root it's inside,
when there is one); its configuration can't be read; the configuration isn't
valid TOML; or it fails niwa's checks.

The configuration is validated in memory. Secret references aren't resolved,
so the check runs no provider and makes no network call. Nothing is written,
no lock is taken and an interrupted refresh is reported, not repaired.

--json prints one niwa.workspace.check/v1 document, or a niwa.refusal/v1
document on a refusal.`,
		Args: cobra.ArbitraryArgs,
		RunE: runWorkspaceCheck,
	}
	cmd.Flags().Bool(workspaceJSONFlag, false, "print a niwa.workspace.check/v1 document, or a niwa.refusal/v1 document on a refusal")
	cmd.SetFlagErrorFunc(usageFlagError(verbWorkspaceCheck, workspaceJSONFlag))
	return cmd
}

// workspaceRefusal is a refusal from workspace list or workspace check: its
// reason word, niwa-written detail, and for not-workspace-root the root of
// the workspace the folder is inside.
type workspaceRefusal struct {
	reason string
	detail string
	root   string
}

func (e *workspaceRefusal) Error() string { return "niwa: error: " + e.detail }

// RefusalReason is the word emitRefusalIfJSON puts in the document.
func (e *workspaceRefusal) RefusalReason() string { return e.reason }

// RefusalRoot is the document's root member; empty for every reason but
// not-workspace-root.
func (e *workspaceRefusal) RefusalRoot() string { return e.root }

func workspaceRefuse(reason, format string, args ...any) error {
	return &workspaceRefusal{reason: reason, detail: fmt.Sprintf(format, args...)}
}

// loadRegistry reads niwa's global config. A missing file is an empty
// registry. A file that can't be read, or a home directory that can't be
// found, refuses global-config-unreadable; one that doesn't parse refuses
// global-config-invalid. The class comes from the error's type, never its
// text.
func loadRegistry() (*config.GlobalConfig, error) {
	path, err := config.GlobalConfigPath()
	if err != nil {
		return nil, workspaceRefuse(clidoc.ReasonGlobalConfigUnreadable, "can't find niwa's global config: %v", err)
	}
	gc, err := config.LoadGlobalConfigFrom(path)
	if err != nil {
		var pe *fs.PathError
		if errors.As(err, &pe) {
			return nil, workspaceRefuse(clidoc.ReasonGlobalConfigUnreadable, "can't read niwa's global config: %v", err)
		}
		return nil, workspaceRefuse(clidoc.ReasonGlobalConfigInvalid, "niwa's global config doesn't parse: %v", err)
	}
	return gc, nil
}

// registryRoot is one workspace root the registry binds, with every
// registered name bound to it.
type registryRoot struct {
	// Root is the root after filelock.CanonicalPath.
	Root string
	// Names are the registered names whose entry resolves to Root, sorted.
	Names []string
}

// groupRegistryRoots walks the registry and binds every registered name to
// its canonical root, so a root registered under two names, or under a path
// through a symlink, is one entry with both names. The entries are ordered by
// root. A name whose entry has no absolute root names no root and is left out.
func groupRegistryRoots(gc *config.GlobalConfig) []registryRoot {
	byRoot := map[string]*registryRoot{}
	for _, name := range gc.RegisteredNames() {
		e := gc.LookupWorkspace(name)
		if e == nil || !filepath.IsAbs(e.Root) {
			continue
		}
		root := filelock.CanonicalPath(e.Root)
		g, ok := byRoot[root]
		if !ok {
			g = &registryRoot{Root: root}
			byRoot[root] = g
		}
		// RegisteredNames is sorted, so Names stays sorted.
		g.Names = append(g.Names, name)
	}
	out := make([]registryRoot, 0, len(byRoot))
	for _, g := range byRoot {
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Root < out[j].Root })
	return out
}

// workspaceListDoc is the niwa.workspace.list/v1 document.
type workspaceListDoc struct {
	Schema     string             `json:"schema"`
	Workspaces []workspaceListRow `json:"workspaces"`
}

// workspaceListRow is one registered name. The counts are pointers so a zero
// prints, and they are left out unless State is ok.
type workspaceListRow struct {
	Name                string `json:"name"`
	Root                string `json:"root"`
	State               string `json:"state"`
	Instances           *int   `json:"instances,omitempty"`
	Repos               *int   `json:"repos,omitempty"`
	UnreadableInstances *int   `json:"unreadable_instances,omitempty"`
}

// workspaceCounts is what the listing counts under one root.
type workspaceCounts struct {
	instances  int
	repos      int
	unreadable int
}

// countWorkspace counts root's instances, the root itself in a
// single-instance layout, and the distinct repositories their recorded state
// names. An instance whose state can't be read counts as an instance, adds no
// repository and is tallied as unreadable. ok is false when the root's entries
// can't be listed.
func countWorkspace(root string) (c workspaceCounts, ok bool) {
	dirs, err := workspace.EnumerateInstances(root)
	if err != nil {
		return workspaceCounts{}, false
	}
	if workspace.IsSingleInstanceLayout(root) {
		dirs = append(dirs, root)
	}
	repos := map[string]bool{}
	for _, dir := range dirs {
		c.instances++
		state, err := workspace.LoadState(dir)
		if err != nil {
			c.unreadable++
			continue
		}
		for name := range state.Repos {
			repos[name] = true
		}
	}
	c.repos = len(repos)
	return c, true
}

// listWorkspaceRows builds one row per registered name, ordered by name. Each
// canonical root is probed and counted once and its result shared by every
// name bound to it, so no root is counted twice. A name or root that can't be
// printed safely leaves its row out.
func listWorkspaceRows(gc *config.GlobalConfig) []workspaceListRow {
	type rootResult struct {
		state  string
		counts workspaceCounts
	}
	byName := map[string]rootResult{}
	for _, g := range groupRegistryRoots(gc) {
		r := rootResult{state: probeWorkspaceRoot(g.Root)}
		if r.state == clidoc.RowOK {
			c, ok := countWorkspace(g.Root)
			if ok {
				r.counts = c
			} else {
				r.state = clidoc.RowRootUnreadable
			}
		}
		for _, name := range g.Names {
			byName[name] = r
		}
	}

	rows := make([]workspaceListRow, 0, len(byName))
	for _, name := range gc.RegisteredNames() {
		e := gc.LookupWorkspace(name)
		if e == nil {
			continue
		}
		cleanName, okName := clidoc.Clean(name)
		cleanRoot, okRoot := clidoc.Clean(e.Root)
		if !okName || !okRoot {
			continue
		}
		// A name with no absolute root was left out of the grouping: it
		// names nothing on disk.
		row := workspaceListRow{Name: cleanName, Root: cleanRoot, State: clidoc.RowNotAWorkspace}
		if r, ok := byName[name]; ok {
			row.State = r.state
			if r.state == clidoc.RowOK {
				instances, repos, unreadable := r.counts.instances, r.counts.repos, r.counts.unreadable
				row.Instances, row.Repos, row.UnreadableInstances = &instances, &repos, &unreadable
			}
		}
		rows = append(rows, row)
	}
	return rows
}

func runWorkspaceList(cmd *cobra.Command, args []string) error {
	jsonOut, _ := cmd.Flags().GetBool(workspaceJSONFlag)
	out := cmd.OutOrStdout()
	err := workspaceListCommand(out, jsonOut, args)
	return emitRefusalIfJSON(jsonOut, out, verbWorkspaceList, map[string]string{}, err)
}

// workspaceListCommand checks the command line, reads the registry and
// prints the listing. Every error it returns is the refusal runWorkspaceList
// reports.
func workspaceListCommand(out io.Writer, jsonOut bool, args []string) error {
	if len(args) > 0 {
		return &usageRefusal{err: usageError("niwa: error: %s takes no arguments, got %d", verbWorkspaceList, len(args))}
	}
	gc, err := loadRegistry()
	if err != nil {
		return err
	}
	rows := listWorkspaceRows(gc)
	if jsonOut {
		return clidoc.Encode(out, workspaceListDoc{Schema: clidoc.KindWorkspaceList, Workspaces: rows})
	}
	printWorkspaceRows(out, rows)
	return nil
}

// printWorkspaceRows prints the listing as a table, a dash for the counts of
// a root that isn't ok.
func printWorkspaceRows(out io.Writer, rows []workspaceListRow) {
	if len(rows) == 0 {
		fmt.Fprintln(out, "No workspaces are registered.")
		return
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tSTATE\tINSTANCES\tREPOS\tROOT")
	for _, r := range rows {
		instances, repos := "-", "-"
		if r.Instances != nil {
			instances = strconv.Itoa(*r.Instances)
			if r.UnreadableInstances != nil && *r.UnreadableInstances > 0 {
				instances += fmt.Sprintf(" (%d unreadable)", *r.UnreadableInstances)
			}
		}
		if r.Repos != nil {
			repos = strconv.Itoa(*r.Repos)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", r.Name, r.State, instances, repos, r.Root)
	}
	_ = tw.Flush()
}

// workspaceCheckDoc is the niwa.workspace.check/v1 document. Names is a
// pointer so an unregistered root prints an empty list while a global config
// that can't be read leaves the member out.
type workspaceCheckDoc struct {
	Schema   string    `json:"schema"`
	Folder   string    `json:"folder,omitempty"`
	Root     string    `json:"root,omitempty"`
	Names    *[]string `json:"names,omitempty"`
	Warnings []string  `json:"warnings"`
}

func runWorkspaceCheck(cmd *cobra.Command, args []string) error {
	jsonOut, _ := cmd.Flags().GetBool(workspaceJSONFlag)
	out := cmd.OutOrStdout()
	request := map[string]string{}
	if len(args) > 0 {
		request["folder"] = args[0]
	}
	err := workspaceCheckCommand(out, jsonOut, args)
	return emitRefusalIfJSON(jsonOut, out, verbWorkspaceCheck, request, err)
}

// workspaceCheckCommand checks the command line, checks the folder and
// prints the result. Every error it returns is the refusal runWorkspaceCheck
// reports.
func workspaceCheckCommand(out io.Writer, jsonOut bool, args []string) error {
	switch {
	case len(args) == 0:
		return &usageRefusal{err: usageError("niwa: error: %s needs a folder", verbWorkspaceCheck)}
	case len(args) > 1:
		return &usageRefusal{err: usageError("niwa: error: %s takes one folder, got %d arguments", verbWorkspaceCheck, len(args))}
	case args[0] == "":
		return &usageRefusal{err: usageError("niwa: error: %s needs a folder", verbWorkspaceCheck)}
	case strings.HasPrefix(args[0], "-"):
		return &usageRefusal{err: usageError("niwa: error: cannot check %q: a folder can't start with '-'", args[0])}
	}
	doc, err := checkWorkspaceFolder(args[0])
	if err != nil {
		return err
	}
	if jsonOut {
		return clidoc.Encode(out, doc)
	}
	printWorkspaceCheck(out, doc)
	return nil
}

// checkWorkspaceFolder checks folder and returns the success document, or
// the refusal for the first check that fails, in this order: folder-missing,
// mid-refresh, not-workspace-root or not-in-workspace, config-unreadable,
// config-syntax, config-invalid.
//
// It only looks. It reads the configuration with os.ReadFile and validates it
// with config.Parse, in memory: config.Discover and config.Load are never
// called, since either can restore an interrupted refresh or wait on the
// snapshot lock, and nothing resolves a secret reference.
func checkWorkspaceFolder(folder string) (workspaceCheckDoc, error) {
	abs, err := filepath.Abs(folder)
	if err != nil {
		return workspaceCheckDoc{}, fmt.Errorf("niwa: error: resolving %q: %v", folder, err)
	}
	info, err := os.Stat(abs)
	switch {
	case err == nil && !info.IsDir():
		return workspaceCheckDoc{}, workspaceRefuse(clidoc.ReasonFolderMissing, "%s isn't a directory", folder)
	case errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR):
		return workspaceCheckDoc{}, workspaceRefuse(clidoc.ReasonFolderMissing, "%s doesn't exist", folder)
	case err != nil:
		return workspaceCheckDoc{}, fmt.Errorf("niwa: error: can't read %s: %v", folder, err)
	}

	switch probeWorkspaceRoot(abs) {
	case clidoc.RowOK:
	case clidoc.RowMidRefresh:
		return workspaceCheckDoc{}, workspaceRefuse(clidoc.ReasonMidRefresh,
			"%s was left partway through a configuration refresh: it holds %s%s but no %s", folder, config.ConfigDir, config.PrevSuffix, config.ConfigDir)
	case clidoc.RowRootUnreadable:
		return workspaceCheckDoc{}, workspaceRefuse(clidoc.ReasonConfigUnreadable, "can't read the workspace configuration in %s", folder)
	default:
		return workspaceCheckDoc{}, refuseNotARoot(folder, abs)
	}

	root := workspace.CanonicalPath(abs)
	data, err := os.ReadFile(filepath.Join(abs, config.ConfigDir, config.ConfigFile))
	if err != nil {
		return workspaceCheckDoc{}, workspaceRefuse(clidoc.ReasonConfigUnreadable, "can't read the workspace configuration: %v", err)
	}
	// A syntax-only decode first, so broken TOML and a well-formed file that
	// fails niwa's checks get their own words without matching error text.
	var generic map[string]any
	if err := toml.Unmarshal(data, &generic); err != nil {
		return workspaceCheckDoc{}, workspaceRefuse(clidoc.ReasonConfigSyntax, "the workspace configuration isn't valid TOML: %v", err)
	}
	parsed, err := config.Parse(data)
	if err != nil {
		return workspaceCheckDoc{}, workspaceRefuse(clidoc.ReasonConfigInvalid, "the workspace configuration fails niwa's checks: %v", err)
	}

	doc := workspaceCheckDoc{Schema: clidoc.KindWorkspaceCheck, Warnings: []string{}}
	doc.Folder, _ = clidoc.Clean(folder)
	doc.Root, _ = clidoc.Clean(root)
	for _, w := range parsed.Warnings {
		if cleaned, ok := clidoc.Clean(w); ok && cleaned != "" {
			doc.Warnings = append(doc.Warnings, cleaned)
		}
	}
	gc, err := loadRegistry()
	if err != nil {
		var wr *workspaceRefusal
		detail := err.Error()
		if errors.As(err, &wr) {
			detail = wr.detail
		}
		if cleaned, ok := clidoc.Clean(detail); ok {
			detail = cleaned
		} else {
			detail = clidoc.ReasonMeaning(clidoc.ReasonGlobalConfigUnreadable)
		}
		doc.Warnings = append(doc.Warnings, "registry names left out: "+detail)
		return doc, nil
	}
	names := []string{}
	for _, g := range groupRegistryRoots(gc) {
		if g.Root != root {
			continue
		}
		for _, name := range g.Names {
			if cleaned, ok := clidoc.Clean(name); ok {
				names = append(names, cleaned)
			}
		}
	}
	doc.Names = &names
	return doc, nil
}

// refuseNotARoot is the refusal for a folder that exists and isn't a
// workspace root: not-workspace-root with the enclosing root when one holds
// it, not-in-workspace otherwise.
func refuseNotARoot(folder, abs string) error {
	root, err := enclosingWorkspaceRoot(abs)
	if err != nil {
		return err
	}
	if root == "" {
		return workspaceRefuse(clidoc.ReasonNotInWorkspace, "%s isn't in a niwa workspace", folder)
	}
	canonical := workspace.CanonicalPath(root)
	return &workspaceRefusal{
		reason: clidoc.ReasonNotWorkspaceRoot,
		detail: fmt.Sprintf("%s is inside the workspace at %s but isn't its root", folder, canonical),
		root:   canonical,
	}
}

// enclosingWorkspaceRoot finds the workspace root at or above dir the way
// config.Discover does, the nearest directory holding .niwa/workspace.toml,
// and returns "" when there is none. It only stats. Where Discover would
// restore a configuration an interrupted refresh left in .niwa.prev, under the
// snapshot lock, this refuses mid-refresh instead, so nothing is renamed or
// locked. workspace.ClassifyCwd isn't used because it calls config.Discover.
//
// A stat that fails counts as nothing there, as it does in Discover. Inside
// an instance it passes over every directory within it, as Discover does, so
// a repository checkout there never counts as the workspace root.
func enclosingWorkspaceRoot(dir string) (string, error) {
	if err := config.LinkedInstanceError(dir); err != nil {
		return "", err
	}
	instance := config.EnclosingInstance(dir)
	for {
		if instance != "" && (dir == instance || strings.HasPrefix(dir, instance+string(filepath.Separator))) {
			dir = filepath.Dir(dir)
			continue
		}
		if present, _ := probeConfigFile(filepath.Join(dir, config.ConfigDir, config.ConfigFile)); present {
			return dir, nil
		}
		if prev, _ := probeConfigFile(filepath.Join(dir, config.ConfigDir+config.PrevSuffix, config.ConfigFile)); prev {
			return "", workspaceRefuse(clidoc.ReasonMidRefresh,
				"the workspace at %s, which holds this folder, was left partway through a configuration refresh", dir)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", nil
		}
		dir = parent
	}
}

// printWorkspaceCheck prints a successful check for a person.
func printWorkspaceCheck(out io.Writer, doc workspaceCheckDoc) {
	fmt.Fprintf(out, "%s is a workspace root with a usable configuration.\n", doc.Root)
	switch {
	case doc.Names == nil:
	case len(*doc.Names) == 0:
		fmt.Fprintln(out, "It isn't registered under any name.")
	default:
		fmt.Fprintf(out, "Registered as: %s\n", strings.Join(*doc.Names, ", "))
	}
	for _, w := range doc.Warnings {
		fmt.Fprintf(out, "warning: %s\n", w)
	}
}
