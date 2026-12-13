package mcp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/donske07/agent-workforce/internal/agentruntime"
	"github.com/donske07/agent-workforce/internal/product"
	"github.com/spf13/cobra"
)

type request struct {
	JSONRPC string          `json:"jsonrpc,omitempty"`
	ID      any             `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type callParams struct {
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments"`
}

const (
	mcpChildDispatchEnv    = "AGENT_WORKFORCE_MCP_CHILD"
	finalAnswerStartMarker = agentruntime.FinalAnswerStartMarker
	finalAnswerEndMarker   = agentruntime.FinalAnswerEndMarker
	maxFailureOutputChars  = 2000
	maxStdioMessageBytes   = 4 << 20
)

// Office event types. The "forge_" prefix predates runtime adapters; it is
// kept for every runtime because the Office frontend and its /forge-event
// endpoint use it.
const (
	runStartedEvent  = "forge_run_started"
	outputEvent      = "forge_output"
	progressEvent    = "forge_progress"
	runFinishedEvent = "forge_run_finished"
)

var (
	runSerial           uint64
	tokenEstimateRegexp = regexp.MustCompile(`[[:alnum:]_]+|[^[:space:]]`)
)

type officeNotifier func(agentID, state, title, officeURL string) bool

type officeEventPoster func(event map[string]any, officeURL string) bool

type outputHandler func(stream, chunk string)

// specialistRunner runs one specialist with the runtime's CLI and returns its
// raw output. Tests replace it with fakes.
type specialistRunner func(rt agentruntime.Runtime, agent product.Agent, prompt string, onOutput outputHandler) runResult

type runResult struct {
	Output   string
	Stderr   string
	ExitCode int
	Err      error
}

type serverState struct {
	notifyOffice    officeNotifier
	postOfficeEvent officeEventPoster
	runSpecialist   specialistRunner
	idleDelay       time.Duration
	agent           *product.Agent
	// runtime overrides AGENT_WORKFORCE_RUNTIME; nil means read the env.
	runtime agentruntime.Runtime
}

func newServerState(agent *product.Agent) *serverState {
	return &serverState{
		notifyOffice:    NotifyOffice,
		postOfficeEvent: PostOfficeEvent,
		runSpecialist:   defaultRunner,
		idleDelay:       product.AgentIdleDelay,
		agent:           agent,
	}
}

var workforceAgentToolByName = func() map[string]product.Agent {
	tools := map[string]product.Agent{}
	for _, agent := range product.SpecialistAgents() {
		tools[product.AgentToolName(agent.ID)] = agent
	}
	return tools
}()

func NotifyOffice(agentID, state, title, officeURL string) bool {
	payload := map[string]string{"agent_id": agentID, "state": state, "title": title}
	return postOfficeJSON(officeURL, "/agent-state", payload)
}

func PostOfficeEvent(event map[string]any, officeURL string) bool {
	return postOfficeJSON(officeURL, "/forge-event", event)
}

func postOfficeJSON(officeURL, path string, payload any) bool {
	if officeURL == "" {
		officeURL = product.DefaultOfficeURL()
	}
	body, _ := json.Marshal(payload)
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Post(stringsTrimRightSlash(officeURL)+path, "application/json", bytes.NewReader(body))
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func (s *serverState) notify(agentID, state, title, officeURL string) bool {
	notify := s.notifyOffice
	if notify == nil {
		notify = NotifyOffice
	}
	return notify(agentID, state, title, officeURL)
}

func (s *serverState) postRunEvent(event map[string]any, officeURL string) bool {
	post := s.postOfficeEvent
	if post == nil {
		post = PostOfficeEvent
	}
	return post(event, officeURL)
}

func (s *serverState) run(rt agentruntime.Runtime, agent product.Agent, prompt string, onOutput outputHandler) runResult {
	run := s.runSpecialist
	if run == nil {
		run = defaultRunner
	}
	return run(rt, agent, prompt, onOutput)
}

func (s *serverState) currentRuntime() (agentruntime.Runtime, error) {
	if s.runtime != nil {
		return s.runtime, nil
	}
	return agentruntime.FromEnv()
}

func (s *serverState) notifyIdleAfterDelay(agentID, title, officeURL string) bool {
	if s.idleDelay > 0 {
		time.Sleep(s.idleDelay)
	}
	return s.notify(agentID, product.OfficeStateIdle, title, officeURL)
}

func defaultRunner(rt agentruntime.Runtime, agent product.Agent, prompt string, onOutput outputHandler) runResult {
	bin, err := agentruntime.ResolveSpecialistBin(rt)
	if err != nil {
		return runResult{ExitCode: -1, Err: fmt.Errorf("resolve %s binary: %w", rt.Name(), err)}
	}
	cmd := exec.Command(bin, rt.SpecialistArgs(agent.ID, prompt)...)
	env := os.Environ()
	env = withEnv(env, mcpChildDispatchEnv, "1")
	env = withEnv(env, "NO_COLOR", "1")
	env = withEnv(env, "CLICOLOR", "0")
	env = withEnv(env, "TERM", "dumb")
	cmd.Env = env

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return runResult{ExitCode: -1, Err: err}
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return runResult{ExitCode: -1, Err: err}
	}

	if err := cmd.Start(); err != nil {
		return runResult{ExitCode: -1, Err: err}
	}

	var stdout, stderr bytes.Buffer
	var wg sync.WaitGroup
	wg.Add(2)
	go captureStream(stdoutPipe, &stdout, "stdout", onOutput, &wg)
	go captureStream(stderrPipe, &stderr, "stderr", onOutput, &wg)
	wg.Wait()

	err = cmd.Wait()
	exitCode := 0
	if err != nil {
		exitCode = -1
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		}
	}
	return runResult{Output: stdout.String(), Stderr: stderr.String(), ExitCode: exitCode, Err: err}
}

func captureStream(reader io.Reader, buffer *bytes.Buffer, stream string, onOutput outputHandler, wg *sync.WaitGroup) {
	defer wg.Done()
	chunk := make([]byte, 4096)
	for {
		n, err := reader.Read(chunk)
		if n > 0 {
			text := string(chunk[:n])
			_, _ = buffer.WriteString(text)
			if onOutput != nil {
				onOutput(stream, text)
			}
		}
		if err != nil {
			return
		}
	}
}

func withEnv(env []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		if !strings.HasPrefix(entry, prefix) {
			out = append(out, entry)
		}
	}
	return append(out, prefix+value)
}

func buildSpecialistPrompt(task, context, expectedOutput string) string {
	var prompt strings.Builder
	prompt.WriteString("Task:\n")
	prompt.WriteString(task)
	if context != "" {
		prompt.WriteString("\n\nContext:\n")
		prompt.WriteString(context)
	}
	if expectedOutput != "" {
		prompt.WriteString("\n\nExpected output:\n")
		prompt.WriteString(expectedOutput)
	}
	prompt.WriteString("\n\nFinal response contract:\n")
	prompt.WriteString("Return only a concise final user-facing answer in the final block. Do not include internal reasoning, todo logs, tool transcripts, or full command output in that block. Summarize changed files, verification, and blockers when relevant.\n")
	prompt.WriteString("End your response with this exact marker block, with each marker on its own line:\n")
	prompt.WriteString(finalAnswerStartMarker)
	prompt.WriteString("\n<final answer only>\n")
	prompt.WriteString(finalAnswerEndMarker)
	return prompt.String()
}

func findSpecialistAgent(id string) (product.Agent, bool) {
	for _, agent := range product.SpecialistAgents() {
		if agent.ID == id {
			return agent, true
		}
	}
	return product.Agent{}, false
}

func toolDefinitionForAgent(agent product.Agent) map[string]any {
	return map[string]any{
		"name":        product.AgentToolName(agent.ID),
		"description": agent.Description,
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"task":            map[string]any{"type": "string", "description": "The task or message for this specialist agent."},
				"context":         map[string]any{"type": "string", "description": "Optional project context, constraints, or relevant file references."},
				"expected_output": map[string]any{"type": "string", "description": "Optional requested response format."},
			},
			"required": []string{"task"},
		},
	}
}

func (s *serverState) toolDefinitions() map[string]any {
	tools := []map[string]any{}
	if s.agent != nil {
		tools = append(tools, toolDefinitionForAgent(*s.agent))
	} else {
		for _, agent := range product.SpecialistAgents() {
			tools = append(tools, toolDefinitionForAgent(agent))
		}
	}
	return map[string]any{"tools": tools}
}

func (s *serverState) agentForTool(name string) (product.Agent, bool) {
	if s.agent != nil {
		if name == product.AgentToolName(s.agent.ID) {
			return *s.agent, true
		}
		return product.Agent{}, false
	}
	agent, ok := workforceAgentToolByName[name]
	return agent, ok
}

func (s *serverState) handleToolCall(params callParams) map[string]any {
	args := params.Arguments
	if args == nil {
		args = map[string]any{}
	}
	task := strings.TrimSpace(toString(args["task"]))
	context := strings.TrimSpace(toString(args["context"]))
	expectedOutput := strings.TrimSpace(toString(args["expected_output"]))
	agent, ok := s.agentForTool(params.Name)
	if !ok {
		return validationFailureResult("unknown tool: " + params.Name)
	}
	if task == "" {
		return specialistFailureResult(agent, "", "task is required", "Provide a non-empty task and retry the specialist request.")
	}
	if os.Getenv(mcpChildDispatchEnv) == "1" {
		return specialistFailureResult(agent, task, "refusing nested Agent Workforce MCP specialist dispatch", "Complete the current specialist task directly instead of delegating to another Agent Workforce MCP specialist.")
	}
	rt, err := s.currentRuntime()
	if err != nil {
		return specialistFailureResult(agent, task, err.Error(), "Set "+agentruntime.EnvRuntime+" in the generated MCP config to a supported runtime and retry.")
	}
	if checker, ok := rt.(agentruntime.SpecialistConfigChecker); ok {
		if err := checker.CheckSpecialistConfig(); err != nil {
			return specialistFailureResult(agent, task, err.Error(), "Fix the specialist permission settings in the generated MCP config (rerun 'agent-workforce install') and retry.")
		}
	}
	prompt := buildSpecialistPrompt(task, context, expectedOutput)
	officeURL := os.Getenv("AGENT_WORKFORCE_OFFICE_URL")
	notified := s.notify(agent.ID, product.OfficeStateThinking, agent.Title, officeURL)
	runID := newRunID(agent.ID)
	s.postRunEvent(map[string]any{
		"type":      runStartedEvent,
		"run_id":    runID,
		"agent_id":  agent.ID,
		"title":     agent.Title,
		"task":      task,
		"prompt":    prompt,
		"sequence":  0,
		"timestamp": time.Now().UTC().Format(time.RFC3339Nano),
		"command":   agentruntime.SpecialistDisplayCommand(rt, agent.ID, prompt),
		"runtime":   rt.Name(),
	}, officeURL)
	parser := rt.NewOutputParser()
	var sequence int64
	var progressMu sync.Mutex
	lastProgressMessage := ""
	runStartedAt := time.Now()
	result := s.run(rt, agent, prompt, func(stream, chunk string) {
		for _, event := range parser.Feed(stream, chunk) {
			if event.Text == "" {
				continue
			}
			seq := atomic.AddInt64(&sequence, 1)
			if event.Kind == agentruntime.EventProgress {
				progressMu.Lock()
				isDuplicateProgress := event.Text == lastProgressMessage
				if !isDuplicateProgress {
					lastProgressMessage = event.Text
				}
				progressMu.Unlock()
				if isDuplicateProgress {
					continue
				}
				s.postRunEvent(map[string]any{
					"type":      progressEvent,
					"run_id":    runID,
					"agent_id":  agent.ID,
					"title":     agent.Title,
					"message":   event.Text,
					"sequence":  seq,
					"timestamp": time.Now().UTC().Format(time.RFC3339Nano),
				}, officeURL)
				continue
			}
			s.postRunEvent(map[string]any{
				"type":      outputEvent,
				"run_id":    runID,
				"agent_id":  agent.ID,
				"title":     agent.Title,
				"stream":    stream,
				"sequence":  seq,
				"chunk":     event.Text,
				"timestamp": time.Now().UTC().Format(time.RFC3339Nano),
			}, officeURL)
		}
	})
	runElapsed := time.Since(runStartedAt)
	outcome := parser.Finish(result.Output, result.Stderr)
	success := result.Err == nil && result.ExitCode == 0 && !outcome.Failed
	tokenUsage := outcome.Usage
	if tokenUsage == nil {
		tokenUsage = estimateTokenUsage(prompt, outcome.Transcript, outcome.Stderr)
	}
	s.postRunEvent(map[string]any{
		"type":        runFinishedEvent,
		"run_id":      runID,
		"agent_id":    agent.ID,
		"title":       agent.Title,
		"ok":          success,
		"exit_code":   result.ExitCode,
		"elapsed":     formatElapsed(runElapsed),
		"elapsed_ms":  runElapsed.Milliseconds(),
		"token_usage": tokenUsage,
		"sequence":    atomic.AddInt64(&sequence, 1),
		"timestamp":   time.Now().UTC().Format(time.RFC3339Nano),
	}, officeURL)
	if notified {
		s.notifyIdleAfterDelay(agent.ID, agent.Title, officeURL)
	}
	output := withDeniedCalls(extractFinalAnswer(outcome.Transcript), outcome.Denied)
	if success {
		return specialistSuccessResult(output)
	}
	return specialistFailureResult(agent, task, failureSummary(result, outcome, output), "Review the specialist diagnostic, address the failure, and retry the task.")
}

func newRunID(agentID string) string {
	serial := atomic.AddUint64(&runSerial, 1)
	cleanAgentID := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			return r
		}
		return '-'
	}, strings.ToLower(agentID))
	return fmt.Sprintf("%s-%d-%d", cleanAgentID, time.Now().UTC().UnixNano(), serial)
}

func extractFinalAnswer(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if marked, ok := extractMarkedFinalAnswer(value); ok {
		return marked
	}
	if section := extractLastMarkdownSection(value); section != "" {
		return section
	}
	return value
}

func extractMarkedFinalAnswer(value string) (string, bool) {
	value = agentruntime.StripANSI(value)
	value = strings.ReplaceAll(value, "\r", "\n")
	value = agentruntime.RemoveControlChars(value)
	start := strings.LastIndex(value, finalAnswerStartMarker)
	if start < 0 {
		return "", false
	}
	contentStart := start + len(finalAnswerStartMarker)
	end := strings.Index(value[contentStart:], finalAnswerEndMarker)
	if end < 0 {
		marked := strings.TrimSpace(value[contentStart:])
		return marked, marked != ""
	}
	marked := strings.TrimSpace(value[contentStart : contentStart+end])
	return marked, marked != ""
}

func extractLastMarkdownSection(value string) string {
	lines := strings.Split(value, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if isFinalMarkdownHeading(strings.TrimSpace(lines[i])) {
			return strings.TrimSpace(strings.Join(lines[i:], "\n"))
		}
	}
	return ""
}

func isFinalMarkdownHeading(line string) bool {
	return strings.HasPrefix(line, "## ") || strings.HasPrefix(line, "# ")
}

func estimateTokenUsage(prompt, output, stderr string) map[string]any {
	inputTokens := estimateTokens(prompt)
	outputTokens := estimateTokens(output)
	stderrTokens := estimateTokens(stderr)
	return map[string]any{
		"source":        "estimated",
		"estimated":     true,
		"input_tokens":  inputTokens,
		"output_tokens": outputTokens,
		"stderr_tokens": stderrTokens,
		"total_tokens":  inputTokens + outputTokens + stderrTokens,
	}
}

func estimateTokens(value string) int64 {
	value = strings.TrimSpace(agentruntime.RemoveControlChars(agentruntime.StripANSI(value)))
	if value == "" {
		return 0
	}
	matches := tokenEstimateRegexp.FindAllString(value, -1)
	if len(matches) == 0 {
		return 0
	}
	return int64(len(matches))
}

func formatElapsed(elapsed time.Duration) string {
	if elapsed < 0 {
		elapsed = 0
	}
	elapsed = elapsed.Round(time.Millisecond)
	if elapsed == 0 {
		return "0ms"
	}
	return elapsed.String()
}

func int64FromAny(value any) (int64, bool) {
	switch v := value.(type) {
	case int:
		return int64(v), true
	case int8:
		return int64(v), true
	case int16:
		return int64(v), true
	case int32:
		return int64(v), true
	case int64:
		return v, true
	case uint:
		return int64FromAny(uint64(v))
	case uint8:
		return int64(v), true
	case uint16:
		return int64(v), true
	case uint32:
		return int64(v), true
	case uint64:
		if v > uint64(1<<63-1) {
			return 0, false
		}
		return int64(v), true
	case float32:
		return int64(v), true
	case float64:
		return int64(v), true
	case json.Number:
		parsed, err := v.Int64()
		return parsed, err == nil
	default:
		return 0, false
	}
}

// withDeniedCalls appends the tool calls the runtime's permissions blocked, so
// the coordinator learns about them even if the specialist's answer omits them.
func withDeniedCalls(output string, denied []string) string {
	if len(denied) == 0 {
		return output
	}
	var out strings.Builder
	out.WriteString(strings.TrimSpace(output))
	if out.Len() > 0 {
		out.WriteString("\n\n")
	}
	out.WriteString("BLOCKED_BY_PERMISSIONS (these tool calls were denied and did not run; any result that depends on them is unverified):\n")
	for _, call := range denied {
		out.WriteString("- ")
		out.WriteString(call)
		out.WriteString("\n")
	}
	return strings.TrimSpace(out.String())
}

func specialistSuccessResult(output string) map[string]any {
	output = strings.TrimSpace(output)
	if output == "" {
		output = "Specialist completed successfully."
	}
	return mcpTextResult(output, false)
}

func validationFailureResult(summary string) map[string]any {
	return mcpTextResult(failureStatusText("", "", summary, ""), true)
}

func specialistFailureResult(agent product.Agent, task, summary, followUp string) map[string]any {
	return mcpTextResult(failureStatusText(agent.ID, task, summary, followUp), true)
}

func mcpTextResult(text string, isError bool) map[string]any {
	return map[string]any{
		"content": []map[string]string{{"type": "text", "text": strings.TrimSpace(text)}},
		"isError": isError,
	}
}

func failureStatusText(agentID, task, summary, followUp string) string {
	summary = strings.TrimSpace(summary)
	if summary == "" {
		summary = "Specialist request failed."
	}

	var out strings.Builder
	out.WriteString("STATUS: failed\n")
	if agentID != "" {
		out.WriteString("AGENT: ")
		out.WriteString(specialistStatusAgentID(agentID))
		out.WriteString("\n")
	}
	if strings.TrimSpace(task) != "" {
		out.WriteString("TASK: ")
		out.WriteString(compactText(task, 240))
		out.WriteString("\n")
	}
	if agentID != "" || strings.TrimSpace(task) != "" {
		out.WriteString("\n")
	}
	out.WriteString("SUMMARY:\n")
	out.WriteString(compactText(summary, maxFailureOutputChars))
	if strings.TrimSpace(followUp) != "" {
		out.WriteString("\n\nFOLLOW_UP:\n")
		out.WriteString(compactText(followUp, 600))
	}
	return strings.TrimSpace(out.String())
}

func specialistStatusAgentID(agentID string) string {
	return strings.ReplaceAll(strings.TrimSpace(agentID), "-", "_")
}

func failureSummary(result runResult, outcome agentruntime.Outcome, output string) string {
	parts := []string{"Specialist execution failed."}
	switch {
	case result.Err != nil:
		parts[0] = "Specialist execution failed: " + result.Err.Error() + "."
	case outcome.FailureDetail != "":
		parts[0] = "Specialist execution failed: " + outcome.FailureDetail + "."
	}
	if diagnostic := failureDiagnostic(output, outcome.Stderr); diagnostic != "" {
		parts = append(parts, "Diagnostic: "+compactText(diagnostic, 800))
	}
	return strings.Join(parts, " ")
}

func failureDiagnostic(output, stderr string) string {
	output = strings.TrimSpace(output)
	stderr = strings.TrimSpace(stderr)
	if stderr == "" {
		return output
	}
	if output == "" || output == stderr {
		return stderr
	}
	return stderr + " Additional output: " + output
}

func compactText(value string, limit int) string {
	value = strings.Join(strings.Fields(value), " ")
	if limit <= 0 || value == "" {
		return value
	}
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return strings.TrimSpace(string(runes[:limit])) + " [truncated]"
}

func initializeResult() map[string]any {
	return map[string]any{
		"protocolVersion": "2024-11-05",
		"capabilities": map[string]any{
			"tools": map[string]any{},
		},
		"serverInfo": map[string]string{"name": product.PackageName, "version": product.Version},
	}
}

func (s *serverState) handleRequest(req request) (map[string]any, bool) {
	switch req.Method {
	case "initialize":
		return map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": initializeResult()}, true
	case "notifications/initialized":
		return nil, false
	case "tools/list":
		return map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": s.toolDefinitions()}, true
	case "tools/call":
		var params callParams
		if err := json.Unmarshal(req.Params, &params); err != nil {
			if req.ID == nil {
				return nil, false
			}
			return map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32602, "message": "Invalid params"}}, true
		}
		result := s.handleToolCall(params)
		return map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result}, true
	default:
		if req.ID == nil {
			return nil, false
		}
		return map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32601, "message": "Method not found"}}, true
	}
}

func RunStdio() error {
	return RunStdioForAgent(nil)
}

func RunStdioForAgent(agent *product.Agent) error {
	return runStdio(os.Stdin, os.Stdout, agent)
}

func runStdio(in io.Reader, out io.Writer, agent *product.Agent) error {
	state := newServerState(agent)
	reader := bufio.NewReader(in)
	for {
		message, framed, err := readStdioMessage(reader)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if len(bytes.TrimSpace(message)) == 0 {
			continue
		}
		var req request
		if err := json.Unmarshal(message, &req); err != nil {
			writeStdioPayload(out, framed, map[string]any{"jsonrpc": "2.0", "error": map[string]any{"code": -32700, "message": "Invalid JSON"}})
			continue
		}
		response, ok := state.handleRequest(req)
		if ok {
			writeStdioPayload(out, framed, response)
		}
	}
}

func readStdioMessage(reader *bufio.Reader) ([]byte, bool, error) {
	for {
		b, err := reader.Peek(1)
		if err != nil {
			return nil, false, err
		}
		if b[0] != ' ' && b[0] != '\t' && b[0] != '\r' && b[0] != '\n' {
			break
		}
		if _, err := reader.ReadByte(); err != nil {
			return nil, false, err
		}
	}
	if hasContentLengthHeader(reader) {
		return readFramedMessage(reader)
	}
	line, err := reader.ReadBytes('\n')
	if errors.Is(err, io.EOF) && len(line) > 0 {
		return bytes.TrimSpace(line), false, nil
	}
	return bytes.TrimSpace(line), false, err
}

func hasContentLengthHeader(reader *bufio.Reader) bool {
	prefix := "Content-Length:"
	data, err := reader.Peek(len(prefix))
	return err == nil && strings.EqualFold(string(data), prefix)
}

func readFramedMessage(reader *bufio.Reader) ([]byte, bool, error) {
	contentLength := -1
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return nil, true, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(key), "Content-Length") {
			length, err := strconv.Atoi(strings.TrimSpace(value))
			if err != nil || length < 0 {
				return nil, true, fmt.Errorf("invalid Content-Length header: %q", value)
			}
			contentLength = length
		}
	}
	if contentLength < 0 {
		return nil, true, errors.New("missing Content-Length header")
	}
	if contentLength > maxStdioMessageBytes {
		return nil, true, fmt.Errorf("Content-Length %d exceeds limit %d", contentLength, maxStdioMessageBytes)
	}
	body := make([]byte, contentLength)
	_, err := io.ReadFull(reader, body)
	return body, true, err
}

func writeStdioPayload(out io.Writer, framed bool, payload any) {
	if framed {
		writeFramed(out, payload)
		return
	}
	writeJSONLine(out, payload)
}

func writeFramed(out io.Writer, payload any) {
	data, _ := json.Marshal(payload)
	fmt.Fprintf(out, "Content-Length: %d\r\n\r\n", len(data))
	_, _ = out.Write(data)
}

func writeJSONLine(out io.Writer, payload any) {
	data, _ := json.Marshal(payload)
	fmt.Fprintln(out, string(data))
}

func Execute() error {
	var notify bool
	var agentID, state, title, officeURL, scopedAgentID string
	cmd := &cobra.Command{
		Use:   product.MCPCommand,
		Short: "Agent Workforce MCP server",
		RunE: func(cmd *cobra.Command, args []string) error {
			if notify {
				if agentID == "" || state == "" {
					return errors.New("--agent-id and --state are required with --notify")
				}
				if state != product.OfficeStateThinking && state != product.OfficeStateIdle {
					return fmt.Errorf("--state must be %s or %s", product.OfficeStateThinking, product.OfficeStateIdle)
				}
				if !NotifyOffice(agentID, state, title, officeURL) {
					return errors.New("office notification failed")
				}
				return nil
			}
			if scopedAgentID == "" {
				return RunStdio()
			}
			scopedAgent, ok := findSpecialistAgent(scopedAgentID)
			if !ok {
				return fmt.Errorf("unknown specialist agent: %s", scopedAgentID)
			}
			return RunStdioForAgent(&scopedAgent)
		},
	}
	cmd.Flags().BoolVar(&notify, "notify", false, "Send one office notification and exit.")
	cmd.Flags().StringVar(&scopedAgentID, "agent", "", "Specialist agent id served by this MCP instance.")
	cmd.Flags().StringVar(&agentID, "agent-id", "", "Agent id to notify.")
	cmd.Flags().StringVar(&state, "state", "", fmt.Sprintf("Agent state: %s or %s.", product.OfficeStateThinking, product.OfficeStateIdle))
	cmd.Flags().StringVar(&title, "title", "", "Optional display title.")
	cmd.Flags().StringVar(&officeURL, "office-url", envDefault("AGENT_WORKFORCE_OFFICE_URL", product.DefaultOfficeURL()), "Pixel office URL.")
	return cmd.Execute()
}

func toString(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

func envDefault(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func stringsTrimRightSlash(value string) string {
	for len(value) > 0 && value[len(value)-1] == '/' {
		value = value[:len(value)-1]
	}
	return value
}
