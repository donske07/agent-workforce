package agentruntime

import (
	"reflect"
	"strings"
	"sync"
	"testing"
)

// Forge parser tests, moved unchanged from the MCP server package.

func TestClassifyForgeStreamEventsSplitsProgressFromTranscript(t *testing.T) {
	events := ClassifyForgeStreamEvents(strings.Join([]string{
		"\x1b[32m⠏\x1b[0m Forging 2:01m · Ctrl+C to interrupt",
		FinalAnswerStartMarker,
		"## Implementation Summary",
		"",
		"Created the app.",
		FinalAnswerEndMarker,
		"● [15:04:17] Finished abc",
		"real stderr warning",
	}, "\n"), MaxOutputChunkSize)

	if len(events) != 3 {
		t.Fatalf("unexpected event count: %#v", events)
	}
	if events[0].Kind != EventProgress || events[0].Text != "Forging 2:01m" {
		t.Fatalf("unexpected progress event: %#v", events[0])
	}
	if events[1].Kind != EventOutput || events[1].Text != "## Implementation Summary\n\nCreated the app.\n" {
		t.Fatalf("unexpected summary output event: %#v", events[1])
	}
	if events[2].Kind != EventOutput || events[2].Text != "real stderr warning" {
		t.Fatalf("unexpected warning output event: %#v", events[2])
	}
}

func TestClassifyForgeStreamEventsHandlesResearchingProgressAndNonLifecycleBullets(t *testing.T) {
	events := ClassifyForgeStreamEvents(strings.Join([]string{
		"\x1b[32m⠋\x1b[0m Migrating credentials 00s · Ctrl+C to interrupt",
		"● [15:15:59] Initialize ce55f2e8-3023-4612-8de1-cc17769dc712",
		"⠹ Researching 03s · Ctrl+C to interrupt",
		"● [15:16:07] Execute [/bin/zsh] ls -la",
		"total 0",
		"⠇ Researching 16s · Ctrl+C to interrupt",
		"● [15:16:15] Update Todos 4 item(s)",
		"  󰄗 Scaffold a non-destructive Vue 3 + Vite JavaScript app in vue-app",
	}, "\n"), MaxOutputChunkSize)

	want := []StreamEvent{
		{Kind: EventProgress, Text: "Migrating credentials 00s"},
		{Kind: EventProgress, Text: "Researching 03s"},
		{Kind: EventOutput, Text: "● [15:16:07] Execute [/bin/zsh] ls -la\ntotal 0\n"},
		{Kind: EventProgress, Text: "Researching 16s"},
		{Kind: EventOutput, Text: "● [15:16:15] Update Todos 4 item(s)\n  󰄗 Scaffold a non-destructive Vue 3 + Vite JavaScript app in vue-app"},
	}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("unexpected events:\ngot  %#v\nwant %#v", events, want)
	}
}

func TestNormalizeForgeProgressMessageSupportsGenericSpinnerStatuses(t *testing.T) {
	for _, tc := range []struct {
		line string
		want string
	}{
		{line: "⠙ Researching 24s · Ctrl+C to interrupt", want: "Researching 24s"},
		{line: "⠋ Migrating credentials 00s · Ctrl+C to interrupt", want: "Migrating credentials 00s"},
		{line: "⠼ Building project 01m · Ctrl+C to interrupt", want: "Building project 01m"},
	} {
		if !isForgeProgressLine(tc.line) {
			t.Fatalf("expected progress line: %q", tc.line)
		}
		if got := normalizeForgeProgressMessage(tc.line); got != tc.want {
			t.Fatalf("unexpected normalized progress: got %q want %q", got, tc.want)
		}
	}
}

func TestCleanForgeTextRemovesAnsiProgressAndLifecycleLines(t *testing.T) {
	raw := "\x1b[36m●\x1b[0m \x1b[2m[10:29:05] \x1b[0m\x1b[2mInitialize abc\x1b[0m\nHello, I received this delegated prompt.\n\x1b[36m●\x1b[0m \x1b[2m[10:29:09] \x1b[0m\x1b[2mFinished\x1b[0m \x1b[2mabc\x1b[0m\n\r\x1b[2K\x1b[32m⠸\x1b[0m \x1b[1;32mContemplating\x1b[0m \x1b[37m02s\x1b[0m \x1b[2;37m· Ctrl+C to interrupt\x1b[0m\r\x1b[2K"
	if got := CleanForgeText(raw); got != "Hello, I received this delegated prompt." {
		t.Fatalf("unexpected cleaned text: %q", got)
	}
}

func TestForgeParserReportsNoUsage(t *testing.T) {
	outcome := Forge().NewOutputParser().Finish("hello\n", "\x1b[31mwarn\x1b[0m")
	if outcome.Transcript != "hello" || outcome.Stderr != "warn" || outcome.Failed || outcome.Usage != nil {
		t.Fatalf("unexpected outcome: %#v", outcome)
	}
}

// Claude Code stream-json parsing. The lines follow the event shapes Claude
// Code prints with --print --output-format stream-json --verbose.

var claudeStream = strings.Join([]string{
	`{"type":"system","subtype":"init","session_id":"s1","tools":["Read","Bash"],"model":"claude-x"}`,
	`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Looking at the tests."},{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"go   test ./...","description":"Run the Go tests"}}]}}`,
	`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}}`,
	`{"type":"user","message":{"role":"user","content":"a string content block"}}`,
	`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"t2","name":"Read","input":{"file_path":"/repo/main.go"}}]}}`,
	`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"` + FinalAnswerStartMarker + `\nSTATUS: completed\n` + FinalAnswerEndMarker + `"}]}}`,
	`{"type":"result","subtype":"success","is_error":false,"result":"` + FinalAnswerStartMarker + `\nSTATUS: completed\n` + FinalAnswerEndMarker + `","total_cost_usd":0.0123,"usage":{"input_tokens":10,"cache_creation_input_tokens":200,"cache_read_input_tokens":3000,"output_tokens":45}}`,
}, "\n") + "\n"

func TestClaudeParserStreamsTextAndToolProgress(t *testing.T) {
	parser := Claude().NewOutputParser()
	var events []StreamEvent
	// Feed in awkward pieces so events split across chunks are reassembled.
	for i := 0; i < len(claudeStream); i += 37 {
		end := min(i+37, len(claudeStream))
		events = append(events, parser.Feed("stdout", claudeStream[i:end])...)
	}
	want := []StreamEvent{
		{Kind: EventOutput, Text: "Looking at the tests.\n"},
		{Kind: EventProgress, Text: "Bash Run the Go tests"},
		{Kind: EventProgress, Text: "Read /repo/main.go"},
		{Kind: EventOutput, Text: "STATUS: completed\n"},
	}
	if !reflect.DeepEqual(events, want) {
		t.Fatalf("unexpected events:\ngot  %#v\nwant %#v", events, want)
	}
}

func TestClaudeParserFinishUsesResultAndReportsUsage(t *testing.T) {
	outcome := Claude().NewOutputParser().Finish(claudeStream, "")
	wantTranscript := FinalAnswerStartMarker + "\nSTATUS: completed\n" + FinalAnswerEndMarker
	if outcome.Transcript != wantTranscript {
		t.Fatalf("transcript: %q", outcome.Transcript)
	}
	if outcome.Failed {
		t.Fatalf("unexpected failure: %#v", outcome)
	}
	wantUsage := map[string]any{
		"source": "claude", "estimated": false,
		"input_tokens": int64(3210), "uncached_input_tokens": int64(10),
		"cache_creation_input_tokens": int64(200), "cache_read_input_tokens": int64(3000),
		"output_tokens": int64(45), "total_tokens": int64(3255), "cost_usd": 0.0123,
	}
	if !reflect.DeepEqual(outcome.Usage, wantUsage) {
		t.Fatalf("usage:\ngot  %#v\nwant %#v", outcome.Usage, wantUsage)
	}
}

func TestClaudeParserReportsErrorResults(t *testing.T) {
	stdout := `{"type":"result","subtype":"error_max_turns","is_error":true,"errors":["Reached max turns"],"usage":{"input_tokens":1,"output_tokens":2}}` + "\n"
	outcome := Claude().NewOutputParser().Finish(stdout, "")
	if !outcome.Failed || outcome.FailureDetail != "Claude Code reported error_max_turns: Reached max turns" {
		t.Fatalf("unexpected outcome: %#v", outcome)
	}
}

func TestClaudeParserReportsPermissionDenials(t *testing.T) {
	// Claude Code reports subtype "success" even when it denied tool calls.
	stdout := `{"type":"result","subtype":"success","is_error":false,"result":"done","permission_denials":[` +
		`{"tool_name":"Bash","tool_use_id":"a","tool_input":{"command":"go   test ./...","description":"Run tests"}},` +
		`{"tool_name":"Bash","tool_use_id":"b","tool_input":{"command":"go test ./..."}},` +
		`{"tool_name":"WebFetch","tool_use_id":"c","tool_input":{"url":"https://example.com"}},` +
		`{"tool_name":"Bash","tool_use_id":"d","tool_input":{"command":"echo \u001b[31mred"}}]}` + "\n"
	outcome := Claude().NewOutputParser().Finish(stdout, "")
	if outcome.Failed {
		t.Fatalf("denials alone must not fail the run: %#v", outcome)
	}
	want := []string{"Bash: go test ./...", "WebFetch: https://example.com", "Bash: echo [31mred"}
	if !reflect.DeepEqual(outcome.Denied, want) {
		t.Fatalf("denied:\ngot  %#v\nwant %#v", outcome.Denied, want)
	}
	if got := Claude().NewOutputParser().Finish(claudeStream, "").Denied; got != nil {
		t.Fatalf("expected no denials, got %#v", got)
	}
}

func TestClaudeParserFallsBackWithoutResultEvent(t *testing.T) {
	stdout := `{"type":"assistant","message":{"content":[{"type":"text","text":"partial answer"}]}}` + "\nnot json\n"
	outcome := Claude().NewOutputParser().Finish(stdout, "")
	if outcome.Transcript != "partial answer" || outcome.Failed || outcome.Usage != nil {
		t.Fatalf("unexpected outcome: %#v", outcome)
	}
	outcome = Claude().NewOutputParser().Finish("Error: not logged in\n", "")
	if outcome.Transcript != "Error: not logged in" {
		t.Fatalf("unparsed output should be kept for diagnostics: %#v", outcome)
	}
}

func TestClaudeParserPassesStderrThroughAndIsConcurrencySafe(t *testing.T) {
	parser := Claude().NewOutputParser()
	if got := parser.Feed("stderr", "\x1b[33mwarning\x1b[0m"); !reflect.DeepEqual(got, []StreamEvent{{Kind: EventOutput, Text: "warning"}}) {
		t.Fatalf("stderr events: %#v", got)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(2)
		go func() { defer wg.Done(); parser.Feed("stdout", claudeStream) }()
		go func() { defer wg.Done(); parser.Feed("stderr", "x") }()
	}
	wg.Wait()
}
