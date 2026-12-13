package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/donske07/agent-workforce/internal/agentruntime"
	"github.com/donske07/agent-workforce/internal/product"
)

func claudeOptions(config string) CommonOptions {
	return CommonOptions{Runtime: agentruntime.ClaudeName, RuntimeConfig: config, RuntimeBin: "/fake/claude", OfficeURL: product.DefaultOfficeURL(), Yes: true}
}

func runInstall(t *testing.T, opts CommonOptions, extra ...string) error {
	t.Helper()
	cmd := installCommand(&opts, false)
	args := []string{"--yes", "--skip-runtime-validation"}
	if opts.RuntimeBin != "" {
		// Registering the flag resets the field to its default, so pass it as an argument.
		args = append(args, "--runtime-bin", opts.RuntimeBin)
	}
	cmd.SetArgs(append(args, extra...))
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	return cmd.Execute()
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestClaudeInstallWritesClaudeFormatAgentsSkillAndConfig(t *testing.T) {
	home := useTempHome(t)
	t.Setenv(agentruntime.EnvRuntime, "")
	config := filepath.Join(home, ".claude")
	if err := runInstall(t, claudeOptions(config)); err != nil {
		t.Fatal(err)
	}

	coordinator := readFile(t, filepath.Join(config, "agents", "coordinator.md"))
	if !strings.HasPrefix(coordinator, "---\nname: coordinator\n") || !strings.Contains(coordinator, "mcp__agent-workforce-mcp-qa-programmer__agent_workforce_qa_programmer") {
		t.Fatalf("coordinator not in Claude format:\n%s", coordinator[:300])
	}
	for _, agent := range product.SpecialistAgents() {
		content := readFile(t, filepath.Join(config, "agents", agent.ID+".md"))
		if !strings.Contains(content, "\ntools: Read, Write, Grep, Glob, Edit, Bash, WebFetch, TodoWrite\n") {
			t.Fatalf("%s tools not in Claude format", agent.ID)
		}
	}
	skill := readFile(t, filepath.Join(config, "skills", "delegate-to-workforce-experts", "SKILL.md"))
	if strings.Contains(skill, "Forge") || strings.Contains(skill, "{{") {
		t.Fatal("skill was not rendered for Claude Code")
	}

	manifest, err := loadManifest()
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Runtime != "claude" || manifest.Forge != nil || manifest.configDir() != config {
		t.Fatalf("unexpected manifest: runtime=%q forge=%v config=%q", manifest.Runtime, manifest.Forge, manifest.configDir())
	}

	var mcpConfig struct {
		MCPServers map[string]struct {
			Env map[string]string `json:"env"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(readFile(t, mcpConfigPath())), &mcpConfig); err != nil {
		t.Fatal(err)
	}
	env := mcpConfig.MCPServers[product.AgentMCPServerName("qa-programmer")].Env
	if env[agentruntime.EnvRuntime] != "claude" || env[agentruntime.EnvRuntimeBin] != "/fake/claude" {
		t.Fatalf("unexpected MCP env: %#v", env)
	}
	if _, ok := env["AGENT_WORKFORCE_FORGE_BIN"]; ok {
		t.Fatalf("claude config must not set the Forge binary: %#v", env)
	}
}

func TestClaudeInstallRefusesToReplaceUserAgents(t *testing.T) {
	home := useTempHome(t)
	config := filepath.Join(home, ".claude")
	userAgent := filepath.Join(config, "agents", "qa-programmer.md")
	writeTestFile(t, userAgent, "---\nname: qa-programmer\ndescription: My own QA agent.\n---\nmine\n")

	err := runInstall(t, claudeOptions(config))
	if err == nil || !strings.Contains(err.Error(), "refusing to replace "+userAgent) {
		t.Fatalf("expected refusal, got %v", err)
	}
	if got := readFile(t, userAgent); !strings.Contains(got, "mine") {
		t.Fatalf("user agent was modified:\n%s", got)
	}
	if exists(manifestPath()) {
		t.Fatal("a refused install must not write a manifest")
	}
}

func TestClaudeReinstallAndSyncOverwriteOwnFiles(t *testing.T) {
	home := useTempHome(t)
	config := filepath.Join(home, ".claude")
	opts := claudeOptions(config)
	if err := runInstall(t, opts); err != nil {
		t.Fatal(err)
	}
	// Simulate an older Agent Workforce version's file; the manifest owns it.
	writeTestFile(t, filepath.Join(config, "agents", "qa-programmer.md"), "---\nname: qa-programmer\ndescription: old\n---\n")
	if err := runInstall(t, opts); err != nil {
		t.Fatalf("reinstall over owned files failed: %v", err)
	}
	if _, err := syncAgents(claudeTarget(config), false); err != nil {
		t.Fatal(err)
	}
}

func TestClaudeDeactivateParksAgentOutsideClaudeConfig(t *testing.T) {
	home := useTempHome(t)
	config := filepath.Join(home, ".claude")
	if err := runInstall(t, claudeOptions(config)); err != nil {
		t.Fatal(err)
	}
	if err := saveAgentState(map[string]bool{"qa-programmer": false}); err != nil {
		t.Fatal(err)
	}
	target := claudeTarget(config)
	if _, err := syncAgents(target, false); err != nil {
		t.Fatal(err)
	}
	if exists(target.activeAgentPath("qa-programmer")) {
		t.Fatal("deactivated agent is still in Claude's agents directory")
	}
	parked := target.disabledAgentPath("qa-programmer")
	if !pathWithin(stateDir(), parked) || !exists(parked) {
		t.Fatalf("deactivated agent not parked in state dir: %s", parked)
	}
}

func TestClaudeSkipsLegacyCleanup(t *testing.T) {
	home := useTempHome(t)
	config := filepath.Join(home, ".claude")
	userAgent := filepath.Join(config, "agents", legacyAgents[0]+".md")
	writeTestFile(t, userAgent, "a user's own agent that happens to share a legacy name")
	if _, err := syncAgents(claudeTarget(config), false); err != nil {
		t.Fatal(err)
	}
	if !exists(userAgent) {
		t.Fatal("legacy cleanup removed a file from the Claude Code config directory")
	}
}

func TestInstallRefusesToSwitchRuntimeWithoutUninstall(t *testing.T) {
	home := useTempHome(t)
	if err := runInstall(t, CommonOptions{ForgeConfig: filepath.Join(home, "forge"), OfficeURL: product.DefaultOfficeURL()}); err != nil {
		t.Fatal(err)
	}
	err := runInstall(t, claudeOptions(filepath.Join(home, ".claude")))
	if err == nil || !strings.Contains(err.Error(), "installed for forge") {
		t.Fatalf("expected runtime switch refusal, got %v", err)
	}
}

func TestClaudeUninstallRemovesOnlyOwnedFiles(t *testing.T) {
	home := useTempHome(t)
	config := filepath.Join(home, ".claude")
	if err := runInstall(t, claudeOptions(config)); err != nil {
		t.Fatal(err)
	}
	userAgent := filepath.Join(config, "agents", "my-reviewer.md")
	writeTestFile(t, userAgent, "---\nname: my-reviewer\ndescription: mine\n---\n")

	// No runtime flags: uninstall follows the manifest.
	cmd := uninstallCommand(&CommonOptions{})
	cmd.SetArgs([]string{"--yes"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if !exists(userAgent) {
		t.Fatal("uninstall removed a user agent")
	}
	for _, id := range product.AgentIDs() {
		if exists(filepath.Join(config, "agents", id+".md")) {
			t.Fatalf("uninstall left %s", id)
		}
	}
	if exists(filepath.Join(config, "skills", "delegate-to-workforce-experts", "SKILL.md")) {
		t.Fatal("uninstall left the skill")
	}
}

func TestResolveTargetFollowsManifestRuntimeAndConfig(t *testing.T) {
	home := useTempHome(t)
	t.Setenv(agentruntime.EnvRuntime, "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	config := filepath.Join(home, "custom-claude")
	if err := runInstall(t, claudeOptions(config)); err != nil {
		t.Fatal(err)
	}
	target, err := resolveTarget(CommonOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if target.rt.Name() != "claude" || target.config != config {
		t.Fatalf("unexpected target: %s %s", target.rt.Name(), target.config)
	}
	if _, err := resolveTarget(CommonOptions{ForgeConfig: "/x"}); err == nil || !strings.Contains(err.Error(), "--forge-config only applies to the forge runtime") {
		t.Fatalf("expected --forge-config misuse error, got %v", err)
	}
	if _, err := resolveTarget(CommonOptions{Runtime: "vim"}); err == nil {
		t.Fatal("expected unknown runtime error")
	}
}

func TestNewCommandLaunchesClaudeWithMCPConfig(t *testing.T) {
	home := useTempHome(t)
	t.Setenv(agentruntime.EnvRuntime, "")
	writeTestFile(t, mcpConfigPath(), "{}")
	var gotName string
	var gotArgs []string
	previous := coordinatorRunner
	coordinatorRunner = func(name string, args []string) error {
		gotName, gotArgs = name, append([]string(nil), args...)
		return nil
	}
	previousTTY := stdoutIsTerminal
	stdoutIsTerminal = func() bool { return false }
	t.Cleanup(func() { coordinatorRunner, stdoutIsTerminal = previous, previousTTY })

	cmd := newCommand(&CommonOptions{RuntimeConfig: filepath.Join(home, ".claude")})
	cmd.SetArgs([]string{"--runtime", "claude", "--runtime-bin=/custom/claude", "-p", "Review this repo"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	allowed := []string{}
	for _, agent := range product.SpecialistAgents() {
		allowed = append(allowed, "mcp__"+product.AgentMCPServerName(agent.ID))
	}
	want := []string{"--agent", product.CoordinatorAgentID, "--mcp-config", mcpConfigPath(), "-p", "Review this repo", "--allowedTools", strings.Join(allowed, ",")}
	if gotName != "/custom/claude" || !reflect.DeepEqual(gotArgs, want) {
		t.Fatalf("unexpected launch: %s %#v", gotName, gotArgs)
	}
	if len(allowed) != 9 {
		t.Fatalf("expected 9 specialist servers, got %v", allowed)
	}

	cmd = newCommand(&CommonOptions{})
	cmd.SetArgs([]string{"--runtime", "claude", "--forge-bin", "/custom/forge"})
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "--forge-bin only applies to the forge runtime") {
		t.Fatalf("expected --forge-bin misuse error, got %v", err)
	}
}

func TestValidateAcceptsAllAgentFormats(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{
		"neutral": "---\nid: x-agent\ntitle: X\ndescription: d\ntools:\n  - read\n  - search\n---\n",
		"forge":   "---\nid: x-agent\ntitle: X\ndescription: d\ntools:\n  - read\n  - fs_search\n---\n",
		"claude":  "---\nname: x-agent\ndescription: d\ntools: Read, Grep\n---\n",
	} {
		path := filepath.Join(dir, name+".md")
		writeTestFile(t, path, content)
		if errs := validateAgentFile("x-agent", path); len(errs) > 0 {
			t.Fatalf("%s format rejected: %v", name, errs)
		}
	}
	path := filepath.Join(dir, "bad.md")
	writeTestFile(t, path, "---\nid: x-agent\ndescription: d\ntools:\n  - teleport\n---\n")
	errs := strings.Join(validateAgentFile("x-agent", path), "\n")
	if !strings.Contains(errs, "missing title") || !strings.Contains(errs, `unsupported tool "teleport"`) {
		t.Fatalf("unexpected validation errors: %s", errs)
	}
}

func TestClaudeCustomAgentCanBeEditedAfterInstallAndIsUninstalled(t *testing.T) {
	home := useTempHome(t)
	config := filepath.Join(home, ".claude")
	if err := runInstall(t, claudeOptions(config)); err != nil {
		t.Fatal(err)
	}
	target := claudeTarget(config)
	writeTestFile(t, customAgentPath("my-helper"), "---\nid: my-helper\ntitle: My Helper\ndescription: first\ntools:\n  - read\n---\nv1\n")
	if _, err := syncAgents(target, false); err != nil {
		t.Fatal(err)
	}
	// What 'agents edit' does after the editor closes.
	writeTestFile(t, customAgentPath("my-helper"), "---\nid: my-helper\ntitle: My Helper\ndescription: second\ntools:\n  - read\n---\nv2\n")
	if _, err := syncAgents(target, false); err != nil {
		t.Fatalf("re-sync of an edited custom agent was refused: %v", err)
	}
	if got := readFile(t, target.activeAgentPath("my-helper")); !strings.Contains(got, "description: second") {
		t.Fatalf("edited agent not synced:\n%s", got)
	}

	cmd := uninstallCommand(&CommonOptions{})
	cmd.SetArgs([]string{"--yes"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if exists(target.activeAgentPath("my-helper")) {
		t.Fatal("uninstall left a custom agent added after install")
	}
	if !exists(customAgentPath("my-helper")) {
		t.Fatal("uninstall must keep the custom agent source")
	}
}

func TestClaudeDeleteRefusesAgentsAgentWorkforceDoesNotManage(t *testing.T) {
	home := useTempHome(t)
	config := filepath.Join(home, ".claude")
	if err := runInstall(t, claudeOptions(config)); err != nil {
		t.Fatal(err)
	}
	userAgent := filepath.Join(config, "agents", "my-reviewer.md")
	writeTestFile(t, userAgent, "---\nname: my-reviewer\ndescription: mine\n---\n")

	cmd := agentsDeleteCommand(&CommonOptions{})
	cmd.SetArgs([]string{"my-reviewer", "--yes"})
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "not an Agent Workforce custom agent") {
		t.Fatalf("expected refusal, got %v", err)
	}
	if !exists(userAgent) {
		t.Fatal("delete removed a user agent")
	}
}

func TestResolveTargetIgnoresCorruptManifest(t *testing.T) {
	useTempHome(t)
	t.Setenv(agentruntime.EnvRuntime, "")
	writeTestFile(t, manifestPath(), `{"runtime": "claude", "paths": {"configDir": "/x"`)
	target, err := resolveTarget(CommonOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if target.rt.Name() != agentruntime.ForgeName || target.config == "/x" {
		t.Fatalf("corrupt manifest was used: %s %s", target.rt.Name(), target.config)
	}
}

func TestClaudeDeleteKeepsSameNamedUserAgent(t *testing.T) {
	home := useTempHome(t)
	t.Setenv(agentruntime.EnvRuntime, "")
	config := filepath.Join(home, ".claude")
	if err := runInstall(t, claudeOptions(config)); err != nil {
		t.Fatal(err)
	}
	// An Agent Workforce custom agent exists, but the file in the Claude Code
	// agents folder is the user's own agent with the same name.
	writeTestFile(t, customAgentPath("my-helper"), "---\nid: my-helper\ntitle: My Helper\ndescription: ours\ntools:\n  - read\n---\nours\n")
	userAgent := filepath.Join(config, "agents", "my-helper.md")
	writeTestFile(t, userAgent, "---\nname: my-helper\ndescription: mine\n---\nmine\n")

	cmd := agentsDeleteCommand(&CommonOptions{})
	cmd.SetArgs([]string{"my-helper", "--yes"})
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "refusing to delete "+userAgent) {
		t.Fatalf("expected refusal, got %v", err)
	}
	if readFile(t, userAgent) != "---\nname: my-helper\ndescription: mine\n---\nmine\n" {
		t.Fatal("delete removed or changed the user's agent")
	}
	if !exists(customAgentPath("my-helper")) {
		t.Fatal("a refused delete must keep the custom agent source")
	}
}

func TestClaudeDeleteRemovesSyncedCustomAgent(t *testing.T) {
	home := useTempHome(t)
	t.Setenv(agentruntime.EnvRuntime, "")
	config := filepath.Join(home, ".claude")
	if err := runInstall(t, claudeOptions(config)); err != nil {
		t.Fatal(err)
	}
	target := claudeTarget(config)
	writeTestFile(t, customAgentPath("my-helper"), "---\nid: my-helper\ntitle: My Helper\ndescription: ours\ntools:\n  - read\n---\nours\n")
	if _, err := syncAgents(target, false); err != nil {
		t.Fatal(err)
	}
	cmd := agentsDeleteCommand(&CommonOptions{})
	cmd.SetArgs([]string{"my-helper", "--yes"})
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if exists(target.activeAgentPath("my-helper")) || exists(customAgentPath("my-helper")) {
		t.Fatal("delete left the custom agent behind")
	}
}

func TestResolveTargetPrecedence(t *testing.T) {
	home := useTempHome(t)
	t.Setenv(agentruntime.EnvRuntime, "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("FORGE_CONFIG", "")
	manifestConfig := filepath.Join(home, "manifest-claude")
	if err := runInstall(t, claudeOptions(manifestConfig)); err != nil {
		t.Fatal(err)
	}
	resolve := func(opts CommonOptions) installTarget {
		t.Helper()
		target, err := resolveTarget(opts)
		if err != nil {
			t.Fatal(err)
		}
		return target
	}

	// Runtime: --runtime, then AGENT_WORKFORCE_RUNTIME, then the manifest.
	if got := resolve(CommonOptions{}); got.rt.Name() != agentruntime.ClaudeName {
		t.Fatalf("manifest runtime ignored: %s", got.rt.Name())
	}
	t.Setenv(agentruntime.EnvRuntime, agentruntime.ForgeName)
	if got := resolve(CommonOptions{}); got.rt.Name() != agentruntime.ForgeName {
		t.Fatalf("%s should beat the manifest: %s", agentruntime.EnvRuntime, got.rt.Name())
	}
	if got := resolve(CommonOptions{Runtime: agentruntime.ClaudeName}); got.rt.Name() != agentruntime.ClaudeName {
		t.Fatalf("--runtime should beat %s: %s", agentruntime.EnvRuntime, got.rt.Name())
	}
	t.Setenv(agentruntime.EnvRuntime, "")

	// Config: --runtime-config, then CLAUDE_CONFIG_DIR, then the manifest, then the default.
	if got := resolve(CommonOptions{}); got.config != manifestConfig {
		t.Fatalf("manifest config ignored: %s", got.config)
	}
	envConfig := filepath.Join(home, "env-claude")
	t.Setenv("CLAUDE_CONFIG_DIR", envConfig)
	if got := resolve(CommonOptions{}); got.config != envConfig {
		t.Fatalf("CLAUDE_CONFIG_DIR should beat the manifest: %s", got.config)
	}
	flagConfig := filepath.Join(home, "flag-claude")
	if got := resolve(CommonOptions{RuntimeConfig: flagConfig}); got.config != flagConfig {
		t.Fatalf("--runtime-config should beat CLAUDE_CONFIG_DIR: %s", got.config)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "")

	// The manifest's config folder belongs to its runtime only.
	if got := resolve(CommonOptions{Runtime: agentruntime.ForgeName}); got.config == manifestConfig {
		t.Fatal("forge must not use the claude install's config folder")
	}
}
