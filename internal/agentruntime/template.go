package agentruntime

import (
	"bytes"
	"fmt"
	"text/template"

	"github.com/donske07/agent-workforce/internal/product"
)

// templateData is what bundled agent and skill sources can reference.
type templateData struct {
	Runtime string
	Product string
	Forge   bool
	Claude  bool
}

// ExpandTemplate renders a bundled source for one runtime. Bundled sources use
// Go text/template syntax:
//
//	{{.Product}}                      runtime product name, e.g. "Claude Code"
//	{{if .Forge}}...{{else}}...{{end}} runtime-specific wording
//	{{tool "todo"}}                   the runtime's primary tool for a capability
//	{{specialistTool "qa-programmer"}} the tool name that reaches a specialist
//	{{exampleTool "qa-programmer"}}    the name used in worked examples
//
// Custom agents written by users are never expanded.
func ExpandTemplate(rt Runtime, name string, source []byte) ([]byte, error) {
	funcs := template.FuncMap{
		"tool": func(capability string) (string, error) {
			names := rt.ToolNames(capability)
			if len(names) == 0 {
				return "", fmt.Errorf("runtime %s has no tool for capability %q", rt.Name(), capability)
			}
			return names[0], nil
		},
		"specialistTool": rt.SpecialistToolName,
		// exampleTool names a specialist in worked examples. Forge accepts the
		// raw MCP tool name there; other runtimes only expose qualified names.
		"exampleTool": func(agentID string) string {
			if rt.Name() == ForgeName {
				return product.AgentToolName(agentID)
			}
			return rt.SpecialistToolName(agentID)
		},
	}
	tmpl, err := template.New(name).Funcs(funcs).Option("missingkey=error").Parse(string(source))
	if err != nil {
		return nil, fmt.Errorf("parse template %s: %w", name, err)
	}
	var out bytes.Buffer
	data := templateData{Runtime: rt.Name(), Product: rt.Product(), Forge: rt.Name() == ForgeName, Claude: rt.Name() == ClaudeName}
	if err := tmpl.Execute(&out, data); err != nil {
		return nil, fmt.Errorf("render template %s: %w", name, err)
	}
	return out.Bytes(), nil
}

// RenderBundledAgent expands a bundled agent source and renders it in the
// runtime's agent format.
func RenderBundledAgent(rt Runtime, name string, source []byte) ([]byte, error) {
	expanded, err := ExpandTemplate(rt, name, source)
	if err != nil {
		return nil, err
	}
	spec, err := ParseAgent(expanded)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return rt.RenderAgent(spec)
}

// RenderCustomAgent renders a user-authored agent file in the runtime's format.
func RenderCustomAgent(rt Runtime, source []byte) ([]byte, error) {
	spec, err := ParseAgent(source)
	if err != nil {
		return nil, err
	}
	return rt.RenderAgent(spec)
}
