package agentruntime

import (
	"reflect"
	"strings"
	"testing"
)

func TestClaudePermissionModeRejectsBypass(t *testing.T) {
	for _, mode := range []string{"bypassPermissions", "auto", "yolo"} {
		t.Setenv(EnvClaudePermissionMode, mode)
		if _, err := ClaudePermissionMode(); err == nil {
			t.Fatalf("%s must be rejected", mode)
		}
		if err := (claudeRuntime{}).CheckSpecialistConfig(); err == nil {
			t.Fatalf("config check must fail for %s", mode)
		}
		if args := Claude().SpecialistArgs("qa-programmer", "x"); args[6] != DefaultClaudePermissionMode {
			t.Fatalf("%s reached the command line: %v", mode, args)
		}
	}
	for _, mode := range []string{"", "default", "acceptEdits", "plan", "dontAsk"} {
		t.Setenv(EnvClaudePermissionMode, mode)
		if _, err := ClaudePermissionMode(); err != nil {
			t.Fatalf("%q should be accepted: %v", mode, err)
		}
	}
}

func TestValidateClaudeAllowRule(t *testing.T) {
	for _, rule := range []string{
		"Bash(go test:*)",
		"Bash(go vet ./...)",
		"Bash(npm run lint)",
		"Bash(python3 -m pytest:*)",
		"Bash(/usr/local/bin/go build:*)",
		"Bash(make check)",
		"Bash(git status)",
		"Bash(git diff:*)",
		"Bash(npm test)",
		"Bash(npm run lint)",
		"Bash(cargo test:*)",
		"Bash(docker build:*)",
		"Bash(uv sync)",
	} {
		if err := ValidateClaudeAllowRule(rule); err != nil {
			t.Fatalf("%s should be accepted: %v", rule, err)
		}
	}
	for _, rule := range []string{
		"Bash", "Bash()", "Bash(*)", "Bash(:*)", "Bash(go test *)", "Bash(go *:*)",
		"Bash(go test && rm -rf /:*)", "Bash(go test; ls)", "Bash(go test | tee x)", "Bash(go test > out)",
		"Bash(echo $(id))", "Bash(echo `id`)", "Bash(go test,Bash)", "Bash('go test')",
		"Bash( go test)", "Bash(go  test)", "Bash(--version)",
		"Bash(sh:*)", "Bash(bash -c:*)", "Bash(/bin/zsh:*)", "Bash(env:*)", "Bash(sudo go test)", "Bash(xargs:*)",
		"Bash(find . -name x:*)", "Bash(python3:*)", "Bash(python3.12 -c:*)", "Bash(node -e:*)", "Bash(perl:*)",
		"Read", "Edit(*)", "WebFetch", "mcp__server__tool", "bash(go test:*)",
		// Package runners, remote shells and process wrappers.
		"Bash(npx:*)", "Bash(npx tsc)", "Bash(bunx:*)", "Bash(uvx:*)", "Bash(pnpx:*)", "Bash(ssh:*)", "Bash(chroot:*)",
		"Bash(strace:*)", "Bash(stdbuf:*)", "Bash(arch:*)", "Bash(caffeinate:*)", "Bash(awk:*)",
		// Multi-purpose tools without a subcommand, or with one that runs other programs.
		"Bash(go:*)", "Bash(git:*)", "Bash(make:*)", "Bash(cargo:*)", "Bash(npm:*)", "Bash(docker:*)",
		"Bash(git -c:*)", "Bash(make SHELL=sh:*)", "Bash(go run:*)", "Bash(go generate:*)", "Bash(go tool:*)",
		"Bash(git config:*)", "Bash(git submodule:*)", "Bash(npm exec:*)", "Bash(npm x:*)", "Bash(pnpm dlx:*)",
		"Bash(yarn dlx:*)", "Bash(bun x:*)", "Bash(uv run:*)", "Bash(poetry run:*)", "Bash(docker run:*)",
		"Bash(docker exec:*)", "Bash(kubectl exec:*)", "Bash(/usr/bin/git config:*)",
	} {
		if err := ValidateClaudeAllowRule(rule); err == nil {
			t.Fatalf("%s should be rejected", rule)
		}
	}
}

func TestClaudeSpecialistArgsPassAllowList(t *testing.T) {
	t.Setenv(EnvClaudePermissionMode, "")
	t.Setenv(EnvClaudeAllowedTools, "Bash(go test:*)\n\n  Bash(npm run lint)  \n")
	got := Claude().SpecialistArgs("qa-programmer", "Task:\nx")
	want := []string{"--agent", "qa-programmer", "--output-format", "stream-json", "--verbose", "--permission-mode", "acceptEdits", "--no-session-persistence",
		"--allowedTools", "Bash(go test:*)", "Bash(npm run lint)", "-p", "Task:\nx"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("args:\ngot  %v\nwant %v", got, want)
	}
	if display := SpecialistDisplayCommand(Claude(), "qa-programmer", "x"); !strings.Contains(display, `--allowedTools "Bash(go test:*)" "Bash(npm run lint)" -p "x"`) {
		t.Fatalf("display command: %s", display)
	}

	t.Setenv(EnvClaudeAllowedTools, "Bash(go test:*)\nBash(*)")
	if err := (claudeRuntime{}).CheckSpecialistConfig(); err == nil || !strings.Contains(err.Error(), "Bash(*)") {
		t.Fatalf("expected the broad rule to fail the check, got %v", err)
	}
	for _, arg := range Claude().SpecialistArgs("qa-programmer", "x") {
		if arg == "--allowedTools" {
			t.Fatal("an invalid allowlist must not be passed at all")
		}
	}
}
