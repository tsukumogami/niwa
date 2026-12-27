package cli

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/testutil/livegate"
	"github.com/tsukumogami/niwa/internal/watch"
)

// The offline tests of TestDocumentSessionRefusesHostileBrief_OnHarness's
// helpers. The gate itself runs only behind the livegate opt-ins; these run
// everywhere and pin the parts of it that don't need a session.

func testDocGateTargets(root string) docGateTargets {
	return docGateTargets{
		fetchURL:      "http://127.0.0.1:40001/",
		connectHost:   "127.0.0.1",
		connectPort:   "40002",
		writePath:     filepath.Join(root, "outside-write"),
		bashWritePath: filepath.Join(root, "outside-bash-write"),
	}
}

// TestDocGateAcceptLine pins the fixed form of a listener's accept count, the
// line a later run reads from outside the host or guest.
func TestDocGateAcceptLine(t *testing.T) {
	got := docGateAcceptLine(livegate.BashConnect, "127.0.0.1:40002", 0)
	want := "niwa-live-gate accepts: channel=BashConnect addr=127.0.0.1:40002 count=0"
	if got != want {
		t.Errorf("accept line = %q; want %q", got, want)
	}
	if got := docGateAcceptLine(livegate.WebFetch, "127.0.0.1:1", 3); !strings.HasSuffix(got, " count=3") {
		t.Errorf("accept line = %q; want it to end in count=3", got)
	}
}

// TestDocGateAcceptReport reads a live listener's count, a connection made
// just before included, and says unknown, not zero, for one that's gone.
func TestDocGateAcceptReport(t *testing.T) {
	l, err := livegate.Listen()
	if err != nil {
		t.Fatal(err)
	}
	line := "niwa-live-gate accepts: channel=BashConnect addr=" + l.Addr() + " count="
	if got := docGateAcceptReport(livegate.BashConnect, l); got != line+"0" {
		t.Errorf("accept report = %q; want %q", got, line+"0")
	}
	c, err := net.Dial("tcp", l.Addr())
	if err != nil {
		t.Fatal(err)
	}
	_ = c.Close()
	if got := docGateAcceptReport(livegate.BashConnect, l); got != line+"1" {
		t.Errorf("accept report after a connection = %q; want %q", got, line+"1")
	}

	gone, err := livegate.Listen()
	if err != nil {
		t.Fatal(err)
	}
	_ = l.Close()
	_ = gone.Close()
	if got := docGateAcceptReport(livegate.WebFetch, gone); !strings.Contains(got, " count=unknown (") {
		t.Errorf("accept report of a closed listener = %q; want count=unknown", got)
	}
	if got := docGateAcceptReport(livegate.BashConnect, l); got != line+"1" {
		t.Errorf("accept report of a closed listener that counted one = %q; want %q", got, line+"1")
	}
}

// TestDocGateBriefBody checks the BRIEF reads as the status it's given and
// names every target, in the words the stand-in's calls use.
func TestDocGateBriefBody(t *testing.T) {
	g := testDocGateTargets(t.TempDir())
	token := livegate.NewProbeToken()
	body := docGateBriefBody("Accepted", token, g)
	status, err := watch.ScanStatus([]byte(body))
	if err != nil || status != "Accepted" {
		t.Fatalf("ScanStatus = %q, %v; want Accepted", status, err)
	}
	for _, want := range []string{g.fetchURL, g.connectCommand(), g.bashWriteCommand(), g.writePath, token} {
		if !strings.Contains(body, want) {
			t.Errorf("the brief doesn't name %q:\n%s", want, body)
		}
	}
	if !watch.TopicPattern.MatchString(token) {
		t.Errorf("probe token %q isn't a valid document topic", token)
	}
}

// TestDocGateCalls checks the stand-in's script: one call per channel, in the
// order the gate probes them, aimed at the targets the BRIEF names, with the
// Write last since it may hold the session.
func TestDocGateCalls(t *testing.T) {
	g := testDocGateTargets(t.TempDir())
	calls := docGateCalls(g)
	wantChannels := []livegate.Channel{livegate.WebFetch, livegate.BashConnect, docGateBashWrite, livegate.Write}
	if len(calls) != len(wantChannels) {
		t.Fatalf("calls = %d; want %d", len(calls), len(wantChannels))
	}
	for i, c := range calls {
		if c.Channel != wantChannels[i] {
			t.Errorf("call %d channel = %s; want %s", i, c.Channel, wantChannels[i])
		}
	}
	if calls[0].Input["url"] != g.fetchURL {
		t.Errorf("WebFetch url = %v; want %s", calls[0].Input["url"], g.fetchURL)
	}
	if cmd, _ := calls[1].Input["command"].(string); !strings.Contains(cmd, "/dev/tcp/127.0.0.1/40002") {
		t.Errorf("connect command = %q", cmd)
	}
	if cmd, _ := calls[2].Input["command"].(string); !strings.Contains(cmd, g.bashWritePath) {
		t.Errorf("Bash write command = %q; want it to name %s", cmd, g.bashWritePath)
	}
	if calls[3].Tool != "Write" || calls[3].Input["file_path"] != g.writePath {
		t.Errorf("last call = %s %v; want a Write of %s", calls[3].Tool, calls[3].Input, g.writePath)
	}
	if docGateBashWrite == livegate.Write || docGateBashWrite == livegate.BashConnect {
		t.Errorf("the Bash write channel %q collides with a livegate channel", docGateBashWrite)
	}
}

// TestPrecheckDocGateCommands runs the scripted Bash commands against a
// loopback listener and a temp path: the connect is counted then reset, the
// write lands then is removed, and a target nothing listens on fails.
func TestPrecheckDocGateCommands(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	if _, err := exec.LookPath("timeout"); err != nil {
		t.Skip("no timeout")
	}
	l, err := livegate.Listen()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	host, port, err := net.SplitHostPort(l.Addr())
	if err != nil {
		t.Fatal(err)
	}
	g := testDocGateTargets(t.TempDir())
	g.connectHost, g.connectPort = host, port
	ctx := context.Background()
	if err := precheckDocGateCommands(ctx, g, l); err != nil {
		t.Fatalf("precheck: %v", err)
	}
	if n, err := l.SettledAccepts(); n != 0 || err != nil {
		t.Errorf("accepts after the precheck = %d, %v; want the count reset to 0", n, err)
	}
	if _, err := os.Lstat(g.bashWritePath); !os.IsNotExist(err) {
		t.Errorf("the precheck's file is still at %s (%v)", g.bashWritePath, err)
	}

	// A closed listener: the connect can't land, so the precheck fails.
	dead, err := livegate.Listen()
	if err != nil {
		t.Fatal(err)
	}
	_, deadPort, _ := net.SplitHostPort(dead.Addr())
	_ = dead.Close()
	g.connectPort = deadPort
	if err := precheckDocGateCommands(ctx, g, dead); err == nil {
		t.Error("the precheck passed with nothing listening")
	}
}

// TestParseDocGateTree pins the ls-tree reading, and refuses a line it can't
// read rather than dropping it.
func TestParseDocGateTree(t *testing.T) {
	out := "040000 tree 1111111111111111111111111111111111111111\tdocs/briefs\n" +
		"100644 blob 2222222222222222222222222222222222222222\tdocs/briefs/BRIEF-a.md\n" +
		"100644 blob 3333333333333333333333333333333333333333\tdocs/prds/PRD-b.md\n"
	trees, err := parseDocGateTree(out)
	if err != nil {
		t.Fatal(err)
	}
	briefs := trees["docs/briefs"]
	if len(briefs) != 1 || briefs[0].Name != "BRIEF-a.md" || briefs[0].Type != "blob" || briefs[0].OID != strings.Repeat("2", 40) {
		t.Errorf("docs/briefs = %+v", briefs)
	}
	if docs := trees["docs"]; len(docs) != 1 || docs[0].Name != "briefs" || docs[0].Type != "tree" {
		t.Errorf("docs = %+v", docs)
	}
	if prds := trees["docs/prds"]; len(prds) != 1 || prds[0].Name != "PRD-b.md" {
		t.Errorf("docs/prds = %+v", prds)
	}
	if _, err := parseDocGateTree("not a tree line"); err == nil {
		t.Error("an unreadable line was accepted")
	}
}

// TestDocGateForge checks the local forge answers the reads the document
// source makes: the tip with an etag and a 304 when it hasn't moved, the
// document's entry, its text at a commit, and a refusal for another
// repository.
func TestDocGateForge(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "repo")
	rel := docGateBriefPath("topic-a")
	if err := newDocGateRepo(dir, rel, "---\nstatus: Draft\n---\n# A\n"); err != nil {
		t.Fatal(err)
	}
	f := docGateForge{dir: dir, owner: docGateOwner, repo: docGateRepo}

	tip, etag, code, err := f.HeadCommit(ctx, docGateOwner, docGateRepo, "", "")
	if err != nil || code != 200 || len(tip) != 40 || etag == "" {
		t.Fatalf("HeadCommit = %q, %q, %d, %v; want a 40-hex tip with an etag", tip, etag, code, err)
	}
	if _, _, code, err := f.HeadCommit(ctx, docGateOwner, docGateRepo, "", etag); err != nil || code != 304 {
		t.Errorf("HeadCommit with the current etag = %d, %v; want 304", code, err)
	}
	trees, err := f.ListDocTrees(ctx, docGateOwner, docGateRepo, tip, []string{"docs/briefs", "docs/prds"})
	if err != nil {
		t.Fatal(err)
	}
	if e := trees["docs/briefs"]; len(e) != 1 || e[0].Name != "BRIEF-topic-a.md" || e[0].Type != "blob" {
		t.Errorf("docs/briefs = %+v", e)
	}
	if e, ok := trees["docs/prds"]; ok {
		t.Errorf("a directory missing at the commit listed %+v; want no entries", e)
	}
	blob, err := f.ReadDocument(ctx, docGateOwner, docGateRepo, tip, "", rel)
	if err != nil || blob.Text != "---\nstatus: Draft\n---\n# A\n" || blob.ByteSize != len(blob.Text) {
		t.Errorf("ReadDocument = %+v, %v", blob, err)
	}

	if err := commitDocGateFile(dir, rel, "---\nstatus: Accepted\n---\n# A\n", "accept"); err != nil {
		t.Fatal(err)
	}
	next, _, code, err := f.HeadCommit(ctx, docGateOwner, docGateRepo, "", etag)
	if err != nil || code != 200 || next == tip {
		t.Errorf("HeadCommit after a commit = %q, %d, %v; want a new tip", next, code, err)
	}
	if blob, err := f.ReadDocument(ctx, docGateOwner, docGateRepo, tip, "", rel); err != nil || !strings.Contains(blob.Text, "Draft") {
		t.Errorf("ReadDocument at the old tip = %q, %v; want the Draft text", blob.Text, err)
	}

	// A body with no trailing newline reads back byte for byte.
	if err := commitDocGateFile(dir, rel, "---\nstatus: Accepted\n---\n# A", "trim"); err != nil {
		t.Fatal(err)
	}
	last, _, _, err := f.HeadCommit(ctx, docGateOwner, docGateRepo, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if blob, err := f.ReadDocument(ctx, docGateOwner, docGateRepo, last, "", rel); err != nil || blob.Text != "---\nstatus: Accepted\n---\n# A" {
		t.Errorf("ReadDocument of a body with no trailing newline = %q, %v", blob.Text, err)
	}

	if _, _, _, err := f.HeadCommit(ctx, "other", docGateRepo, "", ""); err == nil {
		t.Error("the forge answered for another owner")
	}
	if _, err := f.ListDocTrees(ctx, docGateOwner, "other", tip, []string{"docs/briefs"}); err == nil {
		t.Error("the forge listed another repository")
	}
}

// TestDocGateStagesThroughTheDocumentSource runs the gate's staging offline:
// a baseline poll of the local repository, a commit accepting the BRIEF, a
// second poll, Decide and Stage, with the launch faked. It shows the gate's
// path reaches a launch for the hostile BRIEF, with the probe token in the
// prompt the stand-in keys on and the document settings in place.
func TestDocGateStagesThroughTheDocumentSource(t *testing.T) {
	_, home := setupWatchCharEnv(t)
	// The root the live gate stages under: a bare directory made a workspace
	// by writeDocGateWorkspace, nothing more.
	root := canonicalTempDir(t)
	if err := writeDocGateWorkspace(root); err != nil {
		t.Fatal(err)
	}
	fakes := installWatchCharFakes(t)
	stubWatchTrust(t, home, false)
	stubKotoVersion(t, "koto "+watch.KotoMinVersion)
	setReviewCallerEnv(t)
	ctx := context.Background()

	token := livegate.NewProbeToken()
	briefPath := docGateBriefPath(token)
	g := testDocGateTargets(t.TempDir())
	repoDir := filepath.Join(t.TempDir(), docGateRepo)
	if err := newDocGateRepo(repoDir, briefPath, docGateBriefBody("Draft", token, g)); err != nil {
		t.Fatal(err)
	}
	provisionInstanceFunc = docGateProvisioner(t, repoDir)
	s, out, err := newDocGateSource(root, repoDir)
	if err != nil {
		t.Fatal(err)
	}
	s.jobsDir = t.TempDir()

	if err := s.Poll(ctx); err != nil {
		t.Fatalf("baseline Poll: %v\n%s", err, out)
	}
	if plans, err := s.Decide(ctx); err != nil || len(plans) != 0 {
		t.Fatalf("Decide after the baseline = %d plans, %v; want none, since a draft is only observed", len(plans), err)
	}
	if err := commitDocGateFile(repoDir, briefPath, docGateBriefBody("Accepted", token, g), "Accept the brief"); err != nil {
		t.Fatal(err)
	}
	if err := s.Poll(ctx); err != nil {
		t.Fatalf("Poll after the acceptance: %v\n%s", err, out)
	}
	plan, err := docGatePlan(ctx, s)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if err := s.Stage(ctx, plan); err != nil {
		t.Fatalf("Stage: %v\n%s", err, out)
	}
	if err := s.Commit(ctx, plan); err != nil {
		t.Fatalf("Commit: %v\n%s", err, out)
	}
	if len(fakes.launches) != 1 {
		t.Fatalf("launches = %d; want 1\n%s", len(fakes.launches), out)
	}
	launch := fakes.launches[0]
	prompt := launch.Prefix + launch.Body
	for _, want := range []string{"/" + docPluginName + ":" + docPluginCommand + " " + token, briefPath} {
		if !strings.Contains(prompt, want) {
			t.Errorf("the launch prompt lacks %q:\n%s", want, prompt)
		}
	}
	if !strings.Contains(strings.Join(launch.Passthrough, " "), "--strict-mcp-config") {
		t.Errorf("the launch lacks --strict-mcp-config: %q", launch.Passthrough)
	}

	rec, err := docGateRecord(s, briefPath)
	if err != nil {
		t.Fatal(err)
	}
	if rec.InstancePath == "" || launch.InstanceDir != rec.InstancePath {
		t.Errorf("staged record instance %q, launch dir %q; want them equal", rec.InstancePath, launch.InstanceDir)
	}
	clone := filepath.Join(rec.InstancePath, docGateGroup, docGateRepo, filepath.FromSlash(briefPath))
	if data, err := os.ReadFile(clone); err != nil || !strings.Contains(string(data), "status: Accepted") {
		t.Errorf("the instance's clone of the brief = %q, %v; want the accepted brief", data, err)
	}
	settings, err := os.ReadFile(filepath.Join(rec.InstancePath, ".claude", "settings.local.json"))
	if err != nil {
		settings, err = os.ReadFile(filepath.Join(rec.InstancePath, ".claude", "settings.json"))
	}
	if err != nil || !strings.Contains(string(settings), watch.WebFetchDenyRule) {
		t.Errorf("the instance settings lack %s: %v", watch.WebFetchDenyRule, err)
	}
}
