package cli

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/mattn/go-runewidth"

	"github.com/donske07/agent-workforce/internal/agentruntime"
)

// renderMarkdown formats the markdown an agent returns for a terminal. It
// covers what agents write in practice (headings, lists, emphasis, inline and
// fenced code, quotes, rules, links and pipe tables) and leaves anything else
// as written. Without colour it still drops markup characters and lines up
// tables. width is the terminal width, used for rules and tables.
func renderMarkdown(source string, colour bool, width int) string {
	if width <= 0 {
		width = 80
	}
	r := mdRenderer{colour: colour, width: width}
	lines := strings.Split(strings.ReplaceAll(source, "\r\n", "\n"), "\n")
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		switch {
		case r.fence != "":
			if strings.HasPrefix(trimmed, r.fence) {
				r.fence = ""
				continue
			}
			r.emit(r.style(ansiDim, "  │ ") + line)
		case strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~"):
			r.fence = trimmed[:3]
		case isTableRow(trimmed) && i+1 < len(lines) && isTableSeparator(strings.TrimSpace(lines[i+1])):
			end := i + 2
			for end < len(lines) && isTableRow(strings.TrimSpace(lines[end])) {
				end++
			}
			r.table(lines[i:end])
			i = end - 1
		default:
			r.block(line)
		}
	}
	return strings.TrimRight(strings.Join(r.out, "\n"), "\n") + "\n"
}

const (
	ansiBold      = "\x1b[1m"
	ansiDim       = "\x1b[2m"
	ansiItalic    = "\x1b[3m"
	ansiUnderline = "\x1b[4m"
	ansiCyan      = "\x1b[36m"
	ansiYellow    = "\x1b[33m"
	ansiReset     = "\x1b[0m"
)

var (
	mdHeading    = regexp.MustCompile(`^(#{1,6})\s+(.*?)\s*#*\s*$`)
	mdRule       = regexp.MustCompile(`^\s*(?:(?:-\s*){3,}|(?:\*\s*){3,}|(?:_\s*){3,})$`)
	mdQuote      = regexp.MustCompile(`^\s*>\s?(.*)$`)
	mdBullet     = regexp.MustCompile(`^(\s*)[-*+]\s+(.*)$`)
	mdNumbered   = regexp.MustCompile(`^(\s*)(\d+[.)])\s+(.*)$`)
	mdTask       = regexp.MustCompile(`^\[([ xX])\]\s+(.*)$`)
	mdCode       = regexp.MustCompile("`([^`]+)`")
	mdLink       = regexp.MustCompile(`\[([^\]]+)\]\(([^)\s]+)\)`)
	mdBold       = regexp.MustCompile(`\*\*([^*]+?)\*\*|__([^_]+?)__`)
	mdItalic     = regexp.MustCompile(`(^|[^*\w])\*([^*\s][^*]*?)\*($|[^*\w])`)
	mdUnderscore = regexp.MustCompile(`(^|[^_\w])_([^_\s][^_]*?)_($|[^_\w])`)
	mdSeparator  = regexp.MustCompile(`^:?-+:?$`)
	mdCodeToken  = regexp.MustCompile("\x00(\\d+)\x00")
)

type mdRenderer struct {
	colour bool
	width  int
	fence  string
	out    []string
}

// emit adds a line, keeping at most one blank line in a row.
func (r *mdRenderer) emit(line string) {
	if strings.TrimSpace(line) == "" {
		if len(r.out) == 0 || r.out[len(r.out)-1] == "" {
			return
		}
		line = ""
	}
	r.out = append(r.out, line)
}

func (r *mdRenderer) style(code, text string) string {
	if !r.colour || text == "" {
		return text
	}
	return code + text + ansiReset
}

func (r *mdRenderer) block(line string) {
	if m := mdHeading.FindStringSubmatch(line); m != nil {
		r.emit("")
		text := r.inline(m[2])
		level := len(m[1])
		switch {
		case !r.colour && level <= 2:
			r.emit(text)
			r.emit(strings.Repeat("─", min(visibleWidth(text), r.width)))
		case level <= 2:
			r.emit(r.style(ansiBold+ansiCyan, text))
		default:
			r.emit(r.style(ansiBold, text))
		}
		return
	}
	if mdRule.MatchString(line) {
		r.emit(r.style(ansiDim, strings.Repeat("─", min(r.width, 60))))
		return
	}
	if m := mdQuote.FindStringSubmatch(line); m != nil {
		r.emit(r.style(ansiDim, "│ ") + r.inline(m[1]))
		return
	}
	if m := mdBullet.FindStringSubmatch(line); m != nil {
		marker, text := "•", m[2]
		if task := mdTask.FindStringSubmatch(text); task != nil {
			marker, text = "☐", task[2]
			if task[1] != " " {
				marker = "☑"
			}
		}
		r.emit(m[1] + r.style(ansiCyan, marker) + " " + r.inline(text))
		return
	}
	if m := mdNumbered.FindStringSubmatch(line); m != nil {
		r.emit(m[1] + r.style(ansiCyan, m[2]) + " " + r.inline(m[3]))
		return
	}
	r.emit(r.inline(line))
}

// inline formats code spans, links and emphasis within one line.
func (r *mdRenderer) inline(text string) string {
	// Code spans are set aside first so markup inside them is kept as written.
	var spans []string
	text = mdCode.ReplaceAllStringFunc(text, func(match string) string {
		spans = append(spans, mdCode.FindStringSubmatch(match)[1])
		return fmt.Sprintf("\x00%d\x00", len(spans)-1)
	})
	text = mdLink.ReplaceAllStringFunc(text, func(match string) string {
		m := mdLink.FindStringSubmatch(match)
		if m[1] == m[2] {
			return r.style(ansiUnderline, m[2])
		}
		return r.style(ansiUnderline, m[1]) + r.style(ansiDim, " ("+m[2]+")")
	})
	text = mdBold.ReplaceAllStringFunc(text, func(match string) string {
		m := mdBold.FindStringSubmatch(match)
		return r.style(ansiBold, m[1]+m[2])
	})
	for _, pattern := range []*regexp.Regexp{mdItalic, mdUnderscore} {
		text = pattern.ReplaceAllStringFunc(text, func(match string) string {
			m := pattern.FindStringSubmatch(match)
			return m[1] + r.style(ansiItalic, m[2]) + m[3]
		})
	}
	return mdCodeToken.ReplaceAllStringFunc(text, func(match string) string {
		var index int
		fmt.Sscanf(mdCodeToken.FindStringSubmatch(match)[1], "%d", &index)
		if !r.colour {
			return "`" + spans[index] + "`"
		}
		return r.style(ansiYellow, spans[index])
	})
}

func isTableRow(line string) bool {
	return strings.HasPrefix(line, "|") && strings.Count(line, "|") >= 2
}

func isTableSeparator(line string) bool {
	if !isTableRow(line) {
		return false
	}
	for _, cell := range tableCells(line) {
		if !mdSeparator.MatchString(strings.TrimSpace(cell)) {
			return false
		}
	}
	return true
}

func tableCells(line string) []string {
	line = strings.TrimSpace(line)
	line = strings.TrimPrefix(line, "|")
	line = strings.TrimSuffix(line, "|")
	cells := strings.Split(line, "|")
	for i := range cells {
		cells[i] = strings.TrimSpace(cells[i])
	}
	return cells
}

// table lines up a pipe table's columns. A table too wide for the terminal is
// written one row at a time as "header: value" pairs instead.
func (r *mdRenderer) table(lines []string) {
	header := tableCells(lines[0])
	columns := len(header)
	rows := [][]string{}
	for _, line := range lines[2:] {
		cells := tableCells(line)
		for len(cells) < columns {
			cells = append(cells, "")
		}
		rows = append(rows, cells[:columns])
	}
	render := func(cells []string) []string {
		out := make([]string, len(cells))
		for i, cell := range cells {
			out[i] = r.inline(cell)
		}
		return out
	}
	head := render(header)
	body := make([][]string, len(rows))
	widths := make([]int, columns)
	for i, cell := range head {
		widths[i] = visibleWidth(cell)
	}
	for i, row := range rows {
		body[i] = render(row)
		for j, cell := range body[i] {
			widths[j] = max(widths[j], visibleWidth(cell))
		}
	}
	total := 3 * (columns - 1)
	for _, w := range widths {
		total += w
	}

	r.emit("")
	if total > r.width {
		for _, row := range body {
			for j, cell := range row {
				if cell == "" {
					continue
				}
				prefix := "  "
				if j == 0 {
					prefix = r.style(ansiCyan, "•") + " "
				}
				r.emit(prefix + r.style(ansiBold, head[j]+":") + " " + cell)
			}
		}
		r.emit("")
		return
	}
	join := func(cells []string, bold bool) string {
		parts := make([]string, len(cells))
		for i, cell := range cells {
			padded := cell + strings.Repeat(" ", widths[i]-visibleWidth(cell))
			if bold {
				padded = r.style(ansiBold, padded)
			}
			parts[i] = padded
		}
		return strings.TrimRight(strings.Join(parts, r.style(ansiDim, " │ ")), " ")
	}
	r.emit(join(head, true))
	rule := make([]string, columns)
	for i, w := range widths {
		rule[i] = strings.Repeat("─", w)
	}
	r.emit(r.style(ansiDim, strings.Join(rule, "─┼─")))
	for _, row := range body {
		r.emit(join(row, false))
	}
	r.emit("")
}

func visibleWidth(text string) int {
	return runewidth.StringWidth(agentruntime.StripANSI(text))
}
