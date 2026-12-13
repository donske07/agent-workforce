package agentruntime

import (
	"regexp"
	"strconv"
	"strings"
)

// StreamEventKind classifies streamed specialist output for the Office.
type StreamEventKind string

const (
	EventOutput   StreamEventKind = "output"
	EventProgress StreamEventKind = "progress"
)

// StreamEvent is one piece of streamed specialist output.
type StreamEvent struct {
	Kind StreamEventKind
	Text string
}

// Outcome is what a parser extracts from a finished specialist run.
type Outcome struct {
	// Transcript is the cleaned output the final answer is extracted from.
	Transcript string
	// Stderr is the cleaned stderr, used for failure diagnostics.
	Stderr string
	// Failed is true when the runtime reported a failure despite exiting 0.
	Failed bool
	// FailureDetail describes a failure the runtime reported.
	FailureDetail string
	// Usage holds token usage the runtime reported; nil when it reports none.
	Usage map[string]any
	// Denied describes tool calls the runtime's permission settings blocked,
	// such as shell commands with no allow rule. Those calls did not run.
	Denied []string
}

// OutputParser turns one specialist run's raw output into Office events and a
// final outcome. Feed may be called concurrently for stdout and stderr.
type OutputParser interface {
	Feed(stream, chunk string) []StreamEvent
	Finish(stdout, stderr string) Outcome
}

var (
	ansiCSIRegexp = regexp.MustCompile("\x1b\\[[0-?]*[ -/]*[@-~]")
	ansiOSCRegexp = regexp.MustCompile("\x1b\\][^\x07]*(\x07|\x1b\\\\)")
)

// StripANSI removes ANSI escape sequences.
func StripANSI(value string) string {
	return ansiCSIRegexp.ReplaceAllString(ansiOSCRegexp.ReplaceAllString(value, ""), "")
}

// RemoveControlChars drops control characters other than tab and newline.
func RemoveControlChars(value string) string {
	return strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' {
			return r
		}
		if r < 32 || r == 127 {
			return -1
		}
		return r
	}, value)
}

// ChunkText splits text into pieces of at most chunkLimit runes. Blank text
// yields no chunks.
func ChunkText(value string, chunkLimit int) []string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	if chunkLimit <= 0 {
		return []string{value}
	}
	runes := []rune(value)
	chunks := make([]string, 0, (len(runes)/chunkLimit)+1)
	for len(runes) > chunkLimit {
		chunks = append(chunks, string(runes[:chunkLimit]))
		runes = runes[chunkLimit:]
	}
	if len(runes) > 0 {
		chunks = append(chunks, string(runes))
	}
	return chunks
}

// TruncateText shortens text to limit runes, marking the cut.
func TruncateText(value string, limit int) string {
	value = strings.TrimSpace(value)
	if limit <= 0 || value == "" {
		return value
	}
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return strings.TrimSpace(string(runes[:limit])) + "\n\n[output truncated]"
}

// IsFinalAnswerMarker reports whether a trimmed line is a final-answer marker.
func IsFinalAnswerMarker(line string) bool {
	return line == FinalAnswerStartMarker || line == FinalAnswerEndMarker
}

// cleanPlainText strips escapes and control characters and collapses runs of
// blank lines, for runtimes whose output needs no further filtering.
func cleanPlainText(value string) string {
	value = strings.ReplaceAll(StripANSI(value), "\r", "\n")
	lines := strings.Split(value, "\n")
	kept := make([]string, 0, len(lines))
	previousBlank := false
	for _, line := range lines {
		line = strings.TrimRight(RemoveControlChars(line), " \t")
		if strings.TrimSpace(line) == "" {
			if !previousBlank && len(kept) > 0 {
				kept = append(kept, "")
				previousBlank = true
			}
			continue
		}
		kept = append(kept, line)
		previousBlank = false
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}

func quote(value string) string { return strconv.Quote(value) }
