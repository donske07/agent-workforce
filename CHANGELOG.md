# Changelog

All notable changes to Agent Workforce will be documented here.

The project follows Keep a Changelog and intends to use Semantic Versioning after the first public release.

## [Unreleased]

### Added

- Claude Code runtime support. Choose it with `install --runtime claude`.
- Runtime adapters (`internal/agentruntime`). Bundled agents and the delegation skill are runtime-neutral templates rendered in each runtime's format; ForgeCode output is unchanged.
- `--runtime`, `--runtime-config`, `--runtime-bin` and `--skip-runtime-validation` flags, and the `AGENT_WORKFORCE_RUNTIME` environment variable. The `--forge-*` flags still work for ForgeCode.
- Reported token usage and cost in Office run events for Claude Code specialist runs.
- `agent-workforce new -p` with Claude Code pre-approves the specialist MCP servers, so headless runs can delegate.
- Under Claude Code, specialist prompts make validation conditional on the user's command permissions. Commands that Claude Code denies are listed in the specialist result as `BLOCKED_BY_PERMISSIONS`, so the coordinator can tell the user what did not run.
- `install --specialist-allow` for Claude Code: narrow `Bash(...)` rules that specialists may run, passed as `--allowedTools`. Broad rules are rejected: bare `Bash`, wildcards, shell characters, wrappers and package runners (`sh`, `env`, `npx`, `ssh`), and subcommands that run other programs (`go run`, `npm exec`, `docker run`). Multi-purpose tools such as `go`, `git` and `make` need a subcommand or target.
- `agent-workforce new -p` with Claude Code shows specialist progress and formats the final answer when output goes to a terminal. Use `--raw` for unchanged output.
- Coordinator-driven ForgeCode sessions and MCP specialist tools.
- Local Pixel Agent Office for workforce state and Forge output.
- Agent installation, activation, validation, editing, and synchronization commands.
- Reproducible CI and tagged release archives for Linux and macOS.

### Security

- Restrict Pixel Agent Office to loopback hosts and same-origin browser requests.
- Bound Office request bodies and MCP stdio messages.
- Validate agent identifiers and manifest paths before deletion.
- For runtimes whose config directory also holds the user's own agents (Claude Code), refuse to replace files Agent Workforce did not write (checked before anything is written, so a refused install leaves no files behind), and skip legacy-name cleanup there.
- `agents delete` under Claude Code refuses to remove a file in the agents folder that Agent Workforce did not write, or that changed since, so a user's own agent with the same name is kept.
- `AGENT_WORKFORCE_CLAUDE_PERMISSION_MODE` accepts only `default`, `acceptEdits`, `plan` and `dontAsk`. Specialists refuse to run with any other value, including bypass modes.
