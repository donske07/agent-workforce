package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/donske07/agent-workforce/internal/product"
)

func installCommand(opts *CommonOptions, update bool) *cobra.Command {
	local := *opts
	use := "install"
	short := "Interactively install the global Agent Workforce runtime."
	if update {
		use = "update"
		short = "Update previously installed Agent Workforce assets."
	}
	cmd := &cobra.Command{
		Use:   use,
		Short: short,
		Long: strings.TrimSpace(short + `

Installs or re-syncs bundled agent definition files, bundled skill files, generated
MCP config metadata, and the local manifest at ~/.agent-workforce/manifest.json.
Agents and skills are written in the selected runtime's format (--runtime forge or claude).
This command is safe by default and only writes Agent Workforce-owned assets. For Claude Code,
which keeps your own agents in the same directory, it refuses to replace files it did not write.

Claude Code specialists run non-interactively, so shell commands without permission in your
Claude Code settings are denied. --specialist-allow pre-approves narrow commands for specialists
only, for example --specialist-allow 'Bash(go test:*)'. Repeat it for more rules. Bare Bash,
wildcards, shell characters and commands that run other commands (sh, env, xargs, sudo) are
rejected. The list is kept on reinstall; pass --specialist-allow '' to clear it.`),
		Example: fmt.Sprintf("agent-workforce %s --yes\nagent-workforce %s --yes --runtime claude\nagent-workforce %s --yes --skip-mcp-import --forge-config \"$HOME/forge\"", use, use, use),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !local.Yes && !local.JSON {
				ok, err := confirm("Continue with Agent Workforce "+use+"?", true)
				if err != nil {
					return err
				}
				if !ok {
					return nil
				}
			}
			local.SpecialistAllowSet = cmd.Flags().Changed("specialist-allow")
			t, err := resolveTarget(local)
			if err != nil {
				return err
			}
			if local.SkipRuntimeValidation {
				if _, err := explicitBin(t, local); err != nil {
					return err
				}
			} else {
				bin, err := resolveRuntimeBin(t, local)
				if err != nil {
					return fmt.Errorf("%s binary validation failed: %w", t.rt.Name(), err)
				}
				// Pin the resolved binary in the generated MCP config, whose
				// servers may not inherit this shell's PATH.
				local.RuntimeBin, local.ForgeBin = bin, ""
			}
			manifest, err := installAssets(t, local)
			if err != nil {
				return err
			}
			if local.JSON {
				return printJSON(map[string]any{"ok": true, "dryRun": local.DryRun, "manifest": manifest})
			}
			if local.DryRun {
				fmt.Printf("Agent Workforce %s dry run complete. No files were written.\n", use)
				fmt.Printf("%s config: %s\n", t.rt.Product(), t.config)
				return nil
			}
			status := "installed"
			if update {
				status = "updated"
			}
			fmt.Printf("Agent Workforce %s successfully.\n", status)
			fmt.Printf("%s config: %s\n", t.rt.Product(), t.config)
			fmt.Println("Next: agent-workforce doctor && agent-workforce office")
			return nil
		},
	}
	addInstallFlags(cmd, &local)
	return cmd
}

func addInstallFlags(cmd *cobra.Command, opts *CommonOptions) {
	cmd.Flags().BoolVar(&opts.Yes, "yes", false, "Run non-interactively and accept safe defaults.")
	addRuntimeBinFlags(cmd, opts)
	cmd.Flags().BoolVar(&opts.SkipMCPImport, "skip-mcp-import", false, "Do not write generated MCP config.")
	cmd.Flags().BoolVar(&opts.DryRun, "dry-run", false, "Preview actions without writing files.")
	cmd.Flags().BoolVar(&opts.JSON, "json", false, "Print machine-readable JSON output.")
	cmd.Flags().StringVar(&opts.OfficeURL, "office-url", product.DefaultOfficeURL(), "Pixel office URL used in generated MCP config.")
	cmd.Flags().StringArrayVar(&opts.SpecialistAllow, "specialist-allow", nil, "Claude Code only: a narrow command rule specialists may run, such as 'Bash(go test:*)'. Repeatable; '' clears the list.")
}

// addRuntimeBinFlags registers the runtime binary flags shared by install,
// update and doctor. The --forge-* spellings remain for existing scripts.
func addRuntimeBinFlags(cmd *cobra.Command, opts *CommonOptions) {
	cmd.Flags().StringVar(&opts.RuntimeBin, "runtime-bin", "", "Runtime binary path. Defaults to FORGE_BIN/CLAUDE_BIN or a PATH lookup.")
	cmd.Flags().StringVar(&opts.ForgeBin, "forge-bin", "", "Forge binary path (forge runtime only). Same as --runtime-bin.")
	cmd.Flags().BoolVar(&opts.SkipRuntimeValidation, "skip-runtime-validation", false, "Skip checking the runtime binary.")
	cmd.Flags().BoolVar(&opts.SkipRuntimeValidation, "skip-forge-validation", false, "Same as --skip-runtime-validation.")
	_ = cmd.Flags().MarkHidden("skip-forge-validation")
}
