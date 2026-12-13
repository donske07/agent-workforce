package agentruntime

import (
	"reflect"
	"strings"
	"testing"
)

func TestClaudeStreamPrintArgs(t *testing.T) {
	streamer, ok := Claude().(PrintStreamer)
	if !ok {
		t.Fatal("claude runtime should implement PrintStreamer")
	}
	if _, ok := Forge().(PrintStreamer); ok {
		t.Fatal("forge runtime should not implement PrintStreamer")
	}
	got, ok := streamer.StreamPrintArgs([]string{"--agent", "coordinator", "-p", "x"})
	want := []string{"--output-format", "stream-json", "--verbose", "--agent", "coordinator", "-p", "x"}
	if !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("print mode: ok=%v %v", ok, got)
	}
	for name, args := range map[string][]string{
		"interactive":         {"--agent", "coordinator", "x"},
		"own output format":   {"-p", "--output-format", "json", "x"},
		"own output format=":  {"-p", "--output-format=text", "x"},
		"own input format":    {"-p", "--input-format", "stream-json"},
		"-p only after --":    {"--agent", "coordinator", "--", "-p"},
		"--print after --":    {"--", "--print"},
		"format flag after -": {"-p", "x", "--", "--output-format"},
	} {
		got, ok := streamer.StreamPrintArgs(args)
		wantOK := name == "format flag after -"
		if ok != wantOK || (!ok && !reflect.DeepEqual(got, args)) {
			t.Fatalf("%s: ok=%v %v", name, ok, got)
		}
	}
}

// claudeCoordinatorStream has the shape of a real `claude -p --output-format
// stream-json --verbose` coordinator run that delegates to one specialist.
const claudeCoordinatorStream = `{"type":"system","subtype":"init","tools":["Read","mcp__agent-workforce-mcp-qa-programmer__agent_workforce_qa_programmer"]}
{"type":"assistant","message":{"content":[{"type":"text","text":"Checking the file first."},{"type":"tool_use","id":"toolu_1","name":"Read","input":{"file_path":"/repo/calc.py"}}]}}
{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"def add(a, b): return a - b"}]}}
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"toolu_2","name":"mcp__agent-workforce-mcp-qa-programmer__agent_workforce_qa_programmer","input":{"task":"Review calc.py"}}]}}
{"type":"rate_limit_event"}
not json from the runtime
{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_2","is_error":null,"content":[{"type":"text","text":"add subtracts"}]}]}}
{"type":"assistant","message":{"content":[{"type":"text","text":"## Finding\n\nadd subtracts."}]}}
{"type":"result","subtype":"success","is_error":false,"duration_ms":9633,"result":"## Finding\n\n` + "`add`" + ` subtracts.\nAGENT_WORKFORCE_FINAL_END"}
`

func TestClaudeReadPrintStream(t *testing.T) {
	streamer := Claude().(PrintStreamer)
	var events []PrintEvent
	result, err := streamer.ReadPrintStream(strings.NewReader(claudeCoordinatorStream), func(event PrintEvent) {
		events = append(events, event)
	})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Complete || result.Failed || result.Answer != "## Finding\n\n`add` subtracts." {
		t.Fatalf("unexpected result: %+v", result)
	}
	want := []PrintEvent{
		{Kind: PrintToolStarted, ID: "toolu_1", Tool: "Read /repo/calc.py"},
		{Kind: PrintToolFinished, ID: "toolu_1", Tool: "Read /repo/calc.py"},
		{Kind: PrintToolStarted, ID: "toolu_2", Specialist: "qa-programmer", Tool: "mcp__agent-workforce-mcp-qa-programmer__agent_workforce_qa_programmer"},
		{Kind: PrintOutput, Text: "not json from the runtime"},
		{Kind: PrintToolFinished, ID: "toolu_2", Specialist: "qa-programmer", Tool: "mcp__agent-workforce-mcp-qa-programmer__agent_workforce_qa_programmer"},
	}
	for i := range want {
		want[i].Tool = TruncateText(want[i].Tool, 64)
	}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("events:\ngot  %+v\nwant %+v", events, want)
	}
}

func TestClaudeReadPrintStreamFailuresAndTruncation(t *testing.T) {
	streamer := Claude().(PrintStreamer)

	failed := `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t","name":"mcp__agent-workforce-mcp-qa-programmer__agent_workforce_qa_programmer","input":{}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t","is_error":true,"content":"boom"}]}}
{"type":"result","subtype":"error_max_turns","is_error":true,"errors":["Reached maximum number of turns"]}
`
	var finished []PrintEvent
	result, err := streamer.ReadPrintStream(strings.NewReader(failed), func(event PrintEvent) {
		if event.Kind == PrintToolFinished {
			finished = append(finished, event)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(finished) != 1 || !finished[0].Failed || finished[0].Specialist != "qa-programmer" {
		t.Fatalf("expected one failed specialist finish, got %+v", finished)
	}
	if !result.Failed || !strings.Contains(result.Detail, "error_max_turns") || !strings.Contains(result.Detail, "maximum number of turns") {
		t.Fatalf("unexpected failure result: %+v", result)
	}

	// A stream cut off before the result event keeps the assistant text, and
	// lines far longer than bufio.Scanner's default limit are read whole.
	long := strings.Repeat("x", 200_000)
	cut := `{"type":"assistant","message":{"content":[{"type":"text","text":"` + long + `"}]}}`
	result, err = streamer.ReadPrintStream(strings.NewReader(cut), nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Complete || result.Answer != long {
		t.Fatalf("expected incomplete result with the assistant text, got complete=%v len=%d", result.Complete, len(result.Answer))
	}
}

func TestSpecialistFromTool(t *testing.T) {
	for name, want := range map[string]string{
		"mcp__agent-workforce-mcp-backend-programmer__agent_workforce_backend_programmer": "backend-programmer",
		"mcp__agent-workforce-mcp-mcp-agent-platform-programmer__x":                       "mcp-agent-platform-programmer",
		"mcp__other-server__tool": "",
		"Read":                    "",
	} {
		if got := specialistFromTool(name); got != want {
			t.Fatalf("%s: got %q want %q", name, got, want)
		}
	}
}
