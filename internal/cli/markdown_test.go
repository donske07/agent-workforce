package cli

import (
	"bytes"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/donske07/agent-workforce/internal/agentruntime"
	"github.com/donske07/agent-workforce/internal/product"
)

func TestRenderMarkdownPlain(t *testing.T) {
	source := strings.Join([]string{
		"# Plan",
		"",
		"",
		"Fix **the bug** in `calc.py` and see [docs](https://example.com) or snake_case_name.",
		"- first *item*",
		"  - nested",
		"- [x] done task",
		"1. step one",
		"> quoted",
		"---",
		"```go",
		"x := **not bold**",
		"```",
		"| Agent | Role |",
		"| --- | :---: |",
		"| qa | tests |",
		"| backend-programmer | APIs |",
		"### Small heading",
	}, "\n")
	got := renderMarkdown(source, false, 80)
	want := strings.Join([]string{
		"Plan",
		"────",
		"",
		"Fix the bug in `calc.py` and see docs (https://example.com) or snake_case_name.",
		"• first item",
		"  • nested",
		"☑ done task",
		"1. step one",
		"│ quoted",
		strings.Repeat("─", 60),
		"  │ x := **not bold**",
		"",
		"Agent              │ Role",
		"───────────────────┼──────",
		"qa                 │ tests",
		"backend-programmer │ APIs",
		"",
		"Small heading",
	}, "\n") + "\n"
	if got != want {
		t.Fatalf("plain render mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestRenderMarkdownColourAndWideTables(t *testing.T) {
	got := renderMarkdown("## Title\nUse **bold** and `code`.", true, 80)
	for _, want := range []string{ansiBold + ansiCyan + "Title" + ansiReset, ansiBold + "bold" + ansiReset, ansiYellow + "code" + ansiReset} {
		if !strings.Contains(got, want) {
			t.Fatalf("expected %q in %q", want, got)
		}
	}
	if plain := agentruntime.StripANSI(got); plain != "Title\nUse bold and code.\n" {
		t.Fatalf("unexpected visible text: %q", plain)
	}

	wide := "| Agent | Notes |\n|---|---|\n| qa | " + strings.Repeat("long ", 30) + "|"
	got = renderMarkdown(wide, false, 40)
	if !strings.Contains(got, "• Agent: qa\n  Notes: long long") {
		t.Fatalf("wide table should fall back to one row per item:\n%s", got)
	}
	if got := renderMarkdown("| not | a table |\nplain", false, 80); got != "| not | a table |\nplain\n" {
		t.Fatalf("pipe line without separator should stay as written: %q", got)
	}
}

func TestPrintViewShowsProgressAndAnswer(t *testing.T) {
	stream := strings.Join([]string{
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"a","name":"Read","input":{"file_path":"calc.py"}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"a"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"b","name":"mcp__agent-workforce-mcp-backend-programmer__agent_workforce_backend_programmer","input":{}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"b"}]}}`,
		`{"type":"result","subtype":"success","is_error":false,"result":"## Role\n- builds **APIs**"}`,
	}, "\n")
	var stdout, stderr bytes.Buffer
	view := printView{stdout: &stdout, stderr: &stderr, width: 80}
	result, err := view.follow(strings.NewReader(stream), agentruntime.Claude().(agentruntime.PrintStreamer))
	if err := view.finish(result, err); err != nil {
		t.Fatal(err)
	}
	if stdout.String() != "Role\n────\n• builds APIs\n" {
		t.Fatalf("unexpected answer: %q", stdout.String())
	}
	progress := stderr.String()
	for _, want := range []string{"Coordinator working…", "· Read calc.py", "→ backend-programmer working…", "✓ backend-programmer done", "Finished in"} {
		if !strings.Contains(progress, want) {
			t.Fatalf("expected %q in progress:\n%s", want, progress)
		}
	}
	if strings.Contains(progress, "\x1b[") {
		t.Fatalf("no colour expected when colour is off: %q", progress)
	}

	stdout.Reset()
	err = view.finish(agentruntime.PrintResult{Answer: "partial", Failed: true, Detail: "Claude Code reported error_max_turns", Complete: true}, nil)
	if err == nil || err.Error() != "Claude Code reported error_max_turns" || stdout.String() != "partial\n" {
		t.Fatalf("failed run: err=%v stdout=%q", err, stdout.String())
	}
	if err := view.finish(agentruntime.PrintResult{}, nil); err == nil || !strings.Contains(err.Error(), "before giving a final answer") {
		t.Fatalf("incomplete run should be an error, got %v", err)
	}
}

func TestNewFormatsPrintModeOnlyInTerminal(t *testing.T) {
	home := useTempHome(t)
	t.Setenv(agentruntime.EnvRuntime, "")
	writeTestFile(t, mcpConfigPath(), "{}")

	var formatted, passthrough []string
	previousPrint, previousRunner, previousTTY := printRunner, coordinatorRunner, stdoutIsTerminal
	printRunner = func(_ string, args []string, _ agentruntime.PrintStreamer) error {
		formatted = append([]string(nil), args...)
		return nil
	}
	coordinatorRunner = func(_ string, args []string) error {
		passthrough = append([]string(nil), args...)
		return nil
	}
	t.Cleanup(func() { printRunner, coordinatorRunner, stdoutIsTerminal = previousPrint, previousRunner, previousTTY })

	run := func(tty bool, args ...string) {
		t.Helper()
		formatted, passthrough = nil, nil
		stdoutIsTerminal = func() bool { return tty }
		cmd := newCommand(&CommonOptions{RuntimeConfig: filepath.Join(home, ".claude")})
		cmd.SetArgs(append([]string{"--runtime", "claude", "--runtime-bin", "/custom/claude"}, args...))
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
	}

	run(true, "-p", "Review")
	if len(formatted) < 3 || !reflect.DeepEqual(formatted[:3], []string{"--output-format", "stream-json", "--verbose"}) || formatted[len(formatted)-2] != "--allowedTools" {
		t.Fatalf("terminal print run should stream and pre-approve specialists: %v", formatted)
	}
	run(false, "-p", "Review")
	if formatted != nil || passthrough == nil || strings.Contains(strings.Join(passthrough, " "), "stream-json") {
		t.Fatalf("piped output should pass through unchanged: formatted=%v passthrough=%v", formatted, passthrough)
	}
	run(true, "--raw", "-p", "Review")
	if formatted != nil || reflect.DeepEqual(passthrough, nil) || strings.Contains(strings.Join(passthrough, " "), "--raw") {
		t.Fatalf("--raw should pass through and not reach the runtime: formatted=%v passthrough=%v", formatted, passthrough)
	}
	run(true, "-p", "--output-format", "json", "Review")
	if formatted != nil || passthrough == nil {
		t.Fatalf("own --output-format should pass through: formatted=%v", formatted)
	}
	run(true, "Review")
	if formatted != nil || passthrough[0] != "--agent" || passthrough[1] != product.CoordinatorAgentID {
		t.Fatalf("interactive run should pass through: formatted=%v passthrough=%v", formatted, passthrough)
	}
}
