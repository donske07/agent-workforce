package agentruntime

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"github.com/donske07/agent-workforce/internal/product"
)

// PrintStreamer is implemented by runtimes whose non-interactive (print) mode
// can emit a structured event stream. `agent-workforce new -p` uses it to show
// which specialists are working and to format the final answer for a terminal.
// Runtimes without it have their print-mode output passed through unchanged.
type PrintStreamer interface {
	// StreamPrintArgs returns args switched to the runtime's structured
	// output. ok is false when args are not a print-mode run or already
	// choose an output format, and the run should be left alone.
	StreamPrintArgs(args []string) (streamArgs []string, ok bool)
	// ReadPrintStream reads the structured output until it ends, calling
	// onEvent as tools start and finish, and returns the final answer.
	ReadPrintStream(r io.Reader, onEvent func(PrintEvent)) (PrintResult, error)
}

// PrintEventKind says what a PrintEvent reports.
type PrintEventKind int

const (
	// PrintToolStarted: the coordinator called a tool.
	PrintToolStarted PrintEventKind = iota
	// PrintToolFinished: a tool call returned.
	PrintToolFinished
	// PrintOutput: a line that was not part of the event stream.
	PrintOutput
)

// PrintEvent is one progress update from a print-mode coordinator run.
type PrintEvent struct {
	Kind PrintEventKind
	// ID pairs a tool's start and finish events.
	ID string
	// Specialist is the agent id when the tool is an Agent Workforce
	// specialist, and empty for any other tool.
	Specialist string
	// Tool is a short description of the call, such as "Read main.go".
	Tool string
	// Failed is set on PrintToolFinished when the tool returned an error.
	Failed bool
	// Text is the line for PrintOutput.
	Text string
}

// PrintResult is the end of a print-mode coordinator run.
type PrintResult struct {
	// Answer is the coordinator's final answer, as markdown.
	Answer string
	// Failed is set when the runtime reported the run as unsuccessful.
	Failed bool
	// Detail explains a failure.
	Detail string
	// Complete is false when the stream ended without a final result.
	Complete bool
}

// StreamPrintArgs adds Claude Code's stream-json output to a print-mode run.
func (claudeRuntime) StreamPrintArgs(args []string) ([]string, bool) {
	if !claudePrintMode(args) || claudeHasFlag(args, "--output-format", "--input-format") {
		return args, false
	}
	return append([]string{"--output-format", "stream-json", "--verbose"}, args...), true
}

// ReadPrintStream reads Claude Code's stream-json output.
func (claudeRuntime) ReadPrintStream(r io.Reader, onEvent func(PrintEvent)) (PrintResult, error) {
	if onEvent == nil {
		onEvent = func(PrintEvent) {}
	}
	reader := bufio.NewReader(r)
	started := map[string]PrintEvent{}
	var texts []string
	result := PrintResult{}
	for {
		line, err := reader.ReadString('\n')
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			readPrintLine(trimmed, started, &texts, &result, onEvent)
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return result, err
		}
	}
	if !result.Complete {
		result.Answer = strings.TrimSpace(strings.Join(texts, "\n\n"))
	}
	return result, nil
}

func readPrintLine(line string, started map[string]PrintEvent, texts *[]string, result *PrintResult, onEvent func(PrintEvent)) {
	var event claudeEvent
	if err := json.Unmarshal([]byte(line), &event); err != nil {
		onEvent(PrintEvent{Kind: PrintOutput, Text: line})
		return
	}
	switch event.Type {
	case "assistant":
		for _, block := range assistantContent(event) {
			switch block.Type {
			case "text":
				if text := withoutMarkerLines(block.Text); strings.TrimSpace(text) != "" {
					*texts = append(*texts, text)
				}
			case "tool_use":
				start := PrintEvent{Kind: PrintToolStarted, ID: block.ID, Specialist: specialistFromTool(block.Name), Tool: describeToolUse(block)}
				started[block.ID] = start
				onEvent(start)
			}
		}
	case "user":
		for _, block := range assistantContent(event) {
			start, ok := started[block.ToolUseID]
			if block.Type != "tool_result" || !ok {
				continue
			}
			delete(started, block.ToolUseID)
			finish := start
			finish.Kind, finish.Failed = PrintToolFinished, block.IsError
			onEvent(finish)
		}
	case "result":
		result.Complete = true
		if event.Result != nil {
			result.Answer = strings.TrimSpace(withoutMarkerLines(*event.Result))
		}
		if event.IsError || (event.Subtype != "" && event.Subtype != "success") {
			result.Failed = true
			result.Detail = claudeFailureDetail(event)
		}
	}
}

// specialistFromTool returns the agent id behind a generated specialist tool
// name (mcp__agent-workforce-mcp-<id>__<tool>), or "" for any other tool.
func specialistFromTool(name string) string {
	rest, ok := strings.CutPrefix(name, "mcp__"+product.MCPCommand+"-")
	if !ok {
		return ""
	}
	id, _, _ := strings.Cut(rest, "__")
	return id
}

// claudeHasFlag reports whether args set any of the named flags before "--".
func claudeHasFlag(args []string, names ...string) bool {
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		name, _, _ := strings.Cut(arg, "=")
		for _, want := range names {
			if name == want {
				return true
			}
		}
	}
	return false
}
