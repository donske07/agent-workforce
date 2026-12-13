package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/donske07/agent-workforce/internal/agentruntime"
)

func agentsActivateCommand(opts *CommonOptions, activate bool) *cobra.Command {
	verb := "deactivate"
	value := false
	if activate {
		verb = "activate"
		value = true
	}
	cmd := &cobra.Command{Use: verb + " <agent-id>", Short: titleFromID(verb) + " an agent.", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		id := args[0]
		t, err := resolveTarget(*opts)
		if err != nil {
			return err
		}
		inv, err := inventory(t)
		if err != nil {
			return err
		}
		if !agentExists(inv, id) {
			return fmt.Errorf("agent not found: %s", id)
		}
		state, err := loadAgentState()
		if err != nil {
			return err
		}
		state[id] = value
		if err := saveAgentState(state); err != nil {
			return err
		}
		_, err = syncAgents(t, false)
		if err != nil {
			return err
		}
		if opts.JSON {
			return printJSON(map[string]any{"id": id, "active": value})
		}
		fmt.Printf("%s active=%v\n", id, value)
		return nil
	}}
	cmd.Flags().BoolVar(&opts.JSON, "json", false, "Print JSON output.")
	return cmd
}

func agentsDeleteCommand(opts *CommonOptions) *cobra.Command {
	cmd := &cobra.Command{Use: "delete <agent-id>", Short: "Delete a custom agent. Bundled agents cannot be deleted.", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		id := args[0]
		if !agentIDPattern.MatchString(id) {
			return fmt.Errorf("invalid agent id: %s", id)
		}
		if isBundled(id) {
			return fmt.Errorf("bundled agents cannot be deleted: %s. Use 'agents manage' or 'agents deactivate' instead", id)
		}
		if !opts.Yes && !opts.JSON {
			ok, err := confirm("Delete custom agent "+id+"?", false)
			if err != nil {
				return err
			}
			if !ok {
				return nil
			}
		}
		t, err := resolveTarget(*opts)
		if err != nil {
			return err
		}
		if t.rt.SharedConfigDir() && !exists(customAgentPath(id)) {
			// The runtime's agents directory also holds the user's own agents;
			// only delete agents Agent Workforce manages.
			return fmt.Errorf("%s is not an Agent Workforce custom agent", id)
		}
		if err := checkCustomAgentRemovable(t, id); err != nil {
			return err
		}
		removed := []string{}
		errs := []string{}
		paths := []string{customAgentPath(id), t.activeAgentPath(id), t.disabledAgentPath(id)}
		removePaths(paths, &removed, &errs)
		if len(errs) > 0 {
			if opts.JSON {
				if err := printJSON(map[string]any{"removed": removed, "errors": errs}); err != nil {
					return err
				}
			}
			return errors.New(strings.Join(errs, "; "))
		}
		state, err := loadAgentState()
		if err != nil {
			return err
		}
		delete(state, id)
		if err := saveAgentState(state); err != nil {
			return err
		}
		if opts.JSON {
			return printJSON(map[string]any{"removed": removed})
		}
		fmt.Printf("Deleted %s (%d files).\n", id, len(removed))
		return nil
	}}
	cmd.Flags().BoolVar(&opts.Yes, "yes", false, "Run non-interactively.")
	cmd.Flags().BoolVar(&opts.JSON, "json", false, "Print JSON output.")
	return cmd
}

func agentsAddCommand(opts *CommonOptions) *cobra.Command {
	cmd := &cobra.Command{Use: "add <agent-id>", Short: "Create a new custom agent in your editor (Forge's configured editor, or $VISUAL/$EDITOR).", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		id := args[0]
		if !agentIDPattern.MatchString(id) {
			return fmt.Errorf("invalid agent id: %s", id)
		}
		t, err := resolveTarget(*opts)
		if err != nil {
			return err
		}
		editor, err := resolveEditor(t)
		if err != nil {
			return err
		}
		path := customAgentPath(id)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if _, err := os.Stat(path); os.IsNotExist(err) {
			content := fmt.Sprintf("---\nid: %s\ntitle: %s\ndescription: Custom workforce agent for targeted project assistance.\ntools:\n  - read\n  - search\n  - semantic_search\n---\n\n# %s\n\nYou are a custom Agent Workforce specialist. Help with targeted project analysis and implementation tasks within the scope the user provides. Verify codebase facts before making claims, keep responses concise, and summarize changed files and validation when work is completed.\n", id, titleFromID(id), titleFromID(id))
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				return err
			}
		}
		if err := launchEditor(editor, path); err != nil {
			return err
		}
		if errs := validateAgentFile(id, path); len(errs) > 0 {
			return errors.New(strings.Join(errs, "\n"))
		}
		_, err = syncAgents(t, false)
		if err != nil {
			return err
		}
		fmt.Printf("Added custom agent %s.\n", id)
		return nil
	}}
	return cmd
}

func agentsEditCommand(opts *CommonOptions) *cobra.Command {
	cmd := &cobra.Command{Use: "edit [agent-id]", Short: "Open interactive single-select editor screen or edit one agent directly.", Args: cobra.MaximumNArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		t, err := resolveTarget(*opts)
		if err != nil {
			return err
		}
		if len(args) == 1 {
			return editAgent(t, args[0])
		}
		agents, err := inventory(t)
		if err != nil {
			return err
		}
		selected, ok, err := runEditSelector(agents)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		return editAgent(t, selected)
	}}
	return cmd
}

func agentsManageCommand(opts *CommonOptions) *cobra.Command {
	cmd := &cobra.Command{Use: "manage", Short: "Open interactive activation manager.", RunE: func(cmd *cobra.Command, args []string) error {
		t, err := resolveTarget(*opts)
		if err != nil {
			return err
		}
		agents, err := inventory(t)
		if err != nil {
			return err
		}
		staged, confirmed, err := runManageSelector(agents)
		if err != nil {
			return err
		}
		if !confirmed {
			return nil
		}
		if err := saveAgentState(staged); err != nil {
			return err
		}
		_, err = syncAgents(t, false)
		return err
	}}
	return cmd
}

// checkCustomAgentRemovable applies the write guard before 'agents delete'
// removes a custom agent's file from a shared config directory: the file must
// be recorded in the manifest or match what Agent Workforce renders for it.
// Otherwise it is the user's own agent with the same name.
func checkCustomAgentRemovable(t installTarget, id string) error {
	guard := guardFor(t)
	if guard == nil {
		return nil
	}
	var content []byte
	if source, err := os.ReadFile(customAgentPath(id)); err == nil {
		// If the source no longer renders, only a manifest-owned file passes.
		content, _ = agentruntime.RenderCustomAgent(t.rt, source)
	}
	path := t.activeAgentPath(id)
	if err := guard.check(path, content); err != nil {
		return fmt.Errorf("refusing to delete %s: Agent Workforce did not write it, or it changed since. Move it or delete it yourself", path)
	}
	return nil
}
