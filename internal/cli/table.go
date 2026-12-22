package cli

import (
	"io"
	"os"
	"slices"
	"strings"
	"unicode"

	"github.com/mattn/go-runewidth"
	"golang.org/x/term"
)

const (
	columnGap = "  "
	minColumn = 6 // A column does not get narrower than this, even when a line then is too long.
)

// cells measures text in terminal cells. Characters such as Japanese and Chinese ones fill two.
// Those whose width depends on the font count as one, as in current terminals.
var cells = &runewidth.Condition{StrictEmojiNeutral: true}

// table shows a title and rows in aligned columns. In a terminal, long texts continue on the next
// line. Otherwise each row is one line, so that other programs can read it.
func (p *Program) table(title string, header []string, rows [][]string) error {
	lines := [][]string{header, nil}
	for _, row := range rows {
		line := make([]string, len(row))
		for i, text := range row {
			line[i] = strings.Map(printable, text)
		}
		lines = append(lines, line)
	}
	widths := columnWidths(lines, terminalWidth(p.Stdout))
	lines[1] = make([]string, len(header))
	for i, width := range widths {
		lines[1][i] = strings.Repeat("-", width)
	}

	var text strings.Builder
	text.WriteString(title + "\n")
	for _, line := range lines {
		writeRow(&text, line, widths)
	}
	_, err := io.WriteString(p.Stdout, text.String())
	return err
}

// printable replaces the characters that would break a table or control the terminal.
func printable(r rune) rune {
	if unicode.IsControl(r) {
		return ' '
	}
	return r
}

// columnWidths returns the width of each column in cells. If the lines do not fit in available
// cells, the widest columns get narrower. 0 means that there is no limit.
func columnWidths(lines [][]string, available int) []int {
	widths := make([]int, len(lines[0]))
	for _, line := range lines {
		for i, text := range line {
			widths[i] = max(widths[i], cells.StringWidth(text))
		}
	}
	if available <= 0 {
		return widths
	}
	available -= len(columnGap) * (len(widths) - 1)
	limited := func(limit int) []int {
		narrow := slices.Clone(widths)
		for i := range narrow {
			narrow[i] = min(narrow[i], limit)
		}
		return narrow
	}
	limit := max(slices.Max(widths), minColumn)
	for limit > minColumn && sum(limited(limit)) > available {
		limit--
	}
	return limited(limit)
}

func sum(numbers []int) (total int) {
	for _, number := range numbers {
		total += number
	}
	return total
}

// writeRow writes a row, which takes as many lines as its longest text needs.
func writeRow(text *strings.Builder, row []string, widths []int) {
	columns := make([][]string, len(row))
	height := 1
	for i, value := range row {
		columns[i] = []string{value}
		if cells.StringWidth(value) > widths[i] {
			columns[i] = strings.Split(cells.Wrap(value, widths[i]), "\n")
		}
		height = max(height, len(columns[i]))
	}
	for number := range height {
		var line strings.Builder
		for i, column := range columns {
			value := ""
			if number < len(column) {
				value = column[number]
			}
			line.WriteString(cells.FillRight(value, widths[i]) + columnGap)
		}
		text.WriteString(strings.TrimRight(line.String(), " ") + "\n")
	}
}

// terminalWidth returns the number of cells in a line of the terminal, or 0 when w is not one.
func terminalWidth(w io.Writer) int {
	file, ok := w.(*os.File)
	if !ok {
		return 0
	}
	width, _, err := term.GetSize(int(file.Fd()))
	if err != nil {
		return 0
	}
	return width
}
