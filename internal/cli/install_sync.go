package cli

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/donske07/agent-workforce/internal/agentruntime"
	"github.com/donske07/agent-workforce/internal/assets"
	"github.com/donske07/agent-workforce/internal/product"
)

const (
	bundledAgentSourceDir = "files/source/agents"
	bundledSkillSourceDir = "files/source/skills"
)

func installAssets(t installTarget, opts CommonOptions) (*Manifest, error) {
	if existing, err := loadManifest(); err == nil {
		if installed := manifestRuntime(existing); installed != t.rt.Name() {
			return nil, fmt.Errorf("Agent Workforce is installed for %s; run 'agent-workforce uninstall' before installing for %s", installed, t.rt.Name())
		}
	}
	allow, err := specialistAllowList(t, opts)
	if err != nil {
		return nil, err
	}
	opts.SpecialistAllow = allow
	cleanup, err := cleanupLegacy(t, opts.DryRun)
	if err != nil {
		return nil, err
	}
	guard := guardFor(t)
	// Check skills before any agent is written, so a refusal leaves nothing
	// behind; syncAgentFiles checks every agent before writing the first one.
	if err := checkSkills(t, guard); err != nil {
		return nil, err
	}
	if _, err := syncAgentFiles(t, opts.DryRun, guard); err != nil {
		return nil, err
	}
	if !opts.DryRun {
		if err := installSkills(t, guard); err != nil {
			return nil, err
		}
	}
	manifest := &Manifest{SchemaVersion: 1, Package: PackageName, Version: product.Version, InstalledAt: now(), UpdatedAt: now(), Runtime: t.rt.Name(), LegacyCleanup: cleanup, SpecialistAllowedTools: allow}
	manifest.Paths = map[string]any{"configDir": t.config, "agentsDir": t.agentsDir(), "skillsDir": t.skillsDir(), "disabledAgentsDir": t.disabledDir()}
	if t.rt.Name() == agentruntime.ForgeName {
		manifest.Forge = map[string]any{"configDir": t.config, "agentsDir": t.agentsDir(), "skillsDir": t.skillsDir()}
	}
	manifest.MCP = map[string]any{"serverNamePrefix": product.MCPCommand, "serverCount": len(product.SpecialistAgents()), "configWritten": false, "command": MCPCommand}
	agents, err := inventory(t)
	if err != nil {
		return nil, err
	}
	for _, a := range agents {
		active := a.Active
		manifestPath := a.Path
		if a.Source == "custom" {
			manifestPath = t.activeAgentPath(a.ID)
			if !a.Active {
				manifestPath = t.disabledAgentPath(a.ID)
			}
		}
		sha, err := fileSHA(manifestPath)
		if err != nil && !(opts.DryRun && os.IsNotExist(err)) {
			return nil, err
		}
		manifest.Agents = append(manifest.Agents, ManifestRecord{ID: a.ID, Path: manifestPath, Source: a.Source, Active: &active, SHA256: sha})
	}
	for _, skill := range bundledSkills {
		p := filepath.Join(t.skillsDir(), skill, "SKILL.md")
		sha := ""
		if !opts.DryRun {
			var err error
			sha, err = fileSHA(p)
			if err != nil {
				return nil, err
			}
		}
		manifest.Skills = append(manifest.Skills, ManifestRecord{ID: skill, Path: p, SHA256: sha})
	}
	if opts.DryRun {
		return manifest, nil
	}
	if !opts.SkipMCPImport {
		mcpConfigPath, err := writeMCPConfig(t, opts)
		if err != nil {
			return nil, err
		}
		manifest.MCP["configWritten"] = true
		manifest.MCP["configPath"] = mcpConfigPath
	}
	if err := saveManifest(manifest); err != nil {
		return nil, err
	}
	return manifest, nil
}

func syncAgents(t installTarget, dryRun bool) ([]map[string]any, error) {
	cleanup, err := cleanupLegacy(t, dryRun)
	if err != nil {
		return cleanup, err
	}
	actions, err := syncAgentFiles(t, dryRun, guardFor(t))
	if err == nil && !dryRun {
		err = recordSyncedAgents(t, actions)
	}
	return append(cleanup, actions...), err
}

// recordSyncedAgents updates the install manifest with the agent files a sync
// wrote, so files written after install (custom agents, reactivated agents)
// are owned: later syncs may replace them and uninstall removes them.
func recordSyncedAgents(t installTarget, actions []map[string]any) error {
	manifest, err := loadManifest()
	if err != nil || manifestRuntime(manifest) != t.rt.Name() {
		return nil
	}
	index := map[string]int{}
	for i, record := range manifest.Agents {
		index[record.ID] = i
	}
	for _, action := range actions {
		id, _ := action["id"].(string)
		path, _ := action["path"].(string)
		active, _ := action["active"].(bool)
		if id == "" || path == "" {
			continue
		}
		sha, err := fileSHA(path)
		if err != nil {
			return err
		}
		source := "custom"
		if isBundled(id) {
			source = "bundled"
		}
		record := ManifestRecord{ID: id, Path: path, SHA256: sha, Source: source, Active: &active}
		if i, ok := index[id]; ok {
			manifest.Agents[i] = record
		} else {
			index[id] = len(manifest.Agents)
			manifest.Agents = append(manifest.Agents, record)
		}
	}
	manifest.UpdatedAt = now()
	return saveManifest(manifest)
}

// specialistAllowList returns the validated specialist allowlist for an
// install: the --specialist-allow values when the flag was given, otherwise
// the list already in the manifest.
func specialistAllowList(t installTarget, opts CommonOptions) ([]string, error) {
	var rules []string
	if opts.SpecialistAllowSet {
		for _, rule := range opts.SpecialistAllow {
			if rule = strings.TrimSpace(rule); rule != "" {
				rules = append(rules, rule)
			}
		}
	} else if manifest, err := loadManifest(); err == nil && manifestRuntime(manifest) == t.rt.Name() {
		rules = manifest.SpecialistAllowedTools
	}
	if len(rules) == 0 {
		return nil, nil
	}
	if t.rt.Name() != agentruntime.ClaudeName {
		return nil, fmt.Errorf("--specialist-allow only applies to the claude runtime")
	}
	for _, rule := range rules {
		if err := agentruntime.ValidateClaudeAllowRule(rule); err != nil {
			return nil, err
		}
	}
	return rules, nil
}

type agentFile struct {
	id      string
	content []byte
	active  bool
}

// plannedAgentFiles renders every bundled and custom agent for the target.
func plannedAgentFiles(t installTarget) ([]agentFile, error) {
	state, err := loadAgentState()
	if err != nil {
		return nil, err
	}
	isActive := func(id string) bool {
		active, ok := state[id]
		return !ok || active
	}
	files := []agentFile{}
	seen := map[string]bool{}
	for _, id := range bundledAgents {
		content, err := bundledAgentContent(t, id)
		if err != nil {
			return nil, err
		}
		files = append(files, agentFile{id: id, content: content, active: isActive(id)})
		seen[id] = true
	}
	customs, err := filepath.Glob(filepath.Join(customAgentsDir(), "*.md"))
	if err != nil {
		return nil, err
	}
	for _, path := range customs {
		id := strings.TrimSuffix(filepath.Base(path), ".md")
		if isLegacy(id) || seen[id] {
			continue
		}
		source, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		content, err := agentruntime.RenderCustomAgent(t.rt, source)
		if err != nil {
			return nil, fmt.Errorf("custom agent %s: %w", path, err)
		}
		files = append(files, agentFile{id: id, content: content, active: isActive(id)})
	}
	return files, nil
}

func syncAgentFiles(t installTarget, dryRun bool, guard writeGuard) ([]map[string]any, error) {
	files, err := plannedAgentFiles(t)
	if err != nil {
		return nil, err
	}
	// Writing and removing an active file both touch the runtime's config
	// directory, which may hold the user's own files. Check them all first so
	// a refusal writes nothing.
	for _, file := range files {
		if err := guard.check(t.activeAgentPath(file.id), file.content); err != nil {
			return nil, err
		}
	}
	if !dryRun {
		if err := os.MkdirAll(t.agentsDir(), 0o755); err != nil {
			return nil, err
		}
		if err := os.MkdirAll(t.disabledDir(), 0o755); err != nil {
			return nil, err
		}
	}
	actions := []map[string]any{}
	for _, file := range files {
		action, err := syncOne(file.id, file.content, t.activeAgentPath(file.id), t.disabledAgentPath(file.id), file.active, dryRun)
		if err != nil {
			return actions, err
		}
		actions = append(actions, action)
	}
	return actions, nil
}

func syncOne(id string, content []byte, activePath, disabledPath string, active, dryRun bool) (map[string]any, error) {
	action := map[string]any{"id": id, "active": active}
	if active {
		action["path"] = activePath
		if !dryRun {
			if err := os.Remove(disabledPath); err != nil && !os.IsNotExist(err) {
				return action, err
			}
			if err := os.MkdirAll(filepath.Dir(activePath), 0o755); err != nil {
				return action, err
			}
			if err := os.WriteFile(activePath, content, 0o644); err != nil {
				return action, err
			}
		}
	} else {
		action["path"] = disabledPath
		if !dryRun {
			if err := os.Remove(activePath); err != nil && !os.IsNotExist(err) {
				return action, err
			}
			if err := os.MkdirAll(filepath.Dir(disabledPath), 0o755); err != nil {
				return action, err
			}
			if err := os.WriteFile(disabledPath, content, 0o644); err != nil {
				return action, err
			}
		}
	}
	return action, nil
}

// checkSkills applies the write guard to every bundled skill file.
func checkSkills(t installTarget, guard writeGuard) error {
	for _, skill := range bundledSkills {
		content, err := bundledSkillContent(t, skill)
		if err != nil {
			return err
		}
		if err := guard.check(filepath.Join(t.skillsDir(), skill, "SKILL.md"), content); err != nil {
			return err
		}
	}
	return nil
}

func installSkills(t installTarget, guard writeGuard) error {
	for _, skill := range bundledSkills {
		content, err := bundledSkillContent(t, skill)
		if err != nil {
			return err
		}
		path := filepath.Join(t.skillsDir(), skill, "SKILL.md")
		if err := guard.check(path, content); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, content, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func bundledSkillContent(t installTarget, skill string) ([]byte, error) {
	source, err := fs.ReadFile(assets.Files, bundledSkillSourceDir+"/"+skill+"/SKILL.md")
	if err != nil {
		return nil, err
	}
	return agentruntime.ExpandTemplate(t.rt, skill, source)
}

func inventory(t installTarget) ([]AgentInfo, error) {
	state, err := loadAgentState()
	if err != nil {
		return nil, err
	}
	infos := []AgentInfo{}
	for _, id := range bundledAgents {
		active, ok := state[id]
		if !ok {
			active = true
		}
		path := bundledAgentPath(t, id, active)
		title := titleFromID(id)
		if agent, ok := product.AgentByID(id); ok {
			title = agent.Title
		}
		infos = append(infos, AgentInfo{ID: id, Source: "bundled", Active: active, Deletable: false, Path: path, Title: title})
	}
	customs, err := filepath.Glob(filepath.Join(customAgentsDir(), "*.md"))
	if err != nil {
		return nil, err
	}
	sort.Strings(customs)
	for _, path := range customs {
		id := strings.TrimSuffix(filepath.Base(path), ".md")
		if isBundled(id) || isLegacy(id) {
			continue
		}
		active, ok := state[id]
		if !ok {
			active = true
		}
		infos = append(infos, AgentInfo{ID: id, Source: "custom", Active: active, Deletable: true, Path: path, Title: agentTitle(path, id)})
	}
	return infos, nil
}

func agentTitle(path, id string) string {
	data, err := os.ReadFile(path)
	if err == nil {
		if title := parseFrontmatter(string(data))["title"]; title != "" {
			return title
		}
	}
	return titleFromID(id)
}

// bundledAgentContent renders a bundled agent for the target runtime, using the
// user's override in ~/.agent-workforce/custom/agents when there is one.
func bundledAgentContent(t installTarget, id string) ([]byte, error) {
	path := customAgentPath(id)
	if data, err := os.ReadFile(path); err == nil {
		return agentruntime.RenderCustomAgent(t.rt, data)
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	source, err := fs.ReadFile(assets.Files, bundledAgentAssetPath(id))
	if err != nil {
		return nil, err
	}
	return agentruntime.RenderBundledAgent(t.rt, id, source)
}

func bundledAgentAssetPath(id string) string { return bundledAgentSourceDir + "/" + id + ".md" }

func bundledAgentPath(t installTarget, id string, active bool) string {
	installedPath := t.activeAgentPath(id)
	if !active {
		installedPath = t.disabledAgentPath(id)
	}
	if _, err := os.Stat(installedPath); err == nil {
		return installedPath
	}
	if overridePath := customAgentPath(id); exists(overridePath) {
		return overridePath
	}
	return bundledAgentAssetPath(id)
}

func agentExists(agents []AgentInfo, id string) bool {
	for _, agent := range agents {
		if agent.ID == id {
			return true
		}
	}
	return false
}

// cleanupLegacy removes agents and skills from releases before the
// coordinator/programmer split. Those only ever existed in Forge config
// directories; for other runtimes the names could belong to the user's own
// agents, so nothing is removed.
func cleanupLegacy(t installTarget, dryRun bool) ([]map[string]any, error) {
	actions := []map[string]any{}
	if !t.rt.SupportsLegacyCleanup() {
		return actions, nil
	}
	for _, id := range legacyAgents {
		for _, p := range []string{t.activeAgentPath(id), t.disabledAgentPath(id), customAgentPath(id)} {
			if _, err := os.Stat(p); err == nil {
				actions = append(actions, map[string]any{"remove": p})
				if !dryRun {
					if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
						return actions, err
					}
				}
			} else if !os.IsNotExist(err) {
				return actions, err
			}
		}
	}
	for _, skill := range legacySkills {
		p := filepath.Join(t.skillsDir(), skill)
		if _, err := os.Stat(p); err == nil {
			actions = append(actions, map[string]any{"remove": p})
			if !dryRun {
				if err := os.RemoveAll(p); err != nil && !os.IsNotExist(err) {
					return actions, err
				}
			}
		} else if !os.IsNotExist(err) {
			return actions, err
		}
	}
	state, err := loadAgentState()
	if err != nil {
		return actions, err
	}
	changed := false
	for _, id := range legacyAgents {
		if _, ok := state[id]; ok {
			delete(state, id)
			changed = true
		}
	}
	if changed && !dryRun {
		if err := saveAgentState(state); err != nil {
			return actions, err
		}
	}
	return actions, nil
}
