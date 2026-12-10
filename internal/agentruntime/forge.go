package agentruntime

import (
	"path/filepath"
	"regexp"
	"strings"

	"github.com/donske07/agent-workforce/internal/product"
)

// ForgeName identifies the ForgeCode runtime.
const ForgeName = "forge"

// legacyForgeBinEnv is the binary override generated MCP configs used before
// runtimes were selectable.
const legacyForgeBinEnv = "AGENT_WORKFORCE_FORGE_BIN"

var forgeToolCapabilities = map[string]string{
	"read":        CapRead,
	"write":       CapWrite,
	"fs_search":   CapSearch,
	"sem_search":  CapSemanticSearch,
	"remove":      CapRemove,
	"patch":       CapEdit,
	"multi_patch": CapEdit,
	"undo":        CapUndo,
	"shell":       CapShell,
	"fetch":       CapFetch,
	"followup":    CapAskUser,
	"skill":       CapSkill,
	"plan":        CapPlan,
	"todo_write":  CapTodo,
	"todo_read":   CapTodo,
}

var forgeCapabilityTools = map[string][]string{
	CapRead:           {"read"},
	CapWrite:          {"write"},
	CapSearch:         {"fs_search"},
	CapSemanticSearch: {"sem_search"},
	CapRemove:         {"remove"},
	CapEdit:           {"patch", "multi_patch"},
	CapUndo:           {"undo"},
	CapShell:          {"shell"},
	CapFetch:          {"fetch"},
	CapAskUser:        {"followup"},
	CapSkill:          {"skill"},
	CapPlan:           {"plan"},
	CapTodo:           {"todo_write", "todo_read"},
}

type forgeRuntime struct{}

// Forge returns the ForgeCode runtime.
func Forge() Runtime { return forgeRuntime{} }

func (forgeRuntime) Name() string                        { return ForgeName }
func (forgeRuntime) Product() string                     { return "Forge" }
func (forgeRuntime) Binary() string                      { return "forge" }
func (forgeRuntime) BinEnv() string                      { return "FORGE_BIN" }
func (forgeRuntime) ConfigEnv() string                   { return "FORGE_CONFIG" }
func (forgeRuntime) DefaultConfigDir(home string) string { return filepath.Join(home, "forge") }
func (forgeRuntime) SharedConfigDir() bool               { return false }
func (forgeRuntime) SupportsLegacyCleanup() bool         { return true }

// Forge does not load agents from subdirectories, so deactivated agents are
// parked next to the active ones, as they always have been.
func (forgeRuntime) DisabledAgentsDir(configDir, _ string) string {
	return filepath.Join(AgentsDir(configDir), product.DisabledAgentsDirName)
}

func (forgeRuntime) ToolNames(capability string) []string {
	if capability == CapDelegate {
		names := []string{}
		for _, agent := range product.SpecialistAgents() {
			names = append(names, forgeRuntime{}.SpecialistToolName(agent.ID))
		}
		return names
	}
	return forgeCapabilityTools[capability]
}

func (forgeRuntime) SpecialistToolName(agentID string) string {
	return product.ForgeMCPToolName(product.AgentMCPServerName(agentID), product.AgentToolName(agentID))
}

// RenderAgent writes Forge's agent format. A custom agent already written for
// Forge (every tool a Forge tool, no neutral-only keys) is kept byte for byte
// so frontmatter this renderer does not model survives.
func (rt forgeRuntime) RenderAgent(spec AgentSpec) ([]byte, error) {
	if spec.Source != nil && isForgeNative(spec) {
		return spec.Source, nil
	}
	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString("id: " + yamlScalar(spec.ID) + "\n")
	if spec.Title != "" {
		b.WriteString("title: " + yamlScalar(spec.Title) + "\n")
	}
	b.WriteString("description: " + yamlScalar(spec.Description) + "\n")
	if spec.ReasoningEffort != "" {
		b.WriteString("reasoning:\n  enabled: true\n  effort: " + yamlScalar(spec.ReasoningEffort) + "\n  exclude: false\n  tool_supported: false\n")
	}
	if tools := renderToolNames(rt, spec); len(tools) > 0 {
		b.WriteString("tools:\n")
		for _, tool := range tools {
			b.WriteString("  - " + tool + "\n")
		}
	}
	b.WriteString("---\n")
	b.WriteString(spec.Body)
	return []byte(b.String()), nil
}

func isForgeNative(spec AgentSpec) bool {
	if spec.neutralKeys {
		return false
	}
	for _, tool := range spec.Tools {
		if _, ok := forgeToolCapabilities[tool.Name]; ok {
			continue
		}
		if tool.Capability == "" {
			// Unknown to us: leave the file exactly as the user wrote it.
			continue
		}
		if tool.Capability == CapDelegate && tool.Name != CapDelegate && !strings.HasPrefix(tool.Name, "mcp__") {
			// Forge wrapper or raw agent_workforce_* name.
			continue
		}
		return false
	}
	return true
}

func (forgeRuntime) CoordinatorArgs(coordinatorID, _ string, _, extra []string) []string {
	return append([]string{"--agent", coordinatorID}, extra...)
}

func (forgeRuntime) SpecialistArgs(agentID, prompt string) []string {
	return []string{"--agent", agentID, "-p", prompt}
}

func (forgeRuntime) NewOutputParser() OutputParser { return forgeParser{} }

// forgeParser understands Forge's human-oriented terminal output: spinner
// progress lines, timestamped lifecycle lines and ANSI styling.
type forgeParser struct{}

func (forgeParser) Feed(_ string, chunk string) []StreamEvent {
	return ClassifyForgeStreamEvents(chunk, MaxOutputChunkSize)
}

func (forgeParser) Finish(stdout, stderr string) Outcome {
	return Outcome{Transcript: CleanForgeText(stdout), Stderr: CleanForgeText(stderr)}
}

var (
	forgeLifecycleLineRegexp     = regexp.MustCompile(`^● \[[0-9]{2}:[0-9]{2}:[0-9]{2}\] (Initialize|Finished)\b`)
	forgeProgressInterruptRegexp = regexp.MustCompile(`^\S+\s+.+?\s+[0-9]+(?::[0-9]+)?[smh]?\s+· Ctrl\+C to interrupt$`)
)

// ClassifyForgeStreamEvents splits a chunk of Forge output into progress
// events (spinner status) and output events, dropping lifecycle lines and
// final-answer markers.
func ClassifyForgeStreamEvents(value string, chunkLimit int) []StreamEvent {
	value = StripANSI(value)
	value = strings.ReplaceAll(value, "\r", "\n")
	value = RemoveControlChars(value)
	if value == "" {
		return nil
	}

	lines := strings.SplitAfter(value, "\n")
	events := make([]StreamEvent, 0, len(lines))
	var output strings.Builder
	flushOutput := func() {
		text := output.String()
		output.Reset()
		for _, chunk := range ChunkText(text, chunkLimit) {
			events = append(events, StreamEvent{Kind: EventOutput, Text: chunk})
		}
	}

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			output.WriteString(line)
			continue
		}
		if IsFinalAnswerMarker(trimmed) || isForgeLifecycleLine(trimmed) {
			flushOutput()
			continue
		}
		if isForgeProgressLine(trimmed) {
			flushOutput()
			if message := normalizeForgeProgressMessage(trimmed); message != "" {
				events = append(events, StreamEvent{Kind: EventProgress, Text: message})
			}
			continue
		}
		output.WriteString(line)
	}
	flushOutput()
	return events
}

// CleanForgeText removes ANSI styling, progress and lifecycle lines from Forge
// output and collapses blank lines.
func CleanForgeText(value string) string {
	value = StripANSI(value)
	value = strings.ReplaceAll(value, "\r", "\n")

	lines := strings.Split(value, "\n")
	kept := make([]string, 0, len(lines))
	previousBlank := false
	for _, line := range lines {
		line = strings.TrimRight(RemoveControlChars(line), " \t")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			if !previousBlank && len(kept) > 0 {
				kept = append(kept, "")
				previousBlank = true
			}
			continue
		}
		if isForgeLifecycleLine(trimmed) || isForgeProgressLine(trimmed) {
			continue
		}
		kept = append(kept, line)
		previousBlank = false
	}
	for len(kept) > 0 && strings.TrimSpace(kept[len(kept)-1]) == "" {
		kept = kept[:len(kept)-1]
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}

func isForgeLifecycleLine(line string) bool {
	if forgeLifecycleLineRegexp.MatchString(line) {
		return true
	}
	if !strings.HasPrefix(line, "● [") {
		return false
	}
	return strings.Contains(line, "] Initialize ") || strings.Contains(line, "] Finished")
}

func isForgeProgressLine(line string) bool {
	if strings.Contains(line, "· Ctrl+C to interrupt") {
		return startsWithSpinner(line) || forgeProgressInterruptRegexp.MatchString(line)
	}
	if startsWithSpinner(line) && normalizedSpinnerStatus(line) != "" {
		return true
	}
	return false
}

func normalizeForgeProgressMessage(line string) string {
	line = normalizedSpinnerStatus(line)
	if index := strings.Index(line, "· Ctrl+C to interrupt"); index >= 0 {
		line = line[:index]
	}
	line = strings.Join(strings.Fields(line), " ")
	return TruncateText(line, 64)
}

func normalizedSpinnerStatus(line string) string {
	line = strings.TrimSpace(line)
	return strings.TrimSpace(strings.TrimPrefix(line, spinnerPrefix(line)))
}

func spinnerPrefix(line string) string {
	for _, prefix := range []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"} {
		if strings.HasPrefix(line, prefix) {
			return prefix
		}
	}
	return ""
}

func startsWithSpinner(line string) bool {
	return spinnerPrefix(line) != ""
}
