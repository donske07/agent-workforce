package assets

import "embed"

// Files embeds the Agent Workforce frontend, runtime-neutral bundled agent and skill sources.
//
//go:embed files/frontend/* files/source/agents/*.md files/source/skills/*/SKILL.md
var Files embed.FS
