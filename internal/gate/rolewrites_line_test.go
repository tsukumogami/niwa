package gate

import (
	"os"
	"path/filepath"
	"regexp"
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

// A line that is more than one simple command, with only literal cd and
// mkdir -p before it, lifts no write, and the reason names the fix.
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
	// The refusal of a glob that can match an option names the fix.
	inHooks([]string{"cp *.sh a.txt H/"}, func(cmd string) {
		wantVerdict(t, cmd, decideWrite(t, cmd, inst, env, b), VerdictDeny, "-- before a glob")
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
		"cp -t.niwa H/pre.sh",
		"cp -ft .niwa authority.json H/",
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
		// A copy into a directory under a name no role writes.
		"cp s1/.mcp.json H/",
		"cp s1/.mc* H/",
	}, func(cmd string) {
		wantVerdict(t, cmd, decideWrite(t, cmd, inst, env, b), VerdictDeny, "Write or Edit tool", wantOneWrite)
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
			"cp -- \"${a[@]}\" H/",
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
		// Text before the variable, or before a glob's wildcard.
		"cp \"scratch/$X\" H/a.sh",
		"rm H/*.sh",
		"chmod +x H/*.sh",
		"cp scratch/*.sh H/",
	}, func(cmd string) {
		v := decideWrite(t, cmd, inst, env, b)
		wantVerdict(t, cmd, v, VerdictNone)
		if v.Rule != "role:upkeep" {
			t.Errorf("%s: rule %q, want role:upkeep", cmd, v.Rule)
		}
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

// One simple command is lifted, alone or after literal cd and mkdir -p, in
// the checkout and in its recorded worktree.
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
		"tee H/*.sh <<< x",
		"rm H/*.sh",
		"rm -f H/a\\ b.sh 'H/c d.sh'",
		"rm -rf H/n",
		"rm -f -R -- H/n",
		"rmdir H/n",
		"chmod +x H/pre.sh",
		"chmod 0755 H/pre.sh",
		"chmod u=rwx,go-w H/pre.sh",
		"chmod -R u+w H/*.sh",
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
		"cp *.sh H/",
		"cp * H/",
		"cp -- *.sh a.txt H/",
		"cp scratch/*.sh a.txt H/",
		"cp a*.sh b.sh H/",
		"cp a.sh b.sh H/",
		"cp -p a.sh 'b c.sh' H/",
		"mv H/pre.sh H/b.sh H/n/",
		// After cd and mkdir -p.
		"mkdir -p H/n && cp a.sh H/n/a.sh",
		"mkdir -p H/n 'scratch/o p' && cp -- \"$SRC\" H/n/a.sh",
		"cd . && mkdir -p \"H/n\" && echo x > H/n/a.sh",
	}, lifted)
	// The gate records no write for these, so they pass with no role; where
	// it does, the role lifts them.
	inHooks([]string{
		"touch H/a.sh H/b.sh",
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
		"cd '" + inst + "' && cd public/dot-niwa && mkdir -p .niwa/hooks/n && cp a.sh .niwa/hooks/n/a.sh",
	} {
		lifted(cmd)
	}
}
