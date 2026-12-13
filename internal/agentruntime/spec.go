package agentruntime

import (
	"errors"
	"strings"
)

// Neutral capabilities used in bundled agent sources. Each runtime maps them
// to its own tool names; a capability with no equivalent is dropped.
const (
	CapRead           = "read"
	CapWrite          = "write"
	CapSearch         = "search"
	CapSemanticSearch = "semantic_search"
	CapRemove         = "remove"
	CapEdit           = "edit"
	CapUndo           = "undo"
	CapShell          = "shell"
	CapFetch          = "fetch"
	CapAskUser        = "ask_user"
	CapSkill          = "skill"
	CapPlan           = "plan"
	CapTodo           = "todo"
	// CapDelegate grants the coordinator every specialist's MCP tool.
	CapDelegate = "delegate"
)

var capabilities = map[string]bool{
	CapRead: true, CapWrite: true, CapSearch: true, CapSemanticSearch: true, CapRemove: true,
	CapEdit: true, CapUndo: true, CapShell: true, CapFetch: true, CapAskUser: true,
	CapSkill: true, CapPlan: true, CapTodo: true, CapDelegate: true,
}

// Tool is one entry of an agent's tools list. Capability is empty when the name
// is not a known capability or runtime tool; such names are passed through.
type Tool struct {
	Name       string
	Capability string
}

// AgentSpec is an agent definition independent of any runtime's file format.
type AgentSpec struct {
	ID              string
	Title           string
	Description     string
	ReasoningEffort string
	Tools           []Tool
	// Body is everything after the closing frontmatter delimiter.
	Body string
	// Source is the file the spec was parsed from.
	Source []byte
	// neutralKeys is true when the frontmatter uses keys only the neutral
	// format defines, so the file is not already in a runtime's native format.
	neutralKeys bool
}

// Capabilities returns the spec's capabilities in order, without duplicates.
func (s AgentSpec) Capabilities() []string {
	seen := map[string]bool{}
	out := []string{}
	for _, tool := range s.Tools {
		if tool.Capability != "" && !seen[tool.Capability] {
			seen[tool.Capability] = true
			out = append(out, tool.Capability)
		}
	}
	return out
}

// UnknownTools returns tool names that match no capability or runtime tool.
func (s AgentSpec) UnknownTools() []string {
	out := []string{}
	for _, tool := range s.Tools {
		if tool.Capability == "" {
			out = append(out, tool.Name)
		}
	}
	return out
}

// CapabilityFor maps a tool name written in any supported format (neutral,
// Forge or Claude Code) to its neutral capability.
func CapabilityFor(name string) (string, bool) {
	name = strings.TrimSpace(name)
	if capabilities[name] {
		return name, true
	}
	if capability, ok := forgeToolCapabilities[name]; ok {
		return capability, true
	}
	if capability, ok := claudeToolCapabilities[name]; ok {
		return capability, true
	}
	if isDelegateTool(name) {
		return CapDelegate, true
	}
	return "", false
}

func isDelegateTool(name string) bool {
	switch {
	case name == "agent_workforce_*", strings.HasPrefix(name, "agent_workforce_"):
		return true
	case strings.HasPrefix(name, "mcp_agent_workforce_") && strings.Contains(name, "_tool_agent_workforce_"):
		return true
	case strings.HasPrefix(name, "mcp__agent-workforce-mcp-") && strings.Contains(name, "__agent_workforce_"):
		return true
	}
	return false
}

// ParseAgent reads an agent file in the neutral, Forge or Claude Code format.
// It understands the subset of YAML frontmatter these files use: top-level
// "key: value" pairs, a "tools" block list or comma-separated inline list, and
// a nested "reasoning" block whose "effort" sets ReasoningEffort.
func ParseAgent(content []byte) (AgentSpec, error) {
	text := string(content)
	spec := AgentSpec{Source: content}
	if !strings.HasPrefix(text, "---\n") {
		return spec, errors.New("missing frontmatter")
	}
	rest := text[len("---\n"):]
	end := strings.Index(rest, "\n---\n")
	var frontmatter string
	switch {
	case strings.HasPrefix(rest, "---\n"):
		frontmatter, spec.Body = "", rest[len("---\n"):]
	case end >= 0:
		frontmatter, spec.Body = rest[:end], rest[end+len("\n---\n"):]
	case strings.HasSuffix(rest, "\n---"):
		frontmatter = strings.TrimSuffix(rest, "\n---")
	default:
		return spec, errors.New("unterminated frontmatter")
	}

	block := ""
	for _, line := range strings.Split(frontmatter, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indented := strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")
		if indented {
			switch {
			case block == "tools" && strings.HasPrefix(trimmed, "- "):
				spec.addTool(unquote(strings.TrimSpace(strings.TrimPrefix(trimmed, "- "))))
			case block == "reasoning":
				if key, value, ok := strings.Cut(trimmed, ":"); ok && strings.TrimSpace(key) == "effort" {
					spec.ReasoningEffort = unquote(strings.TrimSpace(value))
				}
			}
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			block = ""
			continue
		}
		key = strings.TrimSpace(key)
		value = unquote(strings.TrimSpace(value))
		block = ""
		switch key {
		case "id", "name":
			if spec.ID == "" || key == "id" {
				spec.ID = value
			}
		case "title":
			spec.Title = value
		case "description":
			spec.Description = value
		case "reasoning_effort":
			spec.ReasoningEffort = value
			spec.neutralKeys = true
		case "reasoning":
			block = "reasoning"
		case "tools":
			if value == "" {
				block = "tools"
				continue
			}
			for _, item := range strings.Split(strings.Trim(value, "[]"), ",") {
				spec.addTool(unquote(strings.TrimSpace(item)))
			}
		}
	}
	return spec, nil
}

func (s *AgentSpec) addTool(name string) {
	if name == "" {
		return
	}
	capability, _ := CapabilityFor(name)
	s.Tools = append(s.Tools, Tool{Name: name, Capability: capability})
}

func unquote(value string) string {
	if len(value) >= 2 {
		if (value[0] == '"' && value[len(value)-1] == '"') || (value[0] == '\'' && value[len(value)-1] == '\'') {
			return value[1 : len(value)-1]
		}
	}
	return value
}

// renderToolNames maps the spec's tools to one runtime's names, keeping the
// source order, passing unknown names through and dropping duplicates.
func renderToolNames(rt Runtime, spec AgentSpec) []string {
	seen := map[string]bool{}
	out := []string{}
	add := func(name string) {
		if name != "" && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	for _, tool := range spec.Tools {
		if tool.Capability == "" {
			add(tool.Name)
			continue
		}
		for _, name := range rt.ToolNames(tool.Capability) {
			add(name)
		}
	}
	return out
}

// yamlScalar quotes a value when plain YAML would misread it.
func yamlScalar(value string) string {
	if value == "" {
		return `""`
	}
	needsQuote := strings.ContainsAny(value[:1], "!&*>|%@`'\"#{}[],?:-") ||
		strings.Contains(value, ": ") || strings.Contains(value, " #") ||
		strings.HasSuffix(value, ":") || strings.TrimSpace(value) != value
	if !needsQuote {
		return value
	}
	return quote(value)
}
