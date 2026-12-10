package agentruntime

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/donske07/agent-workforce/internal/product"
)

// ClaudeName identifies the Claude Code runtime.
const ClaudeName = "claude"

// EnvClaudePermissionMode sets the --permission-mode specialists run with.
// Specialists run non-interactively, so anything that would prompt is denied.
const EnvClaudePermissionMode = "AGENT_WORKFORCE_CLAUDE_PERMISSION_MODE"

// DefaultClaudePermissionMode lets specialists edit files without prompting.
// Shell commands still need a matching allow rule in the user's Claude Code
// settings; everything else that would prompt is denied.
const DefaultClaudePermissionMode = "acceptEdits"

var claudeToolCapabilities = map[string]string{
	"Read":            CapRead,
	"Write":           CapWrite,
	"Edit":            CapEdit,
	"MultiEdit":       CapEdit,
	"Grep":            CapSearch,
	"Glob":            CapSearch,
	"Bash":            CapShell,
	"WebFetch":        CapFetch,
	"AskUserQuestion": CapAskUser,
	"Skill":           CapSkill,
	"TodoWrite":       CapTodo,
}

// Capabilities with no Claude Code equivalent (semantic_search, remove, undo,
// plan) map to nothing: specialists remove files with Bash, and Claude Code
// has its own checkpoints and plan mode.
var claudeCapabilityTools = map[string][]string{
	CapRead:    {"Read"},
	CapWrite:   {"Write"},
	CapEdit:    {"Edit"},
	CapSearch:  {"Grep", "Glob"},
	CapShell:   {"Bash"},
	CapFetch:   {"WebFetch"},
	CapAskUser: {"AskUserQuestion"},
	CapSkill:   {"Skill"},
	CapTodo:    {"TodoWrite"},
}

type claudeRuntime struct{}

// Claude returns the Claude Code runtime.
func Claude() Runtime { return claudeRuntime{} }

func (claudeRuntime) Name() string                        { return ClaudeName }
func (claudeRuntime) Product() string                     { return "Claude Code" }
func (claudeRuntime) Binary() string                      { return "claude" }
func (claudeRuntime) BinEnv() string                      { return "CLAUDE_BIN" }
func (claudeRuntime) ConfigEnv() string                   { return "CLAUDE_CONFIG_DIR" }
func (claudeRuntime) DefaultConfigDir(home string) string { return filepath.Join(home, ".claude") }
func (claudeRuntime) SharedConfigDir() bool               { return true }
func (claudeRuntime) SupportsLegacyCleanup() bool         { return false }

// Claude Code may load agents from subdirectories of its agents directory, so
// deactivated agents are parked in Agent Workforce's own state directory.
func (claudeRuntime) DisabledAgentsDir(_, stateDir string) string {
	return filepath.Join(stateDir, "disabled", ClaudeName, "agents")
}

func (claudeRuntime) ToolNames(capability string) []string {
	if capability == CapDelegate {
		names := []string{}
		for _, agent := range product.SpecialistAgents() {
			names = append(names, claudeRuntime{}.SpecialistToolName(agent.ID))
		}
		return names
	}
	return claudeCapabilityTools[capability]
}

// SpecialistToolName follows Claude Code's mcp__<server>__<tool> naming.
func (claudeRuntime) SpecialistToolName(agentID string) string {
	return "mcp__" + product.AgentMCPServerName(agentID) + "__" + product.AgentToolName(agentID)
}

// RenderAgent writes a Claude Code subagent file. Claude Code has no title or
// reasoning settings in agent frontmatter, so those are left out; the title is
// already the body's heading.
func (rt claudeRuntime) RenderAgent(spec AgentSpec) ([]byte, error) {
	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString("name: " + yamlScalar(spec.ID) + "\n")
	b.WriteString("description: " + yamlScalar(spec.Description) + "\n")
	if tools := renderToolNames(rt, spec); len(tools) > 0 {
		b.WriteString("tools: " + strings.Join(tools, ", ") + "\n")
	}
	b.WriteString("---\n")
	b.WriteString(spec.Body)
	return []byte(b.String()), nil
}

// CoordinatorArgs starts the coordinator with the generated specialist MCP
// config. In print mode (-p/--print) Claude Code cannot ask for tool approval
// and denies every specialist call, so the specialist servers are pre-approved
// with --allowedTools, unless the caller passed their own --allowedTools.
// Interactive sessions keep Claude Code's approval prompts.
func (claudeRuntime) CoordinatorArgs(coordinatorID, mcpConfigPath string, specialistServers, extra []string) []string {
	args := []string{"--agent", coordinatorID}
	if mcpConfigPath != "" {
		args = append(args, "--mcp-config", mcpConfigPath)
	}
	args = append(args, extra...)
	if mcpConfigPath == "" || len(specialistServers) == 0 || !claudePrintMode(extra) || claudeHasAllowedTools(extra) {
		return args
	}
	allowed := make([]string, 0, len(specialistServers))
	for _, server := range specialistServers {
		allowed = append(allowed, "mcp__"+server)
	}
	// Appended last: --allowedTools takes a variable number of values, so
	// placing it before the prompt would swallow a positional prompt.
	return append(args, "--allowedTools", strings.Join(allowed, ","))
}

func claudePrintMode(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		if arg == "-p" || arg == "--print" {
			return true
		}
	}
	return false
}

func claudeHasAllowedTools(args []string) bool {
	return claudeHasFlag(args, "--allowedTools", "--allowed-tools")
}

func (claudeRuntime) SpecialistArgs(agentID, prompt string) []string {
	mode := os.Getenv(EnvClaudePermissionMode)
	if mode == "" {
		mode = DefaultClaudePermissionMode
	}
	return []string{
		"--agent", agentID,
		"--output-format", "stream-json",
		"--verbose",
		"--permission-mode", mode,
		"--no-session-persistence",
		"-p", prompt,
	}
}

func (claudeRuntime) NewOutputParser() OutputParser {
	return &claudeParser{pending: map[string]string{}}
}

// claudeParser reads Claude Code's --output-format stream-json output: one
// JSON event per line, ending with a "result" event.
type claudeParser struct {
	mu      sync.Mutex
	pending map[string]string
}

type claudeEvent struct {
	Type         string          `json:"type"`
	Subtype      string          `json:"subtype"`
	Message      json.RawMessage `json:"message"`
	Result       *string         `json:"result"`
	IsError      bool            `json:"is_error"`
	Errors       json.RawMessage `json:"errors"`
	Usage        map[string]any  `json:"usage"`
	TotalCostUSD *float64        `json:"total_cost_usd"`
}

type claudeContent struct {
	Type      string         `json:"type"`
	ID        string         `json:"id"`
	Text      string         `json:"text"`
	Name      string         `json:"name"`
	Input     map[string]any `json:"input"`
	ToolUseID string         `json:"tool_use_id"`
	IsError   bool           `json:"is_error"`
}

func (p *claudeParser) Feed(stream, chunk string) []StreamEvent {
	if stream != "stdout" {
		return plainOutputEvents(chunk)
	}
	p.mu.Lock()
	buffered := p.pending[stream] + chunk
	lines := strings.Split(buffered, "\n")
	p.pending[stream] = lines[len(lines)-1]
	p.mu.Unlock()

	events := []StreamEvent{}
	for _, line := range lines[:len(lines)-1] {
		events = append(events, claudeLineEvents(line)...)
	}
	return events
}

func claudeLineEvents(line string) []StreamEvent {
	line = strings.TrimSpace(line)
	if line == "" {
		return nil
	}
	var event claudeEvent
	if err := json.Unmarshal([]byte(line), &event); err != nil {
		return plainOutputEvents(line + "\n")
	}
	if event.Type != "assistant" {
		return nil
	}
	events := []StreamEvent{}
	for _, block := range assistantContent(event) {
		switch block.Type {
		case "text":
			for _, chunk := range ChunkText(withoutMarkerLines(block.Text)+"\n", MaxOutputChunkSize) {
				events = append(events, StreamEvent{Kind: EventOutput, Text: chunk})
			}
		case "tool_use":
			events = append(events, StreamEvent{Kind: EventProgress, Text: describeToolUse(block)})
		}
	}
	return events
}

func assistantContent(event claudeEvent) []claudeContent {
	var message struct {
		Content []claudeContent `json:"content"`
	}
	if len(event.Message) == 0 || json.Unmarshal(event.Message, &message) != nil {
		return nil
	}
	return message.Content
}

func plainOutputEvents(chunk string) []StreamEvent {
	text := RemoveControlChars(strings.ReplaceAll(StripANSI(chunk), "\r", "\n"))
	events := []StreamEvent{}
	for _, piece := range ChunkText(text, MaxOutputChunkSize) {
		events = append(events, StreamEvent{Kind: EventOutput, Text: piece})
	}
	return events
}

func withoutMarkerLines(text string) string {
	lines := strings.Split(text, "\n")
	kept := lines[:0]
	for _, line := range lines {
		if !IsFinalAnswerMarker(strings.TrimSpace(line)) {
			kept = append(kept, line)
		}
	}
	return strings.TrimRight(strings.Join(kept, "\n"), "\n")
}

// describeToolUse summarises a tool call as a short progress message.
func describeToolUse(block claudeContent) string {
	message := block.Name
	for _, key := range []string{"description", "file_path", "path", "pattern", "command", "url"} {
		if value, ok := block.Input[key].(string); ok && strings.TrimSpace(value) != "" {
			message += " " + strings.Join(strings.Fields(value), " ")
			break
		}
	}
	return TruncateText(message, 64)
}

func (p *claudeParser) Finish(stdout, stderr string) Outcome {
	outcome := Outcome{Stderr: cleanPlainText(stderr)}
	var texts []string
	var result *claudeEvent
	var unparsed []string
	for _, line := range strings.Split(stdout, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var event claudeEvent
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			unparsed = append(unparsed, line)
			continue
		}
		switch event.Type {
		case "assistant":
			for _, block := range assistantContent(event) {
				if block.Type == "text" && strings.TrimSpace(block.Text) != "" {
					texts = append(texts, block.Text)
				}
			}
		case "result":
			current := event
			result = &current
		}
	}

	switch {
	case result != nil && result.Result != nil && strings.TrimSpace(*result.Result) != "":
		outcome.Transcript = strings.TrimSpace(*result.Result)
	case len(texts) > 0:
		outcome.Transcript = strings.TrimSpace(strings.Join(texts, "\n\n"))
	default:
		outcome.Transcript = cleanPlainText(strings.Join(unparsed, "\n"))
	}

	if result == nil {
		return outcome
	}
	if result.IsError || (result.Subtype != "" && result.Subtype != "success") {
		outcome.Failed = true
		outcome.FailureDetail = claudeFailureDetail(*result)
	}
	outcome.Usage = claudeUsage(*result)
	return outcome
}

func claudeFailureDetail(result claudeEvent) string {
	detail := "Claude Code reported " + firstNonEmpty(result.Subtype, "an error")
	if len(result.Errors) > 0 && string(result.Errors) != "null" && string(result.Errors) != "[]" {
		var messages []string
		if json.Unmarshal(result.Errors, &messages) == nil && len(messages) > 0 {
			detail += ": " + strings.Join(messages, "; ")
		} else {
			detail += ": " + string(result.Errors)
		}
	}
	return detail
}

func claudeUsage(result claudeEvent) map[string]any {
	if result.Usage == nil {
		return nil
	}
	input := usageInt(result.Usage, "input_tokens")
	cacheCreation := usageInt(result.Usage, "cache_creation_input_tokens")
	cacheRead := usageInt(result.Usage, "cache_read_input_tokens")
	output := usageInt(result.Usage, "output_tokens")
	usage := map[string]any{
		"source":                      ClaudeName,
		"estimated":                   false,
		"input_tokens":                input + cacheCreation + cacheRead,
		"uncached_input_tokens":       input,
		"cache_creation_input_tokens": cacheCreation,
		"cache_read_input_tokens":     cacheRead,
		"output_tokens":               output,
		"total_tokens":                input + cacheCreation + cacheRead + output,
	}
	if result.TotalCostUSD != nil {
		usage["cost_usd"] = *result.TotalCostUSD
	}
	return usage
}

func usageInt(usage map[string]any, key string) int64 {
	if value, ok := usage[key].(float64); ok {
		return int64(value)
	}
	return 0
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
