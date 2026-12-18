package cli

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/tsukumogami/niwa/internal/gate"
)

// Building the flag table changes no command: cobra adds the help flag and
// merges a parent's persistent flags in only as it runs, and a table that
// did either would change what a later command lists or parses.
func TestNiwaFlagTableChangesNoCommand(t *testing.T) {
	count := func() map[string]int {
		n := map[string]int{}
		var walk func(c *cobra.Command)
		walk = func(c *cobra.Command) {
			k := 0
			c.Flags().VisitAll(func(*pflag.Flag) { k++ })
			n[c.CommandPath()] = k
			for _, sub := range c.Commands() {
				walk(sub)
			}
		}
		walk(rootCmd)
		return n
	}
	before := count()
	flagSpec(destroyCmd)
	niwaFlagTable()
	after := count()
	for path, k := range before {
		if after[path] != k {
			t.Errorf("%s had %d flags before the table was built and %d after", path, k, after[path])
		}
	}
}

// The flag table the gate reads comes from niwa's own command tree: which
// flags take a value, which words mean help, and which commands have a dry
// run marked as writing nothing.
func TestNiwaFlagTable(t *testing.T) {
	ft := niwaFlagTable()
	apply, ok := ft["apply"]
	if !ok {
		t.Fatalf("no apply entry: %v", flagTablePaths(ft))
	}
	if !apply.TakesValue["--instance"] || apply.TakesValue["--allow-dirty"] {
		t.Errorf("apply flags: --instance %v, --allow-dirty %v", apply.TakesValue["--instance"], apply.TakesValue["--allow-dirty"])
	}
	if _, ok := apply.TakesValue["--no-progress"]; !ok {
		t.Error("apply lacks the inherited --no-progress flag")
	}
	if !apply.Help["--help"] || !apply.Help["-h"] || apply.DryRun {
		t.Errorf("apply: help %v, dry run %v", apply.Help, apply.DryRun)
	}
	install, ok := ft["watch schedule install"]
	if !ok || !install.DryRun {
		t.Errorf("watch schedule install: present %v, dry run %v", ok, install.DryRun)
	}
	if _, ok := ft[""]; !ok {
		t.Error("no entry for niwa itself")
	}
}

func flagTablePaths(ft gate.FlagTable) []string {
	var out []string
	for k := range ft {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Every niwa command that defines --dry-run says whether its dry run is
// trusted to write nothing: a command added with --dry-run and neither mark
// fails here, named.
func TestDryRunCommandsAreMarked(t *testing.T) {
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		safe := c.Annotations[dryRunSafeAnnotation] == "true"
		unsafe := c.Annotations[dryRunUnsafeAnnotation] == "true"
		// Flags and PersistentFlags, not LocalFlags, which merges the
		// parents' persistent flags into the command.
		defines := c.Flags().Lookup("dry-run") != nil || c.PersistentFlags().Lookup("dry-run") != nil
		switch {
		case defines && !safe && !unsafe:
			t.Errorf("%s defines --dry-run but carries neither %s nor %s", c.CommandPath(), dryRunSafeAnnotation, dryRunUnsafeAnnotation)
		case safe && unsafe:
			t.Errorf("%s is marked both safe and unsafe", c.CommandPath())
		case (safe || unsafe) && !defines:
			t.Errorf("%s is marked for a dry run it doesn't define", c.CommandPath())
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(rootCmd)
}

// dryRunChecks sets up each dry run marked safe against a temporary home
// and workspace, on the named scheduler driver, and returns the directories
// it must leave unchanged and a function that runs it and returns every
// install call it made. Every marked command has an entry;
// TestMarkedDryRunsChangeNothing fails for one without.
var dryRunChecks = map[string]func(t *testing.T, driver string) (dirs []string, run func() []string){
	"niwa watch schedule install": func(t *testing.T, driver string) ([]string, func() []string) {
		e := newScheduleTestEnv(t)
		switch driver {
		case "systemd":
			e.fake.systemd = true
		case "launchd":
			scheduleGOOS = "darwin"
		}
		return []string{e.home, e.root}, func() []string {
			scheduleDryRun = true
			if _, _, err := runSchedule(t, runScheduleInstall); err != nil {
				t.Fatal(err)
			}
			var calls []string
			if e.fake.writes != 0 {
				calls = append(calls, "a crontab write")
			}
			for _, s := range e.fake.started {
				calls = append(calls, fmt.Sprint("a started pass ", s))
			}
			for _, c := range e.fake.calls {
				// The token check (gh auth token) reads a credential and
				// may reach GitHub, so a marked dry run skips it too.
				if strings.HasPrefix(c, "launchctl") || strings.Contains(c, "daemon-reload") ||
					strings.Contains(c, "enable") || strings.Contains(c, "start") ||
					strings.Contains(c, "auth token") {
					calls = append(calls, c)
				}
			}
			return calls
		}
	},
}

// Every dry run niwa trusts writes no file under a temporary home or
// workspace and makes no install call, on each scheduler driver.
func TestMarkedDryRunsChangeNothing(t *testing.T) {
	var marked []string
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		if c.Annotations[dryRunSafeAnnotation] == "true" {
			marked = append(marked, c.CommandPath())
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(rootCmd)
	if len(marked) == 0 {
		t.Fatal("no command is marked as having a safe dry run")
	}
	for _, path := range marked {
		check, ok := dryRunChecks[path]
		if !ok {
			t.Errorf("%s is marked dry-run safe but has no entry in dryRunChecks", path)
			continue
		}
		for _, driver := range []string{"cron", "systemd", "launchd"} {
			t.Run(path+"/"+driver, func(t *testing.T) {
				dirs, run := check(t, driver)
				before := snapshotTree(t, dirs)
				calls := run()
				after := snapshotTree(t, dirs)
				for _, d := range diffSnapshots(before, after) {
					t.Errorf("the dry run changed %s", d)
				}
				for _, c := range calls {
					t.Errorf("the dry run made an install call: %s", c)
				}
			})
		}
	}
}

// snapshotTree records every path under dirs with its mode, size and
// content hash.
func snapshotTree(t *testing.T, dirs []string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				// An unreadable directory (the gate tests' koto stores)
				// is recorded as such.
				out[p] = "unreadable"
				if d != nil && d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			info, err := os.Lstat(p)
			if err != nil {
				out[p] = "unreadable"
				return nil
			}
			entry := info.Mode().String()
			if info.Mode().IsRegular() {
				b, err := os.ReadFile(p)
				if err == nil {
					entry += fmt.Sprintf(" %d %x", len(b), sha256.Sum256(b))
				}
			} else if info.Mode()&os.ModeSymlink != 0 {
				target, _ := os.Readlink(p)
				entry += " -> " + target
			}
			out[p] = entry
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func diffSnapshots(before, after map[string]string) []string {
	var out []string
	for p, b := range before {
		a, ok := after[p]
		switch {
		case !ok:
			out = append(out, p+" (removed)")
		case a != b:
			out = append(out, p+" (changed)")
		}
	}
	for p := range after {
		if _, ok := before[p]; !ok {
			out = append(out, p+" (created)")
		}
	}
	sort.Strings(out)
	return out
}

// Under a config that asks for niwa and claude and declares no roles, a
// session niwa didn't dispatch runs niwa's help and marked dry-run forms
// and a bare claude --help without being asked; the near misses still ask.
func TestGateExplainHelpForms(t *testing.T) {
	gateTestEnv(t)
	policy := "[gate.commands]\ndeny = [\"curl\"]\nask = [\"claude\", \"niwa watch\", \"niwa apply\"]\n"
	inst := newShowWorkspace(t, policy).instance(t, "ws-1")
	allowed := []string{
		"niwa apply --help",
		"niwa apply -h",
		"niwa watch schedule install --dry-run",
		"niwa watch schedule install --help",
		"claude --help",
	}
	for i, r := range explainResults(t, inst, showSessionB, allowed...) {
		if r.Verdict != gate.VerdictNone || r.Rule != gate.RuleHelpForm {
			t.Errorf("%s = %+v, want allowed by %s", allowed[i], r, gate.RuleHelpForm)
		}
	}
	asked := []string{
		"niwa apply --instance --help",
		"niwa apply -- --help",
		"niwa watch schedule install --dry-run=false",
		// pflag keeps a flag's last value, so a later --help=false or
		// --dry-run=false turns the help or the dry run off and the
		// command runs. Any value form or repeat of the flag is refused.
		"niwa apply --help --help=false",
		"niwa apply -h --help=false",
		"niwa apply -h=true",
		"niwa apply --help --help",
		"niwa apply -h --help",
		"niwa watch schedule install --dry-run --dry-run=false",
		"niwa watch schedule install --dry-run=false --dry-run",
		"niwa watch schedule install --dry-run=true",
		"niwa watch schedule install --dry-run --dry-run",
		"claude plugin --help",
		"claude -h",
		"claude --model x --help",
		"claude --help=x",
		"claude plugin install x --dry-run",
	}
	for i, r := range explainResults(t, inst, showSessionB, asked...) {
		if r.Verdict != gate.VerdictAsk {
			t.Errorf("%s = %+v, want ask", asked[i], r)
		}
	}
	if r := explainResults(t, inst, showSessionB, "curl --help")[0]; r.Verdict != gate.VerdictDeny {
		t.Errorf("curl --help = %+v, want deny", r)
	}
}
