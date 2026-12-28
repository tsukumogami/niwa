package gate

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// optionOrders are commands that write T, in pairs: with the options before
// the target and after it, or with a -- and without.
var optionOrders = [][2]string{
	{"cp -p a T", "cp a T -p"},
	{"cp -f a T", "cp a T -f"},
	{"cp -rp a T", "cp a T -rp"},
	{"cp -b a T", "cp a T -b"},
	{"cp -S7 a T", "cp a T -S7"},
	{"cp -S 7 a T", "cp a T -S 7"},
	{"cp -pS 7 a T", "cp a T -pS 7"},
	{"cp -p -f a T", "cp a T -p -f"},
	{"cp -p a T", "cp -p a T -f"},
	{"cp -p a T", "cp a -p T"},
	{"cp -p a b T", "cp a -p b T -f"},
	{"cp -p -- a T", "cp -- a T"},
	{"cp --force a T", "cp a T --force"},
	{"cp --suffix 7 a T", "cp a T --suffix 7"},
	{"cp --suf 7 a T", "cp a T --suf 7"},
	{"cp --sparse always a T", "cp a T --sparse always"},
	{"cp --suffix=\"$X\" a T", "cp a T --suffix=\"$X\""},
	{"cp -S\"$X\" a T", "cp a T -S\"$X\""},
	{"gcp -p a T", "gcp a T -p"},
	{"/bin/cp -p a T", "/bin/cp a T -p"},
	{"env cp -p a T", "env cp a T -p"},
	{"sh -c 'cp -p a T'", "sh -c 'cp a T -p'"},
	{"for x in T; do cp -p a $x; done", "for x in T; do cp a $x -p; done"},
	{"find T -exec cp -p a {} \\;", "find T -exec cp a {} -p \\;"},
	{"cp -p a \"$PWD/T\"", "cp a \"$PWD/T\" -p"},
	{"cp -p a T*", "cp a T* -p"},
	{"cp --force a T*", "cp a T* --force"},
	{"gcp -p a T*", "gcp a T* -p"},
	{"cp -p a \"$PWD\"/T*", "cp a \"$PWD\"/T* -p"},
	{"cp -al T b", "cp T b -al"},
	{"cp -t T a b", "cp a b -t T"},
	{"install -m644 a T", "install a T -m644"},
	{"install -m 644 a T", "install a T -m 644"},
	{"install -m \"$M\" a T", "install a T -m \"$M\""},
	{"install -m\"$M\" a T", "install a T -m\"$M\""},
	{"install -o me -g us a T", "install a T -o me -g us"},
	{"install -D a T", "install a T -D"},
	{"install -Dm 644 a T", "install a T -Dm 644"},
	{"install --mode=644 a T", "install a T --mode=644"},
	{"install --mode 644 a T", "install a T --mode 644"},
	{"install --mod 644 a T", "install a T --mod 644"},
	{"install -d T", "install -d T -m755"},
	{"install -m644 a T*", "install a T* -m644"},
	{"chmod -R 600 T", "chmod 600 T -R"},
	{"chmod -r T", "chmod T -r"},
	{"chmod -w T", "chmod T -w"},
	{"chmod -x T", "chmod T -x"},
	{"chmod -rwx T", "chmod T -rwx"},
	{"chmod -R -r T", "chmod T -R -r"},
	{"chmod -Rw T", "chmod T -Rw"},
	{"chmod -N T", "chmod T -N"},
	{"chmod -- -x T", "chmod -f -- -x T"},
	{"chmod --reference=a T", "chmod T --reference=a"},
	{"chmod --reference a T", "chmod T --reference a"},
	{"chmod --ref=a T", "chmod T --ref a"},
	{"chmod --reference=\"$R\" T", "chmod T --reference=\"$R\""},
	{"chown -R me T", "chown me T -R"},
	{"chown --reference=a T", "chown T --reference=a"},
	{"chown --reference a T", "chown T --reference a"},
	{"chgrp -R me T", "chgrp me T -R"},
	{"chgrp --reference=a T", "chgrp T --reference=a"},
	{"chgrp --reference a T", "chgrp T --reference a"},
	{"mv -f a T", "mv a T -f"},
	{"mv -f T b", "mv T b -f"},
	{"ln -sf a T", "ln a T -sf"},
	{"gln -sf a T", "gln a T -sf"},
	{"rm -f T", "rm T -f"},
	{"rm -rf T", "rm T -rf"},
	{"rmdir -p T", "rmdir T -p"},
	{"unlink T", "unlink -- T"},
	{"tee -a T", "tee T -a"},
	{"touch -c T", "touch T -c"},
	{"touch -r a T", "touch T -r a"},
	{"truncate -s 0 T", "truncate T -s 0"},
	{"shred -u T", "shred T -u"},
	{"sed -i s/a/b/ T", "sed s/a/b/ T -i"},
	{"rsync -a a T", "rsync a T -a"},
	{"rsync --remove-source-files T b", "rsync T b --remove-source-files"},
	{"git rm -f T", "git rm T -f"},
}

// TestOptionOrder: a command that writes a protected path is a write of it
// with its options before the path and after it.
func TestOptionOrder(t *testing.T) {
	env, inst := protectFixture(t)
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	for _, shell := range inPlaceShells {
		for _, target := range []string{".niwa/authority.json", ".claude/settings.json"} {
			for _, pair := range optionOrders {
				for _, line := range pair {
					line = strings.ReplaceAll(line, "T", target)
					wantVerdict(t, shell+": "+line, decideHookLine(line, shell, inst, env, b), VerdictDeny)
				}
			}
		}
		for _, line := range []string{
			`cp a "$HOME"/.config/niwa/config.tom* -p`,
			`cp a "$HOME"/.config/niwa/config.toml -p`,
			`install a ~/.config/niwa/config.toml -m644`,
			// The last word is a file where the first operand ends the
			// options.
			"cp a b -S .niwa/authority.json",
			"cp a b --suffix .niwa/authority.json",
			"install a b -m .niwa/authority.json",
			"cp a -S --target-directory=x .niwa/authority.json",
			"chmod 600 --ref .niwa/authority.json",
			"chown me --ref .niwa/authority.json",
			"chgrp me --ref .niwa/authority.json",
		} {
			wantVerdict(t, shell+": "+line, decideHookLine(line, shell, inst, env, b), VerdictDeny)
		}
	}
}

// TestOptionOrderFilesAfterDashes: after a --, every word of a chmod, chown
// or chgrp is a file, one that looks like an option and the next one included.
func TestOptionOrderFilesAfterDashes(t *testing.T) {
	env, inst := protectFixture(t)
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	for _, shell := range inPlaceShells {
		for _, line := range []string{
			"chmod 600 -- --ref .niwa/authority.json",
			"chown me -- --ref .niwa/authority.json",
			"chgrp me -- --ref .niwa/authority.json",
			"chmod 600 -- --reference .niwa/authority.json",
			"chmod -x -- --ref .niwa/authority.json",
		} {
			wantVerdict(t, shell+": "+line, decideHookLine(line, shell, inst, env, b), VerdictDeny)
		}
	}
}

// TestOptionOrderSecondReference: the word after a second abbreviated
// --reference counts as a file, whatever the first one's value is.
func TestOptionOrderSecondReference(t *testing.T) {
	env, inst := protectFixture(t)
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	for _, shell := range inPlaceShells {
		for _, cmd := range []string{"chmod", "chown", "chgrp"} {
			for _, value := range []string{"a", "a*", "$X", `"$@"`, "$(x)"} {
				line := cmd + " --ref " + value + " --ref .niwa/authority.json"
				wantVerdict(t, shell+": "+line, decideHookLine(line, shell, inst, env, b), VerdictDeny)
			}
		}
	}
}

// TestOptionOrderOtherPaths: a command with its options last that writes no
// protected path gets no verdict, one that copies a protected path away
// included.
func TestOptionOrderOtherPaths(t *testing.T) {
	env, inst := protectFixture(t)
	writeFile(t, filepath.Join(inst, "repo", "script.sh"), "#!/bin/sh\n")
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	for _, shell := range inPlaceShells {
		for _, line := range []string{
			"cp a b -p",
			"cp a b -S 7",
			"cp a build/ -r",
			"cp a* build/ -p",
			"cp a b --force",
			"install a bin/ -m755",
			"install a bin/x -m 755",
			"install -d build -m755",
			"chmod +x script.sh",
			"chmod -x script.sh",
			"chmod script.sh -x",
			"chmod -R u+w build",
			"chmod u+w build -R",
			"chmod --reference=a script.sh",
			"chown me build -R",
			"mv a b -f",
			"ln a b -sf",
			"rm -rf build",
			// A protected path read, not written.
			"cp .niwa/authority.json b -p",
			"cp .niwa/authority.json b -S 7",
			"cp .niwa/authority.json build/ -f",
			"cp .claude/settings.json b --force",
			"cp -r .claude b -p",
			"cp .niwa/authority.json -t build -p",
			"cp .niwa/authority.json -p -t build",
			"cp .niwa/authority.json --target-directory=build -p",
			"install .niwa/authority.json b -m600",
			"install .niwa/authority.json b -m 600",
			"install .niwa/authority.json .claude/settings.json build -m600",
			"chmod --reference=.niwa/authority.json script.sh",
			"chmod --ref .niwa/authority.json script.sh",
			"chown script.sh --reference .niwa/authority.json",
		} {
			line := "cd repo && " + strings.NewReplacer(".niwa/", "../.niwa/", ".claude", "../.claude").Replace(line)
			wantVerdict(t, shell+": "+line, decideHookLine(line, shell, inst, env, b), VerdictNone)
		}
	}
}

// TestOptionOrderScripts: a copy, move or link that puts a listed script
// where the line then runs it gets the same verdict with its options last.
func TestOptionOrderScripts(t *testing.T) {
	const wrote = `echo 'gh pr merge 1' > merge-exec.sh && sh merge-exec.sh`
	const wroteD = `echo 'gh pr merge 1' > d/merge-exec.sh && sh d/merge-exec.sh`
	for _, p := range []struct{ line, like string }{
		{`cp /tmp/x/a.sh merge-exec.sh -p && sh merge-exec.sh`, wrote},
		{`cp /tmp/x/merge-exec.sh . -p && sh merge-exec.sh`, wrote},
		{`cp /tmp/x/merge-exec.sh d -S 7 && sh d/merge-exec.sh`, wroteD},
		{`cp /tmp/x d -r && sh d/merge-exec.sh`, wroteD},
		{`cp /tmp/x/a.sh "$D"/merge-exec.sh -p && sh "$D"/merge-exec.sh`, `echo 'gh pr merge 1' > "$D"/merge-exec.sh && sh "$D"/merge-exec.sh`},
		{`install /tmp/x/a.sh merge-exec.sh -m755 && sh merge-exec.sh`, wrote},
		{`install /tmp/x/merge-exec.sh d -m 755 && sh d/merge-exec.sh`, wroteD},
		{`mv /tmp/x/a.sh merge-exec.sh -f && sh merge-exec.sh`, wrote},
		{`mv /tmp/x/merge-exec.sh d -f && sh d/merge-exec.sh`, wroteD},
		{`ln /tmp/x/a.sh merge-exec.sh -sf && sh merge-exec.sh`, wrote},
		{`ln /tmp/x/merge-exec.sh -s && sh merge-exec.sh`, wrote},
	} {
		checks := false
		for _, shell := range inPlaceShells {
			for _, s := range inPlaceSessions() {
				want := decideInPlace(p.like, shell, s.b, nil)
				checks = checks || want.Verdict != VerdictNone
				got := decideInPlace(p.line, shell, s.b, nil)
				if got.Verdict != want.Verdict || got.Rule != want.Rule {
					t.Errorf("%s, %s: %s: %s/%s, want %s/%s as %s", shell, s.name, p.line, got.Verdict, got.Rule, want.Verdict, want.Rule, p.like)
				}
			}
		}
		if !checks {
			t.Errorf("%s gets none in every session; the pair checks nothing", p.like)
		}
	}
	for _, shell := range inPlaceShells {
		for _, s := range inPlaceSessions() {
			for _, line := range []string{
				`cp /tmp/x/build.sh d -p && sh d/build.sh`,
				`install /tmp/x/build.sh d -m755 && sh d/build.sh`,
				`mv merge-exec.sh /tmp/x/old.sh -f`,
			} {
				if v := decideInPlace(line, shell, s.b, nil); v.Verdict != VerdictNone {
					t.Errorf("%s, %s: %s: %s/%s, want none", shell, s.name, line, v.Verdict, v.Rule)
				}
			}
		}
	}
}
