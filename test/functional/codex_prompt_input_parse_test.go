package functional

import (
	"encoding/json"
	"testing"
)

// promptInputJSON wraps a skills block the way `codex debug prompt-input`
// renders it: a list of items whose content carries the text.
func promptInputJSON(t *testing.T, block string) []byte {
	t.Helper()
	raw, err := json.Marshal([]map[string]any{
		{"content": []map[string]string{{"text": "preamble"}}},
		{"content": []map[string]string{{"text": block}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func skillFiles(skills []codexPromptInputSkill) map[string]string {
	out := map[string]string{}
	for _, sk := range skills {
		out[sk.Name] = sk.File
	}
	return out
}

// codex-cli 0.177 prints a skill-roots table and short paths under its keys.
func TestParseCodexPromptInputSkillsExpandsSkillRoots(t *testing.T) {
	block := "<skills_instructions>\n" +
		"## Skills\n" +
		"### Skill roots\n" +
		"- `r0` = `/sandbox/ws/.codex/skills`\n" +
		"- `r1` = `/home/u/.codex/skills/.system`\n" +
		"### Available skills\n" +
		"- imagegen: (file: r1/imagegen/SKILL.md)\n" +
		"- demo:greet: Greet somebody. (file: r0/demo/skills/greet/SKILL.md)\n" +
		"</skills_instructions>"
	skills, err := parseCodexPromptInputSkills(promptInputJSON(t, block))
	if err != nil {
		t.Fatal(err)
	}
	got := skillFiles(skills)
	if len(got) != 2 {
		t.Fatalf("parsed %d skills, want 2 (the root lines are not skills): %v", len(got), got)
	}
	if want := "/sandbox/ws/.codex/skills/demo/skills/greet/SKILL.md"; got["demo:greet"] != want {
		t.Errorf("demo:greet file = %q, want %q", got["demo:greet"], want)
	}
	if want := "/home/u/.codex/skills/.system/imagegen/SKILL.md"; got["imagegen"] != want {
		t.Errorf("imagegen file = %q, want %q", got["imagegen"], want)
	}
}

// Earlier releases print the absolute path on the skill line, with no roots.
func TestParseCodexPromptInputSkillsKeepsAbsolutePaths(t *testing.T) {
	block := "<skills_instructions>\n" +
		"### Available skills\n" +
		"- demo:greet: Greet somebody. (file: /sandbox/ws/.codex/skills/demo/skills/greet/SKILL.md)\n" +
		"</skills_instructions>"
	skills, err := parseCodexPromptInputSkills(promptInputJSON(t, block))
	if err != nil {
		t.Fatal(err)
	}
	if want := "/sandbox/ws/.codex/skills/demo/skills/greet/SKILL.md"; skillFiles(skills)["demo:greet"] != want {
		t.Errorf("demo:greet file = %q, want %q", skillFiles(skills)["demo:greet"], want)
	}
}

// A short path whose key the table never defined is left as printed, so the
// location check fails on it rather than on a guessed expansion.
func TestParseCodexPromptInputSkillsLeavesUnknownRoot(t *testing.T) {
	block := "<skills_instructions>\n" +
		"- `r0` = `/sandbox/ws/.codex/skills`\n" +
		"- demo:greet: (file: r9/demo/skills/greet/SKILL.md)\n" +
		"</skills_instructions>"
	skills, err := parseCodexPromptInputSkills(promptInputJSON(t, block))
	if err != nil {
		t.Fatal(err)
	}
	if want := "r9/demo/skills/greet/SKILL.md"; skillFiles(skills)["demo:greet"] != want {
		t.Errorf("demo:greet file = %q, want %q", skillFiles(skills)["demo:greet"], want)
	}
}

// The plain-resume cell resolves to exactly one policy per Codex release, and
// any other cell is taken literally.
func TestResolvePostureCell(t *testing.T) {
	cases := []struct {
		cell   string
		codex  [3]int
		launch string
		want   string
	}{
		{"read-only", [3]int{0, 177, 3}, "workspace-write", "read-only"},
		{"workspace-write", [3]int{0, 149, 0}, "workspace-write", "workspace-write"},
		{plainResumePostureCell, [3]int{0, 149, 0}, "workspace-write", "read-only"},
		{plainResumePostureCell, [3]int{0, 177, 2}, "workspace-write", "read-only"},
		{plainResumePostureCell, [3]int{0, 177, 3}, "workspace-write", "workspace-write"},
		{plainResumePostureCell, [3]int{1, 0, 0}, "workspace-write", "workspace-write"},
	}
	for _, c := range cases {
		if got := resolvePostureCell(c.cell, c.codex, c.launch); got != c.want {
			t.Errorf("resolvePostureCell(%q, %v, %q) = %q, want %q", c.cell, c.codex, c.launch, got, c.want)
		}
	}
}
