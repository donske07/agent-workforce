# Agent Workforce

Agent Workforce installs a coordinator and a set of focused specialist agents for an agent CLI: ForgeCode or Claude Code. The coordinator delegates backend, frontend, AI, workflow, policy, data, privacy/security, QA, and MCP platform work through generated MCP tools, then synthesizes the results.

It ships as two commands:

- `agent-workforce`: installation, lifecycle management, coordinator session launch, diagnostics, and Pixel Agent Office.
- `agent-workforce-mcp`: the stdio MCP server used by the generated specialist integrations.

Both commands are required for the complete workflow.

![Pixel Agent Office showing the local workforce](docs/images/pixel-agent-office.png)

## Features

- One coordinator command for starting a ForgeCode or Claude Code session.
- Nine focused MCP specialists with shared product contracts.
- Runtime adapters: agents are written once in a neutral format and installed in each runtime's own format.
- Safe, manifest-tracked installation and uninstall behavior.
- Custom agent overrides and activation management.
- A localhost-only Pixel Agent Office showing agent state and delegated specialist output.
- Machine-readable JSON output for automation-oriented commands.

## Requirements

- macOS or Linux on `amd64` or `arm64`.
- One supported runtime on `PATH` for installation and live sessions: ForgeCode (`forge`) or Claude Code (`claude`).
- Go 1.25.13 or newer only when building from source.

## Install the commands

### Release archive

Download the archive for your platform from GitHub Releases. Every archive contains both executables, this README, the project license, and third-party notices.

```sh
tar -xzf agent-workforce_v0.1.0_linux_amd64.tar.gz
install -m 0755 agent-workforce_v0.1.0_linux_amd64/agent-workforce* "$HOME/.local/bin/"
export PATH="$HOME/.local/bin:$PATH"
agent-workforce --version
```

Replace the archive name with the release and platform you downloaded. Compare the archive against its adjacent `.sha256` file before installing it.

### Build from source

```sh
git clone https://github.com/donske07/agent-workforce.git
cd agent-workforce
make install
export PATH="$HOME/.local/bin:$PATH"
agent-workforce --version
```

`make build` writes development binaries to `./bin`. `make install` verifies the project, builds both commands, and copies them to `~/.local/bin` by default. Override the destination with `make install BINDIR=/your/bin`.

## Configure a runtime

Installing the commands and installing the runtime assets are separate steps. Pick the runtime with `--runtime`; ForgeCode is the default.

```sh
agent-workforce install --yes                   # ForgeCode
agent-workforce install --yes --runtime claude  # Claude Code
agent-workforce doctor
```

The install command writes package-owned agent and skill files into the runtime's config directory, in that runtime's format. It generates specialist MCP configuration under `~/.agent-workforce/mcp` and records the runtime and every owned file in `~/.agent-workforce/manifest.json`. Later commands use the recorded runtime, so `--runtime` is only needed at install time.

Runtime precedence: `--runtime`, then `AGENT_WORKFORCE_RUNTIME`, then the installed runtime, then `forge`.

Config directory precedence:

1. `--runtime-config` (or `--forge-config` for ForgeCode)
2. `FORGE_CONFIG` or `CLAUDE_CONFIG_DIR`
3. The directory recorded at install time
4. `~/forge` for ForgeCode, `~/.claude` for Claude Code

The binary is found with `--runtime-bin` (or `--forge-bin`), then `FORGE_BIN` or `CLAUDE_BIN`, then `PATH`. Install pins the resolved path in the generated MCP config.

To switch runtimes, run `agent-workforce uninstall --yes` and then install with the new `--runtime`. Install refuses to mix runtimes.

Preview the exact actions without runtime or filesystem changes:

```sh
agent-workforce install --dry-run --skip-runtime-validation
```

### Claude Code notes

- Agents go to `~/.claude/agents` and the delegation skill to `~/.claude/skills`, next to your own. Install refuses to replace any file there that Agent Workforce did not write. Uninstall removes only files recorded in the manifest. Deactivated agents are parked in `~/.agent-workforce/disabled/claude/agents`, outside Claude Code's agents directory.
- `agent-workforce new` starts `claude --agent coordinator --mcp-config ~/.agent-workforce/mcp/agent-workforce.json`. The coordinator has no write, edit or shell tools and cannot use Claude Code's native subagents, so all implementation work goes through the MCP specialists.
- In an interactive session, Claude Code asks before the coordinator's first call to each specialist tool. To skip those prompts, add an allow rule for each specialist server you trust, such as `mcp__agent-workforce-mcp-qa-programmer`, to your Claude Code permission settings.
- In print mode (`agent-workforce new -p "…"`) Claude Code cannot ask, so `new` pre-approves the Agent Workforce specialist servers with `--allowedTools`. Specialists then run and edit files without a prompt. Pass your own `--allowedTools` to replace that list.
- Specialists run as `claude -p --agent <id>` with `--permission-mode acceptEdits`. They can read and edit files, but they can only run shell commands that your Claude Code settings permit; anything else that would prompt is denied. Denied commands are listed in the specialist's result under `BLOCKED_BY_PERMISSIONS`, and the coordinator reports the related checks as unverified.
- To let specialists run specific commands, list narrow rules when you install: `agent-workforce install --runtime claude --specialist-allow 'Bash(go test:*)' --specialist-allow 'Bash(npm run lint)'`. They apply to specialist runs only, are kept when you reinstall, and are cleared with `--specialist-allow ''`. Only `Bash(<command>)` and `Bash(<command prefix>:*)` rules are accepted. Bare `Bash`, wildcards, shell characters, and commands that run other commands (such as `sh`, `env`, `sudo`, `xargs`, `npx`, `ssh`, `python3 -c`, `go run`, `npm exec` or `docker run`) are rejected. Multi-purpose tools such as `go`, `git`, `npm`, `cargo`, `make` and `docker` need a subcommand or target, for example `Bash(go test:*)`.
  These checks narrow the rules but can't make them safe. A `:*` rule allows any further arguments, and commands such as `npm test` or `make check` run code the repository defines. Prefer exact rules, and only allow commands you would run yourself in that repository.
- Set `AGENT_WORKFORCE_CLAUDE_PERMISSION_MODE` to `default`, `acceptEdits`, `plan` or `dontAsk` to choose another mode. Bypass modes are refused. Only use modes your organisation permits.
- Office run events record the token usage and cost Claude Code reports for each specialist run. For ForgeCode, usage is estimated.

## Start working

Start the installed runtime with the coordinator and forward any remaining arguments:

```sh
agent-workforce new
agent-workforce new -p "Review this repository and propose the smallest safe implementation plan"
```

With Claude Code, a `-p` run in a terminal shows each specialist as it starts and finishes, then prints the final answer formatted for the terminal. Piped or redirected output, `--raw`, or your own `--output-format` leave Claude Code's output unchanged. Set `NO_COLOR` to turn off colour. ForgeCode output is always passed through as-is.

Manage the installed agents:

```sh
agent-workforce agents list
agent-workforce agents validate
agent-workforce agents deactivate frontend-programmer
agent-workforce agents activate frontend-programmer
agent-workforce agents sync
```

Use `agent-workforce --help` or `agent-workforce <command> --help` for the complete command reference.

## Pixel Agent Office

```sh
agent-workforce office
```

Open `http://127.0.0.1:8765`. The Office is restricted to loopback hosts and same-origin browser requests because it can display delegated prompts and command output. It intentionally cannot bind to a public or LAN interface.

## How it fits together

```text
agent-workforce new
        |
        v
coordinator (ForgeCode or Claude Code)
        |
        +--> generated MCP specialist tool
        |          |
        |          v
        |     agent-workforce-mcp
        |          |
        |          v
        |     focused specialist agent (same runtime, non-interactive)
        |
        +--> Pixel Agent Office (localhost only)
```

Bundled agent and skill sources (`internal/assets/files/source`) are runtime-neutral templates compiled into the executables. `internal/agentruntime` renders them for each runtime and holds everything else that is runtime-specific: binary and config locations, tool names, launch arguments and output parsing. Adding a runtime means adding one adapter there. Runtime state and user-authored custom agents live under `~/.agent-workforce`; integration files live under the selected runtime's config directory.

## Update and uninstall

```sh
agent-workforce update --yes
agent-workforce uninstall --yes
```

Uninstall removes only package-owned installed projections recorded by the manifest. It preserves user-authored custom agent source files unless `--remove-state` is explicitly supplied.

## Development

```sh
make verify
make build
./bin/agent-workforce --help
```

See `CONTRIBUTING.md` for the development and pull-request workflow, `SECURITY.md` for private vulnerability reporting, and `THIRD_PARTY_NOTICES.md` for dependency licensing.

## Security notes

- Treat runtime (ForgeCode or Claude Code) configuration, environment variables, and editor configuration as trusted local input.
- Do not expose Pixel Agent Office through a reverse proxy or non-loopback bind.
- MCP messages and Office request bodies are size-bounded, and deletion paths are validated before filesystem operations.
- Report vulnerabilities privately using `SECURITY.md`.

## Project license

Agent Workforce is available under the MIT License. See `LICENSE` for the full terms. Third-party dependency licenses are listed separately in `THIRD_PARTY_NOTICES.md`.
