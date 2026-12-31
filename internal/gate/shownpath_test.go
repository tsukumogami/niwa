package gate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/shellops"
)

func TestShownPath(t *testing.T) {
	env := PathEnv{Home: "/home/u"}
	long := "/srv/" + strings.Repeat("d/", 60) + "settings.json"
	for _, c := range []struct{ path, want string }{
		{".claude/settings.json", `".claude/settings.json"`},
		{"/home/u/.niwa/x", `"~/.niwa/x"`},
		{"/home/u", `"~"`},
		{"/home/user2/x", `"/home/user2/x"`},
		{".niwa/" + shellops.UnknownPart, `".niwa/$..."`},
		{shellops.NonLiteral + shellops.UnknownPart + "/x", `"$.../x"`},
		{"a\nb\x1b[1m\u202e\"c", `"a?b?[1m??c"`},
		{long, `"` + long[:shownHead] + "..." + long[len(long)-shownTail:] + `"`},
		{"", `""`},
	} {
		if got := ShownPath(c.path, env); got != c.want {
			t.Errorf("ShownPath(%q) = %s, want %s", c.path, got, c.want)
		}
	}
	// A cut never falls inside a character.
	for n := range 4 {
		got := ShownPath(strings.Repeat("a", n)+strings.Repeat("\u4e16", 60), env)
		if !utf8.ValidString(got) || len(got) > maxShown {
			t.Errorf("a long path of wide characters is shown as %q, %d bytes", got, len(got))
		}
	}
	// With no home directory, or / for one, no path is under it.
	for _, home := range []string{"", "/"} {
		if got := ShownPath("/etc/x", PathEnv{Home: home}); got != `"/etc/x"` {
			t.Errorf("with home %q: %s", home, got)
		}
	}
}

// Every gate-write reason fits its limit with the longest path in it, so the
// cap never cuts what to do instead.
func TestGateWriteReasonsFitWithTheLongestPath(t *testing.T) {
	stop := ""
	for _, s := range []string{stopOutside, stopUnnamed, stopLink, stopInto, stopGlob, StopTilde, "the mode -rwxXst (write chmod a-rwxXst)"} {
		if len(s) > len(stop) {
			stop = s
		}
	}
	texts := []string{
		reasonSettingsRead, reasonServersRead, reasonServersWrite, reasonServersInterpreter,
		reasonGateWrite, reasonSettingsWrite, reasonSecretsWrite, reasonSettingsInterpreter, reasonSecretsInterpreter, reasonLinkUnread, reasonParallelUnplaced, reasonWakeWrite, reasonSessionEnvWrite, reasonSessionRecordWrite, reasonParallelConfig,
		reasonParallelName, reasonLineDir, reasonLineBounds, reasonUnknownName, reasonGateWriteEncloses,
		reasonGateWriteInterpreter, reasonGateWriteInterpreterRole, reasonGateWriteInterpreterRemoval, reasonGateWriteTilde, reasonGateWriteSpace,
		reasonLinkMany, reasonSettingsUnread, reasonGateWriteFullPath, reasonGateWriteLiftable, reasonGlobOver, reasonGlobOverLiftable, reasonParallelLiftable,
		niwaLift.stopBefore + stop + niwaLift.stopAfter, parallelLift.stopBefore + stop + parallelLift.stopAfter,
		findWordReason(shellops.Operation{FindWord: 99, FindChar: '('}),
		findWordReason(shellops.Operation{FindWord: 99}),
	}
	for _, n := range anyDepthNames {
		texts = append(texts, holdsReason(&shellops.Operation{Holds: n}),
			holdsReason(&shellops.Operation{Holds: n, HoldsRepo: true}), holdsReason(&shellops.Operation{Holds: n, HoldsRepo: true, Removes: true}))
	}
	path := ShownPath(strings.Repeat("p", 500), PathEnv{})
	if len(path) != maxShown {
		t.Fatalf("the longest path is %d bytes, want %d", len(path), maxShown)
	}
	for _, why := range texts {
		if strings.Count(why, pathMark) != 1 {
			t.Errorf("%q doesn't hold one path", why)
		}
		if got := withPath(why, path); len(got) > MaxReason {
			t.Errorf("%d bytes, over %d: %s", len(got), MaxReason, got)
		}
	}
	for _, why := range []string{reasonNamesUnread, reasonLineTime, reasonLineFailed, reasonLoopNames, reasonLoopWork, reasonBraceWords} {
		if len(why) > MaxReason || strings.Contains(why, pathMark) {
			t.Errorf("a reason with no path: %s", why)
		}
	}
}

// A refusal shows the path as the line writes it, a pattern's refused match,
// and what a directory holds.
func TestGateWriteReasonShowsThePath(t *testing.T) {
	env, inst := protectFixture(t)
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	writeFile(t, filepath.Join(inst, "work", "sw.a", "x"), "")
	writeFile(t, filepath.Join(inst, "work", "sw.b", ".git", "x"), "")
	for _, c := range []struct{ cmd, want string }{
		{`echo x > .claude/settings.json`, `".claude/settings.json" is a file or folder`},
		{`for f in settings.json; do rm -f .claude/$f; done`, `".claude/settings.json" is a file or folder`},
		{`echo x > "$HOME"/.niwa/gate.log`, `"~/.niwa/gate.log" is a file or folder`},
		{`cp x .niwa/$N`, `".niwa/$..." may be a file`},
		{`cp x .niwa/$(cat n)`, `".niwa/$..." may be a file`},
		{`rm -r work/sw.b`, `"work/sw.b" is a repository, `},
		{`rm -r work/sw.*`, `"work/sw.b" is a repository, `},
	} {
		v := decideHookLine(c.cmd, "/bin/bash", inst, env, b)
		wantVerdict(t, c.cmd, v, VerdictDeny, c.want)
	}
}

// A refused write in a repository's .claude or .niwa folder names the file and
// what to do instead, with the options before the file or after it.
func TestGateWriteReasonInARepository(t *testing.T) {
	env, inst := protectFixture(t)
	repo := filepath.Join(inst, "public", "app")
	writeFile(t, filepath.Join(repo, ".git", "HEAD"), "ref: refs/heads/main\n")
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	const claude, niwa = "ask a person to do it from a terminal", "use the Write or Edit tool"
	for _, c := range []struct{ cmd, file, instead string }{
		{"chmod -x F", ".claude/hooks/pre.sh", claude},
		{"chmod F -x", ".claude/hooks/pre.sh", claude},
		{"cp a F -p", ".claude/hooks/pre.sh", claude},
		{"cp a F -p", ".claude/settings.json", claude},
		{"install a F -m755", ".claude/hooks/pre.sh", claude},
		{"chmod -x F", ".niwa/hooks/pre.sh", "the mode -x (write chmod a-x) stops the lift"},
		{"touch -d now F", ".niwa/hooks/pre.sh", niwa},
	} {
		for dir, before := range map[string]string{inst: "public/app/", repo: ""} {
			cmd := strings.ReplaceAll(c.cmd, "F", before+c.file)
			wantVerdict(t, cmd, decideHookLine(cmd, "/bin/bash", dir, env, b), VerdictDeny, `"`+before+c.file+`"`, c.instead)
		}
	}
}

// What a variable or a command's output holds is never in a refusal, even
// where the gate's own process has the variable or could read the file.
func TestGateWriteReasonHoldsNoValue(t *testing.T) {
	env, inst := protectFixture(t)
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	const value = "zzvalue"
	t.Setenv("ZZNAME", value)
	if err := os.WriteFile(filepath.Join(inst, "names"), []byte(value+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, shell := range sedWriteShells {
		for _, part := range []string{`$ZZNAME`, `${ZZNAME}`, `"$ZZNAME"`, `${ZZNAME%x}`, `$(cat names)`, "`cat names`", `"$(cat names)"`, `$(<names)`} {
			for _, line := range []string{
				`cp x .niwa/` + part,
				`rm -f .niwa/a` + part + `b`,
				`echo x > .claude/` + part,
				`cd ` + part + ` && rm -f .claude/settings.json`,
				`cd ` + part + `; cd .niwa; rm -f instance.json`,
				`X=` + part + `; cp x .niwa/$X`,
				`for f in ` + part + `; do rm -f .niwa/$f; done`,
				`find . ` + part,
				`rm -rf .niwa/` + part + `/*`,
			} {
				v := decideHookLine(line, shell, inst, env, b)
				if v.Verdict == VerdictNone {
					// Refused for the directory it may be in.
					_, v = decideLineDirs(t, line, shell, inst, env, b)
				}
				if v.Verdict != VerdictDeny {
					t.Errorf("%s: %s: verdict %q, want deny", shell, line, v.Verdict)
				}
				if strings.Contains(v.Reason, value) || strings.Contains(v.Reason, "ZZNAME") || strings.Contains(v.Reason, "names") && !strings.Contains(v.Reason, "names a ") {
					t.Errorf("%s: %s: the reason holds the part known at run time: %s", shell, line, v.Reason)
				}
			}
		}
	}
}

// The reason the log keeps is the same text with no path in it.
func TestLogReasonHoldsNoPath(t *testing.T) {
	env, inst := protectFixture(t)
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	for _, cmd := range []string{
		`rm -rf .niwa/zzsecret`,
		`rm -f .claude/settings.json .niwa/zzsecret`,
		`cp x .niwa/zzsecret$N`,
		`python3 -c "open('.niwa/zzsecret', 'w')"`,
		`echo x > ~/.niwa/wake/zzsecret`,
		`cd .niwa && find zzsecret/.. $X`,
	} {
		v := decideHookLine(cmd, "/bin/bash", inst, env, b)
		if v.Verdict != VerdictDeny || v.Rule != RuleGateWrite {
			t.Errorf("%s: %q by %q, want a gate-write deny", cmd, v.Verdict, v.Rule)
			continue
		}
		if strings.Contains(v.LogReason, "zzsecret") || strings.Contains(v.LogReason, `"`) || !strings.Contains(v.LogReason, noPath) {
			t.Errorf("%s: the log's reason is %q", cmd, v.LogReason)
		}
	}
	// A reason with no path is the same in both, a failed binding's too.
	v := Decide(Input{Operations: []shellops.Operation{{Kind: shellops.PRMerge}}}, Floor(), binder(notDispatched(false)), "default")
	if v.Reason == "" || v.LogReason != v.Reason {
		t.Errorf("reason %q, the log's %q", v.Reason, v.LogReason)
	}
	failed := func() (Binding, error) { return Binding{}, os.ErrPermission }
	v = Decide(Input{Operations: []shellops.Operation{{Kind: shellops.PRMerge}}}, Floor(), failed, "default")
	if v.Failure != FailureBind || v.LogReason != v.Reason {
		t.Errorf("failure %q, reason %q, the log's %q", v.Failure, v.Reason, v.LogReason)
	}
}

// The path shown is the one that is refused: not a name the classifier made
// up, nor the folder a loop puts a file in, nor another file of the line.
func TestGateWriteReasonShowsTheRefusedPath(t *testing.T) {
	env, inst := protectFixture(t)
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	writeFile(t, filepath.Join(inst, "both", ".git", "x"), "")
	writeFile(t, filepath.Join(inst, "out", "x"), "")
	for _, c := range []struct{ cmd, want string }{
		{`find . | parallel cp x out/{/}`, `from its input in "out", and`},
		{`find src | parallel cp {} .niwa/{/}`, `".niwa/$..."`},
		{`parallel --results .niwa echo ::: a`, `".niwa"`},
		{`for d in a .niwa; do rm -f $d/b.txt; done`, `".niwa/b.txt"`},
		{`for d in b*; do rm -rf "$d/.git"; done`, `both/.git"`},
		{`rm -f .claude/*.json`, `".claude/settings.json" is a file`},
	} {
		v := decideHookLine(c.cmd, "/bin/bash", inst, env, b)
		wantVerdict(t, c.cmd, v, VerdictDeny, c.want)
	}
	// An unknown folder is shown with the name in it.
	v := decideHookLine(`cd .niwa/$N && rm -f x`, "/bin/bash", inst, env, b)
	wantVerdict(t, "an unknown folder", v, VerdictDeny, `.niwa/$.../x" may be a file`)
}

// An unknown part is never cut in two, and one stays in sight.
func TestShownPathKeepsAnUnknownPart(t *testing.T) {
	for before := range 120 {
		for _, after := range []int{0, 10, 45, 48, 60, 100} {
			p := strings.Repeat("a", before) + shellops.UnknownPart + strings.Repeat("b", after)
			got := ShownPath(p, PathEnv{})
			rest := strings.Replace(got, unknownShown, "", 1)
			if len(got) > maxShown || rest == got || strings.Contains(rest, "$") || strings.Contains(strings.Replace(rest, "...", "", 1), ".") {
				t.Fatalf("%d before and %d after: %s, %d bytes", before, after, got, len(got))
			}
		}
	}
}

// Of several files, the refusal shows the one no entry names, and what a
// program or an option is called stays out of the log.
func TestRoleWriteReasonShowsTheFileOutside(t *testing.T) {
	env, inst := roleWritesFixture(t)
	b := holding("upkeep", []string{hooksRel + "/ok.sh"})
	cmd := "touch " + hooksRel + "/ok.sh " + hooksRel + "/no.sh"
	wantVerdict(t, cmd, decideWrite(t, cmd, inst, env, b), VerdictDeny, `/no.sh" is under`)
	for _, c := range []struct{ cmd, name string }{
		{"zzsecretprog > " + hooksRel + "/ok.sh", "zzsecretprog"},
		{"tee --zzsecret " + hooksRel + "/ok.sh", "a long option stops"},
	} {
		v := decideWrite(t, c.cmd, inst, env, b)
		wantVerdict(t, c.cmd, v, VerdictDeny, c.name, "no lift for")
		if strings.Contains(v.LogReason, "zzsecret") || !strings.Contains(v.LogReason, "stops the lift") {
			t.Errorf("%s: the log's reason is %q", c.cmd, v.LogReason)
		}
	}
}

// The refusal names the option that stopped a role's lift without its value,
// joined to the option or not, and the log names neither.
func TestRoleWriteReasonNamesTheOptionOnly(t *testing.T) {
	env, inst := roleWritesFixture(t)
	b := holding("upkeep", []string{hooksRel + "/**"})
	for _, c := range []struct{ cmd, want string }{
		{"tee -pQZ7 H/ok.sh", "the option -p stops"},
		{"touch -dQZ7 H/ok.sh", "the option -d stops"},
		{"touch -d QZ7 H/ok.sh", "the option -d stops"},
		{"cp -SQZ7 a H/ok.sh", "the option -S stops"},
		{"cp -pQZ7 a H/ok.sh", "an option in -p… stops"},
		{"cp -pfSQZ7 a H/ok.sh", "an option in -p… stops"},
		{"cp -rt H/ a", "an option in -r… stops"},
		{"rm -fQZ7 H/ok.sh", "an option in -f… stops"},
		{"install -mQZ7 a H/ok.sh", "a value joined to -m stops"},
		{"install -vmQZ7 a H/ok.sh", "a value joined to -m stops"},
		{"install -vgQZ7 a H/ok.sh", "an option in -v… stops"},
		{"cp --suffix=QZ7 a H/ok.sh", "the option --suffix stops"},
		{"cp --suf=QZ7 a H/ok.sh", "the option --suffix stops"},
		{"install --mode=QZ7 a H/ok.sh", "the option --mode stops"},
		{"cp --suffixQZ7 a H/ok.sh", "a long option niwa doesn't know stops"},
		{"cp --suffix:QZ7 a H/ok.sh", "a long option niwa doesn't know stops"},
		{"cp --token=QZ7 a H/ok.sh", "a long option niwa doesn't know stops"},
		{"rm --QZ7 H/ok.sh", "a long option stops"},
		{"chmod -x H/ok.sh", "the mode -x (write chmod a-x) stops"},
		{"chmod -R -rw H/ok.sh", "the mode -rw (write chmod a-rw) stops"},
		{"chmod -xQZ7 H/ok.sh", "the option -x stops"},
		{"chmod --verbose=QZ7 600 H/ok.sh", "a long option stops"},
	} {
		inHooks([]string{c.cmd}, func(cmd string) {
			v := decideWrite(t, cmd, inst, env, b)
			wantVerdict(t, cmd, v, VerdictDeny, c.want)
			if strings.Contains(v.Reason+v.LogReason, "QZ7") {
				t.Errorf("%s: the reason %q or the log's %q holds the value", cmd, v.Reason, v.LogReason)
			}
			if len(v.Reason) > MaxReason {
				t.Errorf("%s: the reason is %d bytes, over %d", cmd, len(v.Reason), MaxReason)
			}
			if name, _, _ := strings.Cut(c.want, " stops"); strings.HasPrefix(name, "the option") && strings.Contains(v.LogReason, name) {
				t.Errorf("%s: the log names the option: %q", cmd, v.LogReason)
			}
		})
	}
}

// A repository with a .claude folder of its own is refused by its full path
// too, so its refusal names no form that is refused again and none that takes
// the repository apart. A copy into it is told the form that is allowed.
func TestRepositoryRemovalReason(t *testing.T) {
	env, inst := protectFixture(t)
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	clone := filepath.Join(inst, "tmp", "clone")
	writeFile(t, filepath.Join(clone, ".git", "HEAD"), "")
	writeFile(t, filepath.Join(clone, ".claude", "rules", "x.md"), "")
	for _, cmd := range []string{"rm -r " + clone, "rm -rf " + clone + "/", "rm -rf tmp/clone", "cd tmp/clone && rm -rf ."} {
		v := decideHookLine(cmd, "/bin/bash", inst, env, b)
		wantVerdict(t, cmd, v, VerdictDeny, "is a repository and holds .claude, ", "no role lifts that; leave the folder as it is and name it in your report")
		for _, not := range []string{"name the ", "full", "inside"} {
			if strings.Contains(v.LogReason, not) {
				t.Errorf("%s: reason %q says %q", cmd, v.Reason, not)
			}
		}
	}
	// Other forms of a removal, and a repository that holds only .git, are
	// told to leave the folder first of all.
	writeFile(t, filepath.Join(inst, "repo", ".git", "HEAD"), "")
	for _, cmd := range []string{
		"git status && rm -rf repo", "cp a b && rm -rf repo", "rm -rf repo && git clone x repo", `bash -c 'rm -rf repo'`,
		`f() { rm -rf "$1"; }; f repo`, `for d in re*; do rm -rf "$d"; done`, "find repo -delete", "find repo -exec rm -rf {} +",
		"xargs rm -rf repo", "parallel rm -rf ::: repo", "mv repo old", `cd repo && rm -rf "$PWD"`,
	} {
		v := decideHookLine(cmd, "/bin/bash", inst, env, b)
		wantVerdict(t, cmd, v, VerdictDeny, " is a repository, which the gate protects, and no role lifts that; leave the folder as it is and name it in your report")
	}
	v := decideHookLine("cp x tmp/clone", "/bin/bash", inst, env, b)
	wantVerdict(t, "a copy into it", v, VerdictDeny, "leave the folder as it is and name it in your report; only to put a file in it, write that file's full path")
	wantVerdict(t, "the form it names", decideHookLine("cp x tmp/clone/x", "/bin/bash", inst, env, b), VerdictNone)
}

// The edit tools are named only for a file a role's entry could let them
// write.
func TestInterpreterReasonNamesAFormThatMayWork(t *testing.T) {
	env, inst := roleWritesFixture(t)
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	for file, role := range map[string]bool{hooksRel + "/a.sh": true, ".claude/settings.json": false} {
		cmd := `python3 -c "open('` + file + `', 'w')"`
		v := decideWrite(t, cmd, inst, env, b)
		wantVerdict(t, cmd, v, VerdictDeny, "interpreter code")
		if got := strings.Contains(v.Reason, "edit tools"); got != role {
			t.Errorf("%s: names the edit tools: %v, want %v: %s", cmd, got, role, v.Reason)
		}
	}
}

// Where the gate didn't finish looking, or can't place the path, the refusal
// says so and doesn't say it found a protected file.
func TestReasonOfAnUnfinishedLook(t *testing.T) {
	env, inst := protectFixture(t)
	b := bound(authority.Autonomous, authority.PermissionModeNone)
	v := decideHookLine(`cd "$D" && echo x > .parallel/config`, "/bin/bash", inst, env, b)
	wantVerdict(t, "an unknown folder", v, VerdictDeny, "may be GNU parallel's configuration", "can't tell its folder")
	for _, op := range []shellops.Operation{
		{Kind: shellops.GateWrite, Shown: `"a*"`, GlobOver: true},
		{Kind: shellops.GateWrite, Shown: `"a*"`, GlobOver: true, Via: shellops.ViaInterpreterCode},
		{Kind: shellops.GateWrite, Shown: `"a*"`, GlobOver: true, Via: shellops.ViaInterpreterRemoval},
		{Kind: shellops.GateWrite, Shown: `"a*"`, GlobOver: true, FindWord: 2},
	} {
		v := Decide(Input{Operations: []shellops.Operation{op}, Instance: inst}, Floor(), binder(b), "default")
		wantVerdict(t, "a glob past the bounds", v, VerdictDeny, "more than the gate can check", "may reach a protected file")
	}
}
