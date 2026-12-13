package cli

import (
	"regexp"
	"strings"

	"github.com/spf13/cobra"

	"github.com/donske07/agent-workforce/internal/product"
)

const (
	PackageName           = product.PackageName
	MCPCommand            = product.MCPCommand
	DisabledAgentsDirName = product.DisabledAgentsDirName
)

var bundledAgents = product.AgentIDs()

var legacyAgents = []string{
	"moderation-backend-architect",
	"moderation-backend-programmer",
	"moderation-frontend-architect",
	"moderation-frontend-programmer",
	"moderation-model-architect",
	"moderation-pipeline-architect",
	"moderation-policy-architect",
	"moderation-taxonomy-architect",
	"moderation-data-privacy-architect",
	"moderation-qa-architect",
	"moderation-qa-programmer",
	"mcp-agent-platform-architect",
	"backend-architect",
	"frontend-architect",
	"ai-model-architect",
	"workflow-architect",
	"policy-architect",
	"data-architect",
	"privacy-security-architect",
	"qa-architect",
}

var bundledSkills = []string{"delegate-to-workforce-experts"}
var legacySkills = []string{"delegate-to-moderation-experts"}
var agentIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*[a-z0-9]$`)

type CommonOptions struct {
	Yes bool
	// Runtime selects the agent CLI: forge or claude.
	Runtime string
	// RuntimeConfig and RuntimeBin override the runtime's config directory
	// and binary. ForgeConfig and ForgeBin are the older Forge-only spellings.
	RuntimeConfig         string
	RuntimeBin            string
	ForgeConfig           string
	ForgeBin              string
	SkipRuntimeValidation bool
	SkipMCPImport         bool
	SkipMCPRemove         bool
	DryRun                bool
	JSON                  bool
	RemoveState           bool
	OfficeURL             string
	// SpecialistAllow is install's --specialist-allow list; SpecialistAllowSet
	// records whether the flag was given, so a reinstall without it keeps the
	// list in the manifest.
	SpecialistAllow    []string
	SpecialistAllowSet bool
}

type Manifest struct {
	SchemaVersion int    `json:"schemaVersion"`
	Package       string `json:"package"`
	Version       string `json:"packageVersion"`
	InstalledAt   string `json:"installedAt"`
	UpdatedAt     string `json:"updatedAt"`
	// Runtime is empty in manifests written before runtimes were selectable;
	// those are Forge installs.
	Runtime       string           `json:"runtime,omitempty"`
	Paths         map[string]any   `json:"paths,omitempty"`
	Forge         map[string]any   `json:"forge,omitempty"`
	MCP           map[string]any   `json:"mcp"`
	Agents        []ManifestRecord `json:"agents"`
	Skills        []ManifestRecord `json:"skills"`
	LegacyCleanup []map[string]any `json:"legacyCleanup,omitempty"`
	// SpecialistAllowedTools is the Claude Code specialist allowlist.
	SpecialistAllowedTools []string `json:"specialistAllowedTools,omitempty"`
}

type ManifestRecord struct {
	ID     string `json:"id"`
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Source string `json:"source,omitempty"`
	Active *bool  `json:"active,omitempty"`
}

type AgentInfo struct {
	ID        string `json:"id"`
	Source    string `json:"source"`
	Active    bool   `json:"active"`
	Deletable bool   `json:"deletable"`
	Path      string `json:"path"`
	Title     string `json:"title,omitempty"`
}

func Execute() error {
	return rootCommand(&CommonOptions{OfficeURL: product.DefaultOfficeURL()}).Execute()
}

func rootCommand(opts *CommonOptions) *cobra.Command {
	root := &cobra.Command{
		Use:     "agent-workforce",
		Version: product.Version,
		Short:   "Install and operate a global Agent Workforce for ForgeCode or Claude Code.",
		Long: strings.TrimSpace(`Install and operate a global Agent Workforce for ForgeCode or Claude Code.

This CLI manages global agent installation, global skill installation, generated MCP config,
the Pixel Agent Office runtime, and agent lifecycle/editing workflows.

Runtime selection:
1) --runtime (forge or claude)
2) AGENT_WORKFORCE_RUNTIME environment variable
3) the runtime recorded at install time
4) forge (default)

Config directory resolution:
1) --runtime-config (or --forge-config for forge)
2) FORGE_CONFIG or CLAUDE_CONFIG_DIR environment variable
3) the directory recorded at install time
4) ~/forge for forge, ~/.claude for claude`),
		Example: strings.TrimSpace(`agent-workforce install
agent-workforce install --runtime claude
agent-workforce new
agent-workforce new -p "Review this repo"
agent-workforce doctor
agent-workforce office`),
	}
	root.PersistentFlags().StringVar(&opts.Runtime, "runtime", "", "Agent runtime: forge or claude. Defaults to AGENT_WORKFORCE_RUNTIME, the installed runtime, or forge.")
	root.PersistentFlags().StringVar(&opts.RuntimeConfig, "runtime-config", "", "Runtime config directory. Defaults to FORGE_CONFIG/CLAUDE_CONFIG_DIR, the installed directory, or ~/forge / ~/.claude.")
	root.PersistentFlags().StringVar(&opts.ForgeConfig, "forge-config", "", "Forge config directory (forge runtime only). Same as --runtime-config.")

	root.AddCommand(newCommand(opts))
	root.AddCommand(installCommand(opts, false))
	root.AddCommand(installCommand(opts, true))
	root.AddCommand(uninstallCommand(opts))
	root.AddCommand(doctorCommand(opts))
	root.AddCommand(statusCommand(opts))
	root.AddCommand(officeCommand())
	root.AddCommand(agentsCommand(opts))
	return root
}
