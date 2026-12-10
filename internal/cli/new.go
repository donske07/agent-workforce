package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"

	"github.com/donske07/agent-workforce/internal/agentruntime"
	"github.com/donske07/agent-workforce/internal/product"
)

func newCommand(opts *CommonOptions) *cobra.Command {
	local := *opts
	cmd := &cobra.Command{
		Use:   "new [runtime args...]",
		Short: "Start a new session with the Agent Workforce coordinator.",
		Long: strings.TrimSpace(`Start the selected runtime (ForgeCode or Claude Code) with the Agent Workforce
coordinator agent and forward any remaining arguments to it. For Claude Code the generated
specialist MCP config is passed with --mcp-config. With -p/--print, Claude Code cannot ask
for tool approval, so the specialist servers are pre-approved with --allowedTools unless you
pass your own --allowedTools.

When -p output goes to a terminal and the runtime supports it (Claude Code), Agent Workforce
shows which specialists are working and formats the final answer. Piped output, --raw, or your
own --output-format leave the runtime's output unchanged. NO_COLOR turns off colour.

Agent Workforce reads --runtime, --runtime-bin, --forge-bin and --raw before the first "--";
everything else, and everything after "--", goes to the runtime.`),
		Example:            "agent-workforce new\nagent-workforce new -p \"Review this repo\"\nagent-workforce new --runtime claude\nagent-workforce new -p --raw \"Summarise this repo\" > summary.md\nagent-workforce new --forge-bin /path/to/forge -p \"Plan this feature\"",
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			parsed, err := parseNewCommandArgs(args)
			if err != nil {
				return err
			}
			if parsed.help {
				return cmd.Help()
			}
			local.Runtime = firstNonEmpty(parsed.runtime, local.Runtime)
			local.RuntimeBin = firstNonEmpty(parsed.runtimeBin, local.RuntimeBin)
			local.ForgeBin = firstNonEmpty(parsed.forgeBin, local.ForgeBin)
			t, err := resolveTarget(local)
			if err != nil {
				return err
			}
			bin, err := resolveRuntimeBin(t, local)
			if err != nil {
				return fmt.Errorf("%s binary resolution failed: %w", t.rt.Name(), err)
			}
			mcpConfig := ""
			if exists(mcpConfigPath()) {
				mcpConfig = mcpConfigPath()
			}
			servers := []string{}
			for _, agent := range product.SpecialistAgents() {
				servers = append(servers, product.AgentMCPServerName(agent.ID))
			}
			launchArgs := t.rt.CoordinatorArgs(product.CoordinatorAgentID, mcpConfig, servers, parsed.runtimeArgs)
			if streamer, ok := t.rt.(agentruntime.PrintStreamer); ok && !parsed.raw && stdoutIsTerminal() {
				if streamArgs, ok := streamer.StreamPrintArgs(launchArgs); ok {
					return printRunner(bin, streamArgs, streamer)
				}
			}
			return coordinatorRunner(bin, launchArgs)
		},
	}
	return cmd
}

type newCommandArgs struct {
	runtime     string
	runtimeBin  string
	forgeBin    string
	runtimeArgs []string
	help        bool
	raw         bool
}

func parseNewCommandArgs(args []string) (newCommandArgs, error) {
	parsed := newCommandArgs{runtimeArgs: []string{}}
	ownFlags := map[string]*string{
		"--runtime":     &parsed.runtime,
		"--runtime-bin": &parsed.runtimeBin,
		"--forge-bin":   &parsed.forgeBin,
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			parsed.runtimeArgs = append(parsed.runtimeArgs, args[i+1:]...)
			return parsed, nil
		}
		if arg == "--help" || arg == "-h" {
			parsed.help = true
			return parsed, nil
		}
		if arg == "--raw" {
			parsed.raw = true
			continue
		}
		name, value, inline := strings.Cut(arg, "=")
		target, own := ownFlags[name]
		if !own {
			parsed.runtimeArgs = append(parsed.runtimeArgs, arg)
			continue
		}
		if !inline {
			if i+1 >= len(args) {
				return parsed, errors.New(name + " requires a value")
			}
			i++
			value = args[i]
		}
		if value == "" {
			return parsed, errors.New(name + " requires a value")
		}
		*target = value
	}
	return parsed, nil
}

var coordinatorRunner = runExternalCommand

func runExternalCommand(name string, args []string) error {
	cmd := exec.Command(name, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}
