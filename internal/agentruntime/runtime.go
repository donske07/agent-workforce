// Package agentruntime adapts Agent Workforce to the agent CLI that runs the
// coordinator and specialists (ForgeCode, Claude Code). Everything that depends
// on a specific CLI — binary and config locations, agent file format, tool
// names, launch arguments and output parsing — lives behind the Runtime
// interface so the rest of the product stays runtime-neutral.
package agentruntime

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

const (
	// EnvRuntime selects the runtime for the CLI and the MCP server.
	EnvRuntime = "AGENT_WORKFORCE_RUNTIME"
	// EnvRuntimeBin overrides the runtime binary used by the MCP server.
	EnvRuntimeBin = "AGENT_WORKFORCE_RUNTIME_BIN"
	// DefaultName is used when nothing selects a runtime, for compatibility
	// with installs made before runtimes were selectable.
	DefaultName = ForgeName

	// FinalAnswerStartMarker and FinalAnswerEndMarker delimit the specialist's
	// final answer in its output. The MCP server asks for them in the prompt.
	FinalAnswerStartMarker = "AGENT_WORKFORCE_FINAL_START"
	FinalAnswerEndMarker   = "AGENT_WORKFORCE_FINAL_END"

	// MaxOutputChunkSize bounds a single streamed output event.
	MaxOutputChunkSize = 8000
)

// Runtime is one agent CLI that Agent Workforce can install into and drive.
type Runtime interface {
	// Name is the identifier used in flags, env vars and the manifest.
	Name() string
	// Product is the human-readable product name used in agent prompts.
	Product() string
	// Binary is the default executable name looked up on PATH.
	Binary() string
	// BinEnv is the environment variable that overrides the binary path.
	BinEnv() string
	// ConfigEnv is the environment variable that overrides the config directory.
	ConfigEnv() string
	// DefaultConfigDir returns the config directory used when nothing overrides it.
	DefaultConfigDir(home string) string
	// DisabledAgentsDir is where deactivated agent files are parked. It must be a
	// directory the runtime does not load agents from.
	DisabledAgentsDir(configDir, stateDir string) string
	// SharedConfigDir reports whether the config directory also holds the
	// user's own agents and skills, so existing files there must not be
	// overwritten unless Agent Workforce owns them.
	SharedConfigDir() bool
	// SupportsLegacyCleanup reports whether pre-rename Agent Workforce files
	// may exist in this runtime's config directory and should be removed.
	SupportsLegacyCleanup() bool

	// ToolNames maps a neutral capability to this runtime's tool names.
	ToolNames(capability string) []string
	// SpecialistToolName is the tool name the coordinator calls to reach a
	// specialist through its generated MCP server.
	SpecialistToolName(agentID string) string
	// RenderAgent writes an agent definition in this runtime's file format.
	RenderAgent(spec AgentSpec) ([]byte, error)

	// CoordinatorArgs builds the arguments that start a coordinator session.
	// mcpConfigPath is empty when no config was generated. specialistServers
	// names the generated MCP servers in that config; a runtime that cannot ask
	// for tool approval in non-interactive mode may pre-approve them.
	CoordinatorArgs(coordinatorID, mcpConfigPath string, specialistServers, extra []string) []string
	// SpecialistArgs builds the arguments that run one specialist
	// non-interactively with the given prompt.
	SpecialistArgs(agentID, prompt string) []string
	// NewOutputParser returns a parser for one specialist run's output.
	NewOutputParser() OutputParser
}

// SpecialistConfigChecker is implemented by runtimes whose specialist
// settings come from the environment and can be invalid. The MCP server
// refuses to run a specialist while the check fails.
type SpecialistConfigChecker interface {
	CheckSpecialistConfig() error
}

var registry = map[string]Runtime{
	ForgeName:  Forge(),
	ClaudeName: Claude(),
}

// Get returns the runtime with the given name.
func Get(name string) (Runtime, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if rt, ok := registry[name]; ok {
		return rt, nil
	}
	return nil, fmt.Errorf("unknown runtime %q (supported: %s)", name, strings.Join(Names(), ", "))
}

// Names lists the supported runtime names in sorted order.
func Names() []string {
	names := make([]string, 0, len(registry))
	for name := range registry {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// FromEnv returns the runtime selected by AGENT_WORKFORCE_RUNTIME, or the default.
func FromEnv() (Runtime, error) {
	if name := os.Getenv(EnvRuntime); name != "" {
		return Get(name)
	}
	return Get(DefaultName)
}

// ResolveBin returns the runtime binary: the explicit path if given, then the
// runtime's own env var, then a PATH lookup.
func ResolveBin(rt Runtime, explicit string) (string, error) {
	if explicit != "" {
		return explicit, nil
	}
	if env := os.Getenv(rt.BinEnv()); env != "" {
		return env, nil
	}
	return exec.LookPath(rt.Binary())
}

// ResolveSpecialistBin returns the binary the MCP server runs specialists with.
// AGENT_WORKFORCE_RUNTIME_BIN wins; Forge also honours the older
// AGENT_WORKFORCE_FORGE_BIN that existing generated configs contain.
func ResolveSpecialistBin(rt Runtime) (string, error) {
	if value := os.Getenv(EnvRuntimeBin); value != "" {
		return value, nil
	}
	if rt.Name() == ForgeName {
		if value := os.Getenv(legacyForgeBinEnv); value != "" {
			return value, nil
		}
	}
	return ResolveBin(rt, "")
}

// ConfigDir returns the runtime config directory: the explicit path if given,
// then the runtime's env var, then its default under the user's home.
func ConfigDir(rt Runtime, explicit string) string {
	if explicit != "" {
		return explicit
	}
	if env := os.Getenv(rt.ConfigEnv()); env != "" {
		return env
	}
	home, _ := os.UserHomeDir()
	return rt.DefaultConfigDir(home)
}

// AgentsDir is the directory the runtime loads agent definitions from.
func AgentsDir(configDir string) string { return filepath.Join(configDir, "agents") }

// SkillsDir is the directory the runtime loads skills from.
func SkillsDir(configDir string) string { return filepath.Join(configDir, "skills") }

// SpecialistDisplayCommand renders a specialist invocation for the Office log.
// The prompt is always last, after -p, so the Office can strip it for display.
func SpecialistDisplayCommand(rt Runtime, agentID, prompt string) string {
	parts := []string{rt.Binary()}
	for _, arg := range rt.SpecialistArgs(agentID, prompt) {
		if arg == prompt || arg == "-p" {
			continue
		}
		if strings.ContainsAny(arg, " ()*") {
			arg = quote(arg)
		}
		parts = append(parts, arg)
	}
	return strings.Join(parts, " ") + " -p " + quote(prompt)
}
