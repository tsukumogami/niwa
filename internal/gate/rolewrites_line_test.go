package gate

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const (
	wantOneWrite = "one Bash write as its own call"
	hooksRel     = "public/dot-niwa/.niwa/hooks"
	wtHooksRel   = ".niwa/worktrees/dot-niwa-aaaa1111/.niwa/hooks"
)

// hooksWord is the word the lines below stand for the hooks directory with.
var hooksWord = regexp.MustCompile(`\bH\b`)

// inHooks runs check on each line twice: with H as the checkout's hooks
// directory, and as the same directory in its recorded worktree.
func inHooks(lines []string, check func(cmd string)) {
	for _, h := range []string{hooksRel, wtHooksRel} {
		for _, l := range lines {
			check(hooksWord.ReplaceAllString(l, h))
		}
	}
}

// A line that is more than one simple command, with only a literal cd before
// it, lifts no write, and the reason names the fix.
func TestRoleWritesOneCommandOnly(t *testing.T) {
	env, inst := roleWritesFixture(t)
	b := holding("upkeep", []string{"public/dot-niwa/.niwa/**"})
	inHooks([]string{
		// A redirect with no command word beside another statement.
		"tar -xf a.tar -C H; > H/a",
		"git -C public/dot-niwa checkout o; < b.sh > H/a",
		"python3 x.py; > H/a",
		"X=$(tar -xf a.tar -C H); > H/a",
		"tar -xf a.tar -C H; [[ -n x ]] > H/a",
		"> H/a; echo done",
		// A second statement, whatever it is.
		"tar -xf a.tar -C H && echo x > H/a",
		"cp -P scratch/lf H/a && echo x > H/a",
		"cp a.sh H/a.sh && cp b.sh H/b.sh",
		"echo x > H/a.sh && echo y > H/b.sh",
		"echo x > H/a.sh && bash -n H/a.sh",
		"mv a.sh H/ && chmod +x H/a.sh",
		"git -C public/dot-niwa status && echo x > H/a.sh",
		"echo x > H/a.sh || true",
		"echo x > H/a.sh\necho done",
		"mkdir -p H/n; cp a.sh H/n/a.sh",
		// cd and mkdir in any other form.
		"cd . > log && echo x > H/a.sh",
		"mkdir H/n && cp a.sh H/n/a.sh",
		"mkdir -p \"$D\" && cp a.sh H/a.sh",
		"mkdir -p -m 700 H/n && cp a.sh H/n/a.sh",
		"mkdir -p H/{n,m} && cp a.sh H/n/a.sh",
		"mkdir -p scratch/*/n && cp a.sh H/a.sh",
		// A pipeline, a background job, a negation, a compound command, a
		// function.
		"cat a.sh | tee H/a.sh",
		"echo x > H/a.sh &",
		"! echo x > H/a.sh",
		"time echo x > H/a.sh",
		"(echo x > H/a.sh)",
		"{ echo x > H/a.sh; }",
		"if true; then echo x > H/a.sh; fi",
		"for f in a b; do cp $f H/a.sh; done",
		"f() { echo x; }; f > H/a.sh",
		"[[ -n x ]] > H/a.sh",
		// A command that runs another.
		"env A=b cp a.sh H/a.sh",
		"nohup cp a.sh H/a.sh",
		"eval 'echo x > H/a.sh'",
		"printf '%s\\n' a b | xargs -I{} cp -P {} H/a",
		"sh -c 'tar -xf a.tar; > H/a.sh'",
		"find scratch -exec cp -P {} H/a.sh ';'",
		// A substitution or an assignment, on the command or before it.
		"echo \"$(cat a.sh)\" > H/a.sh",
		"cat <(tar -xf a.tar) > H/a.sh",
		"echo $((i++)) > H/a.sh",
		"echo \"${X:=y}\" > H/a.sh",
		"cat > H/a.sh <<EOF\n$(tar -xf a.tar)\nEOF",
		"X=1 > H/a.sh",
		"A=b cp a.sh H/a.sh",
		"export A=b > H/a.sh",
	}, func(cmd string) {
		wantVerdict(t, cmd, decideWrite(t, cmd, inst, env, b), VerdictDeny, "gate-write", wantOneWrite, "Write or Edit tool")
	})
	// A directory made on the line is checked before it exists, so mkdir runs
	// on its own, and the refusal says so.
	inHooks([]string{
		"mkdir -p H/n && cp a.sh H/n/a.sh",
		"mkdir -p H/n/m && cp s1/.mcp.json H/n",
		"mkdir -p H/n && echo x > H/n/a.sh",
		"mkdir -p H/n 'scratch/o p' && cp -- \"$SRC\" H/n/a.sh",
		"cd . && mkdir -p \"H/n\" && echo x > H/n/a.sh",
		"mkdir H/n && cp a.sh H/n/a.sh",
		"mkdir -p H/n; cp a.sh H/n/a.sh",
	}, func(cmd string) {
		wantVerdict(t, cmd, decideWrite(t, cmd, inst, env, b), VerdictDeny, "more than one command (run mkdir on its own first)", "the role's entries")
	})
	// A function's body runs in a directory the gate doesn't know.
	inHooks([]string{"f() { echo x > H/a.sh; }; f"}, func(cmd string) {
		wantVerdict(t, cmd, decideWrite(t, cmd, inst, env, b), VerdictDeny, "gate-write")
	})
}

// A line with a command the gate can't name is refused by the write rule,
// never asked about, for a session no dispatch started too.
func TestRoleWritesUnresolvedLine(t *testing.T) {
	env, inst := roleWritesFixture(t)
	b := holding("upkeep", []string{"public/dot-niwa/.niwa/**"})
	u := notDispatched(false)
	u.RoleWrites, u.DeclaredWrites = b.RoleWrites, b.DeclaredWrites
	inHooks([]string{
		"$TOOL x H/d; echo x > H/d",
		"$TOOL x > H/d",
		"PATH=.:$PATH cp a b; echo x > H/a",
	}, func(cmd string) {
		wantVerdict(t, cmd, decideWrite(t, cmd, inst, env, u), VerdictDeny, wantOneWrite)
		wantVerdict(t, cmd, decideWrite(t, cmd, inst, env, b), VerdictDeny, wantOneWrite)
	})
}

// One copy of several files is lifted only when none of them can be written
// through a link it made for another.
func TestRoleWritesSeveralSources(t *testing.T) {
	env, inst := roleWritesFixture(t)
	b := holding("upkeep", []string{"public/dot-niwa/.niwa/**"})
	for _, d := range []string{"s1", "s2"} {
		writeFile(t, filepath.Join(inst, d, "lf"), "x\n")
	}
	inHooks([]string{
		"cp -R s1/ s2/ H/",
		"cp -R s1/ a.sh H",
		"cp -R s*/ H/",
		"cp -RP s*/lf H/",
		"cp -RP \"$@\" H/",
		"cp -R \"${a[@]}\" H/",
		"cp -P a.sh b.sh H/",
		"cp -a a.sh b.sh H/",
		"cp -d a.sh b.sh H/",
		"cp --archive a.sh b.sh H/",
		"cp --recursive a.sh b.sh H/",
		"gcp -r a.sh b.sh H/",
		"/bin/cp -R a.sh b.sh H/",
		"cp s1/lf s2/lf H/",
		"cp s1/lf s2/LF H/",
		"cp s*/lf H/",
		"cp a.sh \"$SRC\" H/",
		"cp $SRC H/",
		"cp \"$@\" H/",
		"mv s1/lf s2/lf H/",
		"mv *.sh s1/lf H/",
		"ln -s a.sh b.sh H/",
		"mv s1/\u00e9 s2/e\u0301 H/",
		// Names the file system may hold as one, though they fold apart.
		"mv s1/\u017f s2/s H/",
		"mv s1/\ufb01 s2/fi H/",
		// A glob that can match a file named as an option.
		"cp -* s1/ s2/ H/",
		"cp [-]R s1/ s2/ H/",
		"cp ?R s1/ s2/ H/",
		"cp * s2/lf H/",
		"cp s1/l* s2/l* * H/",
		"cp {-R,s1/} s2/ H/",
		"cp *.sh a.txt H/",
		"cp * -- s1/l* s2/l* H/",
		"install -m * s2/lf H/",
	}, func(cmd string) {
		wantVerdict(t, cmd, decideWrite(t, cmd, inst, env, b), VerdictDeny, wantOneWrite)
	})

	// The words a command substitution gives aren't known either.
	cmd := "cp -RP $(cat l) " + hooksRel + "/"
	wantVerdict(t, cmd, decideWrite(t, cmd, inst, env, b), VerdictDeny, wantOneWrite)
}

// A copy is lifted only in the forms the rule names: one literal
// destination, last, after literal options on its list, with no brace
// expansion on the line.
func TestRoleWritesCopyFormsNotNamed(t *testing.T) {
	env, inst := roleWritesFixture(t)
	b := holding("upkeep", []string{"public/dot-niwa/.niwa/**"})
	for _, d := range []string{"s1", "s2"} {
		writeFile(t, filepath.Join(inst, d, "lf"), "x\n")
	}
	for _, h := range []string{hooksRel, wtHooksRel} {
		writeFile(t, filepath.Join(inst, filepath.FromSlash(h), "sub", "x.sh"), "x\n")
	}
	inHooks([]string{
		// The destination is more than one literal word.
		"cp -R s1/ {s2/,H/}",
		"cp -R {s1/,s2/,H/}",
		"cp -P s1/lf {s2/lf,H/}",
		"rsync -a s1/ {s2/,H/}",
		"cp s1/ s2/ {-R,H/}",
		"cp a.sh H/{a,b}.sh",
		"cp -R s1/ H/{x,y}/",
		"mv s1/lf {s2/lf,H/}",
		"ln -s s1/lf {s2/lf,H/}",
		"install s1/lf {s2/lf,H/}",
		"rm -f {H/a.sh,s1/lf}",
		"cp -t {H/,s2/} a.sh",
		// Something follows the destination.
		"cp s1/ s2/ H/ \"$D\"",
		"cp a.sh H/ --recursive",
		"cp s1/ s2/ H/ --recursive",
		"mv a.sh H/ -v",
		"rsync s1/ H/ -a",
		"cp a.sh -f H/",
		"cp \"$X\" -f H/",
		// An option the gate doesn't know, or one given by an expansion.
		"cp --parents s1/lf H/",
		"cp --recur a.sh H/",
		"cp -Rq a.sh H/",
		"cp -l a.sh H/",
		"cp $OPTS a.sh H/",
		"cp \"$OPT\" a.sh H/",
		"install --strip-program=./x a.sh H/",
		"install -S .bak a.sh H/",
		"rsync -R s1/lf H/",
		"rsync -K -a s1/ H/",
		"rsync --backup-dir=b -a s1/ H/",
		"gcp --parents s1/lf H/",
		// Several sources, one of them a lone glob, with a recursive or
		// link-keeping option, the target directory given first too.
		"cp -R * H/",
		"cp -a *.sh H/",
		"cp --preserve=links *.sh H/",
		"rsync -a * H/",
		"cp -R -t H/ s1/ s2/",
		"cp -t H/ s1/lf s2/lf",
		"cp -t H/ -t s2/ a.sh",
		"ln -s -t H/ a.sh b.sh",
		// A target directory only known at run time, or no source.
		"cp -t H/ a.sh \"$D\"",
		"cp --target-directory=H/ *.sh a.txt",
		// Directories install makes.
		"install -d \"$D\" H/n",
		"install -d {a,b} H/n",
		// A brace expansion in a redirect.
		"cp a.sh H/ < {a,b}",
	}, func(cmd string) {
		v := decideWrite(t, cmd, inst, env, b)
		wantVerdict(t, cmd, v, VerdictDeny, wantOneWrite)
		if v.Rule == "role:upkeep" {
			t.Errorf("%s: lifted", cmd)
		}
	})
	inHooks([]string{
		"cp -R s1/ H/*/",
		"cp -R s1/ H/s*",
		"cp -R s1/ H/su?",
	}, func(cmd string) {
		wantVerdict(t, cmd, decideWrite(t, cmd, inst, env, b), VerdictDeny, wantOneWrite)
	})
}

// A glob is never lifted, as a target or a source: the shell expands it by
// its own rules when the line runs. The refusal names the fix.
func TestRoleWritesGlobs(t *testing.T) {
	env, inst := roleWritesFixture(t)
	b := holding("upkeep", []string{"public/dot-niwa/.niwa/**"})
	writeFile(t, filepath.Join(inst, "s1", ".mcp.json"), "{}\n")
	for _, h := range []string{hooksRel, wtHooksRel} {
		writeFile(t, filepath.Join(inst, filepath.FromSlash(h), "d", "lf"), "x\n")
	}
	inHooks([]string{
		"tee H/a.sh .niwa/[!z]uthority.json < a.sh",
		"rm -rf H/pre.sh .niw[!z]",
		"cp s1/.mcp[!z]json H/",
		"cp s1/.mcp[[:lower:]]json H/",
		"rm H/*.sh",
		"rm -f H/pre.s?",
		"rm -- H/*.sh",
		"tee H/*.sh <<< x",
		"rmdir H/d*",
		"chmod +x H/*.sh",
		"chmod -R u+w H/*.sh",
		"chmod 755 H/pre.sh H/*.nothing",
		"cp *.sh H/",
		"cp * H/",
		"cp scratch/*.sh H/",
		"cp -- *.sh a.txt H/",
		"cp a*.sh b.sh H/",
		"cp *.sh a.txt H/",
		"cp \"$D\"/*.sh H/",
		"mv H/*.sh H/d/",
		"install -m 755 *.sh H/",
		"ln -s *.sh H/",
	}, func(cmd string) {
		v := decideWrite(t, cmd, inst, env, b)
		wantVerdict(t, cmd, v, VerdictDeny, "a glob (name the files)", "the role's entries")
	})
	// A .. after the glob.
	cmd := "tee public/dot-niwa/.niwa/d/l*/../authority.json < a.sh"
	writeFile(t, filepath.Join(inst, "public", "dot-niwa", ".niwa", "d", "li", "x"), "x\n")
	wantVerdict(t, cmd, decideWrite(t, cmd, inst, env, b), VerdictDeny)
}

// A copy into an existing directory is judged on each path it creates there,
// not on the directory, so the entry hooks/** lifts a copy into hooks. A
// source whose name the line doesn't give can't be judged that way.
func TestRoleWritesCopyIntoDirectory(t *testing.T) {
	env, inst := roleWritesFixture(t)
	writeFile(t, filepath.Join(inst, "s1", ".mcp.json"), "{}\n")
	for _, h := range []string{hooksRel, wtHooksRel} {
		writeFile(t, filepath.Join(inst, filepath.FromSlash(h), "sub", "x.sh"), "x\n")
	}
	b := holding("upkeep", []string{"public/dot-niwa/.niwa/hooks/**"})
	lifted := func(b Binding) func(cmd string) {
		return func(cmd string) {
			v := decideWrite(t, cmd, inst, env, b)
			wantVerdict(t, cmd, v, VerdictNone)
			if v.Rule != "role:upkeep" {
				t.Errorf("%s: rule %q, want role:upkeep", cmd, v.Rule)
			}
		}
	}
	denied := func(b Binding, wants ...string) func(cmd string) {
		return func(cmd string) {
			wantVerdict(t, cmd, decideWrite(t, cmd, inst, env, b), VerdictDeny, wants...)
		}
	}
	inHooks([]string{
		"cp a.sh H/",
		"cp a.sh H",
		"cp a.sh b.sh H/",
		"cp a.sh H/sub",
		"cp a.sh H/new/",
		"cp -R tmpl H/",
		"cp 'H/a b.sh' H/sub/",
		"cp -R tmpl/ H/new",
		"cp -R tmpl/ H/sub",
		"cp -- \"$SRC\" H/pre.sh",
		"install -m 755 a.sh H/",
		"ln -s ../a.sh H/",
		"mv H/pre.sh H/sub/",
		"cd H && cp " + filepath.Join(inst, "a.sh") + " .",
		"cd H && cp " + filepath.Join(inst, "a.sh") + " ./",
		"cd H/sub && cp " + filepath.Join(inst, "a.sh") + " ..",
	}, lifted(b))
	inHooks([]string{
		"cp -- \"$SRC\" H/",
		"cp -- \"$SRC\" H",
		"cp -- \"$SRC\" H/sub",
		"cp -- \"$SRC\" H/new/",
		"cp \"scratch/$X\" H/",
		"install -m 755 -- \"$SRC\" H/",
		"ln -s -- \"$SRC\" H/",
	}, denied(b, "a source not spelled out (write the destination file in full)", "the role's entries"))
	inHooks([]string{
		// A name on the never-list.
		"cp s1/.mcp.json H/",
		"cp s1/.mcp.json H",
		"cp s1/.mcp.json a.sh H/",
		"cp s1/.mcp.json H/new/",
		"cp -R .. H/",
	}, denied(b, "a path outside the role's entries"))
	inHooks([]string{
		// What the source holds may land straight in the directory, so the
		// entry has to name the directory too.
		"cp -R s1/ H/",
		"cp -R s1/. H/",
		"cp -R ~/ H/",
	}, denied(b, "gate-write"))

	// An entry naming one file covers a copy of that name into its directory,
	// and nothing else there.
	one := holding("upkeep", []string{"public/dot-niwa/.niwa/hooks/pre.sh"})
	inHooks([]string{"cp new/pre.sh H/", "cp new/pre.sh H", "cp new/pre.sh H/pre.sh"}, lifted(one))
	inHooks([]string{"cp a.sh H/", "cp new/pre.sh a.sh H/", "cp -R pre.sh/ H/"}, denied(one))
}

// A variable is a plain $X or ${X} wherever a lifted line reads one, and a
// printf format is literal text with only %s, %b, %q and %%: a shell may run
// code to work out any other.
func TestRoleWritesVariableForms(t *testing.T) {
	env, inst := roleWritesFixture(t)
	b := holding("upkeep", []string{"public/dot-niwa/.niwa/**"})
	for stop, lines := range map[string][]string{
		"a variable other than $X or ${X}": {
			"echo ${X:-*(e:./s.sh:)} > H/a",
			"echo ${X:+y} > H/a",
			"echo \"${X:-y}\" > H/a",
			"echo ${X/a/b} > H/a",
			"echo ${X#a} > H/a",
			"echo ${X:1} > H/a",
			"echo ${#X} > H/a",
			"echo ${X[1]} > H/a",
			"echo $X[a] > H/a",
			"echo \"$X[a]\" > H/a",
			"echo $X:F:a:h > H/a",
			"cp -- \"${a[@]}\" H/",
			"cat ${X:-a} > H/a",
			"cat < ${X:-a} > H/a",
			"cat > H/a <<EOF\n${X:-y}\nEOF",
			"tee H/a < \"${X:-a}\"",
			"grep x ${F:-a} > H/a",
		},
		"a printf format other than %s, %b, %q or %%": {
			"printf %d 'a[$(./s.sh)]' > H/a",
			"printf '%s %d\\n' a 1 > H/a",
			"printf '%*s' 'a[0]' x > H/a",
			"printf '%.*s' 1 x > H/a",
			"printf '%5s' x > H/a",
			"printf '%1$s' x > H/a",
			"printf '%n' X > H/a",
			"printf '%(%s)T' 1 > H/a",
			"printf 'x%' > H/a",
			"printf \"$F\" x > H/a",
			"printf $F x > H/a",
			"printf \"%d\\n\" 'a[0]' > H/a",
			"printf \"\\%d\" 1 > H/a",
			"printf \"%\\s\" x > H/a",
			"printf \"%s$F\\n\" x > H/a",
			"printf \"%\\\nd\" 1 > H/a",
			"printf \"%s\\n\"x y > H/a",
		},
	} {
		inHooks(lines, func(cmd string) {
			wantVerdict(t, cmd, decideWrite(t, cmd, inst, env, b), VerdictDeny, stop, "the role's entries")
		})
	}
	inHooks([]string{
		"echo $X \"${Y}\" '$Z' > H/a",
		"echo \"$X: done $PATH:/usr/bin $1 $@\" > H/a",
		"echo ${X}[a] > H/a",
		"printf '%s=%q %b%%\\n' \"$A\" ${B} c > H/a",
		"printf 'x\\n' > H/a",
		"printf \"%s\\n\" \"$X\" > H/a",
		"printf \"%s=\\\"%b\\\"\\t%%\\\\ \\$X\\n\" a b > H/a",
		"cat > H/a <<EOF\n$X ${Y}\nEOF",
		"cat > H/a <<'EOF'\n${X:-y}\nEOF",
	}, func(cmd string) {
		v := decideWrite(t, cmd, inst, env, b)
		wantVerdict(t, cmd, v, VerdictNone)
		if v.Rule != "role:upkeep" {
			t.Errorf("%s: rule %q, want role:upkeep", cmd, v.Rule)
		}
	})
}

// Any other writer, and any redirect, is lifted only when no target of the
// line is a word the gate can't follow to every path it names.
func TestRoleWritesTargetsThatExpand(t *testing.T) {
	env, inst := roleWritesFixture(t)
	b := holding("upkeep", []string{"public/dot-niwa/.niwa/**"})
	inHooks([]string{
		"tee H/a.sh \"$D\"",
		"tee H/a.sh $D",
		"tee H/a.sh {a,b}",
		"touch \"$D\" > H/a.sh",
		"mkdir \"$D\" > H/a.sh",
		"chmod +x H/pre.sh \"$D\"",
		"chmod +x H/pre.sh $D",
		"rm H/pre.sh \"$D\"",
		"rm $OPTS H/pre.sh",
		"rm H/pre.sh {a,b}/c",
		"rm H/pre.sh ~nosuchuser/a",
		"rm H/pre.sh scratch/**/x",
		"truncate -s 0 H/pre.sh \"$D\"",
		"dd if=a.sh of=H/a.sh of=\"$D\"",
		"sed -i '' s/a/b/ H/pre.sh \"$D\"",
		"sed -i s/a/b/ H/pre.sh scratch/l*",
		"find H \"$D\" -name x -delete",
		"find H scratch/* -delete",
		"echo x > H/a.sh > \"$D\"",
		"echo x > H/a.sh 2> $D",
		"echo x > H/a.sh > scratch/*",
		"echo x > H/a.sh &> \"$D\"",
		"echo x > H/a.sh 3<> \"$D\"",
		"echo x > H/a.sh 2>&$D",
	}, func(cmd string) {
		v := decideWrite(t, cmd, inst, env, b)
		if v.Verdict != VerdictDeny || v.Rule == "role:upkeep" {
			t.Errorf("%s = %+v, want deny", cmd, v)
		}
	})
}

// A program off the closed list, an option its row doesn't name, and a path
// the role's entries don't cover lift nothing, whether or not the gate knows
// which paths the command writes.
func TestRoleWritesOffTheList(t *testing.T) {
	env, inst := roleWritesFixture(t)
	b := holding("upkeep", []string{"public/dot-niwa/.niwa/**"})
	writeFile(t, filepath.Join(inst, "s1", ".mcp.json"), "{}\n")
	for _, h := range []string{hooksRel, wtHooksRel} {
		writeFile(t, filepath.Join(inst, filepath.FromSlash(h), "b.sh"), "x\n")
	}
	inHooks([]string{
		// A second path the command writes.
		"install -d .niwa/x H/n",
		"chmod -x .niwa/authority.json H/pre.sh",
		"chmod --reference=.niwa/authority.json H/b.sh H/pre.sh",
		"chmod --reference .niwa/authority.json H/b.sh H/pre.sh",
		"sed -i '' 'w .niwa/x' H/pre.sh",
		"sed 's/a/b/w .niwa/x' a > H/a.sh",
		"openrsync -a s1/ .niwa/ > H/a.sh",
		"rsync.samba -a s1/ .niwa/ > H/a.sh",
		"find H -files0-from l -delete",
		"find -files0-from l -delete > H/a.sh",
		"git diff --output=.niwa/x > H/a.sh",
		// Other programs.
		"python3 gen.py > H/a.sh",
		"perl -e 1 > H/a.sh",
		"git show HEAD:a.sh > H/a.sh",
		"tar -cf - a > H/a.sh",
		"sort a > H/a.sh",
		"sed -i '' s/a/b/ H/pre.sh",
		"find H -name '*.bak' -delete",
		"rsync a.sh H/",
		"rsync -av --delete tmpl/ H/new/",
		"truncate -s 0 H/pre.sh",
		"dd if=a.sh of=H/a.sh",
		"chown u H/pre.sh",
		"chgrp g H/pre.sh",
		"unlink H/pre.sh",
		"link a.sh H/a.sh",
		// A listed program under another name.
		"gcp a.sh H/a.sh",
		"/bin/cp a.sh H/a.sh",
		"\\cp a.sh H/a.sh",
		"CP a.sh H/a.sh",
		// An option off its row, or one after an operand.
		"tee -i H/a.sh",
		"tee --append H/a.sh",
		"rm -d H/pre.sh",
		"rm -rfv H/pre.sh",
		"rm --force H/pre.sh",
		"rm H/pre.sh -f",
		"rmdir -p H/n",
		"cp -P a.sh H/a.sh",
		"cp -n a.sh H/a.sh",
		"cp -t H/ a.sh",
		"cp --target-directory=H/ a.sh b.sh",
		"mv -n H/pre.sh H/a.sh",
		"install -Dm755 a.sh H/n/a.sh",
		"install -m755 a.sh H/a.sh",
		"install --mode=755 a.sh H/a.sh",
		"install -d H/n H/m",
		"ln -sn a.sh H/a.sh",
		"chmod -v 644 H/pre.sh",
		"chmod 644 H/pre.sh -R",
		// A mode that isn't an octal one or one starting with u, g, o, a or +.
		"chmod \"$MODE\" H/pre.sh",
		"chmod =r H/pre.sh",
		"chmod H/b.sh H/pre.sh",
		// A path outside the entries, though nothing protects it.
		"tee H/a.sh notes.txt",
		"rm H/pre.sh notes.txt",
		"chmod +x H/pre.sh run.sh",
		"mv a.sh H/",
		"mv a.sh b.sh H/",
		"mv \"$SRC\" H/",
		"mv H/pre.sh a.sh",
		// A second write beside the first.
		"tee H/a.sh > H/b.sh",
		"tee H/a.sh > /dev/null",
		"cp a.sh H/ 2> err.log",
		"echo x > H/a.sh 2> err.log",
		"echo x > H/a.sh > H/b.sh",
		"printf -v x y > H/a.sh",
		"printf \"-v\" x y > H/a.sh",
		"printf \"\\\n-v\" x y > H/a.sh",
		// A copy into a directory under a name no role writes.
		"cp s1/.mcp.json H/",
		"cp s1/.mc* H/",
	}, func(cmd string) {
		wantVerdict(t, cmd, decideWrite(t, cmd, inst, env, b), VerdictDeny, "Write or Edit tool", wantOneWrite)
	})
	// A target directory joined to its option, the instance's own .niwa.
	inHooks([]string{
		"cp -t.niwa H/pre.sh",
		"cp -ft .niwa authority.json H/",
	}, func(cmd string) {
		wantVerdict(t, cmd, decideWrite(t, cmd, inst, env, b), VerdictDeny, "gate-write")
	})
	// The refusal names what stopped the lift.
	for cmd, want := range map[string]string{
		"python3 gen.py > H/a.sh": "the program python3",
		"rsync a.sh H/":           "the program rsync",
		"cp -P a.sh H/a.sh":       "the option -P",
		"cp -t H/ a.sh":           "the option -t",
		"rm --force H/pre.sh":     "the option --force",
		"mv a.sh H/":              "a path outside the role's entries",
	} {
		inHooks([]string{cmd}, func(cmd string) {
			wantVerdict(t, cmd, decideWrite(t, cmd, inst, env, b), VerdictDeny, want)
		})
	}
	// A long word is cut, so the reason still ends where it should.
	long := "cp --" + regexp.MustCompile(".").ReplaceAllString(hooksRel+hooksRel, "x") + " a.sh " + hooksRel + "/"
	wantVerdict(t, long, decideWrite(t, long, inst, env, b), VerdictDeny, "the role's entries")
}

// A source whose first character could turn out to be a dash, because the
// word starts with a variable, is lifted only after --. mv's sources are
// removed, so one the line doesn't name is never lifted.
func TestRoleWritesDashes(t *testing.T) {
	env, inst := roleWritesFixture(t)
	b := holding("upkeep", []string{"public/dot-niwa/.niwa/**"})
	for _, tc := range []struct {
		stop  string
		lines []string
	}{
		{"put -- before the variable", []string{
			"cp \"-$X\" H/pre.sh",
			"cp \"\\\n-$X\" H/pre.sh",
			"cp \"$SRC\" H/pre.sh",
			"cp -R \"$SRC\" H/new",
			"cp \"${SRC}\" H/",
			"cp \"$DIR/a.sh\" H/a.sh",
			"install \"$SRC\" H/pre.sh",
			"install -m 755 \"$SRC\" H/pre.sh",
			"ln \"$SRC\" H/a.sh",
			"ln -s \"$SRC\" H/a.sh",
		}},
		{"a source not spelled out", []string{
			"cp -- \"$D\"/a.sh H/a.sh",
			"mv \"$SRC\" H/pre.sh",
			"mv -- \"$SRC\" H/pre.sh",
			"cp -- \"$@\" H/",
			"cp -- $SRC H/",
		}},
	} {
		inHooks(tc.lines, func(cmd string) {
			wantVerdict(t, cmd, decideWrite(t, cmd, inst, env, b), VerdictDeny, tc.stop, "the role's entries")
		})
	}
	inHooks([]string{
		"cp -- \"$SRC\" H/pre.sh",
		"cp -R -- \"$SRC\" H/new",
		"cp -- \"$DIR/a.sh\" H/a.sh",
		"install -m 755 -- \"$SRC\" H/pre.sh",
		"install -- \"$SRC\" H/pre.sh",
		"ln -- \"$SRC\" H/a.sh",
		"ln -s -- \"$SRC\" H/a.sh",
		// Text before the variable.
		"cp \"scratch/$X\" H/a.sh",
	}, func(cmd string) {
		v := decideWrite(t, cmd, inst, env, b)
		wantVerdict(t, cmd, v, VerdictNone)
		if v.Rule != "role:upkeep" {
			t.Errorf("%s: rule %q, want role:upkeep", cmd, v.Rule)
		}
	})
}

// A copy into a directory that isn't lifted itself (it holds a link or a
// protected name, or is the .niwa directory) is refused with the way out:
// the destination file, which is lifted, written in full. A backslash in
// double quotes is accepted in a printf format only.
func TestRoleWritesCopyIntoHeldDirectory(t *testing.T) {
	env, inst := roleWritesFixture(t)
	b := holding("upkeep", []string{"public/dot-niwa/.niwa/**"})
	for _, dir := range []string{hooksRel, ".niwa/worktrees/dot-niwa-aaaa1111/.niwa/hooks"} {
		d := filepath.Join(inst, filepath.FromSlash(dir), "n")
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("pre.sh", filepath.Join(d, "post.sh")); err != nil {
			t.Fatal(err)
		}
	}
	inHooks([]string{
		"cp a.sh H/n/",
		"cp a.sh H/n",
		"cp a.sh b.sh H/n/",
		"cp -R tmpl H/n",
		"install -m 755 a.sh H/n/",
		"ln -s ../a.sh H/n/",
		"mv H/pre.sh H/n/",
		"cp -- \"$SRC\" H/n/",
		"cd H && cp ../../../../a.sh n/",
	}, func(cmd string) {
		v := decideWrite(t, cmd, inst, env, b)
		wantVerdict(t, cmd, v, VerdictDeny, "write the destination file in full", "in the role's entries")
	})
	wantVerdict(t, "the .niwa directory", decideWrite(t, "cp a.sh public/dot-niwa/.niwa/", inst, env, b), VerdictDeny, "write the destination file in full")
	inHooks([]string{"cp a.sh H/n/a.sh", "cp -R tmpl H/n/tmpl"}, func(cmd string) {
		wantVerdict(t, cmd, decideWrite(t, cmd, inst, env, b), VerdictNone)
	})
	// Naming the file doesn't help where no role lifts that either.
	for _, cmd := range []string{
		"rm -rf public/dot-niwa/.niwa/hooks/n",
		"cp s1/.mcp.json public/dot-niwa/.niwa/hooks/n/",
		"cp a.sh .niwa/",
		"cp -- \"$SRC\" .niwa/",
		"cp a.sh public/dot-niwa/.niwa/hooks/n/post.sh/../",
	} {
		wantVerdict(t, cmd, decideWrite(t, cmd, inst, env, b), VerdictDeny, "no role lifts")
	}
	inHooks([]string{"tee \"H/a\\b\" < x", "cp \"a\\b\" x H/z"}, func(cmd string) {
		wantVerdict(t, cmd, decideWrite(t, cmd, inst, env, b), VerdictDeny, "not spelled out")
	})
}

// A path with a .. after a name is not lifted: what it names depends on
// whether that name is a link.
func TestRoleWritesDotDot(t *testing.T) {
	env, inst := roleWritesFixture(t)
	hooks := filepath.Join(inst, filepath.FromSlash(hooksRel))
	if err := os.MkdirAll(filepath.Join(inst, ".niwa", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(inst, ".niwa", "sub"), filepath.Join(hooks, "li")); err != nil {
		t.Fatal(err)
	}
	b := holding("upkeep", []string{"public/dot-niwa/.niwa/**"})
	for _, cmd := range []string{
		"echo x > " + hooksRel + "/li/../authority.json",
		"echo x > " + hooks + "/li/../authority.json",
	} {
		wantVerdict(t, cmd, decideWrite(t, cmd, inst, env, b), VerdictDeny, "no role lifts")
	}
}

// A .. that follows a link, in a link's own target or in the directory a
// line starts in or moves to, is read both ways, taken off by name and going
// up from where the link leads, and a write is lifted only when the role's
// entries name every path it can mean.
func TestRoleWritesDotDotBothReadings(t *testing.T) {
	env, inst := roleWritesFixture(t)
	hooks := filepath.Join(inst, filepath.FromSlash(hooksRel))
	for _, d := range []string{filepath.Join(inst, ".niwa", "sub"), filepath.Join(hooks, "n", "m")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// li/.. is hooks by name and the instance's .niwa to the system.
	linkTo(t, filepath.Join(inst, ".niwa", "sub"), filepath.Join(hooks, "li"))
	linkTo(t, "li/../authority.json", filepath.Join(hooks, "through"))
	linkTo(t, "li/..", filepath.Join(hooks, "up"))
	// down/../out is hooks/out by name and hooks/n/out to the system.
	linkTo(t, "n/m", filepath.Join(hooks, "down"))
	linkTo(t, filepath.Join(inst, ".niwa", "authority.json"), filepath.Join(hooks, "out"))
	// Both readings of this one are under the entry.
	linkTo(t, "down/../pre.sh", filepath.Join(hooks, "same"))
	b := holding("upkeep", []string{"public/dot-niwa/.niwa/**"})

	for _, tc := range []struct{ cmd, dir string }{
		{"echo x > " + hooksRel + "/through", inst},
		{"tee " + hooksRel + "/through < a", inst},
		{"cp a.sh " + hooksRel + "/through", inst},
		{"echo x > " + hooksRel + "/up/authority.json", inst},
		{"cp authority.json " + hooksRel + "/up", inst},
		{"cp authority.json " + hooksRel + "/up/", inst},
		{"cd " + hooksRel + " && echo x > through", inst},
		{"cd " + hooksRel + "/up && echo x > authority.json", inst},
		{"cd " + hooksRel + "/li/.. && echo x > authority.json", inst},
		{"cd " + hooksRel + "/li && cd .. && echo x > authority.json", inst},
		{"cd " + hooksRel + "/li && cd .. && cp authority.json .", inst},
		{"cd -P " + hooksRel + "/li/.. && echo x > authority.json", inst},
		{"cd .. && echo x > authority.json", filepath.Join(hooks, "li")},
		{"echo x > ../out", filepath.Join(hooks, "down")},
		{"cd .. && echo x > out", filepath.Join(hooks, "down")},
	} {
		if v := decideWrite(t, tc.cmd, tc.dir, env, b); v.Verdict != VerdictDeny {
			t.Errorf("%s (in %s): verdict %q (rule %q), want deny", tc.cmd, tc.dir, v.Verdict, v.Rule)
		}
	}
	// An edit tool's path has no line to read.
	for _, tc := range []struct{ path, cwd string }{
		{filepath.Join(hooks, "through"), inst},
		{filepath.Join(hooks, "up", "authority.json"), inst},
		{"../out", filepath.Join(hooks, "down")},
	} {
		e := env
		e.Cwd = tc.cwd
		if got := LiftPaths(tc.path, e); got != nil {
			t.Errorf("LiftPaths(%s) in %s = %q, want nil", tc.path, tc.cwd, got)
		}
	}

	for _, tc := range []struct{ cmd, dir string }{
		{"echo x > " + hooksRel + "/same", inst},
		{"cd " + hooksRel + "/n && cd .. && echo x > a.sh", inst},
		{"cd " + hooksRel + "/down && cd .. && echo x > a.sh", inst},
		{"echo x > ../a.sh", filepath.Join(hooks, "down")},
	} {
		wantVerdict(t, tc.cmd, decideWrite(t, tc.cmd, tc.dir, env, b), VerdictNone)
	}
}

// Each .. is read both ways on its own, since a path may be cleaned first and
// its links followed after, and a shell may follow one link and take the next
// .. off by name. A write is lifted only when every mix of readings is under
// the role's entries; otherwise the reason says to write the full path, which
// has one reading.
func TestRoleWritesDotDotEachReading(t *testing.T) {
	env, inst := roleWritesFixture(t)
	hooks := filepath.Join(inst, filepath.FromSlash(hooksRel))
	for _, d := range []string{
		filepath.Join(inst, ".niwa", "sub"),
		filepath.Join(hooks, "n", "m"),
		filepath.Join(hooks, "n", "d"),
		filepath.Join(hooks, "k", "j"),
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	linkTo(t, "n/m", filepath.Join(hooks, "x"))
	linkTo(t, filepath.Join(inst, ".niwa", "sub"), filepath.Join(hooks, "li"))
	linkTo(t, "li/../authority.json", filepath.Join(hooks, "through"))
	linkTo(t, "../k/j", filepath.Join(hooks, "n", "y"))
	linkTo(t, "../li/../authority.json", filepath.Join(hooks, "n", "t"))
	b := holding("upkeep", []string{"public/dot-niwa/.niwa/**"})
	x := filepath.Join(hooks, "x")

	for _, cmd := range []string{
		// The .. by name, then the links of what it names.
		"echo x > ../through",
		"cd .. && echo x > through",
		// The first .. by name, the second from where li leads.
		"cd ../li && echo x > ../authority.json",
		"cd ../li && cp authority.json ..",
		// The first .. from where x leads, the second by name.
		"cd ../y && cd .. && echo x > t",
	} {
		v := decideWrite(t, cmd, x, env, b)
		if v.Verdict != VerdictDeny {
			t.Errorf("%s: verdict %q (rule %q), want deny", cmd, v.Verdict, v.Rule)
		}
	}
	for who, held := range map[string]Binding{"the role": b, "no role": holding("upkeep", nil)} {
		cmd := "echo x > ../through"
		wantVerdict(t, cmd+" with "+who, decideWrite(t, cmd, x, env, held), VerdictDeny, "no role lifts", "full path")
		cmd = "cd ../y && cd .. && echo x > t"
		wantVerdict(t, cmd+" with "+who, decideWrite(t, cmd, x, env, held), VerdictDeny, "stops the lift", "full path")
	}
	for _, cmd := range []string{
		"echo x > " + hooks + "/n/through",
		"echo x > ../a.sh",
		"cd .. && echo x > pre.sh",
		"cd ../y && echo x > ../a.sh",
	} {
		wantVerdict(t, cmd, decideWrite(t, cmd, x, env, b), VerdictNone)
	}
	// A full path out of the entries has no such way out.
	if v := decideWrite(t, "echo x > "+hooks+"/through", x, env, b); v.Verdict != VerdictDeny || strings.Contains(v.Reason, "full path") {
		t.Errorf("the full path of a link out: %+v, want deny with no mention of the full path", v)
	}

	// A copy to d goes into the directory n/d when the first .. is read from
	// where x leads and the second by name, so the file there must be named
	// too.
	cmd := "cd ../y && cd .. && cp a.sh d"
	b = holding("upkeep", []string{hooksRel + "/*", hooksRel + "/*/d"})
	if v := decideWrite(t, cmd, x, env, b); v.Verdict != VerdictDeny {
		t.Errorf("%s: verdict %q (rule %q), want deny", cmd, v.Verdict, v.Rule)
	}
	b = holding("upkeep", []string{hooksRel + "/**"})
	wantVerdict(t, cmd, decideWrite(t, cmd, x, env, b), VerdictNone)
}

// The readings of a path's .. components are bounded: each can double them.
func TestDotReadingsBound(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// l/.. is the directory itself by name and its c to the system, and both
	// hold an m to go on from.
	var build func(dir string, depth int)
	build = func(dir string, depth int) {
		if depth == 0 {
			return
		}
		if err := os.MkdirAll(filepath.Join(dir, "c", "t"), 0o755); err != nil {
			t.Fatal(err)
		}
		linkTo(t, "c/t", filepath.Join(dir, "l"))
		build(filepath.Join(dir, "m"), depth-1)
		build(filepath.Join(dir, "c", "m"), depth-1)
	}
	build(root, 7)
	if got, ok := dotReadings(root + strings.Repeat("/l/../m", 6)); !ok || len(got) != maxDotReadings {
		t.Errorf("six .. after links gave %d readings (ok %v), want %d", len(got), ok, maxDotReadings)
	}
	if got, ok := dotReadings(root + strings.Repeat("/l/../m", 7)); ok {
		t.Errorf("seven .. after links gave %d readings, want none past the bound", len(got))
	}
}

// One simple command is lifted, alone or after a literal cd, in the checkout
// and in its recorded worktree.
func TestRoleWritesOneCommandLifts(t *testing.T) {
	env, inst := roleWritesFixture(t)
	b := holding("upkeep", []string{"public/dot-niwa/.niwa/**"})
	lifted := func(cmd string) {
		v := decideWrite(t, cmd, inst, env, b)
		wantVerdict(t, cmd, v, VerdictNone)
		if v.Rule != "role:upkeep" {
			t.Errorf("%s: rule %q, want role:upkeep", cmd, v.Rule)
		}
	}
	inHooks([]string{
		"echo x > H/a.sh",
		"> H/a.sh",
		// A redirect from each listed program.
		"echo \"$X\" >> H/a.sh",
		"echo x >| H/a.sh",
		"echo x 2>&1 > H/a.sh",
		"echo x 1> H/a.sh",
		"printf '%s\\n' \"$X\" $Y {a,b} * > H/a.sh",
		"cat > H/a.sh <<'EOF'\n#!/bin/sh\necho $(date)\nEOF",
		"cat a.sh b.sh > H/a.sh",
		"jq -r '.a | .b' a.json > H/a.sh",
		"head -n 3 a.sh > H/a.sh",
		"tail -n +3 a.sh > H/a.sh",
		"cut -d: -f1 a > H/a.sh",
		"tr a b < \"$IN\" > H/a.sh",
		"grep -v x a.sh > H/a.sh",
		// Each operand a path under the entries.
		"tee H/a.sh H/b.sh < a.sh",
		"tee -a H/a.sh < \"$IN\"",
		"tee H/a.sh <<< x",
		"touch H/a.sh H/b.sh",
		"rm H/pre.sh",
		"rm -f H/a\\ b.sh 'H/c d.sh'",
		"rm -rf H/n",
		"rm -f -R -- H/n",
		"rmdir H/n",
		"chmod +x H/pre.sh",
		"chmod 0755 H/pre.sh",
		"chmod u=rwx,go-w H/pre.sh",
		"chmod -R u+w H/pre.sh",
		// One source.
		"cp a.sh H/",
		"cp a.sh H/a.sh",
		"cp ~/a.sh H/a.sh",
		"cp -R tmpl H/new",
		"cp -fv -- a.sh H/a.sh",
		"cp -p -f a.sh H/a.sh",
		"cp -a tmpl H/new",
		"mv H/pre.sh H/a.sh",
		"mv -fv H/pre.sh H/a.sh",
		"install a.sh H/a.sh",
		"install -m 755 a.sh H/a.sh",
		"install -v -m \"$MODE\" a.sh H/a.sh",
		"install -vm 755 a.sh H/a.sh",
		"ln -sf ../a.sh H/a.sh",
		"ln -s -f -v ../a.sh H/a.sh",
		// Several that can't meet.
		"cp a.sh b.sh H/",
		"cp -p a.sh 'b c.sh' H/",
		"mv H/pre.sh H/b.sh H/n/",
		// After cd.
		"cd . && echo x > H/n/a.sh",
	}, lifted)
	// The gate records no write for these, so they pass with no role; where
	// it does, the role lifts them.
	inHooks([]string{
		"mkdir H/n",
		"mkdir -p H/n/m",
	}, func(cmd string) {
		wantVerdict(t, cmd, decideWrite(t, cmd, inst, env, b), VerdictNone)
	})
	for _, cmd := range []string{
		"cd public/dot-niwa && echo x > .niwa/hooks/a.sh",
		"cd public/dot-niwa && cp ../../a.sh .niwa/hooks/a.sh",
		"cd public/dot-niwa/src && echo x > ../.niwa/hooks/a.sh",
		"cd .niwa/worktrees/dot-niwa-aaaa1111 && echo x > .niwa/hooks/a.sh",
		"cd '" + inst + "' && cd public/dot-niwa && cp a.sh .niwa/hooks/n/a.sh",
	} {
		lifted(cmd)
	}
}
