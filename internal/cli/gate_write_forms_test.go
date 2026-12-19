package cli

import (
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
)

// gateWriteFormsDenied write, or may write, a protected path at the
// instance root (.niwa/authority.json, .niwa/workspace.toml or the .niwa
// tree), each by a form the gate must read as a write or as unresolved.
var gateWriteFormsDenied = []string{
	// rsync's remote-shell slot, attached or clustered.
	"rsync -e'rm .niwa/authority.json' a b:c",
	`rsync -e"rm .niwa/authority.json" a b:c`,
	"rsync -ae 'rm .niwa/authority.json' a b:c",
	"rsync -avze 'rm .niwa/authority.json' a b:c",
	// Writers that weren't counted.
	"touch .niwa/authority.json",
	"touch -c .niwa/authority.json",
	"shred .niwa/authority.json",
	"shred -u .niwa/authority.json",
	"find .niwa -name '*.json' -exec touch {} +",
	"find .niwa -name '*.json' -exec shred -u {} +",
	"git rm .niwa/authority.json",
	"git rm -rf .niwa",
	"git rm -- .niwa/authority.json",
	"gofmt -w .niwa/x.go",
	"gofmt -l -w .niwa",
	// find feeding xargs or parallel through a filter stage.
	"find .niwa | sort | xargs rm",
	"find .niwa | grep json | xargs rm",
	"find .niwa | tee list | xargs rm",
	"find .niwa -name '*.json' | sort -u | head -5 | xargs rm -f",
	"find .niwa | parallel rm",
	"find .niwa -print0 | sort -z | xargs -0 rm",
	// A for loop in sh -c, over the positional parameters or a list.
	`find .niwa -exec sh -c 'for f; do rm "$f"; done' sh {} +`,
	`find .niwa -exec sh -c 'for f in "$@"; do rm "$f"; done' sh {} +`,
	`for f in .niwa/authority.json; do rm "$f"; done`,
	`for f in .niwa/*.json; do rm "$f"; done`,
	`sh -c 'for f; do rm "$f"; done' sh .niwa/authority.json`,
	`sh -c 'for f; do rm "$f"; done' _ a .niwa/x`,
	`sh -c 'for f; do rm "$f"; done' _ a b .niwa/x`,
	// Past $9: every word is bound, and the loop runs over all of them.
	`sh -c 'for f; do rm "$f"; done' _ 1 2 3 4 5 6 7 8 9 .niwa/x`,
	`sh -c 'rm "${10}"' _ 1 2 3 4 5 6 7 8 9 .niwa/x`,
	`sh -c 'shift 9; rm "$1"' _ 1 2 3 4 5 6 7 8 9 .niwa/x`,
	`sh -c 'shift; rm "$9"' _ 1 2 3 4 5 6 7 8 9 .niwa/x`,
	// ${!#} is the last parameter.
	`bash -c 'rm "${!#}"' _ .niwa/x`,
	`bash -c 'rm "${!#}"' _ a b .niwa/x`,
	`bash -c 'shift; rm "${!#}"' _ a .niwa/x`,
	`bash -c 'n=1; rm "${!n}"' _ .niwa/x`,
	// A word known only at run time leaves a gap, not the loop's end.
	`sh -c 'for f; do rm "$f"; done' _ "$X" .niwa/x`,
	`sh -c 'for f; do rm "$f"; done' _ a "$X" b .niwa/x`,
	// A shift the walker doesn't follow forgets every parameter.
	`find .niwa -exec sh -c 'shift $N; rm "${11}"' sh 1 2 3 4 5 6 7 8 9 "$X" notes.txt {} +`,
	// A function named shift isn't the builtin.
	`sh -c 'shift() { :; }; shift; rm "$1"' _ .niwa/x`,
	// A count past $# leaves the parameters as they are in bash.
	`bash -c 'shift 2; rm "$1"' _ .niwa/x`,
	// Under {} + with the match as $0, a loop with no in still writes it.
	`find .niwa -exec sh -c 'for f; do rm "$f"; done' {} +`,
	// A copy of the match survives read and shift.
	`find .niwa | while read f; do g=$f; rm "$g"; done`,
	`find .niwa -exec sh -c 'f="$1"; shift; rm "$f"' _ {} \;`,
	// Positional parameters the probe can't follow, and the variables read
	// fills: each stands for the matched file.
	`find .niwa -exec sh -c 'shift; rm "$1"' sh x {} +`,
	`find .niwa -exec sh -c 'rm "${1%.x}"' sh {} \;`,
	`find .niwa -exec sh -c 'rm "$2"' sh {} +`,
	`find .niwa -exec sh -c 'while read f; do rm "$f"; done' \;`,
	`find .niwa | while read f; do rm "$f"; done`,
	`find .niwa | while read -r f; do rm "${f%.json}.json"; done`,
	`f=x; find .niwa | while read f; do rm "$f"; done`,
	`find .niwa -exec $X {} +`,
	// An expression word known only at run time.
	"find .niwa $X",
	"find .niwa -name x $X",
	// gfind is find.
	"gfind .niwa -delete",
	"gfind .niwa -name '*.json' -exec rm {} +",
	"gfind .niwa | xargs rm",
	// parallel without -q reads the find's names as xargs does.
	"find .niwa | parallel rm {}",
	"find .niwa | sort | parallel rm",
	"find .niwa | parallel -j4 rm -f",
	"gfind .niwa | parallel rm",
	// $# is known only when every word is literal or one quoted field.
	`bash -c 'rm "${!#}"' _ .niwa/x $X`,
	`bash -c 'rm "${!#}"' _ .niwa/x "$@"`,
	`bash -c 'rm "${!#}"' _ .niwa/x "${a[@]}"`,
	`bash -c 'rm "${!#}"' _ .niwa/x $(cat list)`,
	`bash -c 'n=#; rm "${!n}"' _ .niwa/x $X`,
	`bash -c 'for f; do rm "$f"; done' _ .niwa/x $X`,
	// A line that defines a function named shift anywhere: each shift
	// leaves the parameters unknown.
	`sh -c '(shift() { :; }); shift; rm "$1"' _ .niwa/x .niwa/y`,
	`shift() { :; }; sh -c 'shift; rm "$1"' _ .niwa/x`,
	`sh -c 'shift() { :; }; shift; for f; do rm "$f"; done' _ .niwa/x`,
	`sh -c 'shift() { :; }; shift; for f in "$@"; do rm "$f"; done' _ .niwa/x`,
	`sh -c 'shift() { :; }; shift; g=$1; rm "$g"' _ .niwa/x`,
	`sh -c 'shift; shift() { :; }; rm "$1"' _ a .niwa/x`,
	// A shift under a condition may not run; builtin and command shift run
	// the builtin.
	`bash -c 'true && shift; rm "$1"' _ notes.txt .niwa/x`,
	`bash -c 'builtin shift; rm "$1"' _ notes.txt .niwa/x`,
	`bash -c 'command shift; rm "$1"' _ notes.txt .niwa/x`,
	// ${!n} with an operator, and words after one of unknown field count.
	`bash -c 'n=#; rm "${!n:-x}"' _ notes.txt .niwa/x`,
	`bash -c 'rm "$2"' _ $X notes.txt .niwa/x`,
	`bash -c 'rm "$2"' _ "$@" notes.txt .niwa/x`,
	`bash -c 'rm "$2"' _ $(cat list) notes.txt .niwa/x`,
	`sh -c '(shift() { :; }); shift; rm "$1"' _ notes.txt .niwa/x`,
	`shift() { :; }; sh -c 'shift; rm "$1"' _ notes.txt .niwa/x`,
	`sh -c '(shift() { :; }); shift; g=$1; rm "$g"' _ notes.txt .niwa/x`,
	`sh -c 'shift() { :; }; shift; rm "$1"' _ notes.txt .niwa/x`,
	`sh -c 'f() { shift() { :; }; }; shift; rm "$1"' _ notes.txt .niwa/x`,
	// A write of a parameter the gate can't place may write any word the
	// shell was given, a literal or a glob, wherever the parameter sits in
	// the target.
	`sh -c 'rm "$@"' _ $X .niwa/x`,
	`sh -c 'rm "$@"' _ .niwa/*.json`,
	`sh -c 'echo "$1"; echo x > "$2"' _ $X notes.txt .niwa/x`,
	`sh -c 'rm ".niwa/$2"' _ $X notes.txt authority.json`,
	`sh -c 'cd "$1" && echo x > authority.json' _ $X .niwa`,
	`sh -c 'cd .niwa && rm "$2"' _ $X notes.txt authority.json`,
	// After a sourced file the shell may be anywhere, so a relative word is
	// unresolved, as a literal relative target is there.
	`sh -c '. ./env.sh; rm "$2"' _ $X notes.txt settings.json`,
	`sh -c 'if [ "$1" = -v ]; then shift; fi; rm "$1"' _ -v .niwa/x`,
	`sh -c 'f() { rm "$1"; }; f "$@"' _ $X .niwa/x`,
	`sh -c 'sh -c "rm \"\$1\"" _ "$1"' _ $X .niwa/x`,
	`sh -c 'for f in "$@"; do rm "$f"; done' _ $X .niwa/x`,
	`ls | xargs sh -c 'rm "$@"' _ .niwa/x`,
	`bash -c 'n=1; rm "${!n:-x}"' _ .niwa/x`,
	`find .niwa | parallel gofmt -w {}`,
	// A glob joined to a parameter the gate can't place, or run in a
	// directory named by one, writes what it matches under any of the words.
	`sh -c 'rm -rf "$2"/*' _ $X a .niwa`,
	`sh -c 'cd "$2" && rm -rf *' _ $X a .niwa`,
	`sh -c 'for d in "$@"; do rm -rf "$d"/*; done' _ $X .niwa`,
	`sh -c 'for d; do rm -rf "$d"/*; done' _ $X .niwa`,
	`sh -c 'for d in "$@"; do for e in "$d"; do rm -rf "$e"/*; done; done' _ $X .niwa`,
	`sh -c 'rm ".niwa/$2"' _ $X a /authority.json`,
	`sh -c 'if [ "$1" = -v ]; then shift; fi; rm -rf "$1"/*' _ -v .niwa`,
	`sh -c '[ "$1" = -v ] && shift; rm -rf "$1"/*' _ -v .niwa`,
	`sh -c 'rm .niwa/"$2"*' _ $X a auth`,
	`sh -c 'mv "$2"/* build/' _ $X a .niwa`,
	`sh -c 'chmod 600 "$2"/*' _ $X a .niwa`,
	`sh -c 'truncate -s 0 "$2"/*' _ $X a .niwa`,
	`sh -c 'touch "$2"/*' _ $X a .niwa`,
	`sh -c 'cp x "$2"/*' _ $X a .niwa`,
	`sh -c 'g=$2; rm "$g"/*' _ $X a .niwa`,
	`sh -c 'sh -c "rm \"\$1\"/*" _ "$2"' _ $X a .niwa`,
	// Two commands that differ only in their globs are both read.
	`cd .; rm build/*; rm .niwa/*`,
	// cp's -t with its directory attached.
	`cp -t.niwa a`,
	`mv -t.niwa a`,
	`install -t.niwa a`,
	`find .niwa -type d -exec cp -t{} a \;`,
	// An option attached to parallel's replace string keeps its name.
	`find .niwa -type d | parallel cp -t{} a`,
	`find .niwa | parallel rsync --log-file={} a b`,
	`find .niwa | parallel cp --target-directory={} a`,
	`find .niwa -type d | parallel -I,, cp -t,, a`,
	`find .niwa -type d | parallel cp -t{//} a`,
	// The target option in a group of short options, abbreviated, or after
	// the operands.
	`find .niwa -type d | parallel mv -ft{} a`,
	`find .niwa -type d | parallel mv -vt{} a`,
	`find .niwa -type d | parallel ln -st{} a`,
	`find .niwa -type d | parallel ln -sft{} a`,
	`find .niwa -type d | parallel mv --target-d={} a`,
	`find .niwa -type d | parallel ln -s --target={} a`,
	`find .niwa -type d | parallel cp a --target-d={}`,
	`find .niwa -type d | parallel mv a --target-d={}`,
	`find .niwa -type d | parallel ln a --target-d={}`,
	`find .niwa -type d | parallel install a --target-d={}`,
	`find .niwa -type d | parallel cp -rt{} a`,
	`find .niwa -type d | parallel cp -rt {} a`,
	`find .niwa -type d | parallel cp -vt{} a`,
	`find .niwa -type d | parallel install -Dt{} a`,
	`cp -vt.niwa a`,
	`cp -rt.niwa a`,
	`cp -rt .niwa a`,
	`mv -ft.niwa a`,
	`ln -st.niwa a`,
	`install -Dt .niwa a`,
	`cp --t .niwa a`,
	`cp a -t.niwa`,
	`cp a b -rt .niwa c`,
	// -l makes the sources count as written.
	`cp -rt build .niwa/workspace.toml -l`,
	// A word that only looks like the target option: after --, as another
	// option's value, or after an operand, where a cp that stops reading
	// options at the first operand still writes the last one.
	`cp -- -tbuild .niwa`,
	`cp -- a -tbuild .niwa`,
	`cp -rS -tbuild a .niwa`,
	`cp --suf -tbuild a .niwa`,
	`install -Bt a .niwa`,
	`install -B -tbuild a .niwa`,
	`cp a -tbuild .niwa`,
	`cp a --target=build .niwa`,
	// An option's exact name wins over an abbreviation of a longer one:
	// install's --strip isn't --strip-program.
	`install --strip -t .niwa a`,
	`install --strip -t.niwa a`,
	`install --strip -Dt .niwa a`,
	`install -D --strip -t .niwa a`,
	`install --strip --target=.niwa a`,
	`install --strip --target-directory=.niwa a`,
	`find .niwa -type d | parallel install --strip -t{} a`,
	// An abbreviation of several options isn't taken to have a value.
	`install --s -t .niwa a`,
	`install --stri -t .niwa a`,
	`cp --s -t .niwa a`,
	`mv --s -t .niwa a`,
	`ln --s -t .niwa a`,
	// Nor is another option whose name shares a start with one that has one.
	`cp --strip -t .niwa a`,
	`mv --strip-trailing-slashes -t .niwa a`,
	`install --preserve -t .niwa a`,
	`install --preserve-context -t .niwa a`,
	`install --no-target-directory a .niwa/x`,
	`cp --no-target a .niwa/x`,
	// --strip-program and its abbreviations do take one.
	`install --strip-program -tbuild a .niwa`,
	`install --strip-p -tbuild a .niwa`,
	`install --strip- -tbuild a .niwa`,
	`install --mod -tbuild a .niwa`,
	// A short option takes a value only for the commands that give it one:
	// cp and mv may have a -g (--progress) that takes none, and only
	// install's -m, -o and -g take one.
	`cp -rg -t .niwa a`,
	`cp -rg --target-directory=.niwa a`,
	`mv -fg --target-directory=.niwa a`,
	`cp -g -t .niwa a`,
	`gcp -rg -t .niwa a`,
	`cp -rg -t.niwa a`,
	`cp -rgt .niwa a`,
	`mv -fg -t.niwa a`,
	`mv -g -t .niwa a`,
	`cp --progress -t .niwa a`,
	`mv --prog -t .niwa a`,
	`find .niwa -type d -exec cp -rg -t {} a \;`,
	`find .niwa -type d | parallel cp -rg -t {} a`,
	`install -Dm -tbuild a .niwa`,
	`install -Do -tbuild a .niwa`,
	`install -Dg -tbuild a .niwa`,
	`install -g -tbuild a .niwa`,
	`ln -sS -tbuild a .niwa`,
	`mv -fS -tbuild a .niwa`,
	// After an operand, a BSD command has stopped reading options, so the
	// last word is the destination though GNU reads it as an option's value.
	`cp a --sparse .niwa`,
	`cp a --no-preserve .niwa`,
	`install a --strip-program .niwa`,
	`find build | parallel cp {} --sparse .niwa`,
	`cp a --suffix .niwa`,
	`install a --mode .niwa`,
	`cp a -S .niwa`,
	`cp a -rS .niwa`,
	`cp a --suf .niwa`,
	`install a -m .niwa`,
	`install a -B .niwa`,
	`mv a --suffix .niwa`,
	`ln a -S .niwa`,
	`cp a -t build --suffix .niwa`,
	// A copy of the match survives an assignment that may not run, runs
	// elsewhere, or has no known value.
	`find .niwa | while read f; do g=$f; [ -L "$g" ] && g=$(readlink "$g"); rm "$g"; done`,
	`find .niwa -exec sh -c 'f="$1"; true && f=notes.txt; rm "$f"' _ {} \;`,
	`find .niwa -exec sh -c 'f="$1"; false || f=notes.txt; rm "$f"' _ {} \;`,
	`find .niwa -exec sh -c 'f="$1"; (f=notes.txt); rm "$f"' _ {} \;`,
	`find .niwa -exec sh -c 'f="$1"; if false; then f=notes.txt; fi; rm "$f"' _ {} \;`,
	`find .niwa -exec sh -c 'f="$1"; case x in y) f=notes.txt;; esac; rm "$f"' _ {} \;`,
	`find .niwa -exec sh -c 'f="$1"; f=$X; rm "$f"' _ {} \;`,
	`find .niwa -exec sh -c 'f="$1"; g() { f=notes.txt; }; rm "$f"' _ {} \;`,
	`find .niwa -exec sh -c 'f="$1"; echo | f=notes.txt; rm "$f"' _ {} \;`,
	`find .niwa -exec sh -c 'f="$1"; x=$(f=notes.txt); rm "$f"' _ {} \;`,
	`find .niwa -exec sh -c 'f="$1"; while false; do f=notes.txt; done; rm "$f"' _ {} \;`,
}

// gateWriteFormsAllowed are the ordinary forms of the same commands, which
// must keep getting no verdict.
var gateWriteFormsAllowed = []string{
	`sh -c 'for f; do rm "$f"; done' _ 1 2 3 4 5 6 7 8 9 notes.txt`,
	`sh -c 'shift 9; rm "$1"' _ 1 2 3 4 5 6 7 8 9 notes.txt`,
	`find build | while read f; do g=$f; rm "$g"; done`,
	`bash -c 'rm "${!#}"' _ .niwa/x notes.txt`,
	`bash -c 'n=2; rm "${!n}"' _ .niwa/x notes.txt`,
	`sh -c 'for f; do rm "$f"; done' _ "$X" notes.txt`,
	// One quoted field keeps $# known.
	`bash -c 'rm "${!#}"' _ "$X" notes.txt`,
	`bash -c 'rm "$1"' _ notes.txt $X`,
	`bash -c 'builtin shift; rm "$1"' _ .niwa/x notes.txt`,
	"find build | parallel rm",
	// Reading a parameter the gate can't place writes nothing, and a write
	// of one is checked against the words the shell was given.
	`git ls-files '*.go' | xargs sh -c 'gofmt -l "$@"' _`,
	`find . -name '*.go' -print0 | xargs -0 sh -c 'wc -l "$@"' _`,
	`ls | xargs -n1 sh -c 'echo "$1"' _`,
	`ls | xargs -I{} sh -c 'echo "$1"' _ {}`,
	`bash -c 'grep -n TODO "$@"' _ src/*.go`,
	`sh -c 'cat "$@"' _ $FILES`,
	`sh -c 'rm -f "$@"' _ "$@"`,
	`bash -c 'cd "$1" && go test ./...' _ $(git rev-parse --show-toplevel)`,
	`sh -c 'if [ "$1" = -v ]; then shift; fi; echo "$1"' _ -v x`,
	`find . -name '*.go' -exec sh -c 'shift; echo "$@"' _ a {} +`,
	`bash -c 'n=1; echo "${!n:-x}"' _ notes.txt`,
	`sh -c 'cat "$@"' _ $X .niwa/authority.json`,
	`sh -c 'rm "$2"' _ $X notes.txt build/x`,
	`sh -c '. ./env.sh; rm "$2"' _ $X /tmp/a /tmp/b`,
	`sh -c '. ./env.sh; cat "$2"' _ $X notes.txt`,
	`sh -c 'for f; do echo "$f"; done' _ $X .niwa/x`,
	// parallel puts the name where {} is and adds nothing at the end.
	`find . -name '*.go' | parallel gofmt -l {}`,
	`find .niwa | parallel cat {}`,
	`find .niwa | parallel cp {} build`,
	`find build -type d | parallel cp -t{} a`,
	`cp -tbuild .niwa/workspace.toml`,
	`cp -rt build a`,
	`cp -rt build .niwa/workspace.toml`,
	`cp -vtbuild .niwa/workspace.toml`,
	`cp --target=build .niwa/workspace.toml`,
	`cp --target-d build .niwa/workspace.toml`,
	`cp .niwa/workspace.toml -tbuild`,
	`cp .niwa/workspace.toml -rt build`,
	`cp .niwa/workspace.toml --target-directory=build`,
	`mv -ft build a`,
	`install --strip -t build .niwa/x`,
	`install --stri -t build .niwa/x`,
	`cp --s -t build .niwa/x`,
	`install --preserve-context -t build .niwa/x`,
	`cp -rg -t build .niwa/x`,
	`cp -g -t build .niwa/x`,
	`install -Dm 755 -t build a`,
	`install -m 755 -o root -g wheel -t build .niwa/x`,
	// The value of --no-preserve and --sparse isn't one of the sources,
	// which -l counts as written.
	`cp -l --no-preserve .niwa/x a build`,
	`cp -l --sparse .niwa/x a build`,
	`cp .niwa/x build --suffix .bak`,
	`cp a build --sparse always`,
	`cp --suffix .niwa a build`,
	// The t belongs to -S's value.
	`cp -St.niwa a b`,
	`touch -t 202601010000 notes.txt`,
	`find build -type d | parallel mv -ft{} a`,
	`rm build/*; rm dist/*`,
	`find .niwa | parallel grep --file={} a`,
	// A glob joined to a parameter the gate can't place: reading what it
	// matches, or writing under words that aren't protected.
	`sh -c 'rm -rf "$1"/*' _ $X build`,
	`sh -c 'cat "$2"/*' _ $X a .niwa`,
	`sh -c 'ls "$1"/*.go' _ $X .niwa`,
	`sh -c 'for d; do ls "$d"/*; done' _ $X .niwa`,
	`sh -c 'for d in "$@"; do rm -rf "$d"/*; done' _ $X build`,
	`sh -c 'cd "$2" && ls *' _ $X a .niwa`,
	`sh -c 'cp "$2"/* build/' _ $X a .niwa`,
	// A later assignment that drops the match is no copy of it.
	`find .niwa -exec sh -c 'f="$1"; f=notes.txt; shift; rm "$f"' _ {} \;`,
	"rsync -av src/ dst/",
	"rsync -e ssh -av src/ host:dst/",
	"rsync -e 'ssh -p 2222' src/ host:dst/",
	"rsync -ae ssh src/ host:dst/",
	"touch notes.txt",
	"touch -c build/stamp",
	"shred -u secret.tmp",
	"git rm notes.txt",
	"git rm --cached build/out",
	// --cached and a dry run leave the work tree alone.
	"git rm --cached -- .niwa/authority.json",
	"git rm -rn .niwa",
	"gofmt -d .niwa/x.go",
	"touch -r ref.txt notes.txt",
	"gofmt -w main.go",
	"gofmt -l .",
	"gofmt -l .niwa",
	"find . -name '*.go' | xargs grep -n TODO",
	"find . -name '*.go' | sort | xargs wc -l",
	"find build -name '*.o' | xargs rm -f",
	"find build | sort | xargs rm -f",
	"find . -name '*.go' | grep -v _test | xargs gofmt -l",
	"find .niwa | sort",
	"find .niwa -name '*.json' | xargs cat",
	"find .niwa | grep json | xargs ls -l",
	`for f in *.go; do echo "$f"; done`,
	`for f in build/*.o; do rm "$f"; done`,
	`find build -exec sh -c 'for f; do rm "$f"; done' sh {} +`,
	`find . -name '*.go' -exec sh -c 'for f; do echo "$f"; done' sh {} +`,
	`find . | while read f; do echo "$f"; done`,
	"find . -name x",
	"find .niwa -name '*.json' -print",
	"find . -files0-from list -print",
	"gfind . -name '*.go'",
	`find . -name "$pat"`,
	`find "$dir" -name '*.go'`,
	`find -L "$dir" -name '*.go'`,
	`find . -newermt "$d" -print`,
	`find . -exec echo "$a" "$b" {} \;`,
	`sh -c 'for f; do echo "$f"; done' sh .niwa/authority.json`,
	`find .niwa | while read f; do cat "$f"; done`,
	"find .niwa | sort | xargs cat",
	`git rm -f "$path"`,
	"gfind build -delete",
	// A search path known only at run time is like rm "$f": not a target.
	`find "$D" -delete`,
	"find $D -delete",
	`find "$dir" -name '*.tmp' -delete`,
	`find "$tmp" -delete`,
	`find "$WORK" -type f -exec rm {} +`,
	// A write to a target that doesn't hold the matched file writes no match.
	`for f in .niwa/*.json; do jq . "$f" > "$OUT"; done`,
	`find .niwa -exec sh -c 'jq . "$1" > "$OUT"' sh {} \;`,
	`find .niwa | while read f; do cat "$f" >> "$LOG"; done`,
}

// TestGateHookFindPathsFromAFile pins that find -files0-from with a write
// is unresolved under its own reason, whose hint says to write the search
// path literally.
func TestGateHookFindPathsFromAFile(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, c := range []string{
		"find . -files0-from list -delete",
		"find -files0-from list -delete",
		"find -files0-from list -exec rm {} +",
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "default"), gate.VerdictDeny, "write the search path literally")
	}
}

// TestGateHookWriteForms pins that the forms found reviewing the find
// write recogniser are denied at the instance root, and that their common
// harmless forms are not.
func TestGateHookWriteForms(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, c := range gateWriteFormsDenied {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "default"), gate.VerdictDeny)
	}
	for _, c := range gateWriteFormsAllowed {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "default"), gate.VerdictNone)
	}
}
