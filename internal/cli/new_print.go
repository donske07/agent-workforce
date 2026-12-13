package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"

	"github.com/charmbracelet/x/term"

	"github.com/donske07/agent-workforce/internal/agentruntime"
)

// stdoutIsTerminal reports whether formatted output can be shown. Replaced in
// tests.
var stdoutIsTerminal = func() bool { return term.IsTerminal(os.Stdout.Fd()) }

// printRunner runs a print-mode coordinator session through a PrintStreamer.
// Replaced in tests.
var printRunner = runFormattedPrint

type printView struct {
	stdout io.Writer
	stderr io.Writer
	colour bool
	width  int
}

func terminalView() printView {
	width, _, err := term.GetSize(os.Stdout.Fd())
	if err != nil || width <= 0 {
		width = 80
	}
	return printView{stdout: os.Stdout, stderr: os.Stderr, colour: colourAllowed(), width: width}
}

// colourAllowed follows the NO_COLOR convention (https://no-color.org).
func colourAllowed() bool {
	return os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb"
}

// runFormattedPrint runs the coordinator with structured output, writes one
// progress line per tool call to stderr, then renders the final answer to
// stdout. The runtime's own stderr (warnings, errors) passes straight through.
func runFormattedPrint(bin string, args []string, streamer agentruntime.PrintStreamer) error {
	cmd := exec.Command(bin, args...)
	cmd.Stdin = os.Stdin
	cmd.Stderr = os.Stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	view := terminalView()
	result, readErr := view.follow(stdout, streamer)
	waitErr := cmd.Wait()
	return view.finish(result, errors.Join(readErr, waitErr))
}

// follow reads the run's events and reports progress as it happens.
func (v printView) follow(r io.Reader, streamer agentruntime.PrintStreamer) (agentruntime.PrintResult, error) {
	start := time.Now()
	started := map[string]time.Time{}
	v.progress(v.dim("Coordinator working…"))
	result, err := streamer.ReadPrintStream(r, func(event agentruntime.PrintEvent) {
		switch event.Kind {
		case agentruntime.PrintOutput:
			fmt.Fprintln(v.stderr, event.Text)
		case agentruntime.PrintToolStarted:
			started[event.ID] = time.Now()
			if event.Specialist != "" {
				v.progress(v.paint(ansiCyan, "→") + " " + v.paint(ansiBold, event.Specialist) + " working…")
			} else {
				v.progress(v.dim("· " + event.Tool))
			}
		case agentruntime.PrintToolFinished:
			if event.Specialist == "" {
				return
			}
			elapsed := v.dim(formatDuration(time.Since(started[event.ID])))
			if event.Failed {
				v.progress(v.paint(ansiYellow, "✗") + " " + v.paint(ansiBold, event.Specialist) + " failed " + elapsed)
			} else {
				v.progress(v.paint(ansiCyan, "✓") + " " + v.paint(ansiBold, event.Specialist) + " done " + elapsed)
			}
		}
	})
	v.progress(v.dim("Finished in " + formatDuration(time.Since(start))))
	return result, err
}

// finish writes the answer and turns an unsuccessful run into an error.
func (v printView) finish(result agentruntime.PrintResult, runErr error) error {
	if result.Answer != "" {
		fmt.Fprintln(v.stderr)
		fmt.Fprint(v.stdout, renderMarkdown(result.Answer, v.colour, v.width))
	}
	switch {
	case result.Failed:
		return errors.New(result.Detail)
	case runErr != nil:
		return runErr
	case !result.Complete:
		return errors.New("the coordinator stopped before giving a final answer")
	}
	return nil
}

func (v printView) progress(line string) { fmt.Fprintln(v.stderr, "  "+line) }

func (v printView) paint(code, text string) string {
	if !v.colour {
		return text
	}
	return code + text + ansiReset
}

func (v printView) dim(text string) string { return v.paint(ansiDim, text) }

func formatDuration(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%.0fs", d.Seconds())
	}
	return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
}
