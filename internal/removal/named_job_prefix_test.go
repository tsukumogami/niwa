package removal

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// A keep record's "job:" path names a file in the job directory. An
// untracked file of a repository in the instance whose path reads the same
// is another file, which the record doesn't name, so it stays unique and
// keeps the unit. A repository in the job directory is where "job:" does
// point, and its named file is still the record's.
func TestNamedFilesInRepositoriesWithAJobPath(t *testing.T) {
	for name, tc := range map[string]struct {
		// repo is the repository's directory, in the job directory when
		// inJob is set and in the instance otherwise; file is its untracked
		// file; named is the record's path, which the job directory holds.
		repo, file, named string
		inJob             bool
		kind              Kind
		class             Class
	}{
		"a repository at the instance root": {
			repo: ".", file: "job:x", named: "job:x", kind: Keep, class: ClassUnique,
		},
		"a repository under an instance directory named like a job path": {
			repo: "job:repo", file: "x", named: "job:repo/x", kind: Keep, class: ClassUnique,
		},
		"a repository in the job directory": {
			repo: "repo", file: "x", named: "job:repo/x", inJob: true, kind: Reap, class: ClassKept,
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			jobDir := filepath.Join(filepath.Dir(f.instance), "jobs", "s1")
			const body = "the job directory's file\n"
			writeFile(t, filepath.Join(jobDir, filepath.FromSlash(tc.named[len(jobPrefix):])), body)
			base := f.instance
			if tc.inJob {
				base = jobDir
			}
			repo := filepath.Join(base, tc.repo)
			if !tc.inJob {
				writeFile(t, filepath.Join(repo, tc.file), "the instance's own file\n")
			}
			gitRun(t, repo, "init", "-q")
			writeKeep(t, f.instance, keepAt(time.Now(), map[string]any{
				"protects": []string{ProtectsFiles},
				"files":    []any{map[string]any{"path": tc.named, "sha256": sumOf(body), "bytes": len(body)}},
			}))
			u := f.unit()
			u.JobDir = jobDir
			v := Evaluate(context.Background(), u, f.policy(t))
			if v.Kind != tc.kind {
				t.Errorf("verdict %s, checks %+v; want %s", v.Kind, v.Checks, tc.kind)
			}
			wantClass(t, v, tc.named, tc.class, "")
		})
	}
}
