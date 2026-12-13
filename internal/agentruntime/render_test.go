package agentruntime

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/donske07/agent-workforce/internal/assets"
	"github.com/donske07/agent-workforce/internal/product"
)

const (
	sourceAgentsDir = "files/source/agents"
	sourceSkillPath = "files/source/skills/delegate-to-workforce-experts/SKILL.md"
)

func renderBundled(t *testing.T, rt Runtime, id string) string {
	t.Helper()
	source, err := assets.Files.ReadFile(path.Join(sourceAgentsDir, id+".md"))
	if err != nil {
		t.Fatal(err)
	}
	out, err := RenderBundledAgent(rt, id, source)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// The Forge rendering of the neutral sources must stay byte-identical to the
// agent and skill files Forge users had before runtimes were introduced
// (kept in testdata/forge), so switching to runtime adapters changes nothing
// for existing Forge installs.
func TestForgeRenderingMatchesPreviousForgeFiles(t *testing.T) {
	for _, id := range product.AgentIDs() {
		want, err := os.ReadFile(filepath.Join("testdata", "forge", "agents", id+".md"))
		if err != nil {
			t.Fatal(err)
		}
		if got := renderBundled(t, Forge(), id); got != string(want) {
			t.Fatalf("Forge rendering of %s differs from the previous Forge file:\n%s", id, firstDifference(got, string(want)))
		}
	}

	source, err := assets.Files.ReadFile(sourceSkillPath)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ExpandTemplate(Forge(), "skill", source)
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(filepath.Join("testdata", "forge", "skills", "delegate-to-workforce-experts", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("Forge rendering of the skill differs from the previous Forge file:\n%s", firstDifference(string(got), string(want)))
	}
}

func TestBundledSourcesCoverRegistry(t *testing.T) {
	entries, err := fs.ReadDir(assets.Files, sourceAgentsDir)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, entry := range entries {
		ids[strings.TrimSuffix(entry.Name(), ".md")] = true
	}
	for _, id := range product.AgentIDs() {
		if !ids[id] {
			t.Fatalf("registry agent %s has no bundled source", id)
		}
		delete(ids, id)
	}
	if len(ids) > 0 {
		t.Fatalf("bundled sources not in registry: %v", ids)
	}
}

func TestClaudeRenderingOfCoordinator(t *testing.T) {
	got := renderBundled(t, Claude(), product.CoordinatorAgentID)
	spec, err := ParseAgent([]byte(got))
	if err != nil {
		t.Fatal(err)
	}
	if spec.ID != product.CoordinatorAgentID {
		t.Fatalf("unexpected name: %q", spec.ID)
	}
	wantTools := []string{"Grep", "Glob", "Read", "WebFetch", "AskUserQuestion", "Skill", "TodoWrite"}
	for _, agent := range product.SpecialistAgents() {
		wantTools = append(wantTools, "mcp__agent-workforce-mcp-"+agent.ID+"__agent_workforce_"+strings.ReplaceAll(agent.ID, "-", "_"))
	}
	if gotTools := toolNames(spec); !reflect.DeepEqual(gotTools, wantTools) {
		t.Fatalf("coordinator tools:\ngot  %v\nwant %v", gotTools, wantTools)
	}
	for _, forbidden := range []string{"Write", "Edit", "Bash", "Agent", "Task"} {
		for _, tool := range toolNames(spec) {
			if tool == forbidden {
				t.Fatalf("coordinator must not get %s", forbidden)
			}
		}
	}
	assertNoForgeLeak(t, "coordinator", got)
	for _, want := range []string{
		"`TodoWrite`",
		"`mcp__agent-workforce-mcp-frontend-programmer__agent_workforce_frontend_programmer`",
		"Never use native Claude Code subagent delegation",
		"so Claude Code yields the turn properly",
		"a shell command (build, test, install, formatter) runs only if the user's Claude Code settings permit it",
		"When a specialist result includes BLOCKED_COMMANDS or BLOCKED_BY_PERMISSIONS",
		"Never report a build, test, or install as done or passing unless a specialist result says it ran and passed",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("Claude coordinator missing %q", want)
		}
	}
	if strings.Contains(got, "have tools to write code, edit files, run commands") {
		t.Fatal("Claude coordinator must not promise that specialists can run any command")
	}
}

func TestClaudeRenderingOfSpecialistsAndSkill(t *testing.T) {
	for _, agent := range product.SpecialistAgents() {
		got := renderBundled(t, Claude(), agent.ID)
		spec, err := ParseAgent([]byte(got))
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"Read", "Write", "Grep", "Glob", "Edit", "Bash", "WebFetch", "TodoWrite"}
		if gotTools := toolNames(spec); !reflect.DeepEqual(gotTools, want) {
			t.Fatalf("%s tools:\ngot  %v\nwant %v", agent.ID, gotTools, want)
		}
		if !strings.HasPrefix(got, "---\nname: "+agent.ID+"\ndescription: ") {
			t.Fatalf("%s frontmatter:\n%s", agent.ID, got[:200])
		}
		assertNoForgeLeak(t, agent.ID, got)
		for _, want := range []string{
			"when your permissions allow it",
			"do not retry it or work around it",
			"BLOCKED_COMMANDS",
			"`not run (blocked)`",
		} {
			if !strings.Contains(got, want) {
				t.Fatalf("%s missing permission guidance %q", agent.ID, want)
			}
		}
		if strings.Contains(got, "- Validate changes with relevant tests, builds, or diagnostics.\n") {
			t.Fatalf("%s still asks for unconditional validation", agent.ID)
		}
	}
	source, err := assets.Files.ReadFile(sourceSkillPath)
	if err != nil {
		t.Fatal(err)
	}
	skill, err := ExpandTemplate(Claude(), "skill", source)
	if err != nil {
		t.Fatal(err)
	}
	assertNoForgeLeak(t, "skill", string(skill))
	if !strings.Contains(string(skill), "only when the user's Claude Code settings permit those commands") {
		t.Fatal("Claude skill must make specialist validation conditional on permissions")
	}
	if !strings.HasPrefix(string(skill), "---\nname: delegate-to-workforce-experts\ndescription: Use when a default Claude Code agent") {
		t.Fatalf("unexpected skill frontmatter:\n%s", string(skill)[:200])
	}
}

func TestClaudeRenderQuotesUnsafeDescriptions(t *testing.T) {
	out, err := Claude().RenderAgent(AgentSpec{ID: "x-agent", Description: "Does things: carefully", Tools: []Tool{{Name: "read", Capability: CapRead}}, Body: "\nbody\n"})
	if err != nil {
		t.Fatal(err)
	}
	want := "---\nname: x-agent\ndescription: \"Does things: carefully\"\ntools: Read\n---\n\nbody\n"
	if string(out) != want {
		t.Fatalf("got %q want %q", out, want)
	}
}

func TestForgeKeepsNativeCustomAgentsVerbatim(t *testing.T) {
	native := "---\nid: my-agent\ntitle: Mine\ndescription: Custom.\nmodel: some-model\ntools:\n  - read\n  - fs_search\n  - sem_search\n---\n\nBody\n"
	out, err := RenderCustomAgent(Forge(), []byte(native))
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != native {
		t.Fatalf("Forge-native custom agent was rewritten:\n%s", out)
	}
}

func TestCustomAgentsConvertBetweenRuntimes(t *testing.T) {
	forgeNative := "---\nid: my-agent\ntitle: Mine\ndescription: Custom.\ntools:\n  - read\n  - fs_search\n  - sem_search\n  - patch\n  - multi_patch\n---\n\nBody\n"
	claudeOut, err := RenderCustomAgent(Claude(), []byte(forgeNative))
	if err != nil {
		t.Fatal(err)
	}
	if want := "---\nname: my-agent\ndescription: Custom.\ntools: Read, Grep, Glob, Edit\n---\n\nBody\n"; string(claudeOut) != want {
		t.Fatalf("Forge to Claude:\ngot  %q\nwant %q", claudeOut, want)
	}

	// A Claude-format override (what `agents edit` writes when Claude is the
	// runtime) round-trips and converts to Forge.
	again, err := RenderCustomAgent(Claude(), claudeOut)
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != string(claudeOut) {
		t.Fatalf("Claude rendering is not stable:\n%s", again)
	}
	forgeOut, err := RenderCustomAgent(Forge(), claudeOut)
	if err != nil {
		t.Fatal(err)
	}
	if want := "---\nid: my-agent\ndescription: Custom.\ntools:\n  - read\n  - fs_search\n  - patch\n  - multi_patch\n---\n\nBody\n"; string(forgeOut) != want {
		t.Fatalf("Claude to Forge:\ngot  %q\nwant %q", forgeOut, want)
	}
}

func TestParseAgentKeepsUnknownToolsAndReportsThem(t *testing.T) {
	spec, err := ParseAgent([]byte("---\nname: a-b\ndescription: d\ntools: Read, NotebookEdit\n---\nbody"))
	if err != nil {
		t.Fatal(err)
	}
	if got := spec.UnknownTools(); !reflect.DeepEqual(got, []string{"NotebookEdit"}) {
		t.Fatalf("unknown tools: %v", got)
	}
	out, err := Claude().RenderAgent(spec)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "tools: Read, NotebookEdit\n") {
		t.Fatalf("unknown tool not passed through:\n%s", out)
	}
}

func TestParseAgentRejectsMissingFrontmatter(t *testing.T) {
	if _, err := ParseAgent([]byte("# no frontmatter")); err == nil {
		t.Fatal("expected an error")
	}
	if _, err := ParseAgent([]byte("---\nid: x\n")); err == nil {
		t.Fatal("expected an error for unterminated frontmatter")
	}
}

func TestRuntimeRegistry(t *testing.T) {
	if got := Names(); !reflect.DeepEqual(got, []string{"claude", "forge"}) {
		t.Fatalf("names: %v", got)
	}
	if _, err := Get("vim"); err == nil || !strings.Contains(err.Error(), "claude, forge") {
		t.Fatalf("unexpected error: %v", err)
	}
	t.Setenv(EnvRuntime, "")
	rt, err := FromEnv()
	if err != nil || rt.Name() != ForgeName {
		t.Fatalf("default runtime: %v %v", rt, err)
	}
	t.Setenv(EnvRuntime, "Claude")
	rt, err = FromEnv()
	if err != nil || rt.Name() != ClaudeName {
		t.Fatalf("env runtime: %v %v", rt, err)
	}
}

func TestResolveSpecialistBinPrecedence(t *testing.T) {
	t.Setenv(EnvRuntimeBin, "")
	t.Setenv(legacyForgeBinEnv, "/legacy/forge")
	t.Setenv("FORGE_BIN", "/env/forge")
	if got, _ := ResolveSpecialistBin(Forge()); got != "/legacy/forge" {
		t.Fatalf("legacy forge bin: %s", got)
	}
	t.Setenv("CLAUDE_BIN", "/env/claude")
	if got, _ := ResolveSpecialistBin(Claude()); got != "/env/claude" {
		t.Fatalf("claude must ignore the legacy forge variable: %s", got)
	}
	t.Setenv(EnvRuntimeBin, "/explicit")
	if got, _ := ResolveSpecialistBin(Claude()); got != "/explicit" {
		t.Fatalf("explicit runtime bin: %s", got)
	}
}

func TestLaunchArguments(t *testing.T) {
	servers := []string{"agent-workforce-mcp-qa-programmer", "agent-workforce-mcp-backend-programmer"}
	if got := Forge().CoordinatorArgs("coordinator", "/cfg.json", servers, []string{"-p", "x"}); !reflect.DeepEqual(got, []string{"--agent", "coordinator", "-p", "x"}) {
		t.Fatalf("forge coordinator args: %v", got)
	}
	if got := Claude().CoordinatorArgs("coordinator", "", servers, nil); !reflect.DeepEqual(got, []string{"--agent", "coordinator"}) {
		t.Fatalf("claude coordinator args without config: %v", got)
	}
	allow := "mcp__agent-workforce-mcp-qa-programmer,mcp__agent-workforce-mcp-backend-programmer"
	for _, tc := range []struct {
		name  string
		extra []string
		want  []string
	}{
		{"interactive keeps approval prompts", []string{"--model", "opus"}, []string{"--model", "opus"}},
		{"print mode pre-approves specialists", []string{"-p", "x"}, []string{"-p", "x", "--allowedTools", allow}},
		{"long print flag", []string{"x", "--print"}, []string{"x", "--print", "--allowedTools", allow}},
		{"own allowedTools wins", []string{"-p", "x", "--allowedTools", "Read"}, []string{"-p", "x", "--allowedTools", "Read"}},
		{"own allowed-tools= wins", []string{"-p", "--allowed-tools=Read", "x"}, []string{"-p", "--allowed-tools=Read", "x"}},
		{"-p after -- is not a flag", []string{"--", "-p"}, []string{"--", "-p"}},
	} {
		got := Claude().CoordinatorArgs("coordinator", "/cfg.json", servers, tc.extra)
		want := append([]string{"--agent", "coordinator", "--mcp-config", "/cfg.json"}, tc.want...)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s:\ngot  %v\nwant %v", tc.name, got, want)
		}
	}

	t.Setenv(EnvClaudePermissionMode, "")
	got := Claude().SpecialistArgs("qa-programmer", "Task:\nx")
	want := []string{"--agent", "qa-programmer", "--output-format", "stream-json", "--verbose", "--permission-mode", "acceptEdits", "--no-session-persistence", "-p", "Task:\nx"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("claude specialist args:\ngot  %v\nwant %v", got, want)
	}
	t.Setenv(EnvClaudePermissionMode, "dontAsk")
	if got := Claude().SpecialistArgs("qa-programmer", "x"); got[6] != "dontAsk" {
		t.Fatalf("permission mode override ignored: %v", got)
	}

	if got := SpecialistDisplayCommand(Forge(), "qa-programmer", "Task:\nx"); got != `forge --agent qa-programmer -p "Task:\nx"` {
		t.Fatalf("forge display command: %s", got)
	}
	if got := SpecialistDisplayCommand(Claude(), "qa-programmer", "Task:\nx"); !strings.HasPrefix(got, "claude --agent qa-programmer --output-format stream-json") || !strings.HasSuffix(got, ` -p "Task:\nx"`) {
		t.Fatalf("claude display command: %s", got)
	}
}

func toolNames(spec AgentSpec) []string {
	out := []string{}
	for _, tool := range spec.Tools {
		out = append(out, tool.Name)
	}
	return out
}

func assertNoForgeLeak(t *testing.T, name, content string) {
	t.Helper()
	for _, forbidden := range []string{"Forge", "sem_search", "fs_search", "followup", "todo_write", "mcp_agent_workforce_mcp_", "{{", "}}"} {
		if strings.Contains(content, forbidden) {
			t.Fatalf("Claude rendering of %s contains %q", name, forbidden)
		}
	}
}

func firstDifference(got, want string) string {
	gotLines, wantLines := strings.Split(got, "\n"), strings.Split(want, "\n")
	for i := 0; i < len(gotLines) || i < len(wantLines); i++ {
		var g, w string
		if i < len(gotLines) {
			g = gotLines[i]
		}
		if i < len(wantLines) {
			w = wantLines[i]
		}
		if g != w {
			return "line " + itoa(i+1) + ":\n got:  " + g + "\n want: " + w
		}
	}
	return "(no line difference; trailing bytes differ)"
}

func itoa(n int) string {
	digits := ""
	for n > 0 {
		digits = string(rune('0'+n%10)) + digits
		n /= 10
	}
	if digits == "" {
		return "0"
	}
	return digits
}
