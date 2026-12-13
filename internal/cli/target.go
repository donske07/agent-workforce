package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/donske07/agent-workforce/internal/agentruntime"
)

// installTarget is the runtime Agent Workforce installs into and that
// runtime's config directory.
type installTarget struct {
	rt     agentruntime.Runtime
	config string
}

func (t installTarget) agentsDir() string { return agentruntime.AgentsDir(t.config) }

func (t installTarget) skillsDir() string { return agentruntime.SkillsDir(t.config) }

func (t installTarget) disabledDir() string { return t.rt.DisabledAgentsDir(t.config, stateDir()) }

func (t installTarget) activeAgentPath(id string) string {
	return filepath.Join(t.agentsDir(), id+".md")
}

func (t installTarget) disabledAgentPath(id string) string {
	return filepath.Join(t.disabledDir(), id+".md")
}

// resolveTarget picks the runtime and config directory for a command.
//
// Runtime: --runtime, then AGENT_WORKFORCE_RUNTIME, then the runtime recorded
// in the install manifest, then forge.
//
// Config directory: --runtime-config (or --forge-config for forge), then the
// runtime's own env var (FORGE_CONFIG, CLAUDE_CONFIG_DIR), then the directory
// recorded in the manifest for that runtime, then the runtime's default.
func resolveTarget(opts CommonOptions) (installTarget, error) {
	manifest, err := loadManifest()
	if err != nil {
		// Missing or unreadable: commands that need the manifest report it.
		manifest = nil
	}
	name := firstNonEmpty(opts.Runtime, argValue("--runtime"), os.Getenv(agentruntime.EnvRuntime), manifestRuntime(manifest))
	if name == "" {
		name = agentruntime.DefaultName
	}
	rt, err := agentruntime.Get(name)
	if err != nil {
		return installTarget{}, err
	}

	explicit := firstNonEmpty(opts.RuntimeConfig, argValue("--runtime-config"))
	forgeConfig := firstNonEmpty(opts.ForgeConfig, argValue("--forge-config"))
	if forgeConfig != "" {
		if rt.Name() != agentruntime.ForgeName {
			return installTarget{}, fmt.Errorf("--forge-config only applies to the forge runtime; use --runtime-config for %s", rt.Name())
		}
		explicit = firstNonEmpty(explicit, forgeConfig)
	}
	if explicit == "" && os.Getenv(rt.ConfigEnv()) == "" && manifestRuntime(manifest) == rt.Name() {
		explicit = manifest.configDir()
	}
	return installTarget{rt: rt, config: agentruntime.ConfigDir(rt, explicit)}, nil
}

// explicitBin returns the runtime binary given on the command line, if any.
func explicitBin(t installTarget, opts CommonOptions) (string, error) {
	if opts.ForgeBin != "" && t.rt.Name() != agentruntime.ForgeName {
		return "", fmt.Errorf("--forge-bin only applies to the forge runtime; use --runtime-bin for %s", t.rt.Name())
	}
	return firstNonEmpty(opts.RuntimeBin, opts.ForgeBin), nil
}

func resolveRuntimeBin(t installTarget, opts CommonOptions) (string, error) {
	explicit, err := explicitBin(t, opts)
	if err != nil {
		return "", err
	}
	bin, err := agentruntime.ResolveBin(t.rt, explicit)
	if err != nil {
		return "", fmt.Errorf("%s binary not found (set --runtime-bin or %s): %w", t.rt.Name(), t.rt.BinEnv(), err)
	}
	return bin, nil
}

func manifestRuntime(m *Manifest) string {
	if m == nil {
		return ""
	}
	if m.Runtime != "" {
		return m.Runtime
	}
	// Manifests written before runtimes were selectable are Forge installs.
	return agentruntime.ForgeName
}

func (m *Manifest) configDir() string {
	if m == nil {
		return ""
	}
	if dir, ok := m.Paths["configDir"].(string); ok && dir != "" {
		return dir
	}
	if dir, ok := m.Forge["configDir"].(string); ok {
		return dir
	}
	return ""
}

// argValue reads a flag's value straight from the process arguments. Commands
// copy their options before cobra parses persistent flags, so persistent flags
// are read here. Scanning stops at "--".
func argValue(name string) string {
	for index, arg := range os.Args {
		if arg == "--" {
			break
		}
		if value, ok := strings.CutPrefix(arg, name+"="); ok {
			return value
		}
		if arg == name && index+1 < len(os.Args) {
			return os.Args[index+1]
		}
	}
	return ""
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

// ownedPaths lists files the install manifest says Agent Workforce wrote for
// this target's runtime.
func ownedPaths(t installTarget) map[string]bool {
	owned := map[string]bool{}
	manifest, err := loadManifest()
	if err != nil || manifestRuntime(manifest) != t.rt.Name() {
		return owned
	}
	for _, record := range append(append([]ManifestRecord{}, manifest.Agents...), manifest.Skills...) {
		if record.Path != "" {
			owned[filepath.Clean(record.Path)] = true
		}
	}
	return owned
}

// writeGuard protects files Agent Workforce did not write. A runtime whose
// config directory also holds the user's own agents and skills (Claude Code's
// ~/.claude) gets a guard that refuses to replace or remove a file there unless
// the manifest records it or its content is already what would be written.
type writeGuard func(path string, content []byte) error

func guardFor(t installTarget) writeGuard {
	if !t.rt.SharedConfigDir() {
		return nil
	}
	owned := ownedPaths(t)
	return func(path string, content []byte) error {
		if owned[filepath.Clean(path)] || !pathWithin(t.config, path) {
			return nil
		}
		existing, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if content != nil && bytes.Equal(existing, content) {
			return nil
		}
		return fmt.Errorf("refusing to replace %s: it was not installed by Agent Workforce. Move or rename it, then retry", path)
	}
}

func (g writeGuard) check(path string, content []byte) error {
	if g == nil {
		return nil
	}
	return g(path, content)
}
