package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/donske07/agent-workforce/internal/agentruntime"
	"github.com/donske07/agent-workforce/internal/product"
)

// fakeClaude writes a script that records its arguments and environment, then
// prints the given stream-json lines and exits with the given code.
func fakeClaude(t *testing.T, lines []string, exitCode int) (bin, logPath string) {
	t.Helper()
	dir := t.TempDir()
	logPath = filepath.Join(dir, "claude-log.json")
	outPath := filepath.Join(dir, "stdout.jsonl")
	if err := os.WriteFile(outPath, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bin = filepath.Join(dir, "claude")
	script := `#!/bin/sh
python3 - "$@" <<'PY'
import json, os, sys
with open(os.environ["CLAUDE_FAKE_LOG"], "w") as f:
    json.dump({"args": sys.argv[1:], "child": os.environ.get("AGENT_WORKFORCE_MCP_CHILD")}, f)
sys.stdout.write(open(os.environ["CLAUDE_FAKE_OUT"]).read())
PY
exit ` + strconv.Itoa(exitCode) + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_FAKE_LOG", logPath)
	t.Setenv("CLAUDE_FAKE_OUT", outPath)
	t.Setenv(agentruntime.EnvRuntime, agentruntime.ClaudeName)
	t.Setenv(agentruntime.EnvRuntimeBin, bin)
	t.Setenv(agentruntime.EnvClaudePermissionMode, "")
	return bin, logPath
}

func jsonLine(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestClaudeRuntimeRunsSpecialistAndReturnsFinalAnswer(t *testing.T) {
	final := finalAnswerStartMarker + "\nSTATUS: completed\nSUMMARY:\nAdded the test.\n" + finalAnswerEndMarker
	_, logPath := fakeClaude(t, []string{
		`{"type":"system","subtype":"init","session_id":"s"}`,
		jsonLine(t, map[string]any{"type": "assistant", "message": map[string]any{"content": []any{
			map[string]any{"type": "text", "text": "Working on it."},
			map[string]any{"type": "tool_use", "name": "Bash", "input": map[string]any{"command": "go test ./..."}},
		}}}),
		jsonLine(t, map[string]any{"type": "assistant", "message": map[string]any{"content": []any{map[string]any{"type": "text", "text": final}}}}),
		jsonLine(t, map[string]any{"type": "result", "subtype": "success", "is_error": false, "result": final,
			"usage": map[string]any{"input_tokens": 5, "cache_read_input_tokens": 100, "output_tokens": 20}, "total_cost_usd": 0.01}),
	}, 0)

	var events []map[string]any
	state := &serverState{
		notifyOffice:    func(agentID, state, title, officeURL string) bool { return true },
		postOfficeEvent: func(event map[string]any, officeURL string) bool { events = append(events, event); return true },
		runSpecialist:   defaultRunner,
	}
	result := state.handleToolCall(callParams{Name: product.AgentToolName("qa-programmer"), Arguments: map[string]any{"task": "add a test"}})

	if got := resultText(t, result, false); got != "STATUS: completed\nSUMMARY:\nAdded the test." {
		t.Fatalf("unexpected final answer: %q", got)
	}

	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	var call struct {
		Args  []string `json:"args"`
		Child string   `json:"child"`
	}
	if err := json.Unmarshal(data, &call); err != nil {
		t.Fatal(err)
	}
	wantPrefix := []string{"--agent", "qa-programmer", "--output-format", "stream-json", "--verbose", "--permission-mode", "acceptEdits", "--no-session-persistence", "-p"}
	if len(call.Args) != len(wantPrefix)+1 || strings.Join(call.Args[:len(wantPrefix)], " ") != strings.Join(wantPrefix, " ") {
		t.Fatalf("unexpected claude args: %#v", call.Args)
	}
	if !strings.Contains(call.Args[len(call.Args)-1], "Task:\nadd a test") {
		t.Fatalf("prompt not passed: %q", call.Args[len(call.Args)-1])
	}
	if call.Child != "1" {
		t.Fatalf("expected child dispatch marker, got %q", call.Child)
	}

	if events[0]["type"] != runStartedEvent || events[0]["runtime"] != "claude" || !strings.HasPrefix(events[0]["command"].(string), "claude --agent qa-programmer") {
		t.Fatalf("unexpected start event: %#v", events[0])
	}
	var kinds []string
	for _, event := range events[1 : len(events)-1] {
		kinds = append(kinds, event["type"].(string))
	}
	if strings.Join(kinds, ",") != "forge_output,forge_progress,forge_output" {
		t.Fatalf("unexpected streamed events: %v", kinds)
	}
	if events[2]["message"] != "Bash go test ./..." {
		t.Fatalf("unexpected progress message: %#v", events[2])
	}
	finished := events[len(events)-1]
	usage := finished["token_usage"].(map[string]any)
	if finished["ok"] != true || usage["source"] != "claude" || usage["total_tokens"] != int64(125) {
		t.Fatalf("unexpected finish event: %#v", finished)
	}
}

func TestClaudeRuntimeReportsDeniedCommands(t *testing.T) {
	final := finalAnswerStartMarker + "\nSTATUS: completed\nSUMMARY:\nAdded the test.\n" + finalAnswerEndMarker
	fakeClaude(t, []string{
		jsonLine(t, map[string]any{"type": "result", "subtype": "success", "is_error": false, "result": final,
			"permission_denials": []any{map[string]any{"tool_name": "Bash", "tool_use_id": "t1", "tool_input": map[string]any{"command": "go test ./..."}}}}),
	}, 0)
	state := &serverState{
		notifyOffice:    func(agentID, state, title, officeURL string) bool { return false },
		postOfficeEvent: func(event map[string]any, officeURL string) bool { return true },
		runSpecialist:   defaultRunner,
	}
	result := state.handleToolCall(callParams{Name: product.AgentToolName("qa-programmer"), Arguments: map[string]any{"task": "add a test"}})
	want := "STATUS: completed\nSUMMARY:\nAdded the test.\n\n" +
		"BLOCKED_BY_PERMISSIONS (these tool calls were denied and did not run; any result that depends on them is unverified):\n" +
		"- Bash: go test ./..."
	if got := resultText(t, result, false); got != want {
		t.Fatalf("unexpected result:\n%s", got)
	}
}

func TestClaudeRuntimeReportsErrorResultEvenWhenExitZero(t *testing.T) {
	fakeClaude(t, []string{
		jsonLine(t, map[string]any{"type": "result", "subtype": "error_during_execution", "is_error": true, "errors": []string{"permission denied for Bash"}}),
	}, 0)
	state := &serverState{
		notifyOffice:    func(agentID, state, title, officeURL string) bool { return false },
		postOfficeEvent: func(event map[string]any, officeURL string) bool { return true },
		runSpecialist:   defaultRunner,
	}
	result := state.handleToolCall(callParams{Name: product.AgentToolName("qa-programmer"), Arguments: map[string]any{"task": "run tests"}})
	text := resultText(t, result, true)
	if !strings.Contains(text, "Claude Code reported error_during_execution: permission denied for Bash") {
		t.Fatalf("failure detail missing:\n%s", text)
	}
}

func TestUnknownRuntimeFailsTheToolCall(t *testing.T) {
	t.Setenv(agentruntime.EnvRuntime, "vim")
	state := &serverState{
		notifyOffice: func(agentID, state, title, officeURL string) bool {
			t.Fatal("office must not be notified for a misconfigured runtime")
			return false
		},
		runSpecialist: func(_ agentruntime.Runtime, agent product.Agent, prompt string, onOutput outputHandler) runResult {
			t.Fatal("no specialist should run")
			return runResult{}
		},
	}
	result := state.handleToolCall(callParams{Name: product.AgentToolName("qa-programmer"), Arguments: map[string]any{"task": "x"}})
	if text := resultText(t, result, true); !strings.Contains(text, `unknown runtime "vim"`) {
		t.Fatalf("unexpected failure text:\n%s", text)
	}
}

func TestClaudeRuntimeRefusesInvalidPermissionSettings(t *testing.T) {
	for name, env := range map[string][2]string{
		"bypass mode": {agentruntime.EnvClaudePermissionMode, "bypassPermissions"},
		"broad rule":  {agentruntime.EnvClaudeAllowedTools, "Bash(*)"},
	} {
		t.Run(name, func(t *testing.T) {
			_, logPath := fakeClaude(t, []string{`{"type":"result","subtype":"success","result":"ran"}`}, 0)
			t.Setenv(env[0], env[1])
			state := &serverState{
				notifyOffice:    func(agentID, state, title, officeURL string) bool { return false },
				postOfficeEvent: func(event map[string]any, officeURL string) bool { return true },
				runSpecialist:   defaultRunner,
			}
			result := state.handleToolCall(callParams{Name: product.AgentToolName("qa-programmer"), Arguments: map[string]any{"task": "run tests"}})
			if text := resultText(t, result, true); !strings.Contains(text, env[0]) {
				t.Fatalf("failure should name %s:\n%s", env[0], text)
			}
			if _, err := os.Stat(logPath); !os.IsNotExist(err) {
				t.Fatal("claude must not run with invalid permission settings")
			}
		})
	}
}
