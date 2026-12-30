package gate

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// globFolders are folder names with a pattern character or a backslash in
// them, and an ordinary one.
var globFolders = []string{"plain", "[id]", "a[b", "a*b", "a?b", "**", `a\b`, `a\[b`, `\`}

// A relative pattern is expanded in the folder it is given, whatever that is
// called: the folder's name is a name, and only the pattern is one.
func TestGlobInFolderNamed(t *testing.T) {
	for fn, expand := range map[string]func(pattern, dir string) ([]string, bool){
		"expandGlob":       expandGlob,
		"expandGlobShared": func(p, dir string) ([]string, bool) { return expandGlobShared(p, dir, newGlobReader()) },
	} {
		for _, folder := range globFolders {
			t.Run(fn+" "+folder, func(t *testing.T) {
				base := t.TempDir()
				dir := filepath.Join(base, folder)
				// i, axb and the like are what the names would match as patterns.
				for _, d := range []string{dir, filepath.Join(base, "i"), filepath.Join(base, "axb"), filepath.Join(base, "x")} {
					for _, f := range []string{"one.txt", "two.txt", "x[1].md", "sub/three.txt"} {
						writeFile(t, filepath.Join(d, f), "x")
					}
				}
				for pattern, names := range map[string][]string{
					"*.txt":        {"one.txt", "two.txt"},
					"[ot]*.txt":    {"one.txt", "two.txt"},
					"?ne.txt":      {"one.txt"},
					`x\[*`:         {"x[1].md"},
					"*/three.txt":  {"sub/three.txt"},
					"sub/../o*":    {"one.txt"},
					"none*":        nil,
					"**/three.txt": {"sub/three.txt"},
				} {
					want := map[string]bool{}
					for _, n := range names {
						want[filepath.Join(dir, n)] = true
					}
					got, over := expand(pattern, dir)
					if over {
						t.Errorf("%s: over the bounds", pattern)
					}
					for i, g := range got {
						got[i] = filepath.Clean(g)
						if !want[got[i]] {
							t.Errorf("%s: also gives %s", pattern, g)
						}
					}
					for w := range want {
						if !slices.Contains(got, w) {
							t.Errorf("%s: doesn't give %s, got %q", pattern, w, got)
						}
					}
				}
			})
		}
	}
}

// The part a role's pattern reads is judged from the folder the pattern
// starts in, whatever that is called: with a ** in it, a link there has to lead
// below that folder.
func TestGlobReadPartInFolderNamed(t *testing.T) {
	for _, folder := range globFolders {
		t.Run(folder, func(t *testing.T) {
			env, inst := protectFixture(t)
			dir := filepath.Join(inst, "repo", "work", folder)
			env.Cwd = dir
			w := shellops.WriteTarget{Path: "**/cache", Dir: dir, Removes: true}
			writeFile(t, filepath.Join(dir, "a", "cache", "x"), "x")
			want := filepath.Join("repo", "work", folder)
			if got := globLiftRoot(w, env); got != want {
				t.Errorf("the pattern starts in %q, want %q", got, want)
			}
			out := filepath.Join(inst, "repo", "other")
			writeFile(t, filepath.Join(out, "cache"), "x")
			if err := os.Symlink(out, filepath.Join(dir, "away")); err != nil {
				t.Skipf("symbolic links unavailable: %v", err)
			}
			if got := globLiftRoot(w, env); got != "" {
				t.Errorf("with a link that leads out of the folder it starts in %q, want none", got)
			}
		})
	}
}

// A line with a pattern is judged by what the pattern matches in the folder
// the line runs in, whatever that is called.
func TestGlobLineInFolderNamed(t *testing.T) {
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	for _, folder := range globFolders {
		t.Run(folder, func(t *testing.T) {
			env, inst := protectFixture(t)
			dir := filepath.Join(inst, "repo", folder)
			for _, f := range []string{"held/.mcp.json", "held/x", "open/x", "main.go", "main.o"} {
				writeFile(t, filepath.Join(dir, f), "{}\n")
			}
			if err := os.Symlink(filepath.Join(inst, ".niwa", "authority.json"), filepath.Join(dir, "linked.json")); err != nil {
				t.Skipf("symbolic links unavailable: %v", err)
			}
			for _, tc := range []struct{ cmd, want string }{
				{"echo x > link*.json", VerdictDeny},
				{"tee l*.json < main.go", VerdictDeny},
				{"rm -r hel*", VerdictDeny},
				{"rm -r ope*", VerdictNone},
				{"rm *.o", VerdictNone},
				{"touch *.go", VerdictNone},
				{"gofmt -w *.go", VerdictNone},
			} {
				wantVerdict(t, tc.cmd, decideTakes(tc.cmd, "/bin/bash", dir, env, b), tc.want)
			}
		})
	}
}

// A pattern in a folder named a*b matches that folder's files and not a
// neighbour's, and one the command writes to reach the neighbours does.
func TestGlobInFolderBesideAnother(t *testing.T) {
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	for _, folder := range []string{"a*b", "a?b", "a[b", "a[x]b", "plain"} {
		for _, in := range []string{"neighbour", "folder"} {
			t.Run(folder+" "+in, func(t *testing.T) {
				env, inst := protectFixture(t)
				dir, beside := filepath.Join(inst, "repo", folder), filepath.Join(inst, "repo", "axb")
				at, free := beside, dir
				if in == "folder" {
					at, free = dir, beside
				}
				writeFile(t, filepath.Join(free, "x.json"), "{}\n")
				if err := os.MkdirAll(at, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(filepath.Join(env.WorkspaceRoot, ".niwa", "workspace.toml"), filepath.Join(at, "x.json")); err != nil {
					t.Skipf("symbolic links unavailable: %v", err)
				}
				own, near := VerdictNone, VerdictDeny
				if in == "folder" {
					own, near = VerdictDeny, VerdictNone
				}
				for _, tc := range []struct{ cmd, want string }{
					{"echo x > *.json", own},
					{"tee ./x* < y", own},
					{"echo x > ../ax*/x.json", near},
					{"tee ../ax*/*.json < y", near},
				} {
					wantVerdict(t, tc.cmd, decideTakes(tc.cmd, "/bin/bash", dir, env, b), tc.want)
				}
				// This one reaches the neighbour and, but for plain, the folder.
				if folder != "plain" {
					wantVerdict(t, "both", decideTakes("echo x > ../a*/x.json", "/bin/bash", dir, env, b), VerdictDeny)
				}
			})
		}
	}
}

// In a folder of any name beside nothing protected, a role's glob_writes entry
// lifts what it lifts in an ordinary one: a removal below the directory it
// names, where nothing the pattern reads is protected.
func TestGlobWritesInFolderNamed(t *testing.T) {
	for _, folder := range []string{"plain", "[id]", "a*b", "a[b"} {
		t.Run(folder, func(t *testing.T) {
			env, inst := roleWritesFixture(t)
			top := filepath.Join(inst, "public", folder)
			nm := filepath.Join(top, "node_modules")
			overTree(t, nm)
			overTree(t, filepath.Join(top, "src"))
			in, here := "cd 'public/"+folder+"/node_modules' && ", "cd 'public/"+folder+"' && "
			lines := []string{in + "rm -rf **/cache", in + "rm -f **/*.x", here + "rm -rf node_modules/**"}
			named := holdingGlob("deps", []string{"public/*/node_modules"})
			for _, cmd := range lines {
				wantGlobLift(t, cmd, decideSedWrite(cmd, "/bin/bash", named, env))
				wantNoGlobLift(t, "another entry: "+cmd, decideSedWrite(cmd, "/bin/bash", holdingGlob("deps", []string{"public/niwa/node_modules"}), env))
			}
			wantNoGlobLift(t, "another directory", decideSedWrite(here+"rm -rf src/**", "/bin/bash", named, env))

			// A link to a protected file, then a protected name, among what is read.
			link := filepath.Join(nm, "away.x")
			if err := os.Symlink(filepath.Join(inst, ".niwa", "authority.json"), link); err != nil {
				t.Skipf("symbolic links unavailable: %v", err)
			}
			for _, cmd := range lines {
				wantNoGlobLift(t, "with a link: "+cmd, decideSedWrite(cmd, "/bin/bash", named, env))
			}
			if err := os.Remove(link); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(nm, ".mcp.json"), "{}\n")
			for _, cmd := range lines {
				wantNoGlobLift(t, "with a protected name: "+cmd, decideSedWrite(cmd, "/bin/bash", named, env))
			}
		})
	}
}
