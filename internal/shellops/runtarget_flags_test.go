package shellops

import "testing"

// A re-run names its run, or its job once, with flags gh run rerun has, or it
// carries no target. A dispatch's flags are read the same way.
func TestRunTargetFlags(t *testing.T) {
	job := &RunTarget{ID: "77", Job: true, Repo: "o/r"}
	run := &RunTarget{ID: "5", Repo: "o/r"}
	file := &RunTarget{Workflow: "test.yml", Repo: "o/r"}
	for cmd, want := range map[string]*RunTarget{
		"gh run rerun --job 77 -R o/r":                  job,
		"gh run rerun --job=77 -R o/r":                  job,
		"gh run rerun -j 77 -R o/r":                     job,
		"gh run rerun -j77 -R o/r":                      job,
		"gh run rerun --debug --failed --job 77 -R o/r": job,
		"gh run rerun -j 77 -R o/r -d":                  job,

		"gh run rerun --job 77 --job 88 -R o/r":                                   nil,
		"gh run rerun --job=77 --job=88 -R o/r":                                   nil,
		"gh run rerun -j 77 -j 88 -R o/r":                                         nil,
		"gh run rerun -j77 -j88 -R o/r":                                           nil,
		"gh run rerun --job 77 -j 88 -R o/r":                                      nil,
		"gh run rerun -j 77 --job=88 -R o/r":                                      nil,
		"gh run rerun --job 77 --job 77 -R o/r":                                   nil,
		"gh run rerun -j 77 --job 77 -R o/r":                                      nil,
		"gh run rerun --job 77 -R o/r --job":                                      nil,
		"gh run rerun -R o/r --job":                                               nil,
		"gh run rerun 5 --job 77 -R o/r":                                          nil,
		"gh run rerun 5 --job 77 --job 88 -R o/r":                                 nil,
		"gh run rerun 5 -R o/r -d":                                                run,
		"gh run rerun 5 -R o/r --failed --debug":                                  run,
		"gh run rerun 5 -R o/r -dj77":                                             nil,
		"gh run rerun 5 -R o/r -dj=77":                                            nil,
		"gh run rerun -R o/r 5 -dj 77":                                            nil,
		"gh run rerun 5 -R o/r -dRx/y":                                            nil,
		"gh run rerun 5 -dRx/y":                                                   {ID: "5", Repo: "x/y"},
		"gh run rerun -d 5 -R o/r":                                                run,
		"gh run rerun -dj77 -R o/r":                                               job,
		"gh run rerun -dj 77 -R o/r":                                              job,
		"gh run rerun -dj=77 -R=o/r":                                              job,
		`gh run rerun 5 -R o/r "$X"`:                                              nil,
		"gh run rerun 5 -R o/r --other":                                           nil,
		"gh run rerun 5 -R o/r --other=1":                                         nil,
		"gh run rerun --other 5 --another 6 -Ro/r":                                nil,
		`gh run rerun 5 -R o/r "-j$X"`:                                            nil,
		"gh workflow run test.yml -R o/r":                                         file,
		"gh workflow run test.yml -R o/r --json":                                  file,
		"gh workflow run --json test.yml -R o/r":                                  file,
		`gh workflow run test.yml -R o/r "$X"`:                                    nil,
		"gh workflow run test.yml -Ro/r -f a=1 -Fb=2 --field c=3 --raw-field d=4": file,
		"gh workflow run test.yml -R o/r -xRx/y":                                  nil,
		"gh workflow run test.yml -R o/r -xr dev":                                 nil,
		"gh workflow run test.yml -R o/r --other=1":                               nil,
	} {
		n := 0
		for _, o := range Classify(cmd, Options{Cwd: "/w/repo"}).Operations {
			if o.Kind != Unresolved || o.Reason != ReasonUnlistedWorkflow {
				t.Errorf("%s: %+v, want only unlisted-workflow", cmd, o)
				continue
			}
			n++
			if (o.Run == nil) != (want == nil) || o.Run != nil && *o.Run != *want {
				t.Errorf("%s: target %+v, want %+v", cmd, o.Run, want)
			}
		}
		if n == 0 {
			t.Errorf("%s: no operation", cmd)
		}
	}
	// A dispatch that names a ref is looked up in each spelling.
	for _, ref := range []string{"--ref dev", "--ref=dev", "-r dev", "-rdev"} {
		cmd := "gh workflow run test.yml -R o/r " + ref
		ops := Classify(cmd, Options{Cwd: "/w/repo"}).Operations
		if len(ops) == 0 {
			t.Errorf("%s: no operation", cmd)
		}
		for _, o := range ops {
			if o.Run == nil || o.Run.Workflow != "test.yml" || o.Run.Repo != "o/r" {
				t.Errorf("%s: target %+v, want test.yml in o/r", cmd, o.Run)
			}
		}
	}
}
