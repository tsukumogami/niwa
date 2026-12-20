package functional

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/tsukumogami/niwa/internal/testutil/claudestub"
)

// The koto stand-in for a review's needs and wait. CI has no koto, so the
// scenarios about a review's need run against this stand-in: the verbs niwa's
// need client runs (session anchor open, context get, decisions record,
// decisions raised, decisions answer, wait show, wait set, wait clear), each
// with the output and the refusals koto 0.58.0 gives, over a store kept in
// files under the scenario's HOME. Every other verb answers as the suite's
// own koto stub does (exit 3), and version reports 0.58.0.
//
// The stand-in is this test binary: the koto script the steps install sets
// kotoStandInEnv and runs the binary, and TestMain hands such a run to
// runKotoStandIn before anything else. niwa runs koto with exactly HOME,
// KOTO_HOME and a workflows directory in its environment, so the script
// carries the binary's path itself and the store is found through HOME.
//
// A person's answer is made only here (settleStandInNeed), never in a real
// koto store.

// kotoStandInEnv marks a run of this test binary as the koto stand-in.
const kotoStandInEnv = "FUNCTIONAL_KOTO_STANDIN"

// kotoStandInVersion is the koto release the stand-in models.
const kotoStandInVersion = "0.58.0"

// standInDir is the stand-in's store under home.
func standInDir(home string) string { return filepath.Join(home, ".koto-standin") }

// standInPlan says how the stand-in answers one verb: the next allow calls
// are taken, and after them every call is refused when refuse is set.
type standInPlan struct {
	Allow  int  `json:"allow,omitempty"`
	Refuse bool `json:"refuse,omitempty"`
}

// standInControl is what the steps tell the stand-in: the plan for each verb
// and, for each anchor, the transcript whose prompts each call counts.
type standInControl struct {
	Verbs  map[string]standInPlan `json:"verbs"`
	Probes map[string]string      `json:"probes"`
}

// standInNeed is one need on an anchor. Option and Meaning are a stand-in for
// a person's answer; NeedFile is the need file koto was given, as it read it.
type standInNeed struct {
	ID       string `json:"id"`
	Kind     string `json:"need_kind"`
	Question string `json:"question"`
	Text     string `json:"text"`
	State    string `json:"state"`
	Option   string `json:"option,omitempty"`
	Meaning  string `json:"meaning,omitempty"`
	NeedFile string `json:"need_file"`
}

// standInWait is the wait in effect on an anchor.
type standInWait struct {
	ID      string     `json:"id"`
	EndedBy string     `json:"ended_by"`
	Items   [][]string `json:"items"`
}

// standInAnchor is one anchor's store: its observed key, the koto session id
// its needs carry, its needs, its wait and every wait set koto took.
type standInAnchor struct {
	Name     string         `json:"name"`
	Observed string         `json:"observed"`
	UUID     string         `json:"uuid"`
	Seq      int            `json:"seq"`
	Needs    []*standInNeed `json:"needs"`
	Wait     *standInWait   `json:"wait"`
	Sets     [][][]string   `json:"sets"`
}

// standInCall is one call naming an anchor, as the stand-in logged it.
// Prompts is how many prompts the anchor's probed transcript held at the
// call, -1 with no probe.
type standInCall struct {
	Verb    string   `json:"verb"`
	Args    []string `json:"args"`
	Refused bool     `json:"refused,omitempty"`
	Prompts int      `json:"prompts"`
}

func (a *standInAnchor) identity(n *standInNeed) string { return a.UUID + "/" + n.ID }

func (a *standInAnchor) find(identity string) *standInNeed {
	for _, n := range a.Needs {
		if a.identity(n) == identity {
			return n
		}
	}
	return nil
}

func standInAnchorPath(home, anchor string) string {
	return filepath.Join(standInDir(home), "anchors", anchor+".json")
}

func standInCallsPath(home, anchor string) string {
	return filepath.Join(standInDir(home), "anchors", anchor+".calls")
}

// readStandInAnchor reads anchor's store; ok is false when it has none.
func readStandInAnchor(home, anchor string) (a *standInAnchor, ok bool, err error) {
	data, err := os.ReadFile(standInAnchorPath(home, anchor))
	if errors.Is(err, os.ErrNotExist) {
		return &standInAnchor{Name: anchor}, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	a = &standInAnchor{}
	if err := json.Unmarshal(data, a); err != nil {
		return nil, false, fmt.Errorf("decoding the stand-in's store for %s: %w", anchor, err)
	}
	return a, true, nil
}

func writeStandInAnchor(home string, a *standInAnchor) error {
	data, err := json.MarshalIndent(a, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(standInAnchorPath(home, a.Name), append(data, '\n'))
}

func readStandInControl(home string) (standInControl, error) {
	c := standInControl{Verbs: map[string]standInPlan{}, Probes: map[string]string{}}
	data, err := os.ReadFile(filepath.Join(standInDir(home), "control.json"))
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(data, &c); err != nil {
		return c, err
	}
	if c.Verbs == nil {
		c.Verbs = map[string]standInPlan{}
	}
	if c.Probes == nil {
		c.Probes = map[string]string{}
	}
	return c, nil
}

func writeStandInControl(home string, c standInControl) error {
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(standInDir(home), "control.json"), append(data, '\n'))
}

func writeFileAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// readStandInCalls reads the calls logged for anchor.
func readStandInCalls(home, anchor string) ([]standInCall, error) {
	data, err := os.ReadFile(standInCallsPath(home, anchor))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var calls []standInCall
	for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		if line == "" {
			continue
		}
		var c standInCall
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			return nil, fmt.Errorf("decoding a stand-in call: %w", err)
		}
		calls = append(calls, c)
	}
	return calls, nil
}

// withStandInLock runs fn holding the stand-in's lock, so a step's change and
// a koto call never interleave.
func withStandInLock(home string, fn func() error) error {
	dir := standInDir(home)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }()
	return fn()
}

func flagArg(args []string, name string) string {
	for i, a := range args {
		if a == name && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

func subjectArg(args []string, key string) string {
	for i, a := range args {
		if a == "--subject" && i+1 < len(args) && strings.HasPrefix(args[i+1], key+"=") {
			return strings.TrimPrefix(args[i+1], key+"=")
		}
	}
	return ""
}

func standInJSON(w io.Writer, v any) {
	b, _ := json.Marshal(v)
	fmt.Fprintf(w, "%s\n", b)
}

// standInRefusal prints koto's flat error document and returns its exit code.
func standInRefusal(w io.Writer, code, field, msg string, exit int) int {
	standInJSON(w, map[string]string{"code": code, "field": field, "error": msg})
	return exit
}

// standInVerb names a call the way the steps do.
func standInVerb(args []string) string {
	verb := strings.Join(args[:min(2, len(args))], " ")
	switch {
	case verb == "decisions record" && flagArg(args, "--kind") == "escalate":
		return "escalate"
	case verb == "decisions record":
		return "attempt"
	case verb == "session anchor":
		return "open"
	}
	return verb
}

// standInAnchorArg is the anchor a call names.
func standInAnchorArg(verb string, args []string) string {
	switch verb {
	case "open":
		if s := flagArg(args, "--harness-session"); s != "" {
			return "anchor-" + s
		}
	case "decisions answer":
		return flagArg(args, "--in")
	case "context get", "decisions raised", "wait show", "wait set", "wait clear", "attempt", "escalate":
		if len(args) > 2 {
			return args[2]
		}
	}
	return ""
}

// runKotoStandIn is one koto call, answered from the store under HOME.
func runKotoStandIn(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "version" {
		for _, a := range args[1:] {
			if a == "--json" {
				standInJSON(stdout, map[string]string{"version": kotoStandInVersion, "commit": "standin", "built_at": "standin"})
				return 0
			}
		}
		fmt.Fprintf(stdout, "koto %s (standin)\n", kotoStandInVersion)
		return 0
	}
	verb := standInVerb(args)
	anchor := standInAnchorArg(verb, args)
	if anchor == "" {
		fmt.Fprintln(stderr, "koto: stubbed by the functional suite")
		return 3
	}
	home := os.Getenv("HOME")
	if home == "" {
		fmt.Fprintln(stderr, "koto stand-in: no HOME")
		return 3
	}
	code := 3
	err := withStandInLock(home, func() error {
		var err error
		code, err = standInCallLocked(home, verb, anchor, args, stdout)
		return err
	})
	if err != nil {
		fmt.Fprintf(stderr, "koto stand-in: %v\n", err)
		return 3
	}
	return code
}

func standInCallLocked(home, verb, anchor string, args []string, stdout io.Writer) (int, error) {
	ctl, err := readStandInControl(home)
	if err != nil {
		return 3, err
	}
	call := standInCall{Verb: verb, Args: args, Prompts: -1}
	if probe := ctl.Probes[anchor]; probe != "" {
		prompts, err := claudestub.TranscriptPrompts(probe)
		switch {
		case err == nil:
			call.Prompts = len(prompts)
		case errors.Is(err, os.ErrNotExist):
			call.Prompts = 0
		}
	}
	plan := ctl.Verbs[verb]
	switch {
	case plan.Allow > 0:
		plan.Allow--
		ctl.Verbs[verb] = plan
		if err := writeStandInControl(home, ctl); err != nil {
			return 3, err
		}
	case plan.Refuse:
		call.Refused = true
		if err := logStandInCall(home, anchor, call); err != nil {
			return 3, err
		}
		return standInRefusal(stdout, "refused", "", "the koto stand-in refused "+verb, 2), nil
	}
	a, exists, err := readStandInAnchor(home, anchor)
	if err != nil {
		return 3, err
	}
	if !exists && verb != "open" {
		if err := logStandInCall(home, anchor, call); err != nil {
			return 3, err
		}
		return standInRefusal(stdout, "unknown_session", "session", "no session "+anchor, 1), nil
	}
	code, changed := standInAnswer(a, verb, args, stdout)
	if changed {
		if err := writeStandInAnchor(home, a); err != nil {
			return 3, err
		}
	}
	return code, logStandInCall(home, anchor, call)
}

func logStandInCall(home, anchor string, call standInCall) error {
	b, err := json.Marshal(call)
	if err != nil {
		return err
	}
	path := standInCallsPath(home, anchor)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(b, '\n'))
	return err
}

// standInMaxOpenNeeds is koto's limit on a person's open needs.
const standInMaxOpenNeeds = 20

// standInAnswer answers one call on a, reporting whether a changed.
func standInAnswer(a *standInAnchor, verb string, args []string, stdout io.Writer) (code int, changed bool) {
	switch verb {
	case "open":
		if a.UUID == "" {
			a.UUID = "5e5e5e5e-0000-4000-8000-" + fmt.Sprintf("%012d", len(a.Name))
			a.Observed = flagArg(args, "--observed-key")
			changed = true
		}
		fmt.Fprintf(stdout, "anchor=%s\n", a.Name)
		return 0, changed
	case "context get":
		if len(args) < 4 || args[3] != "koto/anchor/observed" {
			return standInRefusal(stdout, "invalid_key", "key", "no such key", 2), false
		}
		standInJSON(stdout, map[string]any{"v": 1, "key": a.Observed})
		return 0, false
	case "decisions raised":
		type need struct {
			Identity string `json:"identity"`
			Session  string `json:"session"`
			ID       string `json:"id"`
			Kind     string `json:"need_kind"`
			Question string `json:"question"`
			State    string `json:"state"`
			Option   string `json:"option,omitempty"`
			Meaning  string `json:"meaning,omitempty"`
		}
		list := []need{}
		for _, n := range a.Needs {
			list = append(list, need{a.identity(n), a.Name, n.ID, n.Kind, n.Question, n.State, n.Option, n.Meaning})
		}
		standInJSON(stdout, map[string]any{"v": 1, "session": a.Name, "needs": list})
		return 0, false
	case "wait show":
		doc := map[string]any{"v": 1, "session": a.Name, "wait": nil}
		if a.Wait != nil {
			items := []map[string]any{}
			for _, it := range a.Wait.Items {
				met := true
				for _, id := range it {
					if n := a.find(id); n == nil || n.State == "open" {
						met = false
					}
				}
				items = append(items, map[string]any{"kind": "need", "needs": it, "met": met})
			}
			doc["wait"] = map[string]any{"id": a.Wait.ID, "harness_session": nil, "activity_hook": "host",
				"ended_by": a.Wait.EndedBy, "ended_at": nil, "items": items}
		}
		standInJSON(stdout, doc)
		return 0, false
	case "wait set":
		by := flagArg(args, "--ended-by-host")
		if by == "" {
			standInJSON(stdout, map[string]any{"error": map[string]string{"code": "invalid_args", "message": "a host-ended wait needs --ended-by-host"}})
			return 2, false
		}
		var items []struct {
			Kind  string   `json:"kind"`
			Needs []string `json:"needs"`
		}
		if err := json.Unmarshal([]byte(flagArg(args, "--items")), &items); err != nil || len(items) == 0 || len(items) > 64 {
			standInJSON(stdout, map[string]any{"error": map[string]string{"code": "invalid_items", "message": "the items can't be read"}})
			return 2, false
		}
		var set [][]string
		for _, it := range items {
			if it.Kind != "need" || len(it.Needs) == 0 || len(it.Needs) > 64 {
				standInJSON(stdout, map[string]any{"error": map[string]string{"code": "invalid_items", "message": "an item isn't a need item"}})
				return 2, false
			}
			for _, id := range it.Needs {
				if n := a.find(id); n == nil || n.State != "open" {
					standInJSON(stdout, map[string]any{"error": map[string]string{"code": "invalid_items", "message": "a need is closed"}})
					return 2, false
				}
			}
			set = append(set, append([]string(nil), it.Needs...))
		}
		a.Seq++
		a.Wait = &standInWait{ID: "w-" + strconv.Itoa(a.Seq), EndedBy: by, Items: set}
		a.Sets = append(a.Sets, set)
		standInJSON(stdout, map[string]any{"v": 1, "wait": map[string]any{"id": a.Wait.ID}})
		return 0, true
	case "wait clear":
		if a.Wait == nil {
			standInJSON(stdout, map[string]any{"v": 1})
			return 0, false
		}
		a.Wait = nil
		standInJSON(stdout, map[string]any{"v": 1})
		return 0, true
	case "attempt":
		a.Seq++
		id := "a" + strconv.Itoa(a.Seq)
		standInJSON(stdout, map[string]any{"v": 1, "session": a.Name, "decision": map[string]any{"id": id, "session": map[string]string{"id": a.UUID}}})
		return 0, true
	case "escalate":
		if flagArg(args, "--basis") == "" {
			return standInRefusal(stdout, "attempt_required", "basis", "a need to a person cites an attempt", 2), false
		}
		open := 0
		for _, n := range a.Needs {
			if n.State == "open" {
				open++
			}
		}
		if open >= standInMaxOpenNeeds {
			return standInRefusal(stdout, "invalid_decision", "subject.recipient", "the person has too many open needs", 2), false
		}
		file := flagArg(args, "--need-file")
		body, err := os.ReadFile(file)
		if err != nil {
			return standInRefusal(stdout, "invalid_need_file", "need-file", "the need file can't be read", 2), false
		}
		var nf struct {
			Kind string `json:"need_kind"`
		}
		_ = json.Unmarshal(body, &nf)
		a.Seq++
		n := &standInNeed{ID: "d" + strconv.Itoa(a.Seq), Kind: nf.Kind, Question: subjectArg(args, "question"),
			Text: subjectArg(args, "text"), State: "open", NeedFile: string(body)}
		a.Needs = append(a.Needs, n)
		standInJSON(stdout, map[string]any{"v": 1, "session": a.Name, "decision": map[string]any{"id": n.ID, "session": map[string]string{"id": a.UUID}}})
		return 0, true
	case "decisions answer":
		if len(args) < 4 {
			return standInRefusal(stdout, "invalid_decision", "id", "no need named", 2), false
		}
		var n *standInNeed
		for _, x := range a.Needs {
			if x.ID == args[3] {
				n = x
			}
		}
		if n == nil {
			return standInRefusal(stdout, "invalid_decision", "id", "no such need", 2), false
		}
		if n.State != "open" {
			return standInRefusal(stdout, "invalid_decision", "id", "is already closed ("+n.State+")", 2), false
		}
		n.State = "withdrawn"
		standInJSON(stdout, map[string]any{"v": 1})
		return 0, true
	}
	return standInRefusal(stdout, "unknown_verb", "", "the koto stand-in doesn't know "+verb, 3), false
}

// installKotoStandIn writes the koto script into dir and the stand-in's
// store under home, with koto's own home made too: niwa runs koto from it.
func installKotoStandIn(dir, home string) error {
	bin, err := os.Executable()
	if err != nil {
		return fmt.Errorf("finding the test binary: %w", err)
	}
	if strings.ContainsAny(bin, "'\n") {
		return fmt.Errorf("the test binary's path %q can't be quoted for the koto stand-in", bin)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	// The stand-in runs with an empty PATH. It starts no program, but the
	// test binary it runs does at start-up: godog's builder package runs
	// "go env GOTOOLDIR" when it initializes, and that go command counts
	// itself in Go's telemetry under the scenario's HOME. A koto call that
	// carries PATH, as niwa's "koto version" check does, would then start go
	// and change files no real koto run changes.
	script := "#!/bin/sh\n" + kotoStandInEnv + "=1 PATH= exec '" + bin + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "koto"), []byte(script), 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(home, ".koto"), 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(standInDir(home), "anchors"), 0o755); err != nil {
		return err
	}
	return withStandInLock(home, func() error {
		return writeStandInControl(home, standInControl{Verbs: map[string]standInPlan{}, Probes: map[string]string{}})
	})
}

// reviewOptionMeanings are the options niwa offers on a review need, as koto
// lists a settled one.
var reviewOptionMeanings = map[string]string{"Ready": "confirmed", "Not ready": "declined", "Wrong": "overturned"}

// settleStandInNeed is the stand-in for a person's answer to the need at
// index i (from 0) on anchor: settled with option, which marks every wait
// item it alone kept open met.
func settleStandInNeed(home, anchor string, i int, option string) error {
	meaning, ok := reviewOptionMeanings[option]
	if !ok {
		return fmt.Errorf("%q isn't an option niwa offers", option)
	}
	return editStandInNeed(home, anchor, i, func(n *standInNeed) error {
		if n.State != "open" {
			return fmt.Errorf("need %s is %s, not open", n.ID, n.State)
		}
		n.State, n.Option, n.Meaning = "settled", option, meaning
		return nil
	})
}

// withdrawStandInNeed withdraws the need at index i on anchor, as a
// withdrawal niwa didn't make.
func withdrawStandInNeed(home, anchor string, i int) error {
	return editStandInNeed(home, anchor, i, func(n *standInNeed) error {
		if n.State != "open" {
			return fmt.Errorf("need %s is %s, not open", n.ID, n.State)
		}
		n.State = "withdrawn"
		return nil
	})
}

func editStandInNeed(home, anchor string, i int, edit func(*standInNeed) error) error {
	return withStandInLock(home, func() error {
		a, ok, err := readStandInAnchor(home, anchor)
		if err != nil {
			return err
		}
		if !ok || i < 0 || i >= len(a.Needs) {
			return fmt.Errorf("the stand-in holds no need %d on %s", i+1, anchor)
		}
		if err := edit(a.Needs[i]); err != nil {
			return err
		}
		return writeStandInAnchor(home, a)
	})
}

// setStandInPlan sets the plan for verb.
func setStandInPlan(home, verb string, plan standInPlan) error {
	return withStandInLock(home, func() error {
		c, err := readStandInControl(home)
		if err != nil {
			return err
		}
		if plan == (standInPlan{}) {
			delete(c.Verbs, verb)
		} else {
			c.Verbs[verb] = plan
		}
		return writeStandInControl(home, c)
	})
}

// clearStandInPlans takes every plan away: koto answers every call.
func clearStandInPlans(home string) error {
	return withStandInLock(home, func() error {
		c, err := readStandInControl(home)
		if err != nil {
			return err
		}
		c.Verbs = map[string]standInPlan{}
		return writeStandInControl(home, c)
	})
}

// setStandInProbe makes every call on anchor count the prompts in transcript.
func setStandInProbe(home, anchor, transcript string) error {
	return withStandInLock(home, func() error {
		c, err := readStandInControl(home)
		if err != nil {
			return err
		}
		c.Probes[anchor] = transcript
		return writeStandInControl(home, c)
	})
}
