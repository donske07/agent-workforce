package agentruntime

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/donske07/agent-workforce/internal/product"
)

// ClaudeName identifies the Claude Code runtime.
const ClaudeName = "claude"

// EnvClaudePermissionMode sets the --permission-mode specialists run with.
// Specialists run non-interactively, so anything that would prompt is denied.
// Only the modes in claudePermissionModes are accepted; bypass modes are not.
const EnvClaudePermissionMode = "AGENT_WORKFORCE_CLAUDE_PERMISSION_MODE"

// EnvClaudeAllowedTools holds the user's specialist allowlist: narrow
// Bash(...) rules, one per line, passed to specialists as --allowedTools.
// install --specialist-allow writes it into the generated MCP config.
const EnvClaudeAllowedTools = "AGENT_WORKFORCE_CLAUDE_ALLOWED_TOOLS"

var claudePermissionModes = []string{"default", "acceptEdits", "plan", "dontAsk"}

// DefaultClaudePermissionMode lets specialists edit files without prompting.
// Shell commands still need permission from the user's Claude Code settings,
// such as an allow rule; anything else that would prompt is denied. The result
// event lists denied calls, and the parser reports them in Outcome.Denied.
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

// SpecialistArgs never passes an invalid permission mode or allow rule: the
// MCP server calls CheckSpecialistConfig first and refuses to run on errors,
// and here anything invalid falls back to the safe default.
func (claudeRuntime) SpecialistArgs(agentID, prompt string) []string {
	mode, err := ClaudePermissionMode()
	if err != nil {
		mode = DefaultClaudePermissionMode
	}
	args := []string{
		"--agent", agentID,
		"--output-format", "stream-json",
		"--verbose",
		"--permission-mode", mode,
		"--no-session-persistence",
	}
	if rules, err := ClaudeAllowedTools(); err == nil && len(rules) > 0 {
		// One value per rule; -p ends the variadic list. Rules always start
		// with "Bash(", so none can be read as a flag.
		args = append(append(args, "--allowedTools"), rules...)
	}
	return append(args, "-p", prompt)
}

// CheckSpecialistConfig reports an invalid permission mode or allow rule in
// the environment the MCP server runs specialists with.
func (claudeRuntime) CheckSpecialistConfig() error {
	if _, err := ClaudePermissionMode(); err != nil {
		return err
	}
	_, err := ClaudeAllowedTools()
	return err
}

// ClaudePermissionMode returns the specialist permission mode from
// AGENT_WORKFORCE_CLAUDE_PERMISSION_MODE, or the default.
func ClaudePermissionMode() (string, error) {
	mode := strings.TrimSpace(os.Getenv(EnvClaudePermissionMode))
	if mode == "" {
		return DefaultClaudePermissionMode, nil
	}
	for _, allowed := range claudePermissionModes {
		if mode == allowed {
			return mode, nil
		}
	}
	return "", fmt.Errorf("%s=%q is not allowed; use one of %s", EnvClaudePermissionMode, mode, strings.Join(claudePermissionModes, ", "))
}

// ClaudeAllowedTools returns the validated specialist allowlist from
// AGENT_WORKFORCE_CLAUDE_ALLOWED_TOOLS. Any invalid rule is an error.
func ClaudeAllowedTools() ([]string, error) {
	var rules []string
	for _, line := range strings.Split(os.Getenv(EnvClaudeAllowedTools), "\n") {
		rule := strings.TrimSpace(line)
		if rule == "" {
			continue
		}
		if err := ValidateClaudeAllowRule(rule); err != nil {
			return nil, fmt.Errorf("%s: %w", EnvClaudeAllowedTools, err)
		}
		rules = append(rules, rule)
	}
	return rules, nil
}

var claudeAllowRuleRegexp = regexp.MustCompile(`^Bash\(([^()]*?)(:\*)?\)$`)

// claudeUnsafeRuleChars could chain, redirect, substitute or quote commands,
// or widen a rule beyond its prefix.
const claudeUnsafeRuleChars = "*?;&|<>$`'\"\\,!{}[]\n\r\t"

// claudeWrapperCommands run whatever follows them, so a rule for them would
// allow any command.
var claudeWrapperCommands = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "fish": true, "dash": true, "ksh": true, "csh": true, "tcsh": true,
	"env": true, "sudo": true, "doas": true, "su": true, "xargs": true, "eval": true, "exec": true,
	"nohup": true, "command": true, "builtin": true, "time": true, "timeout": true, "nice": true,
	"watch": true, "script": true, "find": true, "parallel": true,
	// Package runners download and run arbitrary packages.
	"npx": true, "pnpx": true, "bunx": true, "uvx": true, "pipx": true,
	// Remote shells, debuggers and process wrappers run the program they are given.
	"ssh": true, "chroot": true, "strace": true, "ltrace": true, "dtrace": true, "gdb": true, "lldb": true,
	"stdbuf": true, "unbuffer": true, "arch": true, "caffeinate": true, "flock": true, "setsid": true,
	"nsenter": true, "unshare": true, "runuser": true, "ionice": true, "taskset": true,
	// awk programs can call system().
	"awk": true, "gawk": true, "nawk": true, "mawk": true,
}

// claudeSubcommandTools do many unrelated things, so a rule must name a
// subcommand (or a make target), never just the tool or a global flag such as
// git -c. The listed subcommands run other programs and are rejected.
var claudeSubcommandTools = map[string]map[string]bool{
	"go":      {"run": true, "generate": true, "tool": true},
	"git":     {"config": true, "submodule": true, "bisect": true, "filter-branch": true, "difftool": true, "mergetool": true},
	"npm":     {"exec": true, "x": true, "explore": true, "create": true, "init": true},
	"pnpm":    {"exec": true, "dlx": true, "create": true},
	"yarn":    {"exec": true, "dlx": true, "create": true},
	"bun":     {"x": true, "exec": true, "create": true},
	"cargo":   {},
	"make":    {},
	"uv":      {"run": true, "tool": true},
	"poetry":  {"run": true, "shell": true},
	"docker":  {"run": true, "exec": true, "compose": true, "create": true, "start": true},
	"podman":  {"run": true, "exec": true, "compose": true, "create": true, "start": true},
	"kubectl": {"exec": true, "run": true, "debug": true, "attach": true},
}

// claudeInterpreters run code given on the command line, so a rule must name
// what they run, not just the interpreter or its inline-code flag.
var claudeInterpreters = map[string]bool{
	"python": true, "python3": true, "node": true, "deno": true, "bun": true, "perl": true,
	"ruby": true, "php": true, "lua": true, "osascript": true, "pwsh": true, "powershell": true,
}

var claudeInlineCodeFlags = map[string]bool{"-c": true, "-e": true, "-E": true, "--eval": true, "--command": true, "-p": true, "--print": true}

// ValidateClaudeAllowRule accepts only narrow shell rules: Bash(<prefix>) for
// one exact command or Bash(<prefix>:*) for a command prefix. It rejects bare
// Bash, wildcards, shell metacharacters, and commands that run other commands.
// It cannot make a rule safe: a prefix rule allows any later arguments, and
// commands such as npm test or make check run code the repository defines.
func ValidateClaudeAllowRule(rule string) error {
	invalid := func(reason string) error {
		return fmt.Errorf("allow rule %q rejected: %s", rule, reason)
	}
	match := claudeAllowRuleRegexp.FindStringSubmatch(rule)
	if match == nil {
		return invalid("use Bash(<command>) or Bash(<command prefix>:*), for example Bash(go test:*)")
	}
	prefix := match[1]
	if strings.ContainsAny(prefix, claudeUnsafeRuleChars) {
		return invalid("the command may not contain wildcards, quotes, or shell characters")
	}
	words := strings.Fields(prefix)
	if len(words) == 0 || strings.Join(words, " ") != prefix {
		return invalid("name a command, with single spaces and no leading or trailing space")
	}
	program := strings.ToLower(filepath.Base(words[0]))
	if strings.HasPrefix(program, "-") {
		return invalid("the rule must start with a command, not a flag")
	}
	if claudeWrapperCommands[program] {
		return invalid(program + " runs other commands, so it would allow anything")
	}
	if blocked, ok := claudeSubcommandTools[program]; ok {
		if len(words) < 2 || strings.HasPrefix(words[1], "-") || strings.Contains(words[1], "=") {
			return invalid(program + " does many things; name a subcommand or target, for example Bash(" + program + " test:*)")
		}
		if blocked[words[1]] {
			return invalid(program + " " + words[1] + " runs other programs, so it would allow anything")
		}
	}
	if claudeInterpreters[strings.TrimRight(program, "0123456789.")] {
		if len(words) < 2 || claudeInlineCodeFlags[words[1]] {
			return invalid(program + " runs arbitrary code; name the module or script, for example Bash(python3 -m pytest:*)")
		}
	}
	return nil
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
	// PermissionDenials lists tool calls the permission settings denied.
	// Claude Code still reports subtype "success" for such a run.
	PermissionDenials []claudeDenial `json:"permission_denials"`
}

type claudeDenial struct {
	ToolName  string         `json:"tool_name"`
	ToolInput map[string]any `json:"tool_input"`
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
	outcome.Denied = claudeDenied(result.PermissionDenials)
	return outcome
}

// maxDeniedEntries bounds how many denied calls are reported back.
const maxDeniedEntries = 20

// claudeDenied describes each denied tool call once, in order: the command for
// Bash, otherwise the tool name and its main argument.
func claudeDenied(denials []claudeDenial) []string {
	var described []string
	seen := map[string]bool{}
	for _, denial := range denials {
		text := denial.ToolName
		if command, ok := denial.ToolInput["command"].(string); ok && strings.TrimSpace(command) != "" {
			text += ": " + strings.Join(strings.Fields(command), " ")
		} else {
			for _, key := range []string{"file_path", "path", "pattern", "url"} {
				if value, ok := denial.ToolInput[key].(string); ok && strings.TrimSpace(value) != "" {
					text += ": " + value
					break
				}
			}
		}
		text = RemoveControlChars(TruncateText(text, 300))
		if text == "" || seen[text] {
			continue
		}
		seen[text] = true
		described = append(described, text)
		if len(described) == maxDeniedEntries {
			break
		}
	}
	return described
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
