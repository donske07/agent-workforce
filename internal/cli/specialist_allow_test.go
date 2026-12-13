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

func specialistMCPEnv(t *testing.T) map[string]string {
	t.Helper()
	var config struct {
		MCPServers map[string]struct {
			Env map[string]string `json:"env"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(readFile(t, mcpConfigPath())), &config); err != nil {
		t.Fatal(err)
	}
	return config.MCPServers[product.AgentMCPServerName("qa-programmer")].Env
}

func TestInstallSpecialistAllowListIsWrittenKeptAndCleared(t *testing.T) {
	home := useTempHome(t)
	t.Setenv(agentruntime.EnvRuntime, "")
	opts := claudeOptions(filepath.Join(home, ".claude"))
	rules := []string{"Bash(go test:*)", "Bash(npm run lint)"}

	if err := runInstall(t, opts, "--specialist-allow", rules[0], "--specialist-allow", rules[1]); err != nil {
		t.Fatal(err)
	}
	if got := specialistMCPEnv(t)[agentruntime.EnvClaudeAllowedTools]; got != strings.Join(rules, "\n") {
		t.Fatalf("MCP env allowlist: %q", got)
	}
	manifest, err := loadManifest()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(manifest.SpecialistAllowedTools, rules) {
		t.Fatalf("manifest allowlist: %#v", manifest.SpecialistAllowedTools)
	}

	// A reinstall without the flag keeps the list.
	if err := runInstall(t, opts); err != nil {
		t.Fatal(err)
	}
	if got := specialistMCPEnv(t)[agentruntime.EnvClaudeAllowedTools]; got != strings.Join(rules, "\n") {
		t.Fatalf("reinstall dropped the allowlist: %q", got)
	}

	// An empty value clears it.
	if err := runInstall(t, opts, "--specialist-allow", ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := specialistMCPEnv(t)[agentruntime.EnvClaudeAllowedTools]; ok {
		t.Fatal("allowlist was not cleared from the MCP config")
	}
	if manifest, _ := loadManifest(); len(manifest.SpecialistAllowedTools) != 0 {
		t.Fatalf("allowlist was not cleared from the manifest: %#v", manifest.SpecialistAllowedTools)
	}
}

func TestInstallRejectsBroadSpecialistRulesBeforeWriting(t *testing.T) {
	for _, rule := range []string{"Bash", "Bash(*)", "Bash(sh:*)", "Bash(go test; rm -rf /:*)", "Read"} {
		t.Run(rule, func(t *testing.T) {
			home := useTempHome(t)
			t.Setenv(agentruntime.EnvRuntime, "")
			config := filepath.Join(home, ".claude")
			err := runInstall(t, claudeOptions(config), "--specialist-allow", rule)
			if err == nil || !strings.Contains(err.Error(), "rejected") {
				t.Fatalf("expected %q to be rejected, got %v", rule, err)
			}
			if exists(filepath.Join(config, "agents")) || exists(manifestPath()) {
				t.Fatal("a rejected allowlist must not write anything")
			}
		})
	}
}

func TestInstallSpecialistAllowOnlyForClaude(t *testing.T) {
	home := useTempHome(t)
	t.Setenv(agentruntime.EnvRuntime, "")
	opts := CommonOptions{Runtime: agentruntime.ForgeName, RuntimeConfig: filepath.Join(home, "forge"), RuntimeBin: "/fake/forge", OfficeURL: product.DefaultOfficeURL(), Yes: true}
	err := runInstall(t, opts, "--specialist-allow", "Bash(go test:*)")
	if err == nil || !strings.Contains(err.Error(), "only applies to the claude runtime") {
		t.Fatalf("expected claude-only error, got %v", err)
	}
}

func TestRefusedClaudeInstallWritesNothing(t *testing.T) {
	for name, userFile := range map[string]string{
		"user agent": filepath.Join("agents", "qa-programmer.md"),
		"user skill": filepath.Join("skills", "delegate-to-workforce-experts", "SKILL.md"),
	} {
		t.Run(name, func(t *testing.T) {
			home := useTempHome(t)
			t.Setenv(agentruntime.EnvRuntime, "")
			config := filepath.Join(home, ".claude")
			writeTestFile(t, filepath.Join(config, userFile), "mine\n")

			err := runInstall(t, claudeOptions(config))
			if err == nil || !strings.Contains(err.Error(), "refusing to replace") {
				t.Fatalf("expected refusal, got %v", err)
			}
			entries, _ := os.ReadDir(filepath.Join(config, "agents"))
			for _, entry := range entries {
				if filepath.Join("agents", entry.Name()) != userFile {
					t.Fatalf("refused install left %s behind", entry.Name())
				}
			}
			if readFile(t, filepath.Join(config, userFile)) != "mine\n" {
				t.Fatal("user file was modified")
			}
			if exists(manifestPath()) || exists(mcpConfigPath()) {
				t.Fatal("refused install must not write a manifest or MCP config")
			}
		})
	}
}

func TestClaudeInstallAcceptsIdenticalExistingFile(t *testing.T) {
	home := useTempHome(t)
	t.Setenv(agentruntime.EnvRuntime, "")
	config := filepath.Join(home, ".claude")
	content, err := bundledAgentContent(claudeTarget(config), "qa-programmer")
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(config, "agents", "qa-programmer.md"), string(content))
	if err := runInstall(t, claudeOptions(config)); err != nil {
		t.Fatalf("an identical file should not block the install: %v", err)
	}
}
