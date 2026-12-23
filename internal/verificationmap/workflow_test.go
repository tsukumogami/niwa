package verificationmap

import (
	"fmt"
	"strings"
)

// This file reads the few parts of a GitHub Actions workflow the hosted check
// needs. niwa has no YAML dependency, so it reads block mappings by their
// indentation and returns an error for a shape it doesn't know, rather than
// guessing: a workflow it can't read fails the test.

// step is one step of a job.
type step struct {
	name string
	run  string
	keys map[string]string // every key of the step with an inline value
}

// job is one job of a workflow.
type job struct {
	keys  map[string]string // every key of the job; "" for one that opens a block
	legs  []string          // the check names GitHub reports, one per matrix leg
	oses  []string          // the matrix value of each leg, "" without a matrix
	steps []step
}

// workflow is what a hosted entry is checked against.
type workflow struct {
	branches []string
	types    []string // nil when the trigger doesn't list any
	paths    []string // nil when the trigger has no filter
	other    []string // keys of the pull_request trigger not read above
	jobs     map[string]job
}

func indentOf(line string) int { return len(line) - len(strings.TrimLeft(line, " ")) }

func isNoise(line string) bool {
	t := strings.TrimSpace(line)
	return t == "" || strings.HasPrefix(t, "#")
}

func unquote(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && (s[0] == '\'' || s[0] == '"') && s[len(s)-1] == s[0] {
		return s[1 : len(s)-1]
	}
	return s
}

// entry is one key of a block mapping: its inline value and the lines below it.
type entry struct {
	key, value string
	body       []string
}

// mapping splits lines into the keys at the block's own indentation.
func mapping(lines []string) ([]entry, error) {
	var out []entry
	indent := -1
	for _, l := range lines {
		if isNoise(l) {
			if len(out) > 0 {
				out[len(out)-1].body = append(out[len(out)-1].body, l)
			}
			continue
		}
		in := indentOf(l)
		if indent < 0 {
			indent = in
		}
		if in > indent || (in == indent && strings.HasPrefix(strings.TrimSpace(l), "- ")) {
			if len(out) == 0 {
				return nil, fmt.Errorf("not a mapping: %q", l)
			}
			out[len(out)-1].body = append(out[len(out)-1].body, l)
			continue
		}
		if in < indent {
			return nil, fmt.Errorf("unexpected indentation: %q", l)
		}
		key, value, ok := strings.Cut(strings.TrimSpace(l), ":")
		if !ok || (value != "" && value[0] != ' ') {
			return nil, fmt.Errorf("not a key: %q", l)
		}
		out = append(out, entry{key: unquote(key), value: strings.TrimSpace(value)})
	}
	return out, nil
}

func find(es []entry, key string) (entry, bool) {
	for _, e := range es {
		if e.key == key {
			return e, true
		}
	}
	return entry{}, false
}

// list reads a sequence of scalars, `[a, b]` or one `- a` per line.
func list(e entry) ([]string, error) {
	out := []string{}
	if e.value != "" {
		if !strings.HasPrefix(e.value, "[") || !strings.HasSuffix(e.value, "]") {
			return nil, fmt.Errorf("%s: not a list: %q", e.key, e.value)
		}
		for _, v := range strings.Split(strings.Trim(e.value, "[]"), ",") {
			out = append(out, unquote(v))
		}
		return out, nil
	}
	for _, l := range e.body {
		if isNoise(l) {
			continue
		}
		v, ok := strings.CutPrefix(strings.TrimSpace(l), "- ")
		if !ok {
			return nil, fmt.Errorf("%s: not a list item: %q", e.key, l)
		}
		out = append(out, unquote(v))
	}
	return out, nil
}

func parseWorkflow(text string) (*workflow, error) {
	top, err := mapping(strings.Split(text, "\n"))
	if err != nil {
		return nil, err
	}
	on, ok := find(top, "on")
	if !ok {
		return nil, fmt.Errorf("the workflow has no `on`")
	}
	triggers, err := mapping(on.body)
	if err != nil {
		return nil, fmt.Errorf("on: %w", err)
	}
	pr, ok := find(triggers, "pull_request")
	if !ok {
		return nil, fmt.Errorf("the workflow doesn't run on pull_request")
	}
	wf := &workflow{jobs: map[string]job{}}
	filters, err := mapping(pr.body)
	if err != nil {
		return nil, fmt.Errorf("pull_request: %w", err)
	}
	for _, f := range filters {
		switch f.key {
		case "branches":
			wf.branches, err = list(f)
		case "types":
			wf.types, err = list(f)
		case "paths":
			wf.paths, err = list(f)
		default:
			wf.other = append(wf.other, f.key)
		}
		if err != nil {
			return nil, err
		}
	}
	js, ok := find(top, "jobs")
	if !ok {
		return nil, fmt.Errorf("the workflow has no jobs")
	}
	jobs, err := mapping(js.body)
	if err != nil {
		return nil, fmt.Errorf("jobs: %w", err)
	}
	for _, j := range jobs {
		// Only a job a hosted entry can name has to be readable, so an error
		// is kept with the job and reported when it is the one named.
		parsed, err := parseJob(j)
		if err != nil {
			parsed = job{keys: map[string]string{"unreadable": err.Error()}, legs: parsed.legs}
		}
		wf.jobs[j.key] = parsed
	}
	return wf, nil
}

func parseJob(e entry) (job, error) {
	out := job{keys: map[string]string{}}
	es, err := mapping(e.body)
	if err != nil {
		return out, err
	}
	for _, k := range es {
		out.keys[k.key] = k.value
	}
	name := unquote(out.keys["name"])
	if name == "" {
		name = e.key
	}
	out.legs, out.oses = []string{name}, []string{""}
	if strategy, ok := find(es, "strategy"); ok {
		se, err := mapping(strategy.body)
		if err != nil {
			return out, err
		}
		if matrix, ok := find(se, "matrix"); ok {
			me, err := mapping(matrix.body)
			if err != nil {
				return out, err
			}
			if len(me) != 1 || me[0].key != "os" || strings.Contains(name, "${{") {
				return out, fmt.Errorf("the matrix isn't a single `os` list, so its check names can't be worked out here")
			}
			if out.oses, err = list(me[0]); err != nil {
				return out, err
			}
			out.legs = nil
			for _, v := range out.oses {
				out.legs = append(out.legs, name+" ("+v+")")
			}
		}
	}
	steps, ok := find(es, "steps")
	if !ok {
		return out, fmt.Errorf("the job has no steps")
	}
	out.steps, err = parseSteps(steps.body)
	return out, err
}

func parseSteps(lines []string) ([]step, error) {
	var items [][]string
	dash := -1
	for _, l := range lines {
		if !isNoise(l) {
			if dash < 0 {
				dash = indentOf(l)
			}
			if indentOf(l) == dash {
				if !strings.HasPrefix(l[dash:], "- ") {
					return nil, fmt.Errorf("not a step: %q", l)
				}
				// The key after the dash lines up with the step's others.
				items = append(items, nil)
				l = l[:dash] + "  " + l[dash+2:]
			}
		}
		if len(items) > 0 {
			items[len(items)-1] = append(items[len(items)-1], l)
		}
	}
	var out []step
	for _, it := range items {
		es, err := mapping(it)
		if err != nil {
			return nil, fmt.Errorf("a step: %w", err)
		}
		s := step{keys: map[string]string{}}
		for _, e := range es {
			s.keys[e.key] = e.value
		}
		s.name = unquote(s.keys["name"])
		if run, ok := find(es, "run"); ok {
			switch run.value {
			case "|":
				s.run = strings.Join(run.body, "\n")
			case "", ">", "|-", ">-", "|+", ">+":
				return nil, fmt.Errorf("step %q: a run block of the form %q isn't read here", s.name, run.value)
			default:
				s.run = run.value
			}
		}
		out = append(out, s)
	}
	return out, nil
}
