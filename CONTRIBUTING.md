# Contributing

Thanks for improving Agent Workforce.

## Before opening a change

1. Search existing issues and pull requests.
2. For a large behavioral or architectural change, open an issue first so the scope can be agreed on.
3. Keep pull requests focused. Avoid mixing unrelated cleanup with a feature or fix.

## Development setup

Requirements:

- Go 1.25.13 or newer
- `make`
- For live integration testing, the runtime you change: ForgeCode (`forge`) or Claude Code (`claude`) on `PATH`

```sh
git clone https://github.com/donske07/agent-workforce.git
cd agent-workforce
make verify
```

Build both commands locally:

```sh
make build
./bin/agent-workforce --help
```

## Runtimes

Runtime-specific behaviour (agent file format, tool names, command-line arguments, output parsing) lives in `internal/agentruntime`, one adapter per runtime. Bundled agents and skills are written once as templates in `internal/assets/files/source` and rendered per runtime at install.

When you change a bundled agent, skill or the Forge adapter, `go test ./internal/agentruntime` compares the rendered Forge output with `internal/agentruntime/testdata/forge`. Update those files only when the Forge output is meant to change.

## Pull requests

- Add a focused regression test for bug fixes and observable behavior changes.
- Run `make verify` before submitting.
- Exercise the changed command or web flow manually.
- Update `README.md`, `SECURITY.md`, or `CHANGELOG.md` when their documented contract changes.
- Do not include credentials, local agent transcripts, `.omo/`, `.playwright-mcp/`, or generated binaries.

Security vulnerabilities must follow `SECURITY.md`, not the public issue tracker.
